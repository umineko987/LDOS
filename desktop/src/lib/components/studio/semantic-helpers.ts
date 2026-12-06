// 标签工作室与导出体检共用的语义辅助纯函数：
// 1. 候选分数矩阵转换（TaggerCandidates → CandidateScoreRow[]）与动态阈值查找；
// 2. Atlas 簇映射 / 簇规模提取；
// 3. 多语别名精选（CN/JP 副标题与悬停提示，无知识包时优雅省略）；
// 4. Bias Guard / Preflight 定向补采链接构建（hash 路由 ?q=...&kind=...）；
// 5. 黑名单移除与 Tier 3 本地实体档案卡自动汇总。

import type { AtlasResponse } from "#lib/api/queries/atlas.ts";
import type { DatasetKind } from "#lib/api/queries/datasets.ts";
import type {
  KnowledgePersonalCard,
  KnowledgeResolvedTag,
} from "#lib/api/queries/knowledge-studio.ts";
import type { TaggerCandidates } from "#lib/api/queries/tagger.ts";
import { dedupe, normalizeTag } from "#lib/domain/captions.ts";
import type { CharacterFormMatrix } from "#lib/domain/coverage.ts";
import type { BiasGapHint, CandidateScoreRow } from "#lib/domain/distill.ts";
import { parseTagList } from "#lib/domain/export-plan.ts";
import {
  classifyTagSlot,
  type ArtistPriorProfile,
  type KnowledgeLookup,
} from "#lib/domain/knowledge-types.ts";
import type { ExpectedAbsorbedTag, PreflightCaption } from "#lib/domain/preflight.ts";
import {
  DEFAULT_TAG_FORMAT,
  tagTexts,
  type TagFormat,
  type Thresholds,
} from "#lib/domain/tagger-select.ts";
import { primaryTargetEntity, type TrainingBrief } from "#lib/domain/training-brief.ts";

const CJK_RE = /[\u3040-\u30ff\u3400-\u9fff\uf900-\ufaff]/;

/** 生成指向在线采集页的 hash 路由链接（预填 ?q=... 与可选 &kind=...）。 */
export function collectOnlineHref(
  datasetId: string,
  query?: string,
  entityKind?: "character" | "artist" | "tag",
): string {
  const base = `#/datasets/${encodeURIComponent(datasetId)}/collect/online`;
  const params = new URLSearchParams();
  const cleanQuery = query?.trim();
  if (cleanQuery) params.set("q", cleanQuery);
  if (entityKind) params.set("kind", entityKind);
  const qs = params.toString();
  return qs ? `${base}?${qs}` : base;
}

function formatDanbooruToken(tag: string): string {
  return tag.trim().replace(/\s+/g, "_");
}

/** 根据 Bias Guard 缺口提示与训练简报生成定向补采查询词（OC 一等公民，绝不编造 Danbooru 角色标签）。 */
export function biasGuardBackfillQuery(
  tag: string,
  gapHint: BiasGapHint | undefined,
  kind: DatasetKind,
  brief?: TrainingBrief | null,
): string {
  const isOc = Boolean(brief?.unlistedOc);
  const entity = brief
    ? primaryTargetEntity(brief, kind === "style" ? "artist" : kind === "concept" ? "concept" : "character")
    : null;
  const anchorRaw = isOc
    ? (entity?.displayName ?? "")
    : (entity?.canonicalTag ?? (kind === "concept" ? (brief?.conceptCoreTags[0] ?? "") : ""));
  const anchor = isOc ? anchorRaw.trim() : formatDanbooruToken(anchorRaw);
  const base = anchor ? [anchor] : [];
  const clean = isOc ? [] : ["-chibi", "-comic"];

  switch (gapHint) {
    case "background_simple_leak":
      return (isOc
        ? [...base, "背景"]
        : [...base, "detailed_background", "-simple_background", "-white_background", ...clean]
      ).filter(Boolean).join(" ");
    case "background_environment_monotony":
      return (isOc
        ? [...base, "風景 背景"]
        : [...base, "(outdoors OR indoors OR scenery)", `-${formatDanbooruToken(tag)}`, ...clean]
      ).filter(Boolean).join(" ");
    case "composition_camera_angle":
      return (isOc
        ? [...base, "横顔 OR 後ろ姿"]
        : [...base, "(profile OR from_behind OR from_side)", ...clean]
      ).filter(Boolean).join(" ");
    case "composition_framing":
      return (isOc
        ? [...base, "全身"]
        : [...base, "full_body", ...clean]
      ).filter(Boolean).join(" ");
    case "composition_subject_count":
      return (isOc
        ? [...base, "全身 背景"]
        : [...base, "(full_body OR detailed_background)", ...clean]
      ).filter(Boolean).join(" ");
    case "pose_expression_monotony":
      return (isOc
        ? [...base, "ポーズ"]
        : [...base, "(dynamic_pose OR sitting OR walking)", `-${formatDanbooruToken(tag)}`, ...clean]
      ).filter(Boolean).join(" ");
    case "style_downsample_character":
      return (isOc
        ? [...base, "風景 OR 男子"]
        : [...base, "(scenery OR 1boy OR multiple_others)", `-${formatDanbooruToken(tag)}`, ...clean]
      ).filter(Boolean).join(" ");
    default:
      return (isOc
        ? [...base, "背景"]
        : [...base, "detailed_background", ...clean]
      ).filter(Boolean).join(" ");
  }
}

/** 将 studio 搜索框的单个标签安全加引号（避免含空格或括号时被解析为多词）。 */
export function quoteSearchTag(tag: string): string {
  const trimmed = tag.trim();
  if (!trimmed) return "";
  if (/[\s()":-]/.test(trimmed)) {
    return `"${trimmed.replace(/\\/g, "\\\\").replace(/"/g, '\\"')}"`;
  }
  return trimmed;
}

/** 筛选最适合在英语标签旁紧贴展示的一条中文/日文别名；无知识包或无别名时返回 null。 */
export function primaryOtherName(
  resolved: KnowledgeResolvedTag | null | undefined,
  canonicalTag?: string,
): string | null {
  const names = resolved?.other_names ?? [];
  if (!names.length) return null;
  const selfNorm = normalizeTag(canonicalTag ?? resolved?.canonical_tag ?? "");
  const cleaned = names
    .map((item) => item.trim())
    .filter((item) => item.length > 0 && normalizeTag(item) !== selfNorm);
  if (!cleaned.length) return null;
  const cjk = cleaned.find((item) => CJK_RE.test(item));
  return cjk ?? cleaned[0] ?? null;
}

/** 构造标签悬停提示文本（包含多语别名、槽位与覆盖状态）。 */
export function otherNamesTooltip(
  tag: string,
  resolved: KnowledgeResolvedTag | null | undefined,
  slotLabel?: string,
): string {
  const parts: string[] = [tag];
  const names = (resolved?.other_names ?? [])
    .map((n) => n.trim())
    .filter((n) => n.length > 0 && normalizeTag(n) !== normalizeTag(tag))
    .slice(0, 4);
  if (names.length) parts.push(names.join(" / "));
  if (slotLabel) parts.push(`[${slotLabel}]`);
  return parts.join(" · ");
}

/** 将后端 TaggerCandidates 连续分数转为 distill / preflight 可用的 CandidateScoreRow[]。 */
export function buildCandidateScoreRows(
  candidates: TaggerCandidates | null | undefined,
  captions: readonly { readonly asset_id: string; readonly tags: readonly string[] }[],
  format: TagFormat = DEFAULT_TAG_FORMAT,
): CandidateScoreRow[] {
  if (!candidates || !candidates.models.length) return [];
  const captionByAsset = new Map(captions.map((item) => [item.asset_id, item.tags]));
  const preparedModels = candidates.models.map((model) => ({
    key: model.key,
    texts: tagTexts(model, format),
  }));

  const rows: CandidateScoreRow[] = [];
  for (const [assetId, item] of Object.entries(candidates.items)) {
    if (item.status !== "ok") continue;
    const scoreMap: Record<string, number> = {};
    for (const model of preparedModels) {
      const pairs = item.scores[model.key];
      if (!pairs?.length) continue;
      for (const pair of pairs) {
        const idx = pair[0];
        const score = pair[1];
        if (typeof idx !== "number" || typeof score !== "number" || !Number.isFinite(score) || score <= 0) continue;
        const text = model.texts[idx];
        if (!text) continue;
        const prev = scoreMap[text];
        if (prev === undefined || score > prev) scoreMap[text] = score;
      }
    }
    const activeTags = captionByAsset.get(assetId);
    rows.push({
      assetId,
      scores: scoreMap,
      ...(activeTags !== undefined ? { activeTags } : {}),
    });
  }
  return rows;
}

/** 根据打标模型词表与当前阈值覆盖构造按标签查阈值的函数（回退 0.35）。 */
export function effectiveTagThreshold(
  candidates: TaggerCandidates | null | undefined,
  overrides: Readonly<Record<string, Thresholds>> = {},
  fallback = 0.35,
): (tag: string) => number {
  if (!candidates?.models.length) return () => fallback;
  const tagThresholdMap = new Map<string, number>();

  for (const model of candidates.models) {
    const modelOverrides = overrides[model.key];
    for (const [rawTag, category] of model.tags) {
      const key = normalizeTag(rawTag);
      if (!key) continue;
      const threshold = modelOverrides?.[category] ?? model.default_thresholds[category] ?? fallback;
      const prev = tagThresholdMap.get(key);
      if (prev === undefined || threshold < prev) tagThresholdMap.set(key, threshold);
    }
  }

  return (tag: string) => tagThresholdMap.get(normalizeTag(tag)) ?? fallback;
}

/** 从已就绪的 Atlas 响应中提取 asset_id → clusterId 映射（过滤掉孤立点 cluster < 0）。 */
export function atlasClusterMap(atlas: AtlasResponse | null | undefined): ReadonlyMap<string, number> | null {
  if (!atlas || atlas.status !== "ready" || !atlas.items?.length) return null;
  const map = new Map<string, number>();
  for (const item of atlas.items) {
    if (typeof item.cluster === "number" && Number.isFinite(item.cluster) && item.cluster >= 0) {
      map.set(item.asset_id, item.cluster);
    }
  }
  return map.size > 0 ? map : null;
}

/** 从已就绪的 Atlas 响应中提取每个有效簇的当前存活规模，用于计算多样性熵。 */
export function atlasClusterSizes(atlas: AtlasResponse | null | undefined): number[] | null {
  if (!atlas || atlas.status !== "ready" || !atlas.clusters?.length) return null;
  const sizes = atlas.clusters
    .filter((cluster) => cluster.id >= 0)
    .map((cluster) => (cluster.live_size > 0 ? cluster.live_size : cluster.size))
    .filter((size) => Number.isFinite(size) && size > 0);
  return sizes.length > 0 ? sizes : null;
}

/** 从逗号分隔的黑名单文本里移出指定标签（按 normalizeTag 规范化匹配）。 */
export function removeFromTagList(text: string, removals: readonly string[]): string {
  const toRemove = new Set(removals.map((tag) => normalizeTag(tag)).filter(Boolean));
  if (!toRemove.size) return text;
  return parseTagList(text)
    .filter((tag) => !toRemove.has(normalizeTag(tag)))
    .join(", ");
}

export interface DistillPersonalCardOptions {
  readonly datasetId: string;
  readonly datasetName: string;
  readonly datasetKind: DatasetKind;
  readonly triggerWord: string;
  readonly brief?: TrainingBrief | null;
  readonly expectedAbsorbed?: readonly ExpectedAbsorbedTag[];
  readonly captions?: readonly PreflightCaption[] | null;
  readonly knowledge?: KnowledgeLookup | null;
  readonly forms?: CharacterFormMatrix | null;
  readonly artistPrior?: ArtistPriorProfile | null;
}

/**
 * 将当前策展完毕的数据集提炼为 Tier 3 本地可复用实体档案草稿：
 * - looks：优先收集已吸收的 identity_permanent 标签与高共现固有外貌词；
 * - outfit_clusters：收集 Atlas 形态矩阵里的服装簇签名；
 * - style_medium_tags：收集高共现的 style_medium 标签与画师先验介质词。
 */
export function buildDistilledPersonalCard(options: DistillPersonalCardOptions): KnowledgePersonalCard {
  const {
    datasetId,
    datasetName,
    datasetKind,
    triggerWord,
    brief = null,
    expectedAbsorbed = [],
    captions = null,
    knowledge = null,
    forms = null,
    artistPrior = null,
  } = options;

  const cardKind: "character" | "style" | "concept" =
    datasetKind === "style" ? "style" : datasetKind === "concept" ? "concept" : "character";
  const primary = brief
    ? primaryTargetEntity(
        brief,
        cardKind === "style" ? "artist" : cardKind === "concept" ? "concept" : "character",
      )
    : null;

  const looksPool: string[] = cardKind === "concept" ? [...(brief?.conceptCoreTags ?? [])] : [];
  const stylePool: string[] = [...(artistPrior?.styleMediumTags ?? [])];

  for (const absorbed of expectedAbsorbed) {
    if (cardKind === "concept") {
      looksPool.push(absorbed.tag);
    } else if (absorbed.slot === "identity_permanent") {
      looksPool.push(absorbed.tag);
    }
    if (absorbed.slot === "style_medium") stylePool.push(absorbed.tag);
  }

  const totalCaptions = captions?.length ?? 0;
  if (totalCaptions > 0) {
    const counts = new Map<string, { display: string; count: number }>();
    for (const item of captions ?? []) {
      const seen = new Set<string>();
      for (const raw of item.tags) {
        const clean = raw.trim();
        const key = normalizeTag(clean);
        if (!clean || !key || seen.has(key)) continue;
        seen.add(key);
        const cur = counts.get(key);
        if (cur) cur.count += 1;
        else counts.set(key, { display: clean, count: 1 });
      }
    }

    const sorted = [...counts.values()].sort((a, b) => b.count - a.count || a.display.localeCompare(b.display));
    for (const entry of sorted) {
      const ratio = entry.count / totalCaptions;
      const slot = classifyTagSlot(entry.display, undefined, knowledge);
      if (cardKind === "character" && slot === "identity_permanent" && ratio >= 0.4) {
        looksPool.push(entry.display);
      }
      if (slot === "style_medium" && ratio >= 0.25) {
        stylePool.push(entry.display);
      }
    }
  }

  const outfitClusters = (forms?.clusters ?? []).slice(0, 12).map((cluster) => ({
    label: cluster.label,
    count: cluster.count,
    tags: cluster.signatureTags.map((sig) => sig.tag),
    ...(cluster.formTrigger ? { trigger: cluster.formTrigger } : {}),
  }));

  const name = (primary?.displayName || datasetName || triggerWord).trim() || datasetId;
  const canonicalTag = (primary?.canonicalTag || triggerWord || datasetName).trim();

  return {
    kind: cardKind,
    name,
    canonical_tag: canonicalTag,
    is_oc: Boolean(brief?.unlistedOc || !primary),
    looks: dedupe(looksPool).slice(0, 24),
    outfit_clusters: outfitClusters,
    style_medium_tags: dedupe(stylePool).slice(0, 16),
    source_dataset_id: datasetId,
    notes: "",
  };
}
