// 临时生成素材、配置和模型占位，启动真实 Go 后端；返回的函数负责收尾。
// 去重和打标走真实的 worker / CLI，仅把推理换成 fakes/ 里的替身，不需要下载模型。
//
//   LDOS_GOLDEN_TOOL_PYTHON     模型解释器（默认 .venv/bin/python）
//   LDOS_GOLDEN_KEEP=1          收尾时保留临时目录（后端日志在 <临时目录>/backend.log）

import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, openSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const HERE = dirname(fileURLToPath(import.meta.url));
const REPO = resolve(HERE, "../../..");
const FAKES = join(HERE, "fakes");
/** 开发服务器的 origin，由后端通过 LDOS_DESKTOP_ORIGIN 允许跨源访问。 */
const DEV_ORIGIN = "http://localhost:1420";

/** 传给用例的路径和地址（globalSetup 写进 process.env，worker 进程继承）。 */
export interface GoldenEnv {
  readonly apiOrigin: string;
  /** 导入的图片文件夹。 */
  readonly source: string;
  /** 导出目标目录。 */
  readonly exportTarget: string;
}

export function goldenEnv(): GoldenEnv {
  const apiOrigin = process.env.LDOS_GOLDEN_API;
  const source = process.env.LDOS_GOLDEN_SOURCE;
  const exportTarget = process.env.LDOS_GOLDEN_EXPORT;
  if (!apiOrigin || !source || !exportTarget) throw new Error("黄金路径要用 playwright.golden.config.ts 跑（npm run test:e2e:golden）");
  return { apiOrigin, source, exportTarget };
}

function python(variable: string, fallback: string): string {
  const path = process.env[variable] || join(REPO, fallback);
  if (!existsSync(path)) throw new Error(`找不到 ${path}：先跑 scripts/setup-linux.sh，或用 ${variable} 指定解释器`);
  return path;
}

function freePort(): Promise<number> {
  return new Promise((done, fail) => {
    const server = createServer();
    server.once("error", fail);
    server.listen(0, "127.0.0.1", () => {
      const address = server.address();
      server.close(() => (typeof address === "object" && address ? done(address.port) : fail(new Error("no port"))));
    });
  });
}

function exited(child: ChildProcess): Promise<void> {
  return child.exitCode !== null || child.signalCode !== null
    ? Promise.resolve()
    : new Promise((done) => child.once("exit", () => done()));
}

async function waitHealthy(origin: string, child: ChildProcess, log: string): Promise<void> {
  const deadline = Date.now() + 60_000;
  while (Date.now() < deadline) {
    if (child.exitCode !== null) break;
    try {
      const response = await fetch(`${origin}/healthz`);
      if (response.ok) return;
    } catch {
      // 还没开始监听。
    }
    await new Promise((done) => setTimeout(done, 250));
  }
  const tail = readFileSync(log, "utf8").split("\n").slice(-30).join("\n");
  throw new Error(`后端没有就绪（退出码 ${child.exitCode}）：\n${tail}`);
}

export default async function globalSetup(): Promise<() => Promise<void>> {
  const backendBin = join(REPO, "backend", "build", "ldos-backend");
  if (!existsSync(backendBin)) throw new Error("找不到 Go 后端：先跑 scripts/setup-linux.sh 或 npm run build:backend");
  const toolPython = python("LDOS_GOLDEN_TOOL_PYTHON", ".venv/bin/python");

  const root = mkdtempSync(join(tmpdir(), "ldos-golden-"));
  const data = join(root, "data");
  const source = join(root, "pictures", "golden_set");
  const exportTarget = join(root, "export");
  const dedupModels = join(data, "models", "dedup");
  const taggerModels = join(data, "models", "tagger");
  for (const directory of [data, exportTarget, join(root, "bin")]) mkdirSync(directory, { recursive: true });
  execFileSync(toolPython, [join(FAKES, "prepare.py"), source, dedupModels, taggerModels], { stdio: "inherit" });

  // 去重 Python 的替身：过滤模型探测交给 filter_probe.py，worker 等其余调用照常交给真实解释器。
  const dedupPython = join(root, "bin", "dedup-python");
  writeFileSync(dedupPython, [
    "#!/bin/sh",
    'case "$1" in',
    `  */review_filter_models.py) shift; exec '${toolPython}' '${join(FAKES, "filter_probe.py")}' "$@" ;;`,
    "esac",
    `exec '${toolPython}' "$@"`,
    "",
  ].join("\n"));
  chmodSync(dedupPython, 0o755);

  const port = await freePort();
  const runtime = join(data, "runtime");
  const credentials = join(data, "credentials");
  const config = join(data, "config.json");
  writeFileSync(config, JSON.stringify({
    workspace_dir: REPO,
    runtime_dir: runtime,
    database_path: join(runtime, "backend.sqlite3"),
    default_output_root: join(data, "downloads"),
    allowed_output_roots: [join(data, "downloads")],
    allowed_config_roots: [credentials],
    allowed_cookie_roots: [credentials],
    server: { host: "127.0.0.1", port, cors_origins: [], allow_private_targets: false, strict_target_dns: true },
    encrypted_dns: { enabled: false },
    gallery: {
      cache_file: join(credentials, "managed", "cache.sqlite3"),
      migrate_default_auth: false,
    },
    auth: { chrome_executable: "", authorization_proxy: "" },
    proxy: {
      enabled: false,
      auto_start: false,
      engine: "native",
      subscription_urls: [],
      inline_nodes: [],
      allowed_node_roots: [join(data, "subscriptions")],
      transport_core_enabled: false,
    },
    dedup: {
      enabled: true,
      python_executable: dedupPython,
      worker_script: join(FAKES, "dedup_worker.py"),
      core_script: join(REPO, "dedup", "dedup_core.py"),
      model_dir: dedupModels,
      device: "cpu",
      workers: 1,
      no_sscd: true,
      poll_interval_seconds: 0.2,
    },
    tagger: {
      enabled: true,
      python_executable: toolPython,
      cli_script: join(FAKES, "tagger_cli.py"),
      model_dir: taggerModels,
      cache_path: join(data, "tagger", "tags.sqlite3"),
    },
  }, null, 2), { mode: 0o600 });

  const log = join(root, "backend.log");
  const output = openSync(log, "a");
  const local = "localhost,127.0.0.1,::1";
  // stdin 留着不关：GDL_BACKEND_PARENT_PIPE=1 时后端读到 EOF 就退出，测试进程意外退出也不会留下后端。
  const backend = spawn(backendBin, ["--config", config], {
    cwd: join(REPO, "gallery-dl-backend"),
    env: {
      ...process.env,
      GDL_BACKEND_PARENT_PIPE: "1",
      LDOS_DESKTOP_ORIGIN: DEV_ORIGIN,
      LDOS_DARKROOM_DIR: join(root, "darkroom-copies"),
      no_proxy: local,
      NO_PROXY: local,
    },
    stdio: ["pipe", output, output],
  });
  const apiOrigin = `http://127.0.0.1:${port}`;

  const teardown = async () => {
    backend.stdin?.end();
    const stopped = await Promise.race([exited(backend).then(() => true), new Promise((done) => setTimeout(() => done(false), 15_000))]);
    if (!stopped) {
      backend.kill("SIGKILL");
      await exited(backend);
    }
    if (process.env.LDOS_GOLDEN_KEEP === "1") console.log(`黄金路径临时目录保留在 ${root}`);
    else rmSync(root, { recursive: true, force: true });
  };

  try {
    await waitHealthy(apiOrigin, backend, log);
  } catch (error) {
    await teardown();
    throw error;
  }
  process.env.LDOS_GOLDEN_API = apiOrigin;
  process.env.LDOS_GOLDEN_SOURCE = source;
  process.env.LDOS_GOLDEN_EXPORT = exportTarget;
  return teardown;
}
