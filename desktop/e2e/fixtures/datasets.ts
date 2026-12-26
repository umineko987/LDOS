// 数据集接口的有状态模拟：建数据集、挂来源、排除/恢复都改内存里的状态，
// 后续的列表、详情、漏斗、成员请求按新状态回答，和真实后端一样。
//
//   const backend = new FakeDatasets();
//   await backend.install(page);
//   const id = backend.add({ name: "角色 A", members: 30 }); // 也可以先放好数据
//
// 用 `path` 挂来源时，每个文件夹带 `importSize` 张图（默认 24）。

import type { Page, Request } from "@playwright/test";

import type { components } from "../../src/lib/api/schema";
import { errorEnvelope, mockApi } from "./api";

type Schemas = components["schemas"];
type Stage = Schemas["DatasetFunnelStageResponse"]["stage"];
type Kind = Schemas["DatasetSummaryResponse"]["kind"];
type Member = Schemas["DatasetMemberResponse"];
type Root = Schemas["DatasetRootResponse"];

const STAGES: readonly Stage[] = ["collect", "clean", "dedup", "tag", "export"];
const TIME = 1_760_000_000;

function entersStage(member: Member, index: number) {
  return !member.decisions.some((row) => row.decision === "exclude" && STAGES.indexOf(row.stage) < index);
}

/** 1×1 的灰色 PNG，缩略图和原图都用它。 */
export const PIXEL_PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=",
  "base64",
);

interface FakeDataset {
  readonly dataset_id: string;
  name: string;
  kind: Kind;
  trigger_word: string;
  readonly created_at: number;
  updated_at: number;
  readonly roots: Root[];
  readonly runs: Schemas["DatasetStageRunResponse"][];
  members: Member[];
  config: Record<string, unknown>;
}

export interface FakeDatasetInit {
  readonly name: string;
  readonly kind?: Kind;
  readonly trigger_word?: string;
  /** 预先挂一个有这么多张图的文件夹。 */
  readonly members?: number;
  readonly config?: Record<string, unknown>;
}

function idOf(request: Request, index = 0): string {
  const match = new URL(request.url()).pathname.match(/\/datasets\/([^/]+)(?:\/roots\/([^/]+))?/);
  return decodeURIComponent(match?.[index + 1] ?? "");
}

const missing = () => ({ status: 404, body: errorEnvelope("dataset_not_found", "数据集不存在") });

export class FakeDatasets {
  readonly datasets = new Map<string, FakeDataset>();
  /** 收到的决定请求（按顺序），用例里可以检查请求体。 */
  readonly decisions: Schemas["DatasetDecisionRequest"][] = [];
  /** 每个数据集还没算完哈希的张数（默认 0）；改了以后要靠 dataset.updated reason=hashing 让页面重新取。 */
  readonly hashPending = new Map<string, number>();
  /** `POST /roots { path }` 挂上的文件夹里有几张图。 */
  importSize = 24;
  private sequence = 0;

  add(init: FakeDatasetInit): string {
    const dataset_id = `ds${++this.sequence}`;
    this.datasets.set(dataset_id, {
      dataset_id,
      name: init.name,
      kind: init.kind ?? "character",
      trigger_word: init.trigger_word ?? "",
      created_at: TIME,
      updated_at: TIME,
      roots: [],
      runs: [],
      members: [],
      config: { ...init.config },
    });
    if (init.members) this.attachFolder(dataset_id, `/data/${init.name}`, init.members);
    return dataset_id;
  }

  attachFolder(id: string, path: string, count: number): Root {
    const dataset = this.require(id);
    const n = ++this.sequence;
    const name = path.split("/").filter(Boolean).at(-1) ?? path;
    const root: Root = {
      root_id: `root${n}`,
      dataset_id: id,
      directory_id: `dir${n}`,
      source_id: `src${n}`,
      source_kind: "local",
      source_display_name: name,
      name,
      relative_path: "",
      origin: "import",
      available: true,
      recursive_asset_count: count,
      created_at: TIME,
    };
    dataset.roots.push(root);
    for (let index = 0; index < count; index += 1) {
      const asset_id = `a${n}-${String(index + 1).padStart(3, "0")}`;
      dataset.members.push({
        asset_id,
        content_sha256: asset_id.padEnd(64, "0"),
        name: `${name}-${String(index + 1).padStart(3, "0")}.png`,
        relative_path: `${String(index + 1).padStart(3, "0")}.png`,
        directory_id: root.directory_id,
        source_id: root.source_id,
        format: "png",
        width: 832,
        height: 1216,
        size_bytes: 120_000,
        lifecycle_state: "active",
        txt_state: "normal",
        dedup_visibility: "kept",
        thumbnail_url: `/api/v1/gallery/assets/${asset_id}/thumbnail?size=256`,
        decisions: [],
      });
    }
    dataset.updated_at += 1;
    return root;
  }

  kept(id: string): Member[] {
    return this.require(id).members.filter((member) => entersStage(member, STAGES.length));
  }

  funnel(id: string): Schemas["DatasetFunnelResponse"] {
    const dataset = this.require(id);
    let input = dataset.members.length;
    const stages = STAGES.map((stage, index): Schemas["DatasetFunnelStageResponse"] => {
      let excluded = 0;
      let approved = 0;
      for (const member of dataset.members) {
        if (!member.decisions.length || !entersStage(member, index)) continue;
        const decision = member.decisions.find((item) => item.stage === stage)?.decision;
        if (decision === "exclude") excluded++;
        if (decision === "approve") approved++;
      }
      const run = dataset.runs.find((entry) => entry.stage === stage);
      const digest = `${stage}-${stage === "export" ? input - excluded : input}`;
      const row: Schemas["DatasetFunnelStageResponse"] = {
        stage,
        input,
        excluded,
        approved,
        output: input - excluded,
        status: run?.status ?? "idle",
        stale: run?.status === "succeeded" && run.input_digest !== digest,
        input_digest: digest,
        last_run: run ?? null,
      };
      input = row.output;
      return row;
    });
    return { dataset_id: id, member_count: dataset.members.length, stages };
  }

  summary(id: string): Schemas["DatasetSummaryResponse"] {
    const dataset = this.require(id);
    const { stages, member_count } = this.funnel(id);
    const cover = dataset.members[0];
    const thumbnails: string[] = [];
    for (const member of dataset.members) {
      if (entersStage(member, STAGES.length)) thumbnails.push(member.thumbnail_url);
      if (thumbnails.length === 3) break;
    }
    return {
      dataset_id: id,
      name: dataset.name,
      kind: dataset.kind,
      trigger_word: dataset.trigger_word,
      config: { ...dataset.config },
      created_at: dataset.created_at,
      updated_at: dataset.updated_at,
      member_count,
      root_count: dataset.roots.length,
      output_count: stages.at(-1)?.output ?? 0,
      stage_outputs: stages.map(({ stage, output, stale }) => ({ stage, output, stale })),
      cover_asset_id: cover?.asset_id ?? null,
      cover_thumbnail_url: cover?.thumbnail_url ?? null,
      cover_thumbnail_urls: thumbnails,
    };
  }

  detail(id: string): Schemas["DatasetDetailResponse"] {
    return { ...this.summary(id), funnel: this.funnel(id).stages };
  }

  private require(id: string): FakeDataset {
    const dataset = this.datasets.get(id);
    if (!dataset) throw new Error(`没有数据集 ${id}`);
    return dataset;
  }

  /** 注册全部数据集相关接口；在 `page.goto()` 之前调用。 */
  async install(page: Page): Promise<void> {
    await page.route(
      (url) => /^\/api\/v1\/(?:gallery|datasets\/[^/]+)\/assets\/[^/]+\/(?:thumbnail|content)$/.test(url.pathname),
      (route) => route.fulfill({ status: 200, contentType: "image/png", body: PIXEL_PNG }),
    );

    await mockApi(page, "get", "/api/v1/datasets", () => ({
      body: { items: [...this.datasets.keys()].map((id) => this.summary(id)) },
    }));
    await mockApi(page, "post", "/api/v1/datasets", (request) => {
      const body = request.postDataJSON() as Schemas["DatasetCreateRequest"];
      const id = this.add({ name: body.name, kind: body.kind, trigger_word: body.trigger_word });
      return { status: 201, body: this.detail(id) };
    });
    await mockApi(page, "get", "/api/v1/datasets/{dataset_id}", (request) =>
      this.datasets.has(idOf(request)) ? { body: this.detail(idOf(request)) } : missing(),
    );
    await mockApi(page, "patch", "/api/v1/datasets/{dataset_id}", (request) => {
      const dataset = this.datasets.get(idOf(request));
      if (!dataset) return missing();
      const patch = request.postDataJSON() as Schemas["DatasetPatchRequest"];
      if (patch.name != null) dataset.name = patch.name;
      if (patch.kind != null) dataset.kind = patch.kind;
      if (patch.trigger_word != null) dataset.trigger_word = patch.trigger_word;
      if (patch.config != null) dataset.config = { ...patch.config };
      dataset.updated_at += 1;
      return { body: this.detail(dataset.dataset_id) };
    });
    await mockApi(page, "delete", "/api/v1/datasets/{dataset_id}", (request) => {
      if (!this.datasets.delete(idOf(request))) return missing();
      return { status: 204 };
    });
    await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/funnel", (request) =>
      this.datasets.has(idOf(request)) ? { body: this.funnel(idOf(request)) } : missing(),
    );

    await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/roots", (request) => {
      const dataset = this.datasets.get(idOf(request));
      return dataset ? { body: { items: dataset.roots } } : missing();
    });
    await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/roots", (request) => {
      const id = idOf(request);
      if (!this.datasets.has(id)) return missing();
      const body = request.postDataJSON() as Schemas["DatasetRootCreateRequest"];
      if (!body.path) return { status: 422, body: errorEnvelope("validation_error", "模拟后端只支持 path") };
      return { status: 201, body: this.attachFolder(id, body.path, this.importSize) };
    });
    await mockApi(page, "delete", "/api/v1/datasets/{dataset_id}/roots/{root_id}", (request) => {
      const dataset = this.datasets.get(idOf(request));
      const rootId = idOf(request, 1);
      const root = dataset?.roots.find((item) => item.root_id === rootId);
      if (!dataset || !root) return missing();
      dataset.roots.splice(dataset.roots.indexOf(root), 1);
      dataset.members = dataset.members.filter((member) => member.directory_id !== root.directory_id);
      return { status: 204 };
    });

    await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/members", (request) => {
      const dataset = this.datasets.get(idOf(request));
      if (!dataset) return missing();
      const params = new URL(request.url()).searchParams;
      const stage = params.get("stage") as Stage | null;
      const index = stage ? STAGES.indexOf(stage) : 0;
      const decision = params.get("decision");
      const query = (params.get("query") ?? "").toLowerCase();
      const offset = Number(params.get("cursor") ?? 0);
      const limit = Number(params.get("limit") ?? 200);
      const matches = dataset.members.filter((member) => {
        if (!entersStage(member, index)) return false;
        const current = member.decisions.find((item) => item.stage === stage)?.decision;
        if (decision === "excluded" && current !== "exclude") return false;
        if (decision === "kept" && current === "exclude") return false;
        if (decision === "undecided" && current) return false;
        if (decision === "approved" && current !== "approve") return false;
        return !query || member.name.toLowerCase().includes(query);
      });
      const items = matches.slice(offset, offset + limit);
      const next = offset + limit < matches.length ? String(offset + limit) : null;
      return { body: { items, total: matches.length, limit, next_cursor: next } };
    });
    await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/decisions", (request) => {
      const dataset = this.datasets.get(idOf(request));
      if (!dataset) return missing();
      const body = request.postDataJSON() as Schemas["DatasetDecisionRequest"];
      this.decisions.push(body);
      const targets = new Set(body.asset_ids);
      let updated = 0;
      for (const member of dataset.members) {
        if (!targets.has(member.asset_id)) continue;
        const index = member.decisions.findIndex((item) => item.stage === body.stage);
        if (index !== -1) member.decisions.splice(index, 1);
        if (body.decision !== "clear") {
          member.decisions.push({ stage: body.stage, decision: body.decision, reason: body.reason ?? "", origin: "user" });
        }
        if (index !== -1 || body.decision !== "clear") updated++;
      }
      if (updated) dataset.updated_at += 1;
      return { body: { funnel: this.funnel(dataset.dataset_id), updated } };
    });

    await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/hashing", (request) => {
      const dataset = this.datasets.get(idOf(request));
      if (!dataset) return missing();
      const count = dataset.members.length;
      const pending = Math.min(count, this.hashPending.get(dataset.dataset_id) ?? 0);
      return { body: { hashed_count: count - pending, member_count: count, pending } };
    });
    await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/crawls", (request) =>
      this.datasets.has(idOf(request)) ? { body: { items: [] } } : missing(),
    );
    await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/subscriptions", (request) =>
      this.datasets.has(idOf(request))
        ? {
            body: {
              items: [],
              summary: { total: 0, enabled: 0, pending_items: 0, queued_items: 0, auto_check: false, active_job_id: null },
            },
          }
        : missing(),
    );
    await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/stage-runs", (request) => {
      const dataset = this.datasets.get(idOf(request));
      if (!dataset) return missing();
      const params = new URL(request.url()).searchParams;
      const stage = params.get("stage");
      const runs = stage ? dataset.runs.filter((run) => run.stage === stage) : dataset.runs;
      return { body: { items: runs.slice(0, Number(params.get("limit") ?? 50)) } };
    });
  }
}
