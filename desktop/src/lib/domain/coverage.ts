// 数据集覆盖矩阵与缺口补采构建器：
// 1. Character Form & Coverage Matrix（按 Atlas 簇计算 identity_mutable 标签的 TF-IDF Lift，标记尾部服装 <6 张与主导服装 >75%）
// 2. 4-Axis Coverage Radar（视角 Viewpoint / 景别 Framing / 背景 Background / 画师多样性 Style-Author）
// 3. Style Subject Diversity & Reverse-CCIP Same-Face 风险汇总
// 4. Gap-to-Collect Query Builder（把缺口转成 Danbooru / Pixiv 补采查询模板）

import type { DatasetKind } from "#lib/api/queries/datasets.ts";

import { normalizeTag, tagCategory, type CategoryLookup } from "./captions.ts";
import { detectCaptionStyle, type CaptionStyle } from "./distill.ts";
import {
  classifyTagSlot,
  resolveTagKnowledge,
  type CharacterPriorProfile,
  type KnowledgeLookup,
  type LoraSlot,
} from "./knowledge-types.ts";
import { DEFAULT_TRAINING_BRIEF, primaryTargetEntity, type TrainingBrief } from "./training-brief.ts";

export const TAIL_OUTFIT_MAX_IMAGES = 6;
export const DOMINANT_OUTFIT_SHARE = 0.75;
export const SINGLE_ARTIST_DOMINANCE_THRESHOLD = 0.65;
export const SAME_FACE_MODERATE_SHARE = 0.2;
export const SAME_FACE_HIGH_SHARE = 0.3;
export const RECURRING_CHARACTER_MODERATE_SHARE = 0.25;
export const RECURRING_CHARACTER_HIGH_SHARE = 0.35;

export interface CoverageAsset {
  readonly assetId: string;
  readonly tags: readonly string[];
  /** 可选原始标注文本，用于更精确检测自然语言模式。 */
  readonly text?: string;
  readonly clusterId?: number | string | null;
  readonly author?: string | null;
  readonly artists?: readonly string[];
  readonly characters?: readonly string[];
}

export type FormClusterStatus = "tail" | "balanced" | "dominant";

export interface FormSignatureTag {
  readonly tag: string;
  readonly count: number;
  readonly tf: number;
  readonly lift: number;
  readonly score: number;
}

export interface CharacterFormCluster {
  readonly clusterId: number | string;
  readonly label: string;
  readonly count: number;
  readonly share: number;
  readonly status: FormClusterStatus;
  readonly signatureTags: readonly FormSignatureTag[];
  readonly assetIds: readonly string[];
  readonly formTrigger: string | null;
}

export interface CharacterFormMatrix {
  readonly totalAssets: number;
  readonly clusteredAssets: number;
  readonly clusters: readonly CharacterFormCluster[];
  readonly tailForms: readonly CharacterFormCluster[];
  readonly dominantForms: readonly CharacterFormCluster[];
  readonly entropy: number;
  readonly effectiveFormCount: number;
}

export interface DistributionBucket<K extends string = string> {
  readonly key: K;
  readonly count: number;
  readonly share: number;
}

export type ViewpointBucketKey = "front" | "profile" | "from_behind" | "from_above_below" | "unspecified";
export type FramingBucketKey = "close_up" | "upper_body" | "cowboy_shot" | "full_body" | "unspecified";
export type BackgroundBucketKey = "simple" | "complex" | "unspecified";

export interface AuthorShare {
  readonly author: string;
  readonly count: number;
  readonly share: number;
}

export interface AuthorDiversityAxis {
  readonly totalAssets: number;
  readonly knownAuthorCount: number;
  readonly knownAuthorShare: number;
  readonly uniqueAuthors: number;
  readonly topAuthors: readonly AuthorShare[];
  readonly dominantAuthor: string | null;
  readonly dominantShare: number;
  readonly singleArtistDominant: boolean;
  readonly entropy: number;
}

export type CoverageGapCode =
  | "low_full_body"
  | "low_close_up"
  | "missing_side_back_views"
  | "missing_dynamic_angles"
  | "simple_background_bias"
  | "single_artist_dominance"
  | "tail_outfit"
  | "dominant_outfit"
  | "subject_monoculture"
  | "missing_scenery"
  | "same_face_contamination";

export interface CoverageRadarReport {
  readonly totalAssets: number;
  readonly viewpoint: readonly DistributionBucket<ViewpointBucketKey>[];
  readonly framing: readonly DistributionBucket<FramingBucketKey>[];
  readonly background: readonly DistributionBucket<BackgroundBucketKey>[];
  readonly authorDiversity: AuthorDiversityAxis;
  readonly gaps: readonly CoverageGapCode[];
}

export type SubjectBucketKey = "solo_female" | "solo_male" | "multi_subject" | "scenery_no_humans" | "other";
export type ConcentrationRisk = "low" | "moderate" | "high";

export interface SameFaceClusterInput {
  readonly cluster_id: number | string;
  readonly asset_ids: readonly string[];
  readonly share: number;
  readonly mean_internal_distance?: number;
  readonly representative_asset_id?: string;
}

export interface SameFaceAuditInput {
  readonly clusters: readonly SameFaceClusterInput[];
  readonly max_cluster_share: number;
  readonly concentration_risk?: ConcentrationRisk;
}

export interface CharacterShare {
  readonly character: string;
  readonly count: number;
  readonly share: number;
}

export interface StyleSubjectDiversityReport {
  readonly totalAssets: number;
  readonly subjects: readonly DistributionBucket<SubjectBucketKey>[];
  readonly topCharacters: readonly CharacterShare[];
  readonly maxCharacterShare: number;
  readonly sameFaceClusters: readonly SameFaceClusterInput[];
  readonly maxSameFaceShare: number;
  readonly concentrationRisk: ConcentrationRisk;
  readonly gaps: readonly CoverageGapCode[];
}

export type BackfillReasonCode = CoverageGapCode | "low_full_body_and_simple_bg";

export interface BackfillReasonParams {
  readonly author?: string;
  readonly label?: string;
  readonly count?: number;
  readonly maxImages?: number;
}

export interface BackfillQuerySuggestion {
  readonly gap: CoverageGapCode;
  readonly severity: "high" | "medium";
  readonly site: "danbooru" | "pixiv";
  readonly query: string;
  readonly excludeTags: readonly string[];
  readonly reason: string;
  readonly reasonCode: BackfillReasonCode;
  readonly reasonParams: BackfillReasonParams;
  readonly targetClusterLabel?: string;
}

export type BackfillSuggestion = BackfillQuerySuggestion;

export interface DatasetCoverageReport {
  readonly kind: DatasetKind;
  readonly captionStyle: CaptionStyle;
  readonly naturalLanguageMode: boolean;
  readonly forms: CharacterFormMatrix;
  readonly radar: CoverageRadarReport;
  readonly styleDiversity: StyleSubjectDiversityReport;
  readonly gaps: readonly CoverageGapCode[];
  readonly backfillQueries: readonly BackfillQuerySuggestion[];
}

export type CoverageReport = DatasetCoverageReport;

const EXCLUDED_FORM_SLOTS: ReadonlySet<LoraSlot> = new Set([
  "identity_permanent",
  "scene_composition",
  "expression_pose",
  "environment_lighting",
  "style_medium",
  "quality_noise_meta",
]);

const FRONT_TAGS = new Set(["looking at viewer", "straight-on", "facing viewer"]);
const PROFILE_TAGS = new Set(["profile", "from side", "looking to the side", "facing side", "looking back"]);
const BEHIND_TAGS = new Set(["from behind", "facing away", "back"]);
const ANGLE_TAGS = new Set(["from above", "from below", "dutch angle", "high angle", "low angle", "foreshortening"]);

const FULL_BODY_TAGS = new Set(["full body", "wide shot", "very wide shot"]);
const COWBOY_TAGS = new Set(["cowboy shot"]);
const UPPER_BODY_TAGS = new Set(["upper body"]);
const CLOSE_UP_TAGS = new Set(["close-up", "portrait", "face", "headshot"]);

const SIMPLE_BG_TAGS = new Set([
  "simple background",
  "white background",
  "transparent background",
  "grey background",
  "gray background",
  "black background",
  "blue background",
  "pink background",
  "yellow background",
  "red background",
  "green background",
  "purple background",
  "orange background",
  "brown background",
  "gradient background",
  "solid color background",
  "colored background",
  "two-tone background",
  "abstract background",
  "pattern background",
]);

const COMPLEX_BG_TAGS = new Set([
  "detailed background",
  "scenery",
  "landscape",
  "outdoors",
  "indoors",
  "sky",
  "blue sky",
  "cloudy sky",
  "clouds",
  "night",
  "night sky",
  "starry sky",
  "sunset",
  "sunrise",
  "city",
  "cityscape",
  "street",
  "building",
  "architecture",
  "forest",
  "trees",
  "nature",
  "flower field",
  "water",
  "ocean",
  "sea",
  "beach",
  "river",
  "lake",
  "mountain",
  "snow",
  "rain",
  "bedroom",
  "classroom",
  "school",
  "library",
  "cafe",
  "kitchen",
  "living room",
  "hallway",
  "window",
  "ruins",
  "castle",
  "shrine",
  "temple",
  "garden",
  "park",
  "bridge",
  "space",
  "underwater",
]);

const MULTI_SUBJECT_TAGS = new Set([
  "2girls",
  "3girls",
  "4girls",
  "5girls",
  "6+girls",
  "multiple girls",
  "2boys",
  "3boys",
  "4boys",
  "multiple boys",
  "multiple others",
  "couple",
  "group",
  "crowd",
]);

function shannonEntropy(counts: readonly number[]): number {
  const total = counts.reduce((sum, n) => sum + Math.max(0, n), 0);
  if (total <= 0) return 0;
  let h = 0;
  for (const n of counts) {
    if (n <= 0) continue;
    const p = n / total;
    h -= p * Math.log(p);
  }
  return h;
}

function buildDistribution<K extends string>(
  order: readonly K[],
  counts: ReadonlyMap<K, number>,
  total: number,
): DistributionBucket<K>[] {
  return order.map((key) => {
    const count = counts.get(key) ?? 0;
    return { key, count, share: total > 0 ? count / total : 0 };
  });
}

function hasAny(tagSet: ReadonlySet<string>, candidates: ReadonlySet<string>): boolean {
  for (const tag of candidates) {
    if (tagSet.has(tag)) return true;
  }
  return false;
}

function normalizedTagsOf(tags: readonly string[]): Set<string> {
  const result = new Set<string>();
  for (const tag of tags) {
    const key = normalizeTag(tag);
    if (key) result.add(key);
  }
  return result;
}

export interface CharacterFormOptions {
  readonly knowledge?: KnowledgeLookup | null;
  readonly categoryOf?: CategoryLookup;
  readonly brief?: TrainingBrief | null;
  readonly characterPrior?: CharacterPriorProfile | null;
  readonly triggerWord?: string;
}

/**
 * Character Form & Coverage Matrix：
 * 按 Atlas 簇统计 identity_mutable 标签的 TF-IDF Lift（过滤掉固有外貌 identity_permanent 与噪声），
 * 自动给每个服装/形态簇命名并标记尾部服装（<6 张）与主导服装（>75%）。
 */
export function analyzeCharacterForms(
  assets: readonly CoverageAsset[],
  options: CharacterFormOptions = {},
): CharacterFormMatrix {
  const { knowledge = null, categoryOf, brief = null, characterPrior = null, triggerWord = "" } = options;
  const normalizedTrigger = triggerWord.trim() ? normalizeTag(triggerWord) : "";
  const priorLooks = new Set((characterPrior?.looks ?? []).map((t) => normalizeTag(t)).filter(Boolean));
  const targetCharKeys = new Set(
    (brief?.targetEntities ?? [])
      .filter((entity) => entity.kind === "character")
      .map((entity) => normalizeTag(entity.canonicalTag))
      .filter(Boolean),
  );

  const clusters = new Map<number | string, CoverageAsset[]>();
  let clusteredAssets = 0;
  for (const asset of assets) {
    if (asset.clusterId === undefined || asset.clusterId === null || asset.clusterId === "") continue;
    clusteredAssets += 1;
    let list = clusters.get(asset.clusterId);
    if (!list) {
      list = [];
      clusters.set(asset.clusterId, list);
    }
    list.push(asset);
  }

  // 收集全库与各簇的候选项（优先 identity_mutable，若某簇无已知服装标签则允许未知 general 标签兜底）
  interface MutableTagMeta {
    readonly key: string;
    readonly display: string;
    readonly isKnownMutable: boolean;
  }

  const assetMutableTags = new Map<string, MutableTagMeta[]>();
  const globalDf = new Map<string, number>();

  for (const asset of assets) {
    const seen = new Set<string>();
    const list: MutableTagMeta[] = [];
    for (const raw of asset.tags) {
      const display = raw.trim();
      const key = normalizeTag(display);
      if (!display || !key || seen.has(key)) continue;
      if (normalizedTrigger && key === normalizedTrigger) continue;
      if (priorLooks.has(key) || targetCharKeys.has(key)) continue;

      const category = categoryOf ? tagCategory(display, categoryOf) : "general";
      if (category === "character" || category === "artist" || category === "copyright" || category === "meta" || category === "rating" || category === "quality") {
        continue;
      }

      const known = resolveTagKnowledge(display, knowledge);
      if (known?.imageActionHint === "exclude_image") continue;
      const slot = classifyTagSlot(display, category, knowledge);
      if (slot && EXCLUDED_FORM_SLOTS.has(slot)) continue;

      seen.add(key);
      const isKnownMutable = slot === "identity_mutable" || slot === "ambiguous_accessory";
      list.push({ key, display, isKnownMutable });
      globalDf.set(key, (globalDf.get(key) ?? 0) + 1);
    }
    assetMutableTags.set(asset.assetId, list);
  }

  const denominator = Math.max(1, clusteredAssets);
  const formClusters: CharacterFormCluster[] = [];

  for (const [clusterId, members] of clusters) {
    const clusterCount = members.length;
    const share = clusterCount / denominator;

    const knownCounts = new Map<string, { display: string; count: number }>();
    const fallbackCounts = new Map<string, { display: string; count: number }>();

    for (const member of members) {
      for (const meta of assetMutableTags.get(member.assetId) ?? []) {
        const target = meta.isKnownMutable ? knownCounts : fallbackCounts;
        const cur = target.get(meta.key);
        if (cur) cur.count += 1;
        else target.set(meta.key, { display: meta.display, count: 1 });
      }
    }

    const activePool = knownCounts.size > 0 ? knownCounts : fallbackCounts;
    const scored: FormSignatureTag[] = [];
    for (const [key, { display, count }] of activePool) {
      const tf = count / clusterCount;
      if (clusterCount >= 3 && tf < 0.25) continue;
      const df = (globalDf.get(key) ?? count) / Math.max(1, assets.length);
      const idf = Math.log((assets.length + 1) / ((globalDf.get(key) ?? count) + 1)) + 1;
      const lift = tf / Math.max(df, 1 / Math.max(1, assets.length));
      const score = tf * idf * lift;
      scored.push({ tag: display, count, tf, lift, score });
    }

    scored.sort((a, b) => b.score - a.score || b.count - a.count || a.tag.localeCompare(b.tag));
    const signatureTags = scored.slice(0, 3);
    const label = signatureTags.length ? signatureTags.map((t) => t.tag).join(" + ") : `cluster_${clusterId}`;
    const status: FormClusterStatus =
      share > DOMINANT_OUTFIT_SHARE
        ? "dominant"
        : clusterCount < TAIL_OUTFIT_MAX_IMAGES
          ? "tail"
          : "balanced";

    const formTrigger =
      brief?.formTriggers?.[String(clusterId)] ??
      brief?.formTriggers?.[label] ??
      (signatureTags[0] ? brief?.formTriggers?.[signatureTags[0].tag] : undefined) ??
      null;

    formClusters.push({
      clusterId,
      label,
      count: clusterCount,
      share,
      status,
      signatureTags,
      assetIds: members.map((m) => m.assetId),
      formTrigger,
    });
  }

  formClusters.sort((a, b) => b.count - a.count || String(a.clusterId).localeCompare(String(b.clusterId)));
  const entropy = shannonEntropy(formClusters.map((c) => c.count));
  const effectiveFormCount = formClusters.length > 0 ? Math.exp(entropy) : 0;

  return {
    totalAssets: assets.length,
    clusteredAssets,
    clusters: formClusters,
    tailForms: formClusters.filter((c) => c.status === "tail"),
    dominantForms: formClusters.filter((c) => c.status === "dominant"),
    entropy,
    effectiveFormCount,
  };
}

export interface CoverageRadarOptions {
  readonly kind?: DatasetKind;
  readonly brief?: TrainingBrief | null;
  readonly knowledge?: KnowledgeLookup | null;
  readonly categoryOf?: CategoryLookup;
  readonly naturalLanguageMode?: boolean;
}

function extractAuthors(asset: CoverageAsset, categoryOf?: CategoryLookup): string[] {
  const found = new Map<string, string>();
  const add = (raw: string | null | undefined) => {
    const clean = raw?.trim();
    const key = clean ? normalizeTag(clean) : "";
    if (clean && key && !found.has(key)) found.set(key, clean);
  };

  if (asset.artists?.length) {
    for (const artist of asset.artists) add(artist);
  }
  add(asset.author);

  if (!found.size && categoryOf) {
    for (const tag of asset.tags) {
      if (tagCategory(tag, categoryOf) === "artist") add(tag);
    }
  }
  return [...found.values()];
}

/**
 * 4-Axis Coverage Radar：
 * 评估 Viewpoint（视角）、Framing（景别）、Background（背景复杂度）与 Style/Author（画师集中度）四轴分布与缺口。
 */
export function analyzeCoverageRadar(
  assets: readonly CoverageAsset[],
  options: CoverageRadarOptions = {},
): CoverageRadarReport {
  const { kind = "character", brief = null, knowledge = null, categoryOf } = options;
  const naturalLanguageMode =
    options.naturalLanguageMode ??
    detectCaptionStyle(assets.map((asset) => asset.text ?? asset.tags.join(", "))) === "natural_language";
  const total = assets.length;

  const viewCounts = new Map<ViewpointBucketKey, number>();
  const frameCounts = new Map<FramingBucketKey, number>();
  const bgCounts = new Map<BackgroundBucketKey, number>();
  const authorCounts = new Map<string, { display: string; count: number }>();
  let knownAuthorCount = 0;

  const bump = <K extends string>(map: Map<K, number>, key: K) => {
    map.set(key, (map.get(key) ?? 0) + 1);
  };

  for (const asset of assets) {
    const tagSet = normalizedTagsOf(asset.tags);

    // 1. Viewpoint（优先标记稀缺非正面视角，避免 looking_back + looking_at_viewer 误计为正面）
    if (hasAny(tagSet, BEHIND_TAGS)) bump(viewCounts, "from_behind");
    else if (hasAny(tagSet, ANGLE_TAGS)) bump(viewCounts, "from_above_below");
    else if (hasAny(tagSet, PROFILE_TAGS)) bump(viewCounts, "profile");
    else if (hasAny(tagSet, FRONT_TAGS)) bump(viewCounts, "front");
    else bump(viewCounts, "unspecified");

    // 2. Framing
    if (hasAny(tagSet, FULL_BODY_TAGS)) bump(frameCounts, "full_body");
    else if (hasAny(tagSet, COWBOY_TAGS)) bump(frameCounts, "cowboy_shot");
    else if (hasAny(tagSet, UPPER_BODY_TAGS)) bump(frameCounts, "upper_body");
    else if (hasAny(tagSet, CLOSE_UP_TAGS)) bump(frameCounts, "close_up");
    else bump(frameCounts, "unspecified");

    // 3. Background（若同时出现复杂场景词与简底词，优先看具体场景词，否则判 simple）
    let hasComplexBg = hasAny(tagSet, COMPLEX_BG_TAGS);
    if (!hasComplexBg && knowledge) {
      for (const raw of asset.tags) {
        const key = normalizeTag(raw);
        if (SIMPLE_BG_TAGS.has(key)) continue;
        if (resolveTagKnowledge(raw, knowledge)?.loraSlot === "environment_lighting") {
          hasComplexBg = true;
          break;
        }
      }
    }
    if (hasComplexBg) bump(bgCounts, "complex");
    else if (hasAny(tagSet, SIMPLE_BG_TAGS)) bump(bgCounts, "simple");
    else bump(bgCounts, "unspecified");

    // 4. Author / Style diversity
    const authors = extractAuthors(asset, categoryOf);
    if (authors.length > 0) {
      knownAuthorCount += 1;
      for (const author of authors) {
        const key = normalizeTag(author);
        const cur = authorCounts.get(key);
        if (cur) cur.count += 1;
        else authorCounts.set(key, { display: author, count: 1 });
      }
    }
  }

  const viewpoint = buildDistribution<ViewpointBucketKey>(
    ["front", "profile", "from_behind", "from_above_below", "unspecified"],
    viewCounts,
    total,
  );
  const framing = buildDistribution<FramingBucketKey>(
    ["close_up", "upper_body", "cowboy_shot", "full_body", "unspecified"],
    frameCounts,
    total,
  );
  const background = buildDistribution<BackgroundBucketKey>(["simple", "complex", "unspecified"], bgCounts, total);

  const topAuthors: AuthorShare[] = [...authorCounts.values()]
    .map(({ display, count }) => ({
      author: display,
      count,
      share: knownAuthorCount > 0 ? count / knownAuthorCount : 0,
    }))
    .sort((a, b) => b.count - a.count || a.author.localeCompare(b.author));

  const dominantAuthor = topAuthors[0]?.author ?? null;
  const dominantShare = topAuthors[0]?.share ?? 0;
  const singleArtistDominant = knownAuthorCount >= 3 && dominantShare > SINGLE_ARTIST_DOMINANCE_THRESHOLD;

  const authorDiversity: AuthorDiversityAxis = {
    totalAssets: total,
    knownAuthorCount,
    knownAuthorShare: total > 0 ? knownAuthorCount / total : 0,
    uniqueAuthors: topAuthors.length,
    topAuthors,
    dominantAuthor,
    dominantShare,
    singleArtistDominant,
    entropy: shannonEntropy(topAuthors.map((a) => a.count)),
  };

  // 检测四轴缺口（自然语言模式下跳过基于 Booru 标签的视角/景别/背景缺口，仅保留画师集中度诊断）
  const gaps: CoverageGapCode[] = [];
  if (total >= 3) {
    if (!naturalLanguageMode) {
      const shareOf = <K extends string>(list: readonly DistributionBucket<K>[], key: K) =>
        list.find((b) => b.key === key)?.share ?? 0;

      const conceptCoreSet =
        kind === "concept"
          ? new Set((brief?.conceptCoreTags ?? []).map((t) => normalizeTag(t)).filter(Boolean))
          : null;
      const conceptLocksCloseFraming =
        kind === "concept" &&
        (brief?.conceptMode === "composition" ||
          (conceptCoreSet !== null &&
            (hasAny(conceptCoreSet, CLOSE_UP_TAGS) || hasAny(conceptCoreSet, UPPER_BODY_TAGS))));
      const conceptLocksSimpleBg =
        kind === "concept" && conceptCoreSet !== null && hasAny(conceptCoreSet, SIMPLE_BG_TAGS);
      const conceptLocksAngle =
        kind === "concept" &&
        (brief?.conceptMode === "composition" ||
          (conceptCoreSet !== null &&
            (hasAny(conceptCoreSet, FRONT_TAGS) ||
              hasAny(conceptCoreSet, PROFILE_TAGS) ||
              hasAny(conceptCoreSet, BEHIND_TAGS) ||
              hasAny(conceptCoreSet, ANGLE_TAGS))));

      if (!conceptLocksCloseFraming && shareOf(framing, "full_body") < 0.15) gaps.push("low_full_body");
      if (kind === "character" && shareOf(framing, "close_up") < 0.1) gaps.push("low_close_up");

      const sideBackShare = shareOf(viewpoint, "profile") + shareOf(viewpoint, "from_behind");
      if (!conceptLocksAngle && sideBackShare < 0.1) gaps.push("missing_side_back_views");
      if (!conceptLocksAngle && shareOf(viewpoint, "from_above_below") === 0 && total >= 8) {
        gaps.push("missing_dynamic_angles");
      }

      if (
        !conceptLocksSimpleBg &&
        (shareOf(background, "simple") >= 0.65 ||
          (shareOf(background, "simple") >= 0.5 && shareOf(background, "complex") < 0.2))
      ) {
        gaps.push("simple_background_bias");
      }
    }
    if (kind === "character" && singleArtistDominant) {
      gaps.push("single_artist_dominance");
    }
  }

  return {
    totalAssets: total,
    viewpoint,
    framing,
    background,
    authorDiversity,
    gaps,
  };
}

export interface StyleDiversityOptions {
  readonly categoryOf?: CategoryLookup;
  readonly sameFaceAudit?: SameFaceAuditInput | null;
  readonly naturalLanguageMode?: boolean;
}

const RISK_RANK: Readonly<Record<ConcentrationRisk, number>> = {
  low: 0,
  moderate: 1,
  high: 2,
};

function maxRisk(a: ConcentrationRisk, b: ConcentrationRisk): ConcentrationRisk {
  return RISK_RANK[a] >= RISK_RANK[b] ? a : b;
}

/**
 * Style LoRA 主体多样性与 Reverse-CCIP 同脸污染汇总：
 * 统计单女/单男/多人/纯风景分布，并融合 Reverse-CCIP 同脸聚类与高频角色标签风险。
 */
export function analyzeStyleSubjectDiversity(
  assets: readonly CoverageAsset[],
  options: StyleDiversityOptions = {},
): StyleSubjectDiversityReport {
  const { categoryOf, sameFaceAudit = null } = options;
  const naturalLanguageMode =
    options.naturalLanguageMode ??
    detectCaptionStyle(assets.map((asset) => asset.text ?? asset.tags.join(", "))) === "natural_language";
  const total = assets.length;
  const subjectCounts = new Map<SubjectBucketKey, number>();
  const charCounts = new Map<string, { display: string; count: number }>();

  const bumpSubject = (key: SubjectBucketKey) => subjectCounts.set(key, (subjectCounts.get(key) ?? 0) + 1);

  for (const asset of assets) {
    const tagSet = normalizedTagsOf(asset.tags);
    const has1Girl = tagSet.has("1girl");
    const has1Boy = tagSet.has("1boy");
    const hasMulti = hasAny(tagSet, MULTI_SUBJECT_TAGS) || (has1Girl && has1Boy);
    const hasNoHumans = tagSet.has("no humans") || (tagSet.has("scenery") && !has1Girl && !has1Boy && !tagSet.has("solo"));

    if (hasNoHumans) bumpSubject("scenery_no_humans");
    else if (hasMulti) bumpSubject("multi_subject");
    else if (has1Girl) bumpSubject("solo_female");
    else if (has1Boy) bumpSubject("solo_male");
    else bumpSubject("other");

    const charsInAsset = new Set<string>();
    const addChar = (raw: string) => {
      const clean = raw.trim();
      const key = normalizeTag(clean);
      if (!clean || !key || charsInAsset.has(key)) return;
      charsInAsset.add(key);
      const cur = charCounts.get(key);
      if (cur) cur.count += 1;
      else charCounts.set(key, { display: clean, count: 1 });
    };

    if (asset.characters?.length) {
      for (const ch of asset.characters) addChar(ch);
    } else if (categoryOf) {
      for (const tag of asset.tags) {
        if (tagCategory(tag, categoryOf) === "character") addChar(tag);
      }
    }
  }

  const subjects = buildDistribution<SubjectBucketKey>(
    ["solo_female", "solo_male", "multi_subject", "scenery_no_humans", "other"],
    subjectCounts,
    total,
  );
  const topCharacters: CharacterShare[] = [...charCounts.values()]
    .map(({ display, count }) => ({ character: display, count, share: total > 0 ? count / total : 0 }))
    .sort((a, b) => b.count - a.count || a.character.localeCompare(b.character));
  const maxCharacterShare = topCharacters[0]?.share ?? 0;

  const sameFaceClusters = sameFaceAudit?.clusters ? [...sameFaceAudit.clusters] : [];
  const maxSameFaceShare = sameFaceAudit?.max_cluster_share ?? 0;

  let risk: ConcentrationRisk = sameFaceAudit?.concentration_risk ?? "low";
  if (maxSameFaceShare > SAME_FACE_HIGH_SHARE) risk = maxRisk(risk, "high");
  else if (maxSameFaceShare > SAME_FACE_MODERATE_SHARE) risk = maxRisk(risk, "moderate");

  if (total >= 4) {
    if (maxCharacterShare > RECURRING_CHARACTER_HIGH_SHARE) risk = maxRisk(risk, "high");
    else if (maxCharacterShare > RECURRING_CHARACTER_MODERATE_SHARE) risk = maxRisk(risk, "moderate");
  }

  const gaps: CoverageGapCode[] = [];
  if (total >= 5 && !naturalLanguageMode) {
    const soloFemaleShare = subjects.find((s) => s.key === "solo_female")?.share ?? 0;
    const sceneryShare = subjects.find((s) => s.key === "scenery_no_humans")?.share ?? 0;
    if (soloFemaleShare > 0.85) gaps.push("subject_monoculture");
    if (sceneryShare < 0.05) gaps.push("missing_scenery");
  }
  if (risk !== "low") gaps.push("same_face_contamination");

  return {
    totalAssets: total,
    subjects,
    topCharacters,
    maxCharacterShare,
    sameFaceClusters,
    maxSameFaceShare,
    concentrationRisk: risk,
    gaps,
  };
}

export interface BackfillQueryOptions {
  readonly kind: DatasetKind;
  readonly brief?: TrainingBrief | null;
  readonly targetTag?: string;
  readonly site?: "danbooru" | "pixiv";
  readonly radar?: CoverageRadarReport | null;
  readonly forms?: CharacterFormMatrix | null;
  readonly styleDiversity?: StyleSubjectDiversityReport | null;
  readonly naturalLanguageMode?: boolean;
}

const ANTI_PATTERN_EXCLUDES: readonly string[] = ["-chibi", "-comic"];

function formatDanbooruTag(tag: string): string {
  return tag.trim().replace(/\s+/g, "_");
}

/**
 * Gap-to-Collect Query Builder：
 * 将覆盖矩阵、四轴雷达与同脸检测出的缺口转换为可直接提交的 Danbooru / Pixiv 补采查询模板。
 * 对 unlisted OC 绝不伪造 Danbooru 官方标签；自然语言模式下抑制基于 Booru 标签的补采建议。
 */
export function buildBackfillQueries({
  kind,
  brief = null,
  targetTag,
  site,
  radar = null,
  forms = null,
  styleDiversity = null,
  naturalLanguageMode = false,
}: BackfillQueryOptions): BackfillQuerySuggestion[] {
  if (naturalLanguageMode) return [];

  const resolvedBrief = brief ?? DEFAULT_TRAINING_BRIEF;
  const primary =
    kind === "style"
      ? primaryTargetEntity(resolvedBrief, "artist")
      : kind === "character"
        ? primaryTargetEntity(resolvedBrief, "character")
        : (primaryTargetEntity(resolvedBrief, "concept") ?? primaryTargetEntity(resolvedBrief));

  const isOc = Boolean(brief?.unlistedOc);
  const resolvedSite: "danbooru" | "pixiv" = site ?? (isOc ? "pixiv" : "danbooru");
  const conceptFallback = kind === "concept" ? (brief?.conceptCoreTags[0] ?? "") : "";
  const rawAnchor = (targetTag ?? (!isOc ? (primary?.canonicalTag ?? conceptFallback) : (primary?.displayName ?? conceptFallback)) ?? "").trim();
  const anchor = resolvedSite === "danbooru" ? formatDanbooruTag(rawAnchor) : rawAnchor;

  const suggestions: BackfillQuerySuggestion[] = [];
  const gapSet = new Set<CoverageGapCode>([
    ...(radar?.gaps ?? []),
    ...(styleDiversity?.gaps ?? []),
  ]);

  const joinParts = (parts: readonly string[]) => parts.filter(Boolean).join(" ");

  if (kind === "character") {
    const basePrefix = resolvedSite === "danbooru" ? [anchor, "solo"].filter(Boolean) : [anchor].filter(Boolean);
    const hasLowFullBody = gapSet.has("low_full_body");
    const hasSimpleBg = gapSet.has("simple_background_bias");

    if (hasLowFullBody && hasSimpleBg) {
      const excludes = resolvedSite === "danbooru"
        ? ["-simple_background", "-white_background", ...ANTI_PATTERN_EXCLUDES]
        : [];
      suggestions.push({
        gap: "low_full_body",
        severity: "high",
        site: resolvedSite,
        query: resolvedSite === "danbooru"
          ? joinParts([...basePrefix, "full_body", ...excludes])
          : joinParts([...basePrefix, "全身 背景"]),
        excludeTags: excludes,
        reason: "Full-body framing and complex backgrounds are both underrepresented.",
        reasonCode: "low_full_body_and_simple_bg",
        reasonParams: {},
      });
    } else {
      if (hasLowFullBody) {
        const excludes = resolvedSite === "danbooru" ? [...ANTI_PATTERN_EXCLUDES] : [];
        suggestions.push({
          gap: "low_full_body",
          severity: "high",
          site: resolvedSite,
          query: resolvedSite === "danbooru"
            ? joinParts([...basePrefix, "full_body", ...excludes])
            : joinParts([...basePrefix, "全身"]),
          excludeTags: excludes,
          reason: "Full-body framing share is below 15%.",
          reasonCode: "low_full_body",
          reasonParams: {},
        });
      }
      if (hasSimpleBg) {
        const excludes = resolvedSite === "danbooru"
          ? ["-simple_background", "-white_background", ...ANTI_PATTERN_EXCLUDES]
          : [];
        suggestions.push({
          gap: "simple_background_bias",
          severity: "high",
          site: resolvedSite,
          query: resolvedSite === "danbooru"
            ? joinParts([...basePrefix, "detailed_background", ...excludes])
            : joinParts([...basePrefix, "背景"]),
          excludeTags: excludes,
          reason: "Simple/white backgrounds dominate the dataset and risk background leakage.",
          reasonCode: "simple_background_bias",
          reasonParams: {},
        });
      }
    }

    if (gapSet.has("low_close_up")) {
      const excludes = resolvedSite === "danbooru" ? [...ANTI_PATTERN_EXCLUDES] : [];
      suggestions.push({
        gap: "low_close_up",
        severity: "medium",
        site: resolvedSite,
        query: resolvedSite === "danbooru"
          ? joinParts([...basePrefix, "(portrait OR close-up)", ...excludes])
          : joinParts([...basePrefix, "顔アップ"]),
        excludeTags: excludes,
        reason: "Close-up / portrait framing share is below 10%.",
        reasonCode: "low_close_up",
        reasonParams: {},
      });
    }

    if (gapSet.has("missing_side_back_views")) {
      const excludes = resolvedSite === "danbooru" ? [...ANTI_PATTERN_EXCLUDES] : [];
      suggestions.push({
        gap: "missing_side_back_views",
        severity: "high",
        site: resolvedSite,
        query: resolvedSite === "danbooru"
          ? joinParts([...basePrefix, "(profile OR from_behind OR from_side)", ...excludes])
          : joinParts([...basePrefix, "横顔 OR 後ろ姿"]),
        excludeTags: excludes,
        reason: "Side and back viewpoints are under 10%, risking front-facing lock-in.",
        reasonCode: "missing_side_back_views",
        reasonParams: {},
      });
    }

    if (gapSet.has("missing_dynamic_angles")) {
      const excludes = resolvedSite === "danbooru" ? [...ANTI_PATTERN_EXCLUDES] : [];
      suggestions.push({
        gap: "missing_dynamic_angles",
        severity: "medium",
        site: resolvedSite,
        query: resolvedSite === "danbooru"
          ? joinParts([...basePrefix, "(from_above OR from_below)", ...excludes])
          : joinParts([...basePrefix, "俯瞰 OR 煽り"]),
        excludeTags: excludes,
        reason: "No high-angle or low-angle shots detected.",
        reasonCode: "missing_dynamic_angles",
        reasonParams: {},
      });
    }

    if (gapSet.has("single_artist_dominance") && radar?.authorDiversity.dominantAuthor) {
      const dominantTag = formatDanbooruTag(radar.authorDiversity.dominantAuthor);
      const excludes = resolvedSite === "danbooru" ? [`-${dominantTag}`, ...ANTI_PATTERN_EXCLUDES] : [];
      suggestions.push({
        gap: "single_artist_dominance",
        severity: "high",
        site: resolvedSite,
        query: resolvedSite === "danbooru"
          ? joinParts([...basePrefix, ...excludes])
          : joinParts([...basePrefix, `-${radar.authorDiversity.dominantAuthor}`]),
        excludeTags: excludes,
        reason: `Single artist (${radar.authorDiversity.dominantAuthor}) exceeds 65% of known-author images.`,
        reasonCode: "single_artist_dominance",
        reasonParams: { author: radar.authorDiversity.dominantAuthor },
      });
    }

    for (const tail of forms?.tailForms ?? []) {
      const sig = tail.signatureTags[0]?.tag;
      if (!sig) continue;
      const sigToken = resolvedSite === "danbooru" ? formatDanbooruTag(sig) : sig;
      const excludes = resolvedSite === "danbooru" ? [...ANTI_PATTERN_EXCLUDES] : [];
      suggestions.push({
        gap: "tail_outfit",
        severity: "medium",
        site: resolvedSite,
        query: joinParts([...basePrefix, sigToken, ...excludes]),
        excludeTags: excludes,
        reason: `Outfit form "${tail.label}" has only ${tail.count} images (< ${TAIL_OUTFIT_MAX_IMAGES}).`,
        reasonCode: "tail_outfit",
        reasonParams: { label: tail.label, count: tail.count, maxImages: TAIL_OUTFIT_MAX_IMAGES },
        targetClusterLabel: tail.label,
      });
    }

    for (const dom of forms?.dominantForms ?? []) {
      const sig = dom.signatureTags[0]?.tag;
      if (!sig) continue;
      const excludeSig = `-${resolvedSite === "danbooru" ? formatDanbooruTag(sig) : sig}`;
      const excludes = resolvedSite === "danbooru" ? [excludeSig, ...ANTI_PATTERN_EXCLUDES] : [excludeSig];
      suggestions.push({
        gap: "dominant_outfit",
        severity: "medium",
        site: resolvedSite,
        query: joinParts([...basePrefix, ...excludes]),
        excludeTags: excludes,
        reason: `Outfit form "${dom.label}" accounts for over 75% of clustered images.`,
        reasonCode: "dominant_outfit",
        reasonParams: { label: dom.label },
        targetClusterLabel: dom.label,
      });
    }
  } else if (kind === "style") {
    const basePrefix = anchor ? [anchor] : [];
    const topChar = styleDiversity?.topCharacters[0];
    const excludeChar =
      topChar && topChar.share > RECURRING_CHARACTER_MODERATE_SHARE
        ? `-${formatDanbooruTag(topChar.character)}`
        : "";

    if (gapSet.has("subject_monoculture") || gapSet.has("same_face_contamination")) {
      const excludes = resolvedSite === "danbooru"
        ? [...(excludeChar ? [excludeChar] : []), ...ANTI_PATTERN_EXCLUDES]
        : [];
      const gap: CoverageGapCode = gapSet.has("same_face_contamination")
        ? "same_face_contamination"
        : "subject_monoculture";
      suggestions.push({
        gap,
        severity: "high",
        site: resolvedSite,
        query: resolvedSite === "danbooru"
          ? joinParts([...basePrefix, "(scenery OR 1boy OR multiple_others)", ...excludes])
          : joinParts([...basePrefix, "風景 OR 男子 OR 複数人"]),
        excludeTags: excludes,
        reason:
          gap === "same_face_contamination"
            ? "Recurring face/character concentration risks leaking a specific character into the style LoRA."
            : "Subject distribution is overly concentrated in solo female portraits.",
        reasonCode: gap,
        reasonParams: {},
      });
    }

    if (gapSet.has("missing_scenery")) {
      const excludes = resolvedSite === "danbooru" ? ["-comic", "-4koma"] : [];
      suggestions.push({
        gap: "missing_scenery",
        severity: "medium",
        site: resolvedSite,
        query: resolvedSite === "danbooru"
          ? joinParts([...basePrefix, "no_humans", "scenery", ...excludes])
          : joinParts([...basePrefix, "背景 風景"]),
        excludeTags: excludes,
        reason: "Scenery / non-character illustrations are below 5%.",
        reasonCode: "missing_scenery",
        reasonParams: {},
      });
    }

    if (gapSet.has("simple_background_bias")) {
      const excludes = resolvedSite === "danbooru"
        ? ["-simple_background", "-white_background", ...ANTI_PATTERN_EXCLUDES]
        : [];
      suggestions.push({
        gap: "simple_background_bias",
        severity: "high",
        site: resolvedSite,
        query: resolvedSite === "danbooru"
          ? joinParts([...basePrefix, "detailed_background", ...excludes])
          : joinParts([...basePrefix, "背景あり"]),
        excludeTags: excludes,
        reason: "Simple/white backgrounds dominate the style dataset.",
        reasonCode: "simple_background_bias",
        reasonParams: {},
      });
    }
  } else {
    // concept 模式：优先锚定概念主实体或 conceptCoreTags[0]，结合 conceptMode 生成补采建议
    const basePrefix = anchor ? [anchor] : [];
    const conceptMode = brief?.conceptMode ?? "pose_action";
    if (gapSet.has("simple_background_bias")) {
      const excludes = resolvedSite === "danbooru"
        ? ["-simple_background", "-white_background", ...ANTI_PATTERN_EXCLUDES]
        : [];
      suggestions.push({
        gap: "simple_background_bias",
        severity: "medium",
        site: resolvedSite,
        query: resolvedSite === "danbooru"
          ? joinParts([...basePrefix, "detailed_background", ...excludes])
          : joinParts([...basePrefix, "背景"]),
        excludeTags: excludes,
        reason: "Simple/white backgrounds dominate the concept dataset.",
        reasonCode: "simple_background_bias",
        reasonParams: {},
      });
    }
    if (gapSet.has("low_full_body")) {
      const excludes = resolvedSite === "danbooru" ? [...ANTI_PATTERN_EXCLUDES] : [];
      suggestions.push({
        gap: "low_full_body",
        severity: "medium",
        site: resolvedSite,
        query: resolvedSite === "danbooru"
          ? joinParts([...basePrefix, "full_body", ...excludes])
          : joinParts([...basePrefix, "全身"]),
        excludeTags: excludes,
        reason: "Full-body / wide framing share is below 15%.",
        reasonCode: "low_full_body",
        reasonParams: {},
      });
    }
    if (
      gapSet.has("missing_side_back_views") &&
      (conceptMode === "pose_action" || conceptMode === "outfit_item")
    ) {
      const excludes = resolvedSite === "danbooru" ? [...ANTI_PATTERN_EXCLUDES] : [];
      suggestions.push({
        gap: "missing_side_back_views",
        severity: "medium",
        site: resolvedSite,
        query: resolvedSite === "danbooru"
          ? joinParts([...basePrefix, "(profile OR from_behind OR from_side)", ...excludes])
          : joinParts([...basePrefix, "横顔 OR 後ろ姿"]),
        excludeTags: excludes,
        reason: "Side and back viewpoints are under 10%, risking front-facing lock-in.",
        reasonCode: "missing_side_back_views",
        reasonParams: {},
      });
    }
  }

  return suggestions;
}

export interface AnalyzeDatasetCoverageOptions {
  readonly kind: DatasetKind;
  readonly assets: readonly CoverageAsset[];
  readonly brief?: TrainingBrief | null;
  readonly knowledge?: KnowledgeLookup | null;
  readonly characterPrior?: CharacterPriorProfile | null;
  readonly categoryOf?: CategoryLookup;
  readonly triggerWord?: string;
  readonly sameFaceAudit?: SameFaceAuditInput | null;
  readonly site?: "danbooru" | "pixiv";
}

/** 一站式计算覆盖矩阵、四轴雷达、画风主体多样性与补采查询模板。 */
export function analyzeDatasetCoverage(options: AnalyzeDatasetCoverageOptions): DatasetCoverageReport {
  const captionStyle = detectCaptionStyle(
    options.assets.map((asset) => asset.text ?? asset.tags.join(", ")),
  );
  const naturalLanguageMode = captionStyle === "natural_language";

  const forms = analyzeCharacterForms(options.assets, {
    knowledge: options.knowledge,
    categoryOf: options.categoryOf,
    brief: options.brief,
    characterPrior: options.characterPrior,
    triggerWord: options.triggerWord,
  });
  const radar = analyzeCoverageRadar(options.assets, {
    kind: options.kind,
    brief: options.brief,
    knowledge: options.knowledge,
    categoryOf: options.categoryOf,
    naturalLanguageMode,
  });
  const styleDiversity = analyzeStyleSubjectDiversity(options.assets, {
    categoryOf: options.categoryOf,
    sameFaceAudit: options.sameFaceAudit,
    naturalLanguageMode,
  });

  const gaps = new Set<CoverageGapCode>(radar.gaps);
  if (options.kind === "character") {
    if (forms.tailForms.length > 0) gaps.add("tail_outfit");
    if (forms.dominantForms.length > 0) gaps.add("dominant_outfit");
  }
  if (options.kind === "style") {
    for (const gap of styleDiversity.gaps) gaps.add(gap);
  }

  const backfillQueries = buildBackfillQueries({
    kind: options.kind,
    brief: options.brief,
    site: options.site,
    radar,
    forms,
    styleDiversity,
    naturalLanguageMode,
  });

  return {
    kind: options.kind,
    captionStyle,
    naturalLanguageMode,
    forms,
    radar,
    styleDiversity,
    gaps: [...gaps],
    backfillQueries,
  };
}
