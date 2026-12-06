<script lang="ts">
  import { goto } from "$app/navigation";
  import { page } from "$app/state";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { isApiError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    addAtlasTags,
    atlasJobId,
    atlasQuery,
    atlasThumbnailPath,
    cancelAtlas,
    invalidateAtlas,
    removeFromAtlas,
    restoreToAtlas,
    runAtlas,
    undoCaptionBatch,
    type AtlasLens,
  } from "#lib/api/queries/atlas.ts";
  import { captionsQuery } from "#lib/api/queries/captions.ts";
  import { datasetKeys, updateDataset, type DatasetDetail } from "#lib/api/queries/datasets.ts";
  import {
    buildKnowledgeLookupFromResolved,
    datasetProvenanceQuery,
    datasetSameFaceAuditQuery,
    knowledgeKeys,
    knowledgeStatusQuery,
    resolveKnowledgeTags,
    runDatasetSameFaceAudit,
  } from "#lib/api/queries/knowledge.ts";
  import AtlasPanel from "#lib/components/atlas/atlas-panel.svelte";
  import AtlasStage from "#lib/components/atlas/atlas-stage.svelte";
  import AtlasStatus from "#lib/components/atlas/atlas-status.svelte";
  import AtlasTagDialog from "#lib/components/atlas/atlas-tag-dialog.svelte";
  import EraDriftStrip from "#lib/components/atlas/era-drift-strip.svelte";
  import { useDataset } from "#lib/components/dataset/context.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import {
    applySelection,
    buildAtlasModel,
    buildFlags,
    clusterMembers,
    FLAG_HIDDEN,
    isRemoved,
    liveCount,
    partitionSelection,
    type AtlasColorMode,
    type AtlasModel,
    type SelectMode,
  } from "#lib/domain/atlas-model.ts";
  import {
    ATLAS_MODEL_UNAVAILABLE,
    atlasProgress,
    atlasViewState,
    keepDiverse,
    keepTarget,
    type AtlasTool,
    type AtlasViewState,
    type KeepPlan,
  } from "#lib/domain/atlas-ops.ts";
  import { KEY_ZOOM_STEP } from "#lib/domain/atlas-view.ts";
  import { analyzeDatasetCoverage, type CoverageAsset } from "#lib/domain/coverage.ts";
  import { analyzeEraDrift, type EraDriftAsset } from "#lib/domain/era-drift.ts";
  import { readTrainingBrief, withFormTrigger, withTrainingBrief } from "#lib/domain/training-brief.ts";
  import type { Job } from "#lib/events/bus.ts";
  import { useEvent } from "#lib/events/context.svelte.ts";
  import { buildColorOverlay } from "#lib/gfx/atlas/scene.ts";
  import { useBindings, useEscape } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  // 双透镜语义地图：
  // - 内容透镜 (DINOv2) ↔ 画风透镜 (Kaloscope 2.0)，切换透镜保留 selectedIds 支持双空间联动最远点采样；
  // - 四种着色模式（簇 / 时间轴 / 来源站点 / 风格核心距离）同步传入 Canvas2D / WebGL2；
  // - 时代漂移时间轴（Era Drift）、形态/服装矩阵、四维覆盖雷达与 Reverse-CCIP 同脸审计 + 定向补采。

  const api = useApi();
  const client = useQueryClient();
  const dataset = useDataset();

  const id = $derived(page.params.id ?? dataset.id);
  const datasetKind = $derived(dataset.kind ?? "character");
  const brief = $derived(readTrainingBrief(dataset.detail?.config));

  let lens = $state<AtlasLens>("content");
  let colorMode = $state<AtlasColorMode>("cluster");
  let selectedIds = $state.raw<ReadonlySet<string>>(new Set());
  let carriedSelection = $state(false);
  let pendingDecision = $state.raw<{ datasetId: string; ids: ReadonlySet<string>; restoring: boolean } | null>(null);
  let plan = $state.raw<(KeepPlan & { readonly model: AtlasModel }) | null>(null);
  let showRemoved = $state(false);
  let tool = $state<AtlasTool>("pan");
  let keepN = $state(1);
  let busy = $state(false);
  let sameFaceBusy = $state(false);
  let runError = $state.raw<unknown>(null);
  let job = $state.raw<Job | null>(null);
  let tagOpen = $state(false);
  let stage = $state<ReturnType<typeof AtlasStage>>();

  const query = createQuery(() => atlasQuery(api, id, lens));
  const atlas = $derived(query.data?.atlas.dataset_id === id ? query.data.atlas : undefined);
  const model = $derived(atlas?.items?.length ? buildAtlasModel(atlas) : null);
  const hasMap = $derived(model !== null && model.count > 0);

  const provenanceQ = createQuery(() => ({
    ...datasetProvenanceQuery(api, id),
    enabled: hasMap,
  }));
  const captionsQ = createQuery(() => ({
    ...captionsQuery(api, id),
    enabled: hasMap,
  }));
  const sameFaceQ = createQuery(() => ({
    ...datasetSameFaceAuditQuery(api, id),
    enabled: hasMap && datasetKind === "style",
  }));
  const knowledgeStatusQ = createQuery(() => ({
    ...knowledgeStatusQuery(api),
    enabled: hasMap,
  }));

  // 收集当前数据集高频标签（最多 300 个），在离线知识包已安装时批量解析成完整 8 槽位词表。
  const topDatasetTags = $derived.by(() => {
    const items = captionsQ.data?.list.items;
    if (!items?.length) return [];
    const counts = new Map<string, number>();
    for (const item of items) {
      for (const tag of item.tags ?? []) {
        const clean = tag.trim();
        if (clean) counts.set(clean, (counts.get(clean) ?? 0) + 1);
      }
    }
    return [...counts.entries()]
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .slice(0, 300)
      .map(([tag]) => tag);
  });

  const resolvedTagsQ = createQuery(() => {
    const tags = topDatasetTags;
    const installed = Boolean(knowledgeStatusQ.data?.installed);
    const sig = `${tags.length}:${tags.slice(0, 6).join(",")}`;
    return {
      queryKey: knowledgeKeys.tagsResolve(id, sig),
      enabled: hasMap && installed && tags.length > 0,
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        resolveKnowledgeTags(api, { dataset_id: id, tags }, signal),
    };
  });

  const knowledgeLookup = $derived(buildKnowledgeLookupFromResolved(resolvedTagsQ.data));

  $effect(() => {
    void id;
    clearSelection();
    lens = "content";
    colorMode = "cluster";
    tagOpen = false;
    job = null;
    runError = null;
  });

  function switchLens(next: AtlasLens) {
    if (next === lens) return;
    const hadSelection = selectedIds.size > 0;
    lens = next;
    plan = null;
    job = null;
    runError = null;
    carriedSelection = hadSelection;
    if (next === "content" && colorMode === "style_distance") {
      colorMode = "cluster";
    }
  }

  function indicesOf(ids: ReadonlySet<string>, target: AtlasModel | null): Set<number> {
    const out = new Set<number>();
    if (!target) return out;
    for (const assetId of ids) {
      const index = target.indexOf.get(assetId);
      if (index !== undefined) out.add(index);
    }
    return out;
  }

  const pending = $derived.by(() => {
    const decision = pendingDecision?.datasetId === id ? pendingDecision : null;
    const indices = decision ? indicesOf(decision.ids, model) : new Set<number>();
    return { pendingRemoved: decision?.restoring ? new Set<number>() : indices, pendingRestored: decision?.restoring ? indices : new Set<number>() };
  });
  const activePlan = $derived(plan && plan.model === model ? plan : null);
  const selected = $derived.by(() => {
    const indices = indicesOf(selectedIds, model);
    if (showRemoved || !model) return indices;
    const current = model;
    return new Set([...indices].filter((index) => !isRemoved(current, pending, index)));
  });
  const selection = $derived(model ? partitionSelection(model, pending, selected) : { live: [], removed: [] });

  // 切透镜后如果保留了跨透镜选中集合，自动更新 keepN 落入合法范围。
  $effect(() => {
    const live = selection.live.length;
    if (live >= 2 && (keepN < 1 || keepN > live)) {
      keepN = Math.max(1, Math.min(live, Math.round(live / 2)));
    }
  });

  const captionExcluded = $derived.by(() => {
    if (!model || !atlas?.items) return [];
    const current = model;
    const items = atlas.items;
    return selection.live.flatMap((index) => {
      const item = items[current.vectorRow[index]!];
      return item?.caption_writable === false ? [item.name ?? item.asset_id] : [];
    });
  });
  const flags = $derived(
    model ? buildFlags(model, { ...pending, selected, drop: new Set(activePlan?.drop ?? []), showRemoved }) : null,
  );
  const liveTotal = $derived(model ? liveCount(model, pending) : 0);

  const isKaloscopeGate = $derived(
    lens === "style" &&
      ((atlas?.availability.kaloscope_installed === false && !hasMap) ||
        (isApiError(runError) && runError.code === "model_unavailable") ||
        (atlas?.status === "failed" && atlas.error?.code === "model_unavailable")),
  );

  const viewState = $derived<AtlasViewState>(
    isKaloscopeGate ? "gate" : atlasViewState(atlas, query.error, runError),
  );
  const progress = $derived(atlasProgress(atlas, job));

  // ---- 着色叠层、时代漂移与覆盖/审计计算 ----

  const provenanceByAsset = $derived(provenanceQ.data?.by_asset ?? {});

  const colorOverlay = $derived(
    model
      ? buildColorOverlay(model, colorMode, {
          provenanceByAsset,
          labels: {
            undated: m.atlas_color_undated(),
            otherSite: m.atlas_color_site_other(),
            styleCore: m.atlas_color_style_core(),
            styleFar: m.atlas_color_style_far(),
          },
        })
      : null,
  );

  const captionsByAsset = $derived.by(() => {
    const map = new Map<string, { readonly tags: readonly string[]; readonly text: string }>();
    for (const item of captionsQ.data?.list.items ?? []) {
      map.set(item.asset_id, { tags: item.tags ?? [], text: item.text ?? "" });
    }
    return map;
  });

  const eraAssets = $derived.by<EraDriftAsset[]>(() => {
    if (!model) return [];
    const out: EraDriftAsset[] = [];
    for (let i = 0; i < model.count; i += 1) {
      if (isRemoved(model, pending, i)) continue;
      const assetId = model.ids[i]!;
      const modelTs = model.publishedAt[i]!;
      const publishedAt = Number.isFinite(modelTs) ? modelTs : (provenanceByAsset[assetId]?.published_at ?? null);
      out.push({
        assetId,
        publishedAt,
        tags: captionsByAsset.get(assetId)?.tags ?? provenanceByAsset[assetId]?.tags ?? [],
        vectorRow: model.vectorRow[i]!,
      });
    }
    return out;
  });

  const eraReport = $derived.by(() => {
    if (!model || !eraAssets.length) return null;
    const report = analyzeEraDrift(eraAssets, {
      vectors: model.vectors,
      knowledge: knowledgeLookup,
      backendEraDrift: model.eraDrift ?? undefined,
    });
    return report.datedAssets >= 2 && report.buckets.length >= 2 ? report : null;
  });

  const coverageReport = $derived.by(() => {
    if (!model) return null;
    const assets: CoverageAsset[] = [];
    for (let i = 0; i < model.count; i += 1) {
      if (isRemoved(model, pending, i)) continue;
      const assetId = model.ids[i]!;
      const prov = provenanceByAsset[assetId];
      const cap = captionsByAsset.get(assetId);
      const tags = cap?.tags ?? prov?.tags ?? [];
      assets.push({
        assetId,
        tags,
        text: cap?.text,
        clusterId: model.clusters[i]!,
        author: model.authors[i] ?? prov?.author ?? null,
        artists: prov?.artists,
        characters: prov?.characters,
      });
    }
    if (!assets.length) return null;
    return analyzeDatasetCoverage({
      kind: datasetKind,
      assets,
      brief,
      knowledge: knowledgeLookup,
      triggerWord: dataset.triggerWord,
      sameFaceAudit: sameFaceQ.data && sameFaceQ.data.status !== "none" ? sameFaceQ.data : null,
    });
  });

  const lensOptions = $derived<{ value: AtlasLens; label: string }[]>([
    { value: "content", label: m.atlas_lens_content() },
    { value: "style", label: m.atlas_lens_style() },
  ]);

  const colorOptions = $derived<{ value: AtlasColorMode; label: string; disabled?: boolean }[]>([
    { value: "cluster", label: m.atlas_color_cluster() },
    { value: "era", label: m.atlas_color_era() },
    { value: "site", label: m.atlas_color_site() },
    { value: "style_distance", label: m.atlas_color_style_distance(), disabled: !model?.hasStyleDistance },
  ]);

  const clusterLabel = (cluster: number) =>
    model?.clusterTags.get(cluster)?.join(" · ") ?? m.atlas_cluster_label({ n: cluster + 1 });
  const thumbnailUrl = (index: number) => api.resourceUrl(atlasThumbnailPath(model?.ids[index] ?? ""));
  const thumbnailByAssetId = (assetId: string) => api.resourceUrl(atlasThumbnailPath(assetId, 256));

  const refresh = (datasetId = id, targetLens?: AtlasLens) => invalidateAtlas(client, datasetId, targetLens);

  useEvent("atlas.updated", (event) => {
    if (event.dataset_id === id) void refresh(id);
  });
  useEvent("dataset.updated", (event) => {
    if (event.dataset_id === id) void refresh(id);
  });
  useEvent("job.updated", ({ job: next }) => {
    if (next.id !== atlasJobId(id, lens)) return;
    job = next;
    if (next.status !== "running" && next.status !== "queued") void refresh(id, lens);
  });
  useEvent("resync", () => {
    job = null;
    void refresh(id);
  });

  const undoQueue: (() => void)[] = [];

  function finishBusy() {
    busy = false;
    undoQueue.shift()?.();
  }

  function select(indices: readonly number[], mode: SelectMode, keep?: number) {
    if (!model) return;
    const next = applySelection(selected, indices, mode);
    const current = model;
    selectedIds = new Set([...next].map((index) => current.ids[index]!));
    carriedSelection = false;
    plan = null;
    const live = partitionSelection(current, pending, next).live.length;
    keepN = Math.max(1, Math.min(live, keep ?? Math.round(live / 2)));
  }

  function selectByAssetIds(assetIds: readonly string[], additive = false) {
    if (!model) return;
    const indices: number[] = [];
    for (const assetId of assetIds) {
      const idx = model.indexOf.get(assetId);
      if (idx !== undefined && !isRemoved(model, pending, idx)) indices.push(idx);
    }
    select(indices, additive ? "add" : "replace");
  }

  function selectCluster(cluster: number, additive: boolean) {
    if (!model) return;
    const current = model;
    const members = clusterMembers(current, cluster, (index) => !isRemoved(current, pending, index));
    select(members, additive ? "add" : "replace", additive ? undefined : keepTarget(liveTotal, members.length, current.shareThreshold));
  }

  function selectAll() {
    if (!model || !flags) return;
    const visible: number[] = [];
    for (let index = 0; index < model.count; index += 1) if (!(flags[index]! & FLAG_HIDDEN)) visible.push(index);
    select(visible, "replace");
  }

  function clearSelection() {
    selectedIds = new Set();
    carriedSelection = false;
    plan = null;
  }

  function focusAsset(index: number) {
    stage?.focus(index);
    select([index], "replace");
  }

  function setKeepN(value: number) {
    const live = selection.live.length;
    keepN = Number.isFinite(value) ? Math.max(1, Math.min(live, Math.round(value))) : 1;
    plan = null;
  }

  function previewKeep() {
    if (!model) return;
    const result = keepDiverse(model, selection.live, keepN);
    plan = result ? { ...result, model } : null;
  }

  async function run(force: boolean) {
    if (busy) return;
    busy = true;
    const datasetId = id;
    const targetLens = lens;
    runError = null;
    try {
      await runAtlas(api, datasetId, { force, lens: targetLens });
      if (id === datasetId && lens === targetLens) job = null;
      await refresh(datasetId, targetLens);
    } catch (error) {
      if (id === datasetId && lens === targetLens) runError = error;
      if (!(isApiError(error) && (error.code === ATLAS_MODEL_UNAVAILABLE || error.code === "model_unavailable"))) {
        toast.error(m.atlas_run_failed({ reason: apiErrorMessage(error) }));
      }
    } finally {
      finishBusy();
    }
  }

  async function cancel() {
    if (busy) return;
    busy = true;
    const datasetId = id;
    const targetLens = lens;
    try {
      await cancelAtlas(api, datasetId, targetLens);
      await refresh(datasetId, targetLens);
    } catch (error) {
      toast.error(m.atlas_cancel_failed({ reason: apiErrorMessage(error) }));
    } finally {
      finishBusy();
    }
  }

  async function runSameFaceAudit(force: boolean) {
    if (sameFaceBusy) return;
    sameFaceBusy = true;
    const datasetId = id;
    try {
      const res = await runDatasetSameFaceAudit(api, datasetId, { force });
      client.setQueryData(knowledgeKeys.sameFaceAudit(datasetId), res);
      client.setQueryData(["knowledge-studio", "same-face", datasetId], res);
    } catch (error) {
      toast.error(m.atlas_same_face_failed({ reason: apiErrorMessage(error) }));
    } finally {
      sameFaceBusy = false;
    }
  }

  function openBackfill(queryText: string, site: "danbooru" | "pixiv") {
    const entityKind = datasetKind === "style" ? "artist" : "character";
    const params = new URLSearchParams({ q: queryText, kind: entityKind, site });
    void goto(`#/datasets/${encodeURIComponent(id)}/collect/online?${params.toString()}`);
  }

  async function saveFormTrigger(formKey: string, trigger: string) {
    try {
      const latestDetail = client.getQueryData<DatasetDetail>(datasetKeys.detail(id));
      const baseConfig = latestDetail?.config ?? dataset.detail?.config;
      const nextBrief = withFormTrigger(readTrainingBrief(baseConfig), formKey, trigger);
      const updated = await updateDataset(api, id, { config: withTrainingBrief(baseConfig, nextBrief) });
      client.setQueryData(datasetKeys.detail(id), updated);
      void client.invalidateQueries({ queryKey: datasetKeys.list() });
      const clean = trigger.trim();
      toast.success(
        clean ? m.atlas_form_trigger_saved({ trigger: clean }) : m.atlas_form_trigger_cleared(),
      );
    } catch (error) {
      toast.error(m.atlas_form_trigger_failed({ reason: apiErrorMessage(error) }));
    }
  }

  function undoDecision(datasetId: string, ids: readonly string[], restoring: boolean) {
    const submit = () => void decide(datasetId, ids, restoring, false);
    if (busy) undoQueue.push(submit);
    else submit();
  }

  /** 只把这次已确认的决定绑定至原数据集，撤销不从当前地图重新取图。 */
  async function decide(datasetId: string, ids: readonly string[], restoring: boolean, undoable: boolean) {
    if (!ids.length || busy) return;
    busy = true;
    pendingDecision = { datasetId, ids: new Set(ids), restoring };
    if (undoable) clearSelection();
    try {
      const mutate = restoring ? restoreToAtlas : removeFromAtlas;
      const result = await mutate(api, datasetId, ids);
      pendingDecision = { datasetId, ids: new Set(result.updatedIds), restoring };
      const count = result.updated;
      const message = restoring ? m.atlas_restored_toast({ count }) : m.atlas_removed_toast({ count });
      const details: string[] = [];
      if (result.skipped) details.push(m.atlas_decision_skipped({ count: result.skipped }));
      if (result.failure) {
        const { error, unconfirmed, unattempted } = result.failure;
        const reason = apiErrorMessage(error);
        details.push(restoring ? m.atlas_restore_failed({ reason }) : m.atlas_remove_failed({ reason }));
        details.push(m.atlas_decision_unconfirmed({ unconfirmed, unattempted }));
      }
      if (undoable && count > result.updatedIds.length) {
        details.push(m.atlas_decision_undo_unknown({ count: count - result.updatedIds.length }));
      }
      const action = undoable && result.updatedIds.length
        ? { label: m.atlas_undo(), onClick: () => undoDecision(datasetId, result.updatedIds, !restoring) }
        : undefined;
      const notify = result.failure && !count ? toast.error : toast;
      notify(message, { action, description: details.join(" · ") || undefined });
      await refresh(datasetId);
    } finally {
      pendingDecision = null;
      finishBusy();
    }
  }

  const idsOf = (indices: readonly number[]) => (model ? indices.map((index) => model!.ids[index]!) : []);

  function removeSelected() {
    void decide(id, idsOf(selection.live), false, true);
  }

  function restoreSelected() {
    void decide(id, idsOf(selection.removed), true, true);
  }

  function applyKeep() {
    if (activePlan) void decide(id, idsOf(activePlan.drop), false, true);
  }

  function excludeOutsideEra(excludedAssetIds: readonly string[]) {
    if (!excludedAssetIds.length) return;
    void decide(id, excludedAssetIds, false, true);
  }

  async function undoTags(batchId: string) {
    try {
      await undoCaptionBatch(api, batchId);
      toast(m.atlas_tag_undone());
    } catch (error) {
      toast.error(m.atlas_tag_undo_failed({ reason: apiErrorMessage(error) }));
    }
  }

  const previewTags = (tags: string[]) => addAtlasTags(api, id, idsOf(selection.live), tags, true);

  async function applyTags(tags: string[]) {
    const result = await addAtlasTags(api, id, idsOf(selection.live), tags, false);
    const batchId = result.batch_id;
    const message = m.atlas_tag_done({ count: result.stats.written });
    if (batchId) toast(message, { action: { label: m.atlas_undo(), onClick: () => void undoTags(batchId) } });
    else toast(message);
  }

  const canRun = () => viewState !== "running" && viewState !== "loading" && viewState !== "unavailable";
  const mapReady = () => hasMap;
  const group = m.atlas_title;

  useBindings("page", () => [
    { id: "atlas.tool.pan", keys: "v", label: m.atlas_key_pan, group, run: () => void (tool = "pan"), when: mapReady },
    { id: "atlas.tool.lasso", keys: "l", label: m.atlas_key_lasso, group, run: () => void (tool = "lasso"), when: mapReady },
    { id: "atlas.reset", keys: "0", label: m.atlas_key_reset, group, run: () => stage?.reset(), when: mapReady },
    { id: "atlas.zoom.in", keys: "=", label: m.atlas_key_zoom_in, group, run: () => stage?.zoom(KEY_ZOOM_STEP), when: mapReady },
    { id: "atlas.zoom.out", keys: "-", label: m.atlas_key_zoom_out, group, run: () => stage?.zoom(1 / KEY_ZOOM_STEP), when: mapReady },
    { id: "atlas.pan.left", keys: "arrowleft", label: m.atlas_key_pan_left, group, run: () => stage?.pan(-1, 0), when: mapReady },
    { id: "atlas.pan.right", keys: "arrowright", label: m.atlas_key_pan_right, group, run: () => stage?.pan(1, 0), when: mapReady },
    { id: "atlas.pan.up", keys: "arrowup", label: m.atlas_key_pan_up, group, run: () => stage?.pan(0, -1), when: mapReady },
    { id: "atlas.pan.down", keys: "arrowdown", label: m.atlas_key_pan_down, group, run: () => stage?.pan(0, 1), when: mapReady },
    { id: "atlas.select.all", keys: "mod+a", label: m.atlas_key_select_all, group, run: selectAll, when: mapReady, inInput: false },
    {
      id: "atlas.remove",
      keys: ["x", "delete"],
      label: m.atlas_key_remove,
      group,
      run: removeSelected,
      when: () => selection.live.length > 0 && !busy,
    },
    {
      id: "atlas.tag",
      keys: "t",
      label: m.atlas_key_tag,
      group,
      run: () => void (tagOpen = true),
      when: () => selection.live.length > 0,
    },
    {
      id: "atlas.run",
      label: () => (viewState === "none" ? m.atlas_run() : m.atlas_key_rerun()),
      group,
      run: () => void run(viewState !== "none"),
      when: () => canRun() && !busy,
      palette: true,
    },
    {
      id: "atlas.cancel",
      label: m.atlas_key_cancel,
      group,
      run: () => void cancel(),
      when: () => viewState === "running" && !busy,
      palette: true,
    },
  ]);

  useEscape("selection", () => {
    if (activePlan) {
      plan = null;
      return true;
    }
    if (selectedIds.size) {
      clearSelection();
      return true;
    }
    return false;
  });
</script>

<div class="flex min-h-0 flex-1 flex-col" data-testid="atlas-page" data-state={viewState} data-lens={lens}>
  <!-- 双透镜切换与着色叠加顶栏 -->
  <div
    class="flex flex-none flex-wrap items-center gap-x-4 gap-y-1.5 border-b border-line bg-bg1/55 px-5 py-1.5"
    data-testid="atlas-topbar"
  >
    <div class="flex items-center gap-2">
      <span class="text-2xs text-fg3">{m.atlas_lens_label()}</span>
      <Segmented
        size="sm"
        label={m.atlas_lens_label()}
        value={lens}
        options={lensOptions}
        onchange={switchLens}
        data-testid="atlas-lens-switcher"
      />
    </div>

    {#if hasMap}
      <div class="flex items-center gap-2">
        <span class="text-2xs text-fg3">{m.atlas_color_label()}</span>
        <Segmented
          size="sm"
          label={m.atlas_color_label()}
          value={colorMode}
          options={colorOptions}
          onchange={(next) => (colorMode = next)}
          data-testid="atlas-color-mode"
        />
      </div>
    {/if}
  </div>

  <AtlasStatus
    state={viewState}
    {lens}
    {atlas}
    {progress}
    error={query.error}
    {hasMap}
    {busy}
    onrun={(force) => void run(force)}
    oncancel={() => void cancel()}
    onretry={() => void query.refetch()}
  />

  {#if hasMap && eraReport}
    <EraDriftStrip
      report={eraReport}
      assets={eraAssets}
      {busy}
      onselectwindow={(ids) => selectByAssetIds(ids)}
      onexcludeoutside={excludeOutsideEra}
    />
  {/if}

  {#if hasMap && model && flags}
    <div class="grid min-h-0 flex-1 grid-cols-[minmax(0,1fr)_328px]">
      <AtlasStage
        bind:this={stage}
        {model}
        {flags}
        {colorOverlay}
        {tool}
        ontool={(next) => (tool = next)}
        onselect={select}
        resolveUrl={api.resourceUrl}
        {thumbnailUrl}
        {clusterLabel}
      />
      <AtlasPanel
        {model}
        {liveTotal}
        method={atlas?.run?.method ?? null}
        {datasetKind}
        {brief}
        {lens}
        {carriedSelection}
        {selection}
        {keepN}
        plan={activePlan}
        {showRemoved}
        {busy}
        coverage={coverageReport}
        sameFaceAudit={sameFaceQ.data ?? null}
        {sameFaceBusy}
        {thumbnailUrl}
        {thumbnailByAssetId}
        {clusterLabel}
        onkeepn={setKeepN}
        onpreview={previewKeep}
        onapply={applyKeep}
        oncancelplan={() => (plan = null)}
        onclear={clearSelection}
        ontag={() => (tagOpen = true)}
        onremove={removeSelected}
        onrestore={restoreSelected}
        onselectcluster={selectCluster}
        onselectassets={selectByAssetIds}
        onfocus={focusAsset}
        onshowremoved={(show) => (showRemoved = show)}
        onrunsameface={(force) => void runSameFaceAudit(force)}
        onbackfill={openBackfill}
        onsaveformtrigger={saveFormTrigger}
      />
    </div>
  {/if}
</div>

<AtlasTagDialog bind:open={tagOpen} count={selection.live.length} excluded={captionExcluded} preview={previewTags} apply={applyTags} />
