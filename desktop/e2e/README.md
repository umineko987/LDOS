# 端到端测试

在 `desktop/` 目录运行以下命令。常规套件用 Playwright + Chromium 在浏览器中模拟后端；黄金路径单独启动真实 Go 后端。

```sh
npm run test:e2e                      # 两个项目都跑
LDOS_E2E_DEV_ONLY=1 npm run test:e2e  # 只启动开发服务器并运行 dev 项目
npx playwright test e2e/gfx.spec.ts   # 单个文件
npm run test:e2e:ui                   # 交互式调试
```

Linux 上有 `/usr/bin/chromium` 时直接用它；别的路径用 `LDOS_CHROMIUM_PATH` 指定。

设了 `http_proxy` 的 shell 里，Playwright 等待 `localhost:1420` 的探测会走代理（代理回 502），
等满 60 秒报 `Timed out waiting ... from config.webServer`。代理不用关，把本地地址加进白名单：
`no_proxy=localhost,127.0.0.1,::1 NO_PROXY=localhost,127.0.0.1,::1 npm run test:e2e`。

## 两个项目

| 项目 | 匹配 | 服务 | CSP |
| --- | --- | --- | --- |
| `dev` | 常规 `*.spec.ts`，不含 `*.dist.spec.ts` | `npm run dev:web`，`:1420` | Vite 给 HTML 响应加上 [`csp.json`](../csp.json) 的 `development` 策略 |
| `dist` | `*.dist.spec.ts` | `npm run build:web` 后用 `node scripts/serve-dist.mjs 1421` 提供静态文件 | 同一文件的 `production` 策略 |

本地会复用已经在跑的服务（`reuseExistingServer`），CI 上每次重新起。

`--project=dev` 只筛选用例，默认仍会启动 `dist` 服务并构建静态产物。`LDOS_E2E_DEV_ONLY=1` 同时跳过 `dist` 项目和服务，适合复现 [CI 的桌面工作流回归](../../.github/workflows/ci.yml)；具体文件以该任务的 `npm run test:e2e` 命令为准。验证生产 CSP 时不要设置此变量。

## 自动生效的夹具（`fixtures/test.ts`）

从 `./fixtures/test` 导入 `test` 和 `expect`，不要直接用 `@playwright/test` 的；下面这些对每条用例都生效：

- **runtimeErrors**：出现 `pageerror`、`console.error` 或静态资源 4xx/5xx 时用例失败。接口的 4xx/5xx 不算（错误路径是要测的）。
  `shell.spec.ts` 模拟路由模块加载失败时用 `test.use({ allowConsoleErrors: true })` 放行预期的 `console.error`；未捕获异常和静态资源错误仍会导致用例失败。
- **cspViolations**：页面里任何 `securitypolicyviolation` 事件都会让用例失败。
- **backend**：默认用 `mockHealthyBackend()` 模拟一个健康的后端（`/healthz`、`/readyz`、`/api/v1/config`），启动门直接放行；
  再用 `mockQuietRealtime()` 给外壳一个空的任务快照和不发事件的 SSE 流。
  要测后端不可用的情况就 `test.use({ healthyBackend: false })`，或者在用例里用 `mockApi()` 覆盖单个接口。

运行环境固定为 `zh-CN`、`Asia/Shanghai`、深色、`reducedMotion: "reduce"`，视口 1280×800。

## 模拟接口（`fixtures/api.ts`）

```ts
await mockApi(page, "get", "/readyz", { ...READY, ready: false }); // 直接给正文：200
await mockApi(page, "get", "/api/v1/config", () => ({ status: 403, body: errorEnvelope("forbidden", "只允许本机访问") }));
```

- 第四个参数可以直接是 200 的正文，也可以是返回 `{ status, body, headers }` 的处理函数。
- 路径和方法按 `src/lib/api/schema.d.ts` 的 `paths` 类型化，写错会在 `npm run check`（`tsc -p e2e`）里报错；有响应模型的接口，正文类型也会被检查。
- `{id}` 这类路径参数匹配任意一段。后注册的路由优先，所以用例里的 `mockApi()` 会盖过默认的健康后端。
- `errorEnvelope(code, message)` 生成后端统一的错误正文；`HEALTHY`、`READY`、`DIAGNOSTICS_CONFIG` 是默认响应，可以展开后改字段。
- 处理函数拿到 `Request`，可以计数或检查请求体（见 `diagnostics.spec.ts` 的刷新用例）。

## 模拟实时任务（`fixtures/jobs.ts`）

外壳挂载后先拉 `/api/v1/jobs` 快照，再用它的 `last_event_id` 连 `/api/v1/events`（SSE）。

```ts
await mockJobs(page, [CRAWL_JOB], "e1-0");                       // 快照
const connections = await mockEvents(page, [                      // 第一次连接收到这些事件，之后重连拿到空流
  { event: "job.updated", id: "e1-1", data: { job: CRAWL_JOB } },
]);
```

- 模拟的流发完就断开，客户端按退避策略重连（前三次约为 1、2、4 秒），并带上收到的最后一个事件 id。
  `mockEvents()` 返回每次连接的 URL，可以检查 `last_event_id`。用例中途再调一次 `mockEvents()`，下一次重连就拿到新的事件。
- `job()` 生成一条运行中的任务，按需覆盖字段；`CRAWL_BATCH`、`CRAWL_TASKS`、`DOWNLOAD_TASKS`、`TASK_LOGS` 等是批次页和任务页的样例响应。

## 模拟宿主和设备

页面脚本运行前用 `page.addInitScript()` 改环境：

- **MyGo 宿主**（`boot.spec.ts`）：给 `window.mygo` 设置 `call(method, ...args)`，按 `Host.BackendStatus`、`Host.RuntimeMetadata` 等完整 Go 方法名返回结果。
  页面实际执行 `mygo-runtime 0.9.1` 的 `isMyGo()` 与 CLI 生成的 Host 绑定；宿主状态放在 `window` 上，用例里用 `page.evaluate()` 改。
- **已就绪的桌面宿主**（`fixtures/exports.ts` 的 `fakeDesktopHost()`）：后端直接就绪，选目录返回给定路径，
  其余方法（例如 `Host.RevealInFileManager`）以 `{ command: method, args: [...] }` 记在 `window.__hostCalls`，用 `hostCalls(page)` 读。
- **GPU**（`gfx.spec.ts` 的 `stubGpu()`）：无头 Chromium 的 WebGL2 是 SwiftShader（软件实现）。
  改掉 `UNMASKED_RENDERER_WEBGL` 返回的设备名，模拟有硬件加速或只有 llvmpipe；或者让 `getContext("webgl2")` 返回 `null`，模拟没有 WebGL2。

## 写用例的约定

- 用例名用中文写清楚行为，一条用例测一条用户能感知的路径。
- 定位优先用角色和可见文字（`getByRole`、`getByText`），其次 `data-testid` 和组件暴露的 `data-*` 状态（`data-boot-phase`、`data-status`、`data-kind`）。
  不按 CSS 类名定位。
- 不用 `waitForTimeout`；等状态就用 `expect(...).toHave*` 或 `expect.poll()`。
- 键盘交互走真实按键（`page.keyboard.press("Control+k")`），这样按键注册表和 Esc 链也一起被测到。

## 黄金路径（真实后端）

`golden/pipeline.golden.ts` 在真实后端上走一遍 建数据集 → 导入文件夹 → 清洗 → 去重 → 打标 → 导出，
用 Node 核对导出目录里的图片和 caption。随后在临时图库模拟预览后新增的手写标签，验证旧预览失效、重新预览默认跳过、逐项勾选后才写回。它用单独的配置，`npm run test:e2e` 不会跑到它。

首次运行可在仓库根目录执行 `./scripts/setup-linux.sh --device cpu` 准备环境。测试用根目录的 `.venv/bin/python` 生成素材和运行模型替身，也可用 `LDOS_GOLDEN_TOOL_PYTHON` 指定已装好依赖的解释器。

```sh
npm run build:backend   # 在 desktop/ 下构建当前源码；测试不会自动重编后端
no_proxy=localhost,127.0.0.1,::1 NO_PROXY=localhost,127.0.0.1,::1 npm run test:e2e:golden
```

- `golden/setup.ts`（globalSetup）在系统临时目录里创建配置和测试图库。流水线用 8 张合成 PNG，其他用例另备样图，避免共享推理缓存。
  测试在空闲回环端口上启动 `backend/build/ldos-backend --config <临时配置>`。测试不使用真实数据目录，不访问外部站点，也不需要 HF token。
- 页面按桌面模式连后端：用例模拟 MyGo 宿主，`Host.RuntimeMetadata` 返回真实后端的 `apiOrigin`，选目录按队列返回素材和导出目录。
- 去重和打标运行真实的 worker、CLI 和后端流水线，推理由 `golden/fakes/` 里的替身按像素判断。
  完成度过滤按灰度 / 近白判黑白和草稿，WD 打标按底色给 `*_theme`。模型文件是占位，探测脚本直接报可用。
- 测试结束时会关闭后端并删除临时目录。调试时设置 `LDOS_GOLDEN_KEEP=1` 可保留现场，日志在该目录的 `backend.log`。

要核对本地编译的实际静态产物，可在 `desktop/` 先运行 `npm run build`，再执行以下命令。它使用生产 CSP 和同一套隔离后端。请确保 1420 端口空闲，测试不会复用开发服务器。

```sh
LDOS_GOLDEN_DIST=1 no_proxy=localhost,127.0.0.1,::1 NO_PROXY=localhost,127.0.0.1,::1 npm run test:e2e:golden
```

## 图片检查、文字工具与修图暗房

[用户指南](../../docs/assistant.md)对应两组测试。以下命令在 `desktop/` 执行。第一组使用模拟接口，第二组需要按上文准备真实后端。

```sh
LDOS_E2E_DEV_ONLY=1 npx playwright test e2e/tutorial.spec.ts e2e/workbench.spec.ts e2e/inspection-navigation.spec.ts e2e/text-tools.spec.ts e2e/darkroom.spec.ts
npm run test:e2e:golden -- ai.golden.ts studio-tools.golden.ts darkroom.golden.ts
```

### 模拟接口

- [tutorial.spec.ts](tutorial.spec.ts) 验证首次启动、跳过、重看、三步练习和新建数据集，练习只操作内置样图。
- [workbench.spec.ts](workbench.spec.ts) 验证图片检查、功能搜索、双卡设置、登录退出、偏好和五站点补采。定位写回或导出控件不应触发写入。
- [inspection-navigation.spec.ts](inspection-navigation.spec.ts) 检查排除和撤销是否只影响图片检查结果中的匹配图片，以及返回后能否恢复选中项、滚动位置和逐张校对游标。
- [text-tools.spec.ts](text-tools.spec.ts) 检查整集审计按完整标签删词、改写范围、单项拒答与整批停止、仅重试失败项，以及取消重新分析后保留上次建议。
- [darkroom.spec.ts](darkroom.spec.ts) 检查逐张校对和右键多选入口、窄窗口裁切、无观察服务时单轮处理、拒答保留选区、中途停止及蒙版外校验失败时禁止采用。

### 真实后端与本机服务替身

- [ai.golden.ts](golden/ai.golden.ts) 验证服务设置、图片检查、单张局部修图、审片、采用与撤销。
- [studio-tools.golden.ts](golden/studio-tools.golden.ts) 检查实际发送的词频或单条描述和偏好，验证图片数据没有外发。再检查黑名单、私有标签删除、三条试跑、逐条差异、冲突跳过和整批撤销。
- [darkroom.golden.ts](golden/darkroom.golden.ts) 检查裁切像素、外部副本写入与清理、自动定位和两轮复查、版本恢复，以及原盘和另一份数据集的隔离。外部编辑器由测试宿主模拟。
- [pipeline.golden.ts](golden/pipeline.golden.ts) 覆盖导出与原盘写回保护。运行完整的 `npm run test:e2e:golden` 可同时包含这条流水线。

### 桌面与线上人工核对

自动化不消耗真实账号额度。请使用隔离配置、测试账号和不含隐私的样图。

1. 在桌面端选择外部编辑器，保存到同一个临时 PNG。切回暗房，核对最新保存、差异、采用和恢复原图，再检查图库原图。
2. 在 **设置 → AI 服务** 登录 ChatGPT，检查浏览器回跳、可用模型和用量入口。已有其他服务时仍可登录，退出后该账号不可调用。
3. 添加本机模型服务和有消费上限的兼容 API，检查模型列表、默认服务和偏好开关。更改服务地址时应要求重新填写已保存的密钥。
4. 仅在同意发送图片和相关费用后，使用一张样图检查生成和观察服务、轮数、总请求上限及估价。失败时确认没有切换计费来源，成功后对比采用版和原图。

## CSP 检查

- `csp.spec.ts`：开发服务器的响应头与 `csp.json` 的 `development` 策略一致，页面没有内联脚本。
- `csp.dist.spec.ts`：静态服务器的响应头和构建产物的 `<meta>` 均使用 `production` 策略；去掉响应头后，页面仍能靠内嵌策略启动。
- 其余每条用例都带着 `cspViolations` 夹具，所以新页面只要被测到，就同时检查了 CSP。

CSP 里不写 `http://[::1]:*`：CSP 的主机语法不接受 IPv6 字面量。后端监听 `::1` 时，桌面端给前端的源是
`http://localhost:{port}`（见 [Go 宿主的 `endpoint.apiOrigin()`](../src-mygo/config.go)）。
