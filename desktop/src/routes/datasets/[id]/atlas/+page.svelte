<script lang="ts">
  import { goto } from "$app/navigation";
  import { resolve } from "$app/paths";
  import { page } from "$app/state";
  import ArrowRightIcon from "@lucide/svelte/icons/arrow-right";
  import CheckIcon from "@lucide/svelte/icons/check";
  import CrosshairIcon from "@lucide/svelte/icons/crosshair";
  import RotateCcwIcon from "@lucide/svelte/icons/rotate-ccw";
  import XIcon from "@lucide/svelte/icons/x";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { isApiError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    addAtlasTags,
    atlasJobId,
    atlasQuery,
    cancelAtlas,
    invalidateAtlas,
    removeFromAtlas,
    restoreToAtlas,
    runAtlas,
    undoCaptionBatch,
    type AtlasLens,
  } from "#lib/api/queries/atlas.ts";
  import { captionsQuery } from "#lib/api/queries/captions.ts";
  import {
    buildKnowledgeLookupFromResolved,
    datasetProvenanceQuery,
    datasetSameFaceAuditQuery,
    knowledgeKeys,
    runDatasetSameFaceAudit,
  } from "#lib/api/queries/knowledge.ts";
  import { knowledgeTarget, resolveKnowledgeTagsQuery } from "#lib/api/queries/knowledge-studio.ts";
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import { useDatasetMedia } from "#lib/components/ai/dataset-media.svelte.ts";
  import AtlasPanel from "#lib/components/atlas/atlas-panel.svelte";
  import AtlasReviewWorkbench from "#lib/components/atlas/atlas-review-workbench.svelte";
  import AtlasStage from "#lib/components/atlas/atlas-stage.svelte";
  import AtlasStatus from "#lib/components/atlas/atlas-status.svelte";
  import AtlasTagDialog from "#lib/components/atlas/atlas-tag-dialog.svelte";
  import EraDriftStrip from "#lib/components/atlas/era-drift-strip.svelte";
  import { useDataset } from "#lib/components/dataset/context.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import { Viewer, type ViewerItem } from "#lib/components/viewer/index.ts";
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
  import {
    buildAttentionQueues,
    findStyleFarIndices,
    formatYearMonth,
    publishedAtOf,
    type AttentionQueue,
    type CompareRefMode,
    type EraWindowReviewDraft,
    type ProvenanceTimestampLookup,
    type ReviewSubView,
  } from "#lib/domain/atlas-review.ts";
  import { KEY_ZOOM_STEP } from "#lib/domain/atlas-view.ts";
  import { analyzeDatasetCoverage, type CoverageAsset, type FormClusterStatus } from "#lib/domain/coverage.ts";
  import { analyzeEraDrift, type EraDriftAsset } from "#lib/domain/era-drift.ts";
  import { readTrainingBrief } from "#lib/domain/training-brief.ts";
  import type { Job } from "#lib/events/bus.ts";
  import { useEvent } from "#lib/events/context.svelte.ts";
  import { buildColorOverlay, CLUSTER_PALETTE, clusterColorIndex, rgbCss } from "#lib/gfx/atlas/scene.ts";
  import { useBindings, useEscape } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  // 双透镜语义地图 + 暗房审查工作台：
  // - 「图谱探索」：DINOv2 构图视图 ↔ Kaloscope 画风视图，空间定位、套索、四类着色与时代漂移；
  // - 「审查台」：统一承接所有程序指出的关注项（过占比簇、离群图、画风偏离、同脸簇、服装分布、时代窗外、
  //   当前选区与已移除项），支持完整比例网格、保留/待移除分栏、同步缩放并排对照与全屏原图查看，逐张改判后统一确认。

  type WorkspaceMode = "map" | "review";

  const api = useApi();
  const client = useQueryClient();
  const dataset = useDataset();

  const id = $derived(page.params.id ?? dataset.id);
  const datasetKind = $derived(dataset.kind ?? "character");
  const brief = $derived(readTrainingBrief(dataset.detail?.config));

  let lens = $state<AtlasLens>("content");
  let workspaceMode = $state<WorkspaceMode>("map");
  let colorMode = $state<AtlasColorMode>("cluster");
  let selectedIds = $state.raw<ReadonlySet<string>>(new Set());
  let hasManualSelection = $state(false);
  let stagedDropIds = $state.raw<ReadonlySet<string>>(new Set());
  let suggestedDropIds = $state.raw<ReadonlySet<string>>(new Set());
  let stagedRestoreIds = $state.raw<ReadonlySet<string>>(new Set());
  let seededQueueIds = $state.raw<ReadonlySet<string>>(new Set());
  let activeQueueId = $state<string | null>(null);
  let customClusterQueueId = $state<number | null>(null);
  let customFormQueue = $state.raw<{ readonly id: string; readonly label: string; readonly assetIds: readonly string[]; readonly status: FormClusterStatus; readonly clusterId?: number } | null>(null);
  let eraDraft = $state.raw<EraWindowReviewDraft | null>(null);
  let reviewSubView = $state<ReviewSubView>("grid");
  let compareRefMode = $state<CompareRefMode>("nearest_kept");
  let reviewFocusIndex = $state(-1);
  let reviewRangeAnchor = $state<number | null>(null);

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
  let reviewWorkbench = $state<ReturnType<typeof AtlasReviewWorkbench>>();

  // 全屏原图查看器状态（图谱探索与审查工作台共用）。
  let viewerOpen = $state(false);
  let viewerIndices = $state.raw<number[]>([]);
  let viewerIndex = $state(0);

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

  // 未安装离线包时仍要解析个人标签偏好。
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

  const resolvedTagsQ = createQuery(() =>
    resolveKnowledgeTagsQuery(api, hasMap ? topDatasetTags : [], {
      datasetId: id,
      entityTag: knowledgeTarget(brief, dataset.kind, dataset.triggerWord, dataset.name).tag,
    }),
  );

  const knowledgeLookup = $derived(buildKnowledgeLookupFromResolved(resolvedTagsQ.data));

  $effect(() => {
    void id;
    clearSelection();
    lens = "content";
    workspaceMode = "map";
    colorMode = "cluster";
    activeQueueId = null;
    customClusterQueueId = null;
    customFormQueue = null;
    eraDraft = null;
    stagedRestoreIds = new Set();
    seededQueueIds = new Set();
    reviewSubView = "grid";
    reviewFocusIndex = -1;
    reviewRangeAnchor = null;
    viewerOpen = false;
    tagOpen = false;
    job = null;
    runError = null;
  });

  function switchLens(next: AtlasLens) {
    if (next === lens) return;
    const hadSelection = selectedIds.size > 0;
    lens = next;
    plan = null;
    eraDraft = null;
    customClusterQueueId = null;
    customFormQueue = null;
    seededQueueIds = new Set();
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

  // 地图上的红圈标记直接反映当前全部存活暂存待移除项（跨队列与跨视图持久保留）。
  const liveStagedDropIndices = $derived.by(() => {
    const out = new Set<number>();
    if (!model) return out;
    for (const assetId of stagedDropIds) {
      const idx = model.indexOf.get(assetId);
      if (idx !== undefined && !isRemoved(model, pending, idx)) out.add(idx);
    }
    return out;
  });

  const dropIndices = $derived.by(() => {
    if (!model) return new Set<number>();
    if (liveStagedDropIndices.size > 0) return liveStagedDropIndices;
    return new Set(activePlan?.drop ?? []);
  });

  const globalDropCount = $derived(liveStagedDropIndices.size);

  // 切透镜或换选区后让 keepN 保持合法范围。
  $effect(() => {
    const live = selection.live.length;
    if (live >= 2 && (keepN < 1 || keepN > live)) {
      keepN = Math.max(1, Math.min(live, Math.round(live / 2)));
    }
  });

  const flags = $derived(
    model ? buildFlags(model, { ...pending, selected, drop: dropIndices, showRemoved }) : null,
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

  // ---- 着色叠层、时代漂移、覆盖分析与关注队列 ----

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

  const tagsOf = (index: number): readonly string[] => {
    if (!model || index < 0 || index >= model.count) return [];
    const assetId = model.ids[index]!;
    return captionsByAsset.get(assetId)?.tags ?? provenanceByAsset[assetId]?.tags ?? [];
  };

  const eraAssets = $derived.by<EraDriftAsset[]>(() => {
    if (model?.lens !== "style" || !model.eraDrift) return [];
    const dated = new Set(model.eraDrift.buckets.flatMap((bucket) => bucket.asset_ids ?? []));
    const out: EraDriftAsset[] = [];
    for (let i = 0; i < model.count; i += 1) {
      if (isRemoved(model, pending, i)) continue;
      const assetId = model.ids[i]!;
      const modelTs = model.publishedAt[i]!;
      const publishedAt = Number.isFinite(modelTs) ? modelTs : (provenanceByAsset[assetId]?.published_at ?? null);
      out.push({
        assetId,
        publishedAt: dated.has(assetId) ? publishedAt : null,
        tags: captionsByAsset.get(assetId)?.tags ?? provenanceByAsset[assetId]?.tags ?? [],
      });
    }
    return out;
  });

  const eraReport = $derived.by(() => {
    if (model?.lens !== "style" || !model.eraDrift || !eraAssets.length) return null;
    const report = analyzeEraDrift(eraAssets, {
      knowledge: knowledgeLookup,
      backendEraDrift: model.eraDrift,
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

  const clusterLabel = (cluster: number) =>
    model?.clusterTags.get(cluster)?.join(" · ") ?? m.atlas_cluster_label({ n: cluster + 1 });

  const styleFarIndices = $derived(model ? findStyleFarIndices(model, pending) : []);

  const attentionQueues = $derived.by<AttentionQueue[]>(() => {
    if (!model) return [];
    const base = buildAttentionQueues({
      model,
      pending,
      liveTotal,
      selectedLive: hasManualSelection ? selection.live : [],
      coverage: coverageReport,
      sameFaceAudit: sameFaceQ.data ?? null,
      eraDraft,
      clusterLabel,
      labels: {
        selection: (count) => m.atlas_review_queue_selection({ count }),
        selectionDetail: m.atlas_review_queue_selection_detail(),
        overCluster: (name) => m.atlas_review_queue_over({ name }),
        overClusterDetail: (share, keep) => m.atlas_review_queue_over_detail({ share, keep }),
        outliers: m.atlas_review_queue_outliers(),
        outliersDetail: (count, score) => m.atlas_review_queue_outliers_detail({ count, score }),
        styleFar: m.atlas_review_queue_style_far(),
        styleFarDetail: (count, dist) => m.atlas_review_queue_style_far_detail({ count, dist }),
        sameFace: (clusterId) => m.atlas_review_queue_same_face({ id: clusterId }),
        sameFaceDetail: (share, distance) => m.atlas_review_queue_same_face_detail({ share, distance }),
        formTail: (name) => m.atlas_review_queue_form_tail({ name }),
        formTailDetail: (count) => m.atlas_review_queue_form_tail_detail({ count }),
        formDominant: (name) => m.atlas_review_queue_form_dom({ name }),
        formDominantDetail: (share) => m.atlas_review_queue_form_dom_detail({ share }),
        eraWindow: (label) => m.atlas_review_queue_era({ label }),
        eraWindowDetail: (keep, drop) => m.atlas_review_queue_era_detail({ keep, drop }),
        removed: m.atlas_review_queue_removed(),
        removedDetail: (count) => m.atlas_review_queue_removed_detail({ count }),
      },
    });
    if (customClusterQueueId !== null) {
      const existing = base.some((q) => q.id === `over:${customClusterQueueId}`);
      if (!existing) {
        const members = clusterMembers(model, customClusterQueueId, (idx) => !isRemoved(model, pending, idx));
        if (members.length > 0) {
          const info = model.clusterList.find((c) => c.id === customClusterQueueId);
          base.push({
            id: `cluster:${customClusterQueueId}`,
            kind: "cluster",
            label: clusterLabel(customClusterQueueId),
            detail: m.atlas_summary({ count: members.length, clusters: 1 }),
            severity: "neutral",
            indices: members,
            defaultRefMode: "nearest_kept",
            defaultSubView: "grid",
            suggestedKeepCount: info ? keepTarget(liveTotal, members.length, model.shareThreshold) : undefined,
            clusterId: customClusterQueueId,
          });
        }
      }
    }
    if (customFormQueue && !base.some((q) => q.id === customFormQueue!.id)) {
      const indices: number[] = [];
      for (const assetId of customFormQueue.assetIds) {
        const idx = model.indexOf.get(assetId);
        if (idx !== undefined && !isRemoved(model, pending, idx)) indices.push(idx);
      }
      if (indices.length > 0) {
        base.push({
          id: customFormQueue.id,
          kind: "cluster",
          label: customFormQueue.label,
          detail: m.atlas_review_queue_form_tail_detail({ count: indices.length }),
          severity: "neutral",
          indices,
          defaultRefMode: "queue_peers",
          defaultSubView: "grid",
          clusterId: customFormQueue.clusterId,
        });
      }
    }
    return base;
  });

  const activeQueue = $derived.by<AttentionQueue | null>(() => {
    if (!attentionQueues.length) return null;
    if (activeQueueId) {
      const found = attentionQueues.find((q) => q.id === activeQueueId);
      if (found) return found;
    }
    return attentionQueues.find((q) => !q.removedMode) ?? attentionQueues[0] ?? null;
  });

  // 审查队列内的有效存活下标（用于加标签边界检测）。
  const activeActionIndices = $derived.by<readonly number[]>(() => {
    if (workspaceMode === "review" && activeQueue && !activeQueue.removedMode) {
      return activeQueue.indices;
    }
    return selection.live;
  });

  const captionExcluded = $derived.by(() => {
    if (!model || !atlas?.items) return [];
    const current = model;
    const items = atlas.items;
    return activeActionIndices.flatMap((index) => {
      const item = items[current.vectorRow[index]!];
      return item?.caption_writable === false ? [item.name ?? item.asset_id] : [];
    });
  });

  // 统计当前图谱上程序指出的关注项（不含普通选区、自选簇和已移除）。
  const flaggedOnlyQueues = $derived(
    attentionQueues.filter((q) => q.kind !== "selection" && q.kind !== "removed" && q.kind !== "cluster"),
  );
  const flaggedAttentionCount = $derived(flaggedOnlyQueues.length);

  const lensOptions = $derived<{ value: AtlasLens; label: string }[]>([
    { value: "content", label: m.atlas_lens_content() },
    { value: "style", label: m.atlas_lens_style() },
  ]);

  const workspaceOptions = $derived<{ value: WorkspaceMode; label: string }[]>([
    { value: "map", label: m.atlas_mode_map() },
    {
      value: "review",
      label:
        flaggedAttentionCount > 0
          ? m.atlas_mode_review_count({ count: flaggedAttentionCount })
          : hasManualSelection && selectedIds.size > 0
            ? m.atlas_mode_review_count({ count: selectedIds.size })
            : m.atlas_mode_review(),
    },
  ]);

  const colorOptions = $derived<{ value: AtlasColorMode; label: string; disabled?: boolean }[]>([
    { value: "cluster", label: m.atlas_color_cluster() },
    { value: "era", label: m.atlas_color_era() },
    { value: "site", label: m.atlas_color_site() },
    { value: "style_distance", label: m.atlas_color_style_distance(), disabled: !model?.hasStyleDistance },
  ]);

  const workspace = useWorkspace();
  $effect(() => {
    workspace.lens = lens;
    return () => { workspace.lens = undefined; };
  });
  const image = useDatasetMedia(() => id);
  const thumbnailUrl = (index: number) => image(model?.ids[index] ?? "", 256);
  const contentUrl = (index: number) => image(model?.ids[index] ?? "");
  const thumbnailByAssetId = (assetId: string) => image(assetId,256);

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
    hasManualSelection = next.size > 0;
    carriedSelection = false;
    plan = null;
    stagedDropIds = new Set();
    suggestedDropIds = new Set();
    seededQueueIds = new Set();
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
    hasManualSelection = false;
    stagedDropIds = new Set();
    suggestedDropIds = new Set();
    seededQueueIds = new Set();
    carriedSelection = false;
    plan = null;
  }

  function clearStagedDrops() {
    stagedDropIds = new Set();
    suggestedDropIds = new Set();
    seededQueueIds = new Set();
    plan = null;
  }

  function focusAsset(index: number) {
    stage?.focus(index);
    select([index], "replace");
  }

  function setKeepN(value: number) {
    const cap = workspaceMode === "review" && activeQueue ? activeQueue.indices.length : selection.live.length;
    keepN = Number.isFinite(value) ? Math.max(1, Math.min(Math.max(1, cap), Math.round(value))) : 1;
    plan = null;
  }

  function previewKeep() {
    if (!model) return;
    const result = keepDiverse(model, selection.live, keepN);
    plan = result ? { ...result, model } : null;
    if (result) {
      const drops = new Set(idsOf(result.drop));
      stagedDropIds = drops;
      suggestedDropIds = new Set(drops);
    } else {
      stagedDropIds = new Set();
      suggestedDropIds = new Set();
    }
  }

  // ---- 审查工作台激活与队列切换 ----

  function activateReviewQueue(
    queue: AttentionQueue,
    options: { readonly subView?: ReviewSubView; readonly focusIdx?: number; readonly preserveStaged?: boolean } = {},
  ) {
    if (!model) return;
    activeQueueId = queue.id;
    reviewRangeAnchor = null;
    compareRefMode = queue.defaultRefMode;
    reviewSubView = options.subView ?? queue.defaultSubView;
    reviewFocusIndex = options.focusIdx ?? queue.indices[0] ?? -1;

    if (queue.removedMode) {
      stagedRestoreIds = new Set();
      workspaceMode = "review";
      return;
    }

    if (!options.preserveStaged) {
      // 不伪造地图选区，仅保留用户真实框选，并跨关注项保留已标记的暂存决定。
      if (!seededQueueIds.has(queue.id)) {
        if (queue.initialDropIndices?.length) {
          const added = idsOf(queue.initialDropIndices);
          stagedDropIds = new Set([...stagedDropIds, ...added]);
          suggestedDropIds = new Set([...suggestedDropIds, ...added]);
          seededQueueIds = new Set([...seededQueueIds, queue.id]);
          plan = null;
        } else if (queue.kind === "over_cluster" && model.vectors && queue.suggestedKeepCount && queue.indices.length >= 2) {
          keepN = queue.suggestedKeepCount;
          const result = keepDiverse(model, queue.indices, queue.suggestedKeepCount);
          plan = result ? { ...result, model } : null;
          if (result) {
            const added = idsOf(result.drop);
            stagedDropIds = new Set([...stagedDropIds, ...added]);
            suggestedDropIds = new Set([...suggestedDropIds, ...added]);
          }
          seededQueueIds = new Set([...seededQueueIds, queue.id]);
        } else {
          plan = null;
          keepN = Math.max(1, Math.min(queue.indices.length, queue.suggestedKeepCount ?? Math.round(queue.indices.length / 2)));
        }
      } else {
        keepN = Math.max(1, Math.min(queue.indices.length, queue.suggestedKeepCount ?? Math.round(queue.indices.length / 2)));
      }
    }
    workspaceMode = "review";
  }

  function openReviewForSelection(preferSplit = false) {
    if (!model) return;
    if (selection.live.length > 0) {
      activeQueueId = "selection";
      reviewFocusIndex = selection.live[0] ?? -1;
      reviewRangeAnchor = null;
      compareRefMode = stagedDropIds.size > 0 || activePlan ? "nearest_kept" : "core_reference";
      reviewSubView = preferSplit || stagedDropIds.size > 0 || activePlan ? "split" : "grid";
      if (activePlan && stagedDropIds.size === 0) {
        const drops = new Set(idsOf(activePlan.drop));
        stagedDropIds = drops;
        suggestedDropIds = new Set(drops);
      }
      workspaceMode = "review";
      return;
    }
    if (selection.removed.length > 0) {
      const removedQ = attentionQueues.find((q) => q.removedMode);
      if (removedQ) {
        stagedRestoreIds = new Set(idsOf(selection.removed));
        activeQueueId = removedQ.id;
        reviewFocusIndex = selection.removed[0] ?? removedQ.indices[0] ?? -1;
        reviewSubView = "grid";
        workspaceMode = "review";
        return;
      }
    }
    const first = attentionQueues.find((q) => !q.removedMode) ?? attentionQueues[0];
    if (first) activateReviewQueue(first);
    else workspaceMode = "review";
  }

  function openReviewForOutliers(focusIdx?: number) {
    const q = attentionQueues.find((item) => item.id === "outliers");
    if (!q) return;
    activateReviewQueue(q, {
      focusIdx: focusIdx ?? q.indices[0],
      subView: focusIdx !== undefined ? "compare" : "grid",
    });
  }

  function openReviewForStyleFar() {
    const q = attentionQueues.find((item) => item.id === "style-far");
    if (q) activateReviewQueue(q, { subView: "grid" });
  }

  function openReviewForSameFace(clusterId: number, assetIds: readonly string[]) {
    const existing = attentionQueues.find((item) => item.id === `same-face:${clusterId}`);
    if (existing) {
      activateReviewQueue(existing);
      return;
    }
    if (!model) return;
    const indices = assetIds.flatMap((aid) => {
      const idx = model!.indexOf.get(aid);
      return idx !== undefined && !isRemoved(model!, pending, idx) ? [idx] : [];
    });
    if (!indices.length) return;
    select(indices, "replace");
    openReviewForSelection(false);
  }

  function openReviewForForm(clusterId: string | number, label: string, assetIds: readonly string[], status: FormClusterStatus) {
    const existing = attentionQueues.find((item) => item.id === `form:${clusterId}`);
    if (existing) {
      activateReviewQueue(existing);
      return;
    }
    if (!model) return;
    customFormQueue = {
      id: `form-custom:${clusterId}`,
      label,
      assetIds,
      status,
      clusterId: typeof clusterId === "number" ? clusterId : undefined,
    };
    const indices = assetIds.flatMap((aid) => {
      const idx = model!.indexOf.get(aid);
      return idx !== undefined && !isRemoved(model!, pending, idx) ? [idx] : [];
    });
    if (!indices.length) return;
    activeQueueId = `form-custom:${clusterId}`;
    plan = null;
    reviewFocusIndex = indices[0] ?? -1;
    compareRefMode = "queue_peers";
    reviewSubView = "grid";
    workspaceMode = "review";
  }

  function openReviewForCluster(clusterId: number) {
    const overQ = attentionQueues.find((item) => item.id === `over:${clusterId}`);
    if (overQ) {
      activateReviewQueue(overQ);
      return;
    }
    if (!model) return;
    customClusterQueueId = clusterId;
    const members = clusterMembers(model, clusterId, (idx) => !isRemoved(model, pending, idx));
    if (!members.length) return;
    activeQueueId = `cluster:${clusterId}`;
    plan = null;
    keepN = Math.max(1, Math.min(members.length, keepTarget(liveTotal, members.length, model.shareThreshold)));
    reviewFocusIndex = members[0] ?? -1;
    compareRefMode = "nearest_kept";
    reviewSubView = "grid";
    workspaceMode = "review";
  }

  function openReviewForEraWindow(draft: {
    readonly label: string;
    readonly includedAssetIds: readonly string[];
    readonly excludedAssetIds: readonly string[];
  }) {
    if (!model) return;
    const includedIndices = draft.includedAssetIds.flatMap((aid) => {
      const idx = model!.indexOf.get(aid);
      return idx !== undefined && !isRemoved(model!, pending, idx) ? [idx] : [];
    });
    const excludedIndices = draft.excludedAssetIds.flatMap((aid) => {
      const idx = model!.indexOf.get(aid);
      return idx !== undefined && !isRemoved(model!, pending, idx) ? [idx] : [];
    });
    eraDraft = { label: draft.label, includedIndices, excludedIndices };
    const combined = [...excludedIndices, ...includedIndices];
    if (!combined.length) return;
    activeQueueId = "era-window";
    const drops = idsOf(excludedIndices);
    const combinedIds = new Set(idsOf(combined));
    const nextDrops = new Set([...stagedDropIds].filter((aid) => !combinedIds.has(aid)));
    const nextSuggested = new Set([...suggestedDropIds].filter((aid) => !combinedIds.has(aid)));
    for (const aid of drops) {
      nextDrops.add(aid);
      nextSuggested.add(aid);
    }
    stagedDropIds = nextDrops;
    suggestedDropIds = nextSuggested;
    seededQueueIds = new Set([...seededQueueIds, "era-window"]);
    plan = null;
    reviewFocusIndex = excludedIndices[0] ?? includedIndices[0] ?? -1;
    compareRefMode = "core_reference";
    reviewSubView = excludedIndices.length > 0 ? "split" : "grid";
    workspaceMode = "review";
  }

  function switchWorkspace(next: WorkspaceMode) {
    if (next === workspaceMode) return;
    if (next === "review") {
      openReviewForSelection(false);
    } else {
      workspaceMode = "map";
    }
  }

  function backToMap(focusIdx?: number) {
    workspaceMode = "map";
    if (focusIdx !== undefined && model && focusIdx >= 0 && focusIdx < model.count) {
      queueMicrotask(() => stage?.focus(focusIdx));
    }
  }

  // ---- 审查台单张/批量改判 ----

  function setVerdictForIndex(index: number, marked: boolean) {
    if (!model || index < 0 || index >= model.count) return;
    const assetId = model.ids[index]!;
    reviewFocusIndex = index;
    if (isRemoved(model, pending, index)) {
      const next = new Set(stagedRestoreIds);
      if (marked) next.add(assetId);
      else next.delete(assetId);
      stagedRestoreIds = next;
    } else {
      const next = new Set(stagedDropIds);
      if (marked) next.add(assetId);
      else next.delete(assetId);
      stagedDropIds = next;
      plan = null;
    }
  }

  function toggleReviewItem(index: number, shiftKey: boolean, visibleOrder: readonly number[]) {
    if (!model || index < 0 || index >= model.count) return;
    const isRemovedQ = Boolean(activeQueue?.removedMode);
    const currentSet = isRemovedQ ? stagedRestoreIds : stagedDropIds;
    const targetMarked = !currentSet.has(model.ids[index]!);
    const next = new Set(currentSet);

    if (shiftKey && reviewRangeAnchor !== null) {
      const from = visibleOrder.indexOf(reviewRangeAnchor);
      const to = visibleOrder.indexOf(index);
      if (from >= 0 && to >= 0) {
        const [start, end] = from <= to ? [from, to] : [to, from];
        for (let pos = start; pos <= end; pos += 1) {
          const aid = model.ids[visibleOrder[pos]!]!;
          if (targetMarked) next.add(aid);
          else next.delete(aid);
        }
      } else if (targetMarked) {
        next.add(model.ids[index]!);
      } else {
        next.delete(model.ids[index]!);
      }
    } else if (targetMarked) {
      next.add(model.ids[index]!);
    } else {
      next.delete(model.ids[index]!);
    }

    reviewFocusIndex = index;
    reviewRangeAnchor = index;
    if (isRemovedQ) {
      stagedRestoreIds = next;
    } else {
      stagedDropIds = next;
      plan = null;
    }
  }

  function bulkVerdict(indices: readonly number[], action: "keep" | "drop" | "invert") {
    if (!model) return;
    const isRemovedQ = Boolean(activeQueue?.removedMode);
    const next = new Set(isRemovedQ ? stagedRestoreIds : stagedDropIds);
    for (const idx of indices) {
      const aid = model.ids[idx]!;
      if (action === "drop") next.add(aid);
      else if (action === "keep") next.delete(aid);
      else if (next.has(aid)) next.delete(aid);
      else next.add(aid);
    }
    if (isRemovedQ) {
      stagedRestoreIds = next;
    } else {
      stagedDropIds = next;
      plan = null;
    }
  }

  function proposeDiverseInReview(indices: readonly number[]) {
    if (!model || indices.length < 2) return;
    const result = keepDiverse(model, indices, keepN);
    if (!result) return;
    plan = { ...result, model };
    const scopeIds = new Set(idsOf(indices));
    const nextDrops = new Set([...stagedDropIds].filter((aid) => !scopeIds.has(aid)));
    const nextSuggested = new Set([...suggestedDropIds].filter((aid) => !scopeIds.has(aid)));
    for (const aid of idsOf(result.drop)) {
      nextDrops.add(aid);
      nextSuggested.add(aid);
    }
    stagedDropIds = nextDrops;
    suggestedDropIds = nextSuggested;
    if (reviewSubView === "grid") reviewSubView = "split";
  }

  function commitReviewDecisions() {
    if (!model || !activeQueue || busy) return;
    if (activeQueue.removedMode) {
      const ids = model.ids.filter((aid, idx) => stagedRestoreIds.has(aid) && isRemoved(model!, pending, idx));
      if (!ids.length) return;
      stagedRestoreIds = new Set();
      void decide(id, ids, true, true);
    } else {
      const ids = [...liveStagedDropIndices].map((idx) => model!.ids[idx]!);
      if (!ids.length) return;
      clearStagedDrops();
      void decide(id, ids, false, true);
    }
  }

  // ---- 全屏原图查看器 ----

  function openViewer(indices: readonly number[], targetIndex: number) {
    if (!model || !indices.length) return;
    viewerIndices = [...indices];
    const pos = indices.indexOf(targetIndex);
    viewerIndex = pos >= 0 ? pos : 0;
    viewerOpen = true;
  }

  const viewerItems = $derived.by<ViewerItem[]>(() => {
    if (!model) return [];
    const current = model;
    return viewerIndices.map((idx) => {
      const assetId = current.ids[idx]!;
      const name = current.names[idx] ?? assetId;
      const parts: string[] = [clusterLabel(current.clusters[idx]!)];
      const outlierScore = current.outlier[idx] ?? 0;
      if (outlierScore >= current.outlierThreshold) parts.push(m.atlas_outlier_score({ score: outlierScore.toFixed(2) }));
      const styleDist = current.styleDistance[idx] ?? Number.NaN;
      if (current.lens === "style" && Number.isFinite(styleDist)) {
        parts.push(m.atlas_style_distance_metric({ dist: styleDist.toFixed(3) }));
      }
      const dateStr = formatYearMonth(publishedAtOf(current, idx, provenanceByAsset as ProvenanceTimestampLookup));
      if (dateStr) parts.push(dateStr);
      return {
        id: assetId,
        name,
        src: contentUrl(idx),
        thumb: thumbnailUrl(idx),
        meta: parts.join(" · "),
      };
    });
  });

  const viewerCurrentModelIndex = $derived(viewerIndices[viewerIndex] ?? -1);

  const viewerExtraBindings = [
    {
      id: "atlas.viewer.drop",
      keys: "x",
      label: m.atlas_review_flip_to_drop,
      group: m.keys_group_viewer,
      when: () => viewerOpen && viewerCurrentModelIndex >= 0,
      run: () => {
        if (viewerCurrentModelIndex < 0 || !model) return;
        const assetId = model.ids[viewerCurrentModelIndex]!;
        const isRem = isRemoved(model, pending, viewerCurrentModelIndex);
        if (isRem) {
          const next = new Set(stagedRestoreIds);
          if (next.has(assetId)) next.delete(assetId);
          else next.add(assetId);
          stagedRestoreIds = next;
        } else {
          setVerdictForIndex(viewerCurrentModelIndex, !stagedDropIds.has(assetId));
        }
      },
    },
    {
      id: "atlas.viewer.keep",
      keys: "k",
      label: m.atlas_key_keep,
      group: m.keys_group_viewer,
      when: () => viewerOpen && viewerCurrentModelIndex >= 0 && !activeQueue?.removedMode,
      run: () => {
        if (viewerCurrentModelIndex >= 0) setVerdictForIndex(viewerCurrentModelIndex, false);
      },
    },
  ];

  // ---- 运行、同脸审计、移除/恢复与标注 ----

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
    const entityKind = datasetKind === "style" ? "artist" : datasetKind === "concept" ? "tag" : "character";
    const params = new URLSearchParams({ q: queryText, kind: entityKind, site });
    void goto(`#/datasets/${encodeURIComponent(id)}/collect/online?${params.toString()}`);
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
    if (undoable && workspaceMode === "map") clearSelection();
    else if (undoable) {
      const nextSel = new Set(selectedIds);
      for (const aid of ids) {
        if (!restoring) nextSel.delete(aid);
      }
      selectedIds = nextSel;
    }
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

  async function undoTags(batchId: string) {
    try {
      await undoCaptionBatch(api, batchId);
      toast(m.atlas_tag_undone());
    } catch (error) {
      toast.error(m.atlas_tag_undo_failed({ reason: apiErrorMessage(error) }));
    }
  }

  const previewTags = (tags: string[]) => addAtlasTags(api, id, idsOf(activeActionIndices), tags, true);

  async function applyTags(tags: string[]) {
    const result = await addAtlasTags(api, id, idsOf(activeActionIndices), tags, false);
    const batchId = result.batch_id;
    const message = m.atlas_tag_done({ count: result.stats.written });
    if (batchId) toast(message, { action: { label: m.atlas_undo(), onClick: () => void undoTags(batchId) } });
    else toast(message);
  }

  // ---- 键盘编排（图谱探索 + 审查工作台） ----

  const canRun = () => viewState !== "running" && viewState !== "loading" && viewState !== "unavailable";
  const mapReady = () => hasMap && workspaceMode === "map";
  const reviewReady = () => hasMap && workspaceMode === "review" && activeQueue !== null && activeQueue.indices.length > 0;
  const needsSelection = () => selectedIds.size ? undefined : m.keys_select_image();
  const group = m.atlas_title;
  const swatch = (cluster: number) => rgbCss(CLUSTER_PALETTE[clusterColorIndex(cluster, CLUSTER_PALETTE.length)]!);

  function stepReviewFocus(delta: number) {
    const order = reviewWorkbench?.visibleOrder() ?? activeQueue?.indices ?? [];
    if (!order.length) return;
    if (reviewSubView === "compare") {
      reviewWorkbench?.stepCompare(delta);
      return;
    }
    const pos = order.indexOf(reviewFocusIndex);
    const nextPos = pos < 0 ? 0 : Math.max(0, Math.min(order.length - 1, pos + delta));
    reviewFocusIndex = order[nextPos]!;
  }

  useBindings("page", () => [
    {
      id: "atlas.workspace.toggle",
      keys: "r",
      label: m.atlas_key_review,
      group,
      run: () => switchWorkspace(workspaceMode === "map" ? "review" : "map"),
      when: () => hasMap,
      palette: true,
    },
    // 图谱探索快捷键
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
      id: "atlas.map.viewer",
      keys: "space",
      label: m.atlas_key_viewer,
      group,
      run: () => {
        const list = selection.live.length ? selection.live : selection.removed;
        if (list.length) openViewer(list, list[0]!);
      },
      when: mapReady,
      blockedBy: needsSelection,
    },
    {
      id: "atlas.remove",
      keys: ["x", "delete"],
      label: m.atlas_key_remove,
      group,
      run: removeSelected,
      when: () => mapReady() && !busy && (!selectedIds.size || selection.live.length > 0),
      blockedBy: needsSelection,
    },
    // 审查工作台快捷键
    { id: "atlas.review.prev", keys: ["arrowleft", "h"], label: m.viewer_prev, group, run: () => stepReviewFocus(-1), when: reviewReady },
    { id: "atlas.review.next", keys: ["arrowright", "l"], label: m.viewer_next, group, run: () => stepReviewFocus(1), when: reviewReady },
    {
      id: "atlas.review.drop",
      keys: ["x", "delete"],
      label: m.atlas_review_flip_to_drop,
      group,
      run: () => {
        if (reviewSubView === "compare") {
          reviewWorkbench?.decideCompare(true);
          return;
        }
        const order = reviewWorkbench?.visibleOrder() ?? activeQueue?.indices ?? [];
        const target = reviewFocusIndex >= 0 ? reviewFocusIndex : order[0];
        if (target === undefined) return;
        toggleReviewItem(target, false, order);
      },
      when: reviewReady,
    },
    {
      id: "atlas.review.keep",
      keys: "k",
      label: m.atlas_key_keep,
      group,
      run: () => {
        if (reviewSubView === "compare") {
          reviewWorkbench?.decideCompare(false);
          return;
        }
        const order = reviewWorkbench?.visibleOrder() ?? activeQueue?.indices ?? [];
        const target = reviewFocusIndex >= 0 ? reviewFocusIndex : order[0];
        if (target !== undefined) setVerdictForIndex(target, false);
      },
      when: () => reviewReady() && !activeQueue?.removedMode,
    },
    {
      id: "atlas.review.compare",
      keys: "c",
      label: m.atlas_key_compare,
      group,
      run: () => {
        if (reviewSubView === "compare") {
          reviewSubView = stagedDropIds.size > 0 && !activeQueue?.removedMode ? "split" : "grid";
        } else {
          const order = reviewWorkbench?.visibleOrder() ?? activeQueue?.indices ?? [];
          if (reviewFocusIndex < 0 && order.length) reviewFocusIndex = order[0]!;
          reviewSubView = "compare";
        }
      },
      when: reviewReady,
    },
    {
      id: "atlas.review.viewer",
      keys: "space",
      label: m.atlas_key_viewer,
      group,
      run: () => {
        const order = reviewWorkbench?.visibleOrder() ?? activeQueue?.indices ?? [];
        const target = reviewFocusIndex >= 0 ? reviewFocusIndex : order[0];
        if (target !== undefined) openViewer(order, target);
      },
      when: reviewReady,
    },
    {
      id: "atlas.review.zoom.reset",
      keys: "0",
      label: m.atlas_compare_reset_zoom,
      group,
      run: () => reviewWorkbench?.resetCompareZoom(),
      when: () => reviewReady() && reviewSubView === "compare",
    },
    // 双态通用快捷键
    {
      id: "atlas.tag",
      keys: "t",
      label: m.atlas_key_tag,
      group,
      run: () => void (tagOpen = true),
      when: () => !activeQueue?.removedMode && (activeActionIndices.length > 0 || (mapReady() && !selectedIds.size)),
      blockedBy: () => mapReady() ? needsSelection() : undefined,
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
    if (workspaceMode === "review") {
      if (reviewSubView === "compare") {
        reviewSubView = stagedDropIds.size > 0 && !activeQueue?.removedMode ? "split" : "grid";
        return true;
      }
      workspaceMode = "map";
      return true;
    }
    if (activePlan) {
      plan = null;
      stagedDropIds = new Set();
      suggestedDropIds = new Set();
      return true;
    }
    if (selectedIds.size) {
      clearSelection();
      return true;
    }
    return false;
  });
</script>

<div
  class="flex min-h-0 flex-1 flex-col"
  data-testid="atlas-page"
  data-state={viewState}
  data-lens={lens}
  data-workspace={workspaceMode}
>
  <!-- 双透镜切换、工作区切换与着色叠加顶栏 -->
  <div
    class="flex flex-none flex-wrap items-center gap-x-2.5 gap-y-1.5 border-b border-line bg-bg1/55 px-5 py-1.5"
    data-testid="atlas-topbar"
  >
    <Segmented
      size="sm"
      label={m.atlas_lens_label()}
      value={lens}
      options={lensOptions}
      onchange={switchLens}
      data-testid="atlas-lens-switcher"
    />

    {#if hasMap}
      <Segmented
        size="sm"
        label={m.atlas_mode_label()}
        value={workspaceMode}
        options={workspaceOptions}
        onchange={switchWorkspace}
        data-testid="atlas-workspace-mode"
      />

      {#if workspaceMode === "map"}
        <span class="hidden h-4 w-px bg-line2 sm:inline-block" aria-hidden="true"></span>
        <Segmented
          size="xs"
          label={m.atlas_color_label()}
          value={colorMode}
          options={colorOptions}
          onchange={(next) => (colorMode = next)}
          data-testid="atlas-color-mode"
        />
      {/if}
    {/if}

    <Button variant="ghost" size="xs" class="ml-auto" href={resolve("/datasets/[id]/export", { id })} data-testid="atlas-next-stage">
      {m.atlas_next_stage()}<ArrowRightIcon data-icon="inline-end" />
    </Button>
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

  {#if hasMap && eraReport && workspaceMode === "map"}
    <EraDriftStrip
      report={eraReport}
      assets={eraAssets}
      {busy}
      onselectwindow={(ids) => selectByAssetIds(ids)}
      onreviewwindow={openReviewForEraWindow}
    />
  {/if}

  {#if hasMap && model && flags}
    {#if workspaceMode === "review"}
      <AtlasReviewWorkbench
        bind:this={reviewWorkbench}
        {model}
        {pending}
        queues={attentionQueues}
        {activeQueue}
        subView={reviewSubView}
        {compareRefMode}
        focusIndex={reviewFocusIndex}
        {stagedDropIds}
        {suggestedDropIds}
        {stagedRestoreIds}
        {globalDropCount}
        {keepN}
        {busy}
        {provenanceByAsset}
        {tagsOf}
        {clusterLabel}
        thumbUrl={thumbnailUrl}
        onselectqueue={(q) => activateReviewQueue(q)}
        onselectcluster={openReviewForCluster}
        onsubview={(next) => (reviewSubView = next)}
        onrefmode={(next) => (compareRefMode = next)}
        onfocuschange={(idx) => (reviewFocusIndex = idx)}
        ontoggleitem={toggleReviewItem}
        onsetverdict={setVerdictForIndex}
        onbulkverdict={bulkVerdict}
        onkeepn={setKeepN}
        onproposediverse={proposeDiverseInReview}
        onclearstaged={clearStagedDrops}
        oncommit={commitReviewDecisions}
        ontag={() => (tagOpen = true)}
        onbacktomap={backToMap}
        oninspect={openViewer}
      />
    {:else}
      <div class="grid min-h-0 flex-1 grid-cols-[minmax(0,1fr)_336px]">
        <AtlasStage
          bind:this={stage}
          {model}
          {flags}
          {colorOverlay}
          {tool}
          ontool={(next) => (tool = next)}
          onselect={select}
          oninspect={(idx) => openViewer(selection.live.includes(idx) ? selection.live : [idx], idx)}
          resolveUrl={api.resourceUrl}
          {thumbnailUrl}
          {clusterLabel}
        />
        <AtlasPanel
          {model}
          {liveTotal}
          method={atlas?.run?.method ?? null}
          {datasetKind}
          {lens}
          {carriedSelection}
          {selection}
          {keepN}
          plan={activePlan}
          flaggedQueues={flaggedOnlyQueues}
          {styleFarIndices}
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
          oncancelplan={() => {
            plan = null;
            clearStagedDrops();
          }}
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
          onopenreviewselection={openReviewForSelection}
          onopenreviewoutliers={openReviewForOutliers}
          onopenreviewstylefar={openReviewForStyleFar}
          onopenreviewsameface={openReviewForSameFace}
          onopenreviewform={openReviewForForm}
          onopenqueue={(q) => activateReviewQueue(q)}
          oninspectselection={(idx) => openViewer(selection.live.length ? selection.live : selection.removed, idx)}
        />
      </div>
    {/if}
  {/if}
</div>

<AtlasTagDialog
  bind:open={tagOpen}
  count={activeActionIndices.length}
  excluded={captionExcluded}
  preview={previewTags}
  apply={applyTags}
/>

<Viewer datasetId={id}
  items={viewerItems}
  bind:index={viewerIndex}
  bind:open={viewerOpen}
  extraBindings={viewerExtraBindings}
  onclose={(idx) => {
    const target = viewerIndices[idx];
    if (target !== undefined) reviewFocusIndex = target;
  }}
>
  {#snippet actions(_item, idx)}
    {@const modelIdx = viewerIndices[idx]}
    {#if model && modelIdx !== undefined}
      {@const assetId = model.ids[modelIdx]!}
      {@const isRem = isRemoved(model, pending, modelIdx)}
      {#if isRem}
        {@const markedRestore = stagedRestoreIds.has(assetId)}
        <Button
          variant={markedRestore ? "primary" : "outline"}
          size="sm"
          onclick={() => setVerdictForIndex(modelIdx, !markedRestore)}
          data-testid="atlas-viewer-verdict"
        >
          <RotateCcwIcon />{markedRestore ? m.atlas_review_stamp_restore() : m.atlas_review_flip_to_restore()} <Kbd>X</Kbd>
        </Button>
      {:else}
        {@const markedDrop = stagedDropIds.has(assetId)}
        <Button
          variant={!markedDrop ? "secondary" : "ghost"}
          size="sm"
          class={!markedDrop ? "border-ok/45 bg-ok-12 text-ok hover:bg-ok-12" : "text-fg3"}
          onclick={() => setVerdictForIndex(modelIdx, false)}
          data-testid="atlas-viewer-keep"
        >
          <CheckIcon />{m.atlas_review_stamp_keep()} <Kbd>K</Kbd>
        </Button>
        <Button
          variant={markedDrop ? "destructive" : "outline"}
          size="sm"
          onclick={() => setVerdictForIndex(modelIdx, !markedDrop)}
          data-testid="atlas-viewer-drop"
        >
          <XIcon />{markedDrop ? m.atlas_review_stamp_drop() : m.atlas_review_flip_to_drop()} <Kbd>X</Kbd>
        </Button>
      {/if}
      <Button
        variant="ghost"
        size="sm"
        onclick={() => {
          viewerOpen = false;
          backToMap(modelIdx);
        }}
        data-testid="atlas-viewer-locate"
      >
        <CrosshairIcon />{m.atlas_review_locate()}
      </Button>
    {/if}
  {/snippet}

  {#snippet aside(_item, idx)}
    {@const modelIdx = viewerIndices[idx]}
    {#if model && modelIdx !== undefined}
      {@const assetId = model.ids[modelIdx]!}
      {@const cluster = model.clusters[modelIdx]!}
      {@const outlierScore = model.outlier[modelIdx] ?? 0}
      {@const styleDist = model.styleDistance[modelIdx] ?? Number.NaN}
      {@const dateText = formatYearMonth(publishedAtOf(model, modelIdx, provenanceByAsset as ProvenanceTimestampLookup))}
      {@const prov = provenanceByAsset[assetId]}
      {@const authorText = model.authors[modelIdx] ?? prov?.author ?? null}
      {@const siteText = model.sites[modelIdx] ?? prov?.site ?? null}
      {@const itemTags = tagsOf(modelIdx)}
      <div class="flex flex-col gap-4 p-4 text-xs" data-testid="atlas-viewer-aside">
        <section class="flex flex-col gap-2">
          <h3 class="text-xs font-semibold text-fg2">{m.atlas_viewer_aside_meta()}</h3>
          <dl class="grid grid-cols-[88px_minmax(0,1fr)] gap-x-2 gap-y-1.5 text-xs">
            <dt class="text-fg3">{m.atlas_viewer_aside_cluster()}</dt>
            <dd class="flex min-w-0 items-center gap-1.5 text-fg">
              <span class="size-2 shrink-0 rounded-full" style:background={swatch(cluster)} aria-hidden="true"></span>
              <span class="truncate">{clusterLabel(cluster)}</span>
            </dd>

            <dt class="text-fg3">{m.atlas_viewer_aside_outlier()}</dt>
            <dd class="font-mono tabular-nums {outlierScore >= model.outlierThreshold ? 'font-medium text-warn' : 'text-fg2'}">
              {outlierScore.toFixed(3)}
            </dd>

            {#if model.lens === "style" && Number.isFinite(styleDist)}
              <dt class="text-fg3">{m.atlas_viewer_aside_style_dist()}</dt>
              <dd class="font-mono text-fg2 tabular-nums">{styleDist.toFixed(3)}</dd>
            {/if}

            {#if dateText}
              <dt class="text-fg3">{m.atlas_viewer_aside_date()}</dt>
              <dd class="font-mono text-fg2 tabular-nums">{dateText}</dd>
            {/if}

            {#if authorText}
              <dt class="text-fg3">{m.atlas_viewer_aside_author()}</dt>
              <dd class="truncate text-fg2">{authorText}</dd>
            {/if}

            {#if siteText}
              <dt class="text-fg3">{m.atlas_viewer_aside_site()}</dt>
              <dd class="text-fg2">{siteText}</dd>
            {/if}
          </dl>
        </section>

        <section class="flex flex-col gap-2 border-t border-line pt-3">
          <h3 class="text-xs font-semibold text-fg2">
            {m.atlas_viewer_aside_tags({ count: itemTags.length })}
          </h3>
          {#if itemTags.length === 0}
            <p class="text-2xs text-fg3">{m.atlas_viewer_aside_tags_empty()}</p>
          {:else}
            <div class="flex flex-wrap gap-1">
              {#each itemTags as tag (tag)}
                <Badge variant="outline" class="font-mono text-[10px] leading-4 text-fg2">{tag}</Badge>
              {/each}
            </div>
          {/if}
        </section>
      </div>
    {/if}
  {/snippet}
</Viewer>
