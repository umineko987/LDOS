import { onMount } from "svelte";
import { useQueryClient } from "@tanstack/svelte-query";
import { data } from "#lib/api/client.ts";
import { useApi } from "#lib/api/context.ts";
import { datasetKeys } from "#lib/api/queries/datasets.ts";
import { captionKeys } from "#lib/api/queries/captions.ts";
import { useEvent } from "#lib/events/context.svelte.ts";
import type { Size } from "#lib/components/viewer/viewer-model.ts";
import { m } from "#lib/paraglide/messages.js";
import { errorMessage } from "./labels.ts";
import { media, type Schema, type Version } from "./model.ts";
import { eligible, bulkSelection, type Stroke, type Tool } from "./mask.ts";
import type { EditorContext } from "./workspace.svelte.ts";
import { RepairQueue } from "./repair-queue.svelte.ts";
import { ExternalCopy } from "./external-copy.svelte.ts";
import {
  budget,
  centerCrop,
  editTarget,
  pending,
  target,
  type Status,
  type Member,
  type Box,
  type Draft,
  type Ratio,
  type Scope,
  type Tab,
} from "./darkroom.ts";

type Decision = Schema["AIVersionDecision"]["action"];
const key = (a: Member) => [a.asset_id, a.revision, a.content_version].join(":");

export class Darkroom {
  private api = useApi();
  private client = useQueryClient();
  private path: { dataset_id: string };
  private controller = new AbortController();
  private refreshID = 0;
  private versionID = 0;
  private timer?: ReturnType<typeof setTimeout>;
  private selectionSeed: string[];
  // Until the first explicit checkbox or stroke, an unscoped launch edits
  // the visible image. Once a batch is explicit, browsing cannot change it.
  followCurrent = $state(false);
  repair: RepairQueue;
  external: ExternalCopy;
  loading = $state(true);
  busy = $state(false);
  error = $state("");
  notice = $state("");
  members = $state.raw<Member[]>([]);
  id = $state("");
  index = $derived(new Map(this.members.map((row) => [row.asset_id, row])));
  current = $derived(this.index.get(this.id));
  scope = $state<Scope>("all");
  incoming = $derived.by(() => this.selectionSeed.filter((id) => this.index.has(id)));
  queue = $derived.by(() =>
    this.repair.status?.items.map((item) => item.asset_id) ?? (this.repair.sending ? this.selected : []),
  );
  selected = $state.raw<string[]>([]);
  checked = $derived(new Set(this.selected));
  query = $state("");
  page = $state(0);
  readonly pageSize = 80;
  private membersFor(ids: string[]) {
    return ids.map((id) => this.index.get(id)).filter((row): row is Member => !!row);
  }
  edited = $derived(this.members.filter((row) => row.version_id));
  private scopeRows = $derived.by(() => {
    switch (this.scope) {
      case "incoming": return this.membersFor(this.incoming);
      case "selected": return this.membersFor(this.selected);
      case "queue": return this.membersFor(this.queue);
      case "edited": return this.edited;
      case "pending": return this.reviewing;
      case "all": return this.members;
    }
  });
  rows = $derived.by(() => {
    const query = this.query.trim().toLowerCase();
    return query ? this.scopeRows.filter((row) => row.name.toLowerCase().includes(query)) : this.scopeRows;
  });
  pageCount = $derived(Math.max(1, Math.ceil(this.rows.length / this.pageSize)));
  activePage = $derived(Math.min(this.pageCount - 1, this.page));
  visible = $derived(this.rows.slice(this.activePage * this.pageSize, (this.activePage + 1) * this.pageSize));
  hiddenSelected = $derived(
    this.selected.length - this.visible.reduce((n, row) => n + Number(this.checked.has(row.asset_id)), 0),
  );
  tab = $state<Tab>("crop");
  ready = $state(false);
  visualSize = $state.raw<Size>();
  box = $state.raw<Box>();
  ratio = $state<Ratio>("free");
  tool = $state<Tool>("rect");
  brush = $state(36);
  overlay = $state(true);
  drafts = $state.raw<Record<string, Draft>>({});
  draft = $derived(this.current ? this.drafts[key(this.current)] : undefined);
  whole = $derived(this.draft?.whole ?? false);
  mask = $derived(this.draft?.mask ?? { strokes: [], feather: 2 });
  targets = $derived(
    this.selected.flatMap((id) => {
      const row = this.index.get(id);
      return row ? [editTarget(row, this.drafts[key(row)])] : [];
    }),
  );
  plan = $derived.by(() =>
    this.repair.editor ? budget(this.targets, this.repair.rounds, this.repair.editor, this.repair.observer) : undefined,
  );
  locked = $derived.by(() => this.busy || this.external.busy || !!this.external.copy || this.repair.running);
  canEdit = $derived(!!this.current && !this.current.conflict && !this.locked && this.ready);
  canSubmit = $derived.by(
    () =>
      this.canEdit &&
      !this.review &&
      !this.repair.loading &&
      !!this.plan &&
      this.targets.length > 0 &&
      this.targets.length <= 100 &&
      !this.selected.some((id) => this.index.get(id)?.conflict) &&
      !!this.repair.prompt.trim() &&
      (!this.plan.automatic || !!this.repair.observer),
  );
  versions = $state.raw<Version[]>([]);
  history = $state.raw<Schema["AIImageHistory"][]>([]);
  reviewID = $state("");
  review = $derived(this.versions.find((v) => v.id === this.reviewID));
  marked = $state.raw<Version[]>([]);
  ack = $state(false);
  reviewing = $derived(this.members.filter((row) => row.pending > 0));
  pending = $derived(this.versions.filter(pending));
  pendingCount = $derived(this.reviewing.reduce((n, row) => n + row.pending, 0));
  progress = $derived.by(() => this.repair.byAsset.get(this.id));

  constructor(context: EditorContext) {
    this.path = { dataset_id: context.dataset_id };
    this.selectionSeed = [...new Set([...(context.asset_ids ?? []), ...(context.asset_id ? [context.asset_id] : [])])];
    this.followCurrent = this.selectionSeed.length === 0;
    this.id = context.asset_id ?? this.selectionSeed[0] ?? "";
    this.repair = new RepairQueue(this.api, this.path, (s) => void this.finished(s));
    this.external = new ExternalCopy(this.api, this.path, (id) => void this.refresh(id));
    onMount(() => {
      void this.refresh(undefined, true);
      void this.repair.init();
      return () => {
        clearTimeout(this.timer);
        this.controller.abort();
        this.external.dispose();
        this.repair.dispose();
      };
    });
    useEvent("dataset.updated", (event) => {
      if (
        event.dataset_id === this.path.dataset_id &&
        event.reason?.startsWith("image_") &&
        !this.busy &&
        !this.repair.running &&
        !this.external.copy
      )
        this.resync();
    });
    useEvent("resync", () => this.resync());
  }
  url(id: string, thumb = false, version = "") {
    return media(this.api, this.path.dataset_id, id, thumb, version, this.index.get(id)?.revision);
  }
  private resync() {
    clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      if (!this.busy) void this.refresh();
    }, 350);
  }
  async refresh(show?: string, initial = false) {
    const own = ++this.refreshID;
    try {
      const { items } = await data(
        this.api.client.GET("/api/v1/datasets/{dataset_id}/darkroom", {
          params: { path: this.path },
          signal: this.controller.signal,
        }),
      );
      if (own !== this.refreshID) return;
      const before = this.current;
      const oldIndex = this.index;
      this.members = items;
      if (initial) {
        if (this.incoming.length) this.scope = "incoming";
        this.id = this.current?.asset_id ?? this.incoming[0] ?? items[0]?.asset_id ?? "";
        this.selected = this.incoming.length ? this.incoming : this.id && this.followCurrent ? [this.id] : [];
        if (this.selectionSeed.length && !this.incoming.length) this.error = m.ai_target_unavailable();
      } else {
        this.selected = this.selected.filter((id) => {
          const old = oldIndex.get(id),
            next = this.index.get(id);
          if (!old || !next) return false;
          if (key(old) === key(next) || this.followCurrent) return true;
          // Do not silently turn a stale manual mask into an auto-location job.
          if (this.drafts[key(old)]) {
            this.notice = m.dark_stale_mask();
            return false;
          }
          return true;
        });
        if (!this.current) this.id = items[0]?.asset_id ?? "";
        if (this.followCurrent && this.id) this.selected = [this.id];
      }
      this.marked = this.marked.filter((v) => this.index.get(v.asset_id)?.revision === v.revision);
      if (!this.current) {
        this.resetCanvas();
        return;
      }
      if (!before || key(before) !== key(this.current)) {
        this.resetCanvas();
        if (before && show === undefined) this.notice = m.ai_direct_new_base();
      }
      await this.loadVersions(show ?? (initial ? "pending" : this.reviewID));
    } catch (e) {
      if (own === this.refreshID && !this.controller.signal.aborted) this.error = errorMessage(e);
    } finally {
      if (own === this.refreshID) this.loading = false;
    }
  }
  private async loadVersions(show: string) {
    const own = ++this.versionID,
      asset_id = this.id;
    if (!asset_id) return;
    try {
      const r = await data(
        this.api.client.GET("/api/v1/datasets/{dataset_id}/image-versions", {
          params: { path: this.path, query: { asset_id } },
          signal: this.controller.signal,
        }),
      );
      if (this.id !== asset_id || this.versionID !== own) return;
      this.versions = r.items;
      this.history = r.history;
      const copy = this.external.copy;
      const id = copy
        ? this.pending.find((v) => v.id === copy.version_id)?.id
        : show === "pending" ? this.pending[0]?.id : r.items.find((v) => v.id === show)?.id;
      if (id !== this.reviewID) this.show(id);
    } catch (e) {
      if (own === this.versionID && !this.controller.signal.aborted) this.error = errorMessage(e);
    }
  }
  private resetCanvas() {
    this.ready = false;
    this.versions = [];
    this.history = [];
    this.reviewID = "";
    this.ack = false;
    this.visualSize = undefined;
    this.box = undefined;
  }
  choose(id: string, show = "pending") {
    if (this.busy || this.external.busy || this.external.copy || !this.index.has(id)) return;
    this.error = this.notice = "";
    if (this.id !== id) {
      this.id = id;
      if (this.followCurrent && !this.repair.running) this.selected = [id];
      this.resetCanvas();
    }
    void this.loadVersions(show);
  }
  show(id = "") {
    if (this.reviewID !== id) this.ready = false;
    this.reviewID = id;
    this.ack = false;
  }
  edit(tab: Tab) {
    if (this.external.copy || this.busy) return;
    this.show();
    this.tab = tab;
    this.error = this.notice = "";
    if (tab === "external") void this.external.choose("current");
  }
  canvasReady(ready: boolean, size?: Size) {
    this.ready = ready;
    // Only the edit source is in crop coordinates, not a review's parent or
    // the raw JPEG dimensions in the catalog. Preserve drags across redraws.
    if (!ready || !size || this.visualSize) return;
    this.visualSize = size;
    this.setRatio(this.ratio);
  }
  setRatio(ratio: Ratio) {
    this.ratio = ratio;
    if (this.visualSize) this.box = centerCrop(this.visualSize, ratio);
  }
  select(ids: string[]) {
    if (this.locked) return;
    this.followCurrent = false;
    this.selected = ids;
  }
  toggle(id: string) {
    this.select(this.selected.includes(id) ? this.selected.filter((a) => a !== id) : [...this.selected, id]);
  }
  private update(draft: Draft) {
    if (!this.current || this.locked) return;
    this.followCurrent = false;
    this.drafts = { ...this.drafts, [key(this.current)]: draft };
    if (!this.selected.includes(this.id)) this.toggle(this.id);
    this.overlay = true;
  }
  setWhole(whole: boolean) {
    this.update({ mask: this.mask, whole });
  }
  setMask(strokes: Stroke[], feather = this.mask.feather) {
    this.update({ mask: { strokes, feather }, whole: false });
  }
  reedit(v: Version) {
    this.edit("ai");
    this.repair.prompt = v.detail.prompt ?? m.dark_goal();
    const selection = v.detail.selection;
    if (this.current && v.base_revision === this.current.revision)
      this.update({ mask: selection ?? { strokes: [], feather: 2 }, whole: !selection });
    else this.notice = m.ai_risk_stale();
  }
  async submit() {
    const { editor, observer, prompt } = this.repair,
      plan = this.plan;
    if (!this.canSubmit || !editor || !plan) return;
    this.error = this.notice = "";
    this.followCurrent = false;
    this.query = "";
    this.scope = "queue";
    if (!this.checked.has(this.id)) this.choose(this.targets[0]!.asset_id, "");
    await this.repair.start({
      request_id: crypto.randomUUID(),
      items: this.targets,
      prompt: prompt.trim(),
      provider_id: editor.id,
      provider_revision: editor.revision,
      observer_id: observer?.id,
      observer_revision: observer?.revision,
      max_requests: plan.maxRequests,
      max_rounds: plan.maxRounds,
    });
    if (this.repair.error) this.scope = "selected";
  }
  private async finished(status: Status) {
    const results = status.items.filter((r) => r.version_id);
    const first = results[0] ?? status.items.find((r) => r.issue);
    this.followCurrent = false;
    this.selected = status.items.filter((r) => !r.version_id).map((r) => r.asset_id);
    this.query = "";
    this.scope = "queue";
    if (first && this.id !== first.asset_id) {
      this.id = first.asset_id;
      this.resetCanvas();
    }
    if (!results.length) this.tab = "ai";
    await this.refresh(first?.version_id ?? "");
  }
  private invalidate() {
    const id = this.path.dataset_id;
    for (const queryKey of [datasetKeys.dataset(id), datasetKeys.list(), captionKeys.dataset(id)])
      void this.client.invalidateQueries({ queryKey });
  }
  async saveCrop() {
    const row = this.current;
    if (!row || !this.box || !this.canEdit) return;
    this.busy = true;
    this.error = this.notice = "";
    try {
      const r = await data(
        this.api.client.POST("/api/v1/datasets/{dataset_id}/image-crops", {
          params: { path: this.path },
          body: { ...target(row), box: this.box },
        }),
      );
      this.invalidate();
      await this.refresh(r.version_id);
      this.notice = m.dark_saved();
    } catch (e) {
      this.error = errorMessage(e);
    } finally {
      this.busy = false;
    }
  }
  mark(v: Version) {
    const rest = this.marked.filter((row) => row.asset_id !== v.asset_id);
    this.marked = this.marked.some((row) => row.id === v.id) ? rest : [...rest, v];
  }
  nextPending() {
    const local = this.pending.find((v) => v.id !== this.reviewID);
    const next = this.nextAsset();
    if (next) {
      if (this.scope !== "all" && (this.scope !== "queue" || !this.queue.includes(next.asset_id)))
        this.scope = "pending";
      this.choose(next.asset_id);
    } else if (local) this.show(local.id);
  }
  private nextAsset() {
    const index = this.reviewing.findIndex((row) => row.asset_id === this.id);
    if (index < 0) return this.reviewing[0];
    if (this.reviewing.length > 1) return this.reviewing[(index + 1) % this.reviewing.length];
  }
  async decide(action: Decision, v?: Version, bulk = false) {
    if (this.busy || !this.current || this.repair.running || this.external.busy || this.external.reading) return;
    if (action === "adopt" && !bulk && (!v || !this.ready || !eligible(v) || (v.state === "risk" && !this.ack))) return;
    const rows = bulk
      ? bulkSelection(
          this.marked,
          this.marked.map((v) => v.id),
        )
      : [v];
    if (!rows.length) return;
    const show = v?.id ?? this.reviewID;
    const items = rows.map((r) => ({
      asset_id: r?.asset_id ?? this.id,
      revision: r?.revision ?? this.current!.revision,
      version_id: r?.id ?? "",
      acknowledge_risk: !bulk && r?.state === "risk" && this.ack,
    }));
    this.busy = true;
    this.error = this.notice = "";
    let advance = "";
    try {
      if (action === "adopt" && this.external.copy) {
        const checked = await this.external.read(true);
        if (checked?.state !== "ready" || checked.version_id !== show) {
          this.notice = m.dark_rereview();
          return;
        }
      }
      await data(
        this.api.client.POST("/api/v1/datasets/{dataset_id}/image-versions", {
          params: { path: this.path },
          body: { action, items },
        }),
      );
      this.marked = this.marked.filter((row) => !items.some((item) => item.asset_id === row.asset_id));
      // Reject only the reviewed version. The editor may already have saved
      // another revision that the copy monitor has not read yet.
      if (action !== "reject") await this.external.close();
      this.invalidate();
      await this.refresh(action === "reject" ? "pending" : show);
      if (action !== "reject") this.notice = m.ai_adopted();
      if (
        !bulk &&
        !this.external.copy &&
        (action === "adopt" || action === "reject") &&
        this.scope === "pending" &&
        !this.current?.pending &&
        this.reviewing.length
      )
        advance = this.reviewing[0].asset_id;
    } catch (e) {
      this.error = errorMessage(e);
      await this.refresh();
    } finally {
      this.busy = false;
    }
    if (advance) this.choose(advance);
  }
}
