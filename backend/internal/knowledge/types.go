// Package knowledge implements LDOS's Three-Tier Domain Knowledge Foundation
// for strong-Booru ecosystems (NoobAI-XL / Illustrious-XL / Animagine-XL):
//   - Tier 1: On-demand offline SQLite + FTS5 Knowledge Pack with hot-reload.
//   - Tier 2: Runtime Danbooru live enrichment cache with TTL and 8-slot slicing.
//   - Tier 3: Persistent personal tag slot overrides and local OC/style cards.
package knowledge

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"
)

const (
	PackSchemaVersion = 1
	PackFileName      = "knowledge.sqlite3"
	CacheFileName     = "knowledge_cache.sqlite3"
	PersonalFileName  = "personal_knowledge.sqlite3"

	ActionExcludeImage = "exclude_image"

	SlotIdentityPermanent   = "identity_permanent"
	SlotIdentityMutable     = "identity_mutable"
	SlotAmbiguousAccessory  = "ambiguous_accessory"
	SlotSceneComposition    = "scene_composition"
	SlotExpressionPose      = "expression_pose"
	SlotEnvironmentLighting = "environment_lighting"
	SlotStyleMedium         = "style_medium"
	SlotQualityNoiseMeta    = "quality_noise_meta"

	TierUnlisted = "unlisted"
	TierSparse   = "sparse"
	TierModerate = "moderate"
	TierStrong   = "strong"

	DefaultDanbooruBaseURL = "https://danbooru.donmai.us"
	MaxBatchResolveTags    = 2000
	MaxCentroidB64Bytes    = 256 * 1024
)

var AllLoraSlots = []string{
	SlotIdentityPermanent,
	SlotIdentityMutable,
	SlotAmbiguousAccessory,
	SlotSceneComposition,
	SlotExpressionPose,
	SlotEnvironmentLighting,
	SlotStyleMedium,
	SlotQualityNoiseMeta,
}

var validLoraSlots = map[string]bool{
	SlotIdentityPermanent:   true,
	SlotIdentityMutable:     true,
	SlotAmbiguousAccessory:  true,
	SlotSceneComposition:    true,
	SlotExpressionPose:      true,
	SlotEnvironmentLighting: true,
	SlotStyleMedium:         true,
	SlotQualityNoiseMeta:    true,
}

func ValidLoraSlot(slot string) bool { return validLoraSlots[slot] }

func ValidImageActionHint(hint string) bool { return hint == "" || hint == ActionExcludeImage }

func ValidEntityKind(kind string) bool { return kind == "character" || kind == "artist" }

func NormalizeCardKind(raw string) string {
	kind := strings.ToLower(strings.TrimSpace(raw))
	if kind == "artist" {
		return "style"
	}
	return kind
}

func ValidCardKind(kind string) bool {
	return kind == "character" || kind == "style" || kind == "concept"
}

// ComputeBasePriorTier estimates base model familiarity for strong-Booru models
// (NoobAI-XL / Illustrious-XL / Animagine-XL) from Danbooru + e621 post counts.
func ComputeBasePriorTier(kind string, danbooruCount, e621Count int) string {
	if kind == "artist" {
		total := max(0, danbooruCount) + max(0, e621Count)
		switch {
		case total <= 0:
			return TierUnlisted
		case total < 40:
			return TierSparse
		case total < 300:
			return TierModerate
		default:
			return TierStrong
		}
	}
	count := max(0, danbooruCount)
	switch {
	case count <= 0:
		return TierUnlisted
	case count < 50:
		return TierSparse
	case count < 500:
		return TierModerate
	default:
		return TierStrong
	}
}

// Error is the structured HTTP-mappable error matching LDOS's API envelope.
type Error struct {
	Status  int
	Code    string
	Message string
	Details any
}

func (e *Error) Error() string { return e.Message }

func failure(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

func validationError(message string) *Error {
	if message == "" {
		message = "请求参数校验失败"
	}
	return &Error{Status: http.StatusUnprocessableEntity, Code: "validation_error", Message: message}
}

// PackMeta reflects the pack_meta table inside knowledge.sqlite3.
type PackMeta struct {
	SchemaVersion  int             `json:"schema_version"`
	PackVersion    string          `json:"pack_version"`
	BuiltAt        string          `json:"built_at"`
	Sources        json.RawMessage `json:"sources"`
	SHA256Manifest json.RawMessage `json:"sha256_manifest"`
}

type PackCounts struct {
	Tags            int `json:"tags"`
	TagAliases      int `json:"tag_aliases"`
	TagImplications int `json:"tag_implications"`
	TagNearSynonyms int `json:"tag_near_synonyms"`
	Characters      int `json:"characters"`
	Artists         int `json:"artists"`
}

type Status struct {
	Installed              bool       `json:"installed"`
	PackPath               string     `json:"pack_path"`
	PackSizeBytes          int64      `json:"pack_size_bytes"`
	Meta                   *PackMeta  `json:"meta"`
	Counts                 PackCounts `json:"counts"`
	Installing             bool       `json:"installing"`
	InstallMessage         string     `json:"install_message,omitempty"`
	OfficialPackConfigured bool       `json:"official_pack_configured"`
	OfficialPackVersion    string     `json:"official_pack_version,omitempty"`
	CachePath              string     `json:"cache_path"`
	CacheEntries           int        `json:"cache_entries"`
	PersonalPath           string     `json:"personal_path"`
	PersonalOverrides      int        `json:"personal_overrides"`
	PersonalCards          int        `json:"personal_cards"`
	LastError              string     `json:"last_error,omitempty"`
}

type InstallPackRequest struct {
	Mode           string `json:"mode,omitempty"`
	URL            string `json:"url,omitempty"`
	HFRepo         string `json:"hf_repo,omitempty"`
	HFRevision     string `json:"hf_revision,omitempty"`
	HFFilename     string `json:"hf_filename,omitempty"`
	LocalPath      string `json:"local_path,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
}

type EntitySearchResult struct {
	Kind          string   `json:"kind"`
	CanonicalTag  string   `json:"canonical_tag"`
	DisplayName   string   `json:"display_name,omitempty"`
	BaseCharacter string   `json:"base_character,omitempty"`
	Copyright     string   `json:"copyright,omitempty"`
	OtherNames    []string `json:"other_names"`
	DanbooruCount int      `json:"danbooru_count"`
	SoloCount     int      `json:"solo_count"`
	E621Count     int      `json:"e621_count"`
	BasePriorTier string   `json:"base_prior_tier"`
	IsBanned      bool     `json:"is_banned"`
	Source        string   `json:"source"`
}

type EntitySearchResponse struct {
	Installed bool                 `json:"installed"`
	Query     string               `json:"query"`
	Kind      string               `json:"kind,omitempty"`
	Items     []EntitySearchResult `json:"items"`
}

type EntityVariant struct {
	CanonicalTag  string   `json:"canonical_tag"`
	OtherNames    []string `json:"other_names"`
	DanbooruCount int      `json:"danbooru_count"`
	SoloCount     int      `json:"solo_count"`
	BasePriorTier string   `json:"base_prior_tier"`
}

type EntityProfile struct {
	Installed       bool            `json:"installed"`
	Found           bool            `json:"found"`
	Kind            string          `json:"kind"`
	CanonicalTag    string          `json:"canonical_tag"`
	Source          string          `json:"source"`
	BaseCharacter   string          `json:"base_character,omitempty"`
	Copyright       string          `json:"copyright,omitempty"`
	Looks           []string        `json:"looks"`
	Outfit          []string        `json:"outfit"`
	CoreTags        []string        `json:"core_tags"`
	CompositionTags []string        `json:"composition_tags"`
	StyleMediumTags []string        `json:"style_medium_tags"`
	OtherNames      []string        `json:"other_names"`
	DanbooruCount   int             `json:"danbooru_count"`
	SoloCount       int             `json:"solo_count"`
	E621Count       int             `json:"e621_count"`
	BasePriorTier   string          `json:"base_prior_tier"`
	IsBanned        bool            `json:"is_banned"`
	PixivTags       []string        `json:"pixiv_tags"`
	URLs            []string        `json:"urls"`
	WikiURL         string          `json:"wiki_url,omitempty"`
	WikiExcerpt     string          `json:"wiki_excerpt,omitempty"`
	Variants        []EntityVariant `json:"variants"`
	RefreshedAt     *int64          `json:"refreshed_at,omitempty"`
	CacheStale      bool            `json:"cache_stale"`
	PersonalCard    *PersonalCard   `json:"personal_card,omitempty"`
}

type ResolveTagsRequest struct {
	Tags      []string `json:"tags"`
	EntityTag string   `json:"entity_tag,omitempty"`
	DatasetID string   `json:"dataset_id,omitempty"`
}

type ResolvedTag struct {
	Query               string   `json:"query"`
	CanonicalTag        string   `json:"canonical_tag"`
	Found               bool     `json:"found"`
	Source              string   `json:"source"`
	DanbooruCategory    string   `json:"danbooru_category"`
	LoraSlot            string   `json:"lora_slot"`
	BaseLoraSlot        string   `json:"base_lora_slot,omitempty"`
	CategoryL1          string   `json:"category_l1,omitempty"`
	CategoryL2          string   `json:"category_l2,omitempty"`
	ParentTag           string   `json:"parent_tag,omitempty"`
	PostCount           int      `json:"post_count"`
	OtherNames          []string `json:"other_names"`
	AliasOf             string   `json:"alias_of,omitempty"`
	Aliases             []string `json:"aliases"`
	Implies             []string `json:"implies"`
	ImpliedBy           []string `json:"implied_by"`
	NearSynonyms        []string `json:"near_synonyms"`
	ImageActionHint     string   `json:"image_action_hint"`
	BaseImageActionHint string   `json:"base_image_action_hint,omitempty"`
	Deprecated          bool     `json:"deprecated"`
	OverrideApplied     bool     `json:"override_applied"`
	OverrideScope       string   `json:"override_scope,omitempty"`
}

type ResolveTagsResponse struct {
	Installed bool                   `json:"installed"`
	Items     []ResolvedTag          `json:"items"`
	ByTag     map[string]ResolvedTag `json:"by_tag"`
}

// PersonalOverride represents a Tier 3 user override for a tag's LoRA slot or
// image exclusion action at scope 'global', 'entity:<tag>', or 'dataset:<id>'.
type PersonalOverride struct {
	Scope           string  `json:"scope"`
	Tag             string  `json:"tag"`
	LoraSlot        string  `json:"lora_slot"`
	ImageActionHint string  `json:"image_action_hint"`
	UpdatedAt       float64 `json:"updated_at"`
}

// PersonalCard represents a Tier 3 local entity card (OC character or personal style).
type PersonalCard struct {
	ID                   string            `json:"id"`
	Kind                 string            `json:"kind"`
	Name                 string            `json:"name"`
	CanonicalTag         string            `json:"canonical_tag"`
	IsOC                 bool              `json:"is_oc"`
	Looks                []string          `json:"looks"`
	OutfitClusters       []json.RawMessage `json:"outfit_clusters"`
	StyleMediumTags      []string          `json:"style_medium_tags"`
	Notes                string            `json:"notes"`
	CCIPCentroidB64      string            `json:"ccip_centroid_b64,omitempty"`
	KaloscopeCentroidB64 string            `json:"kaloscope_centroid_b64,omitempty"`
	SourceDatasetID      string            `json:"source_dataset_id,omitempty"`
	UpdatedAt            float64           `json:"updated_at"`
}

func validateOverrideScope(raw string) (string, error) {
	scope := strings.TrimSpace(raw)
	if scope == "" || !utf8.ValidString(scope) || utf8.RuneCountInString(scope) > 256 {
		return "", validationError("scope 必须为 global、entity:<tag> 或 dataset:<id>")
	}
	if scope == "global" {
		return scope, nil
	}
	if rest, ok := strings.CutPrefix(scope, "entity:"); ok {
		tag := normalizeTag(rest)
		if tag == "" {
			return "", validationError("entity scope 必须包含非空标签")
		}
		return "entity:" + tag, nil
	}
	if rest, ok := strings.CutPrefix(scope, "dataset:"); ok {
		id := strings.TrimSpace(rest)
		if id == "" || strings.ContainsAny(id, "\r\n\t ") {
			return "", validationError("dataset scope 必须包含有效数据集 ID")
		}
		return "dataset:" + id, nil
	}
	return "", validationError("scope 必须为 global、entity:<tag> 或 dataset:<id>")
}

func validateBase64Optional(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > MaxCentroidB64Bytes {
		return "", validationError("特征向量数据过大")
	}
	if _, err := base64.StdEncoding.DecodeString(trimmed); err != nil {
		return "", validationError("特征向量必须为合法 Base64 编码")
	}
	return trimmed, nil
}

// Built-in critical fallback slot table so even when the offline Knowledge Pack
// is NOT installed, live Danbooru slicing and batch tag resolution never
// misclassify critical strong-Booru composition/background/anti-pattern tags.
type fallbackSlotInfo struct {
	slot string
	hint string
}

var builtinCriticalFallback = map[string]fallbackSlotInfo{
	// scene_composition
	"1girl":             {SlotSceneComposition, ""},
	"2girls":            {SlotSceneComposition, ""},
	"multiple_girls":    {SlotSceneComposition, ""},
	"1boy":              {SlotSceneComposition, ""},
	"2boys":             {SlotSceneComposition, ""},
	"multiple_boys":     {SlotSceneComposition, ""},
	"solo":              {SlotSceneComposition, ""},
	"solo_focus":        {SlotSceneComposition, ""},
	"no_humans":         {SlotSceneComposition, ""},
	"scenery":           {SlotSceneComposition, ""},
	"looking_at_viewer": {SlotSceneComposition, ""},
	"looking_away":      {SlotSceneComposition, ""},
	"looking_back":      {SlotSceneComposition, ""},
	"portrait":          {SlotSceneComposition, ""},
	"close-up":          {SlotSceneComposition, ""},
	"upper_body":        {SlotSceneComposition, ""},
	"cowboy_shot":       {SlotSceneComposition, ""},
	"full_body":         {SlotSceneComposition, ""},
	"wide_shot":         {SlotSceneComposition, ""},
	"from_above":        {SlotSceneComposition, ""},
	"from_below":        {SlotSceneComposition, ""},
	"from_behind":       {SlotSceneComposition, ""},
	"from_side":         {SlotSceneComposition, ""},
	"profile":           {SlotSceneComposition, ""},
	"depth_of_field":    {SlotSceneComposition, ""},
	"blurry_background": {SlotSceneComposition, ""},
	"4koma":             {SlotSceneComposition, ActionExcludeImage},
	"comic":             {SlotSceneComposition, ActionExcludeImage},
	"manga":             {SlotSceneComposition, ActionExcludeImage},
	"character_sheet":   {SlotSceneComposition, ActionExcludeImage},
	"reference_sheet":   {SlotSceneComposition, ActionExcludeImage},
	"multiple_views":    {SlotSceneComposition, ActionExcludeImage},
	// environment_lighting
	"simple_background":      {SlotEnvironmentLighting, ""},
	"white_background":       {SlotEnvironmentLighting, ""},
	"black_background":       {SlotEnvironmentLighting, ""},
	"grey_background":        {SlotEnvironmentLighting, ""},
	"gradient_background":    {SlotEnvironmentLighting, ""},
	"transparent_background": {SlotEnvironmentLighting, ""},
	"outdoors":               {SlotEnvironmentLighting, ""},
	"indoors":                {SlotEnvironmentLighting, ""},
	"sky":                    {SlotEnvironmentLighting, ""},
	"blue_sky":               {SlotEnvironmentLighting, ""},
	"night":                  {SlotEnvironmentLighting, ""},
	"sunlight":               {SlotEnvironmentLighting, ""},
	"backlighting":           {SlotEnvironmentLighting, ""},
	// expression_pose
	"smile":          {SlotExpressionPose, ""},
	"open_mouth":     {SlotExpressionPose, ""},
	"closed_eyes":    {SlotExpressionPose, ""},
	"blush":          {SlotExpressionPose, ""},
	"standing":       {SlotExpressionPose, ""},
	"sitting":        {SlotExpressionPose, ""},
	"lying":          {SlotExpressionPose, ""},
	"expressionless": {SlotExpressionPose, ""},
	// style_medium & anti-pattern styles
	"painterly":           {SlotStyleMedium, ""},
	"flat_color":          {SlotStyleMedium, ""},
	"cel_shading":         {SlotStyleMedium, ""},
	"thick_lineart":       {SlotStyleMedium, ""},
	"no_lineart":          {SlotStyleMedium, ""},
	"watercolor_(medium)": {SlotStyleMedium, ""},
	"traditional_media":   {SlotStyleMedium, ""},
	"chibi":               {SlotStyleMedium, ActionExcludeImage},
	"sketch":              {SlotStyleMedium, ActionExcludeImage},
	"rough_sketch":        {SlotStyleMedium, ActionExcludeImage},
	"monochrome":          {SlotStyleMedium, ActionExcludeImage},
	"greyscale":           {SlotStyleMedium, ActionExcludeImage},
	"pixel_art":           {SlotStyleMedium, ActionExcludeImage},
	"cosplay":             {SlotStyleMedium, ActionExcludeImage},
	// ambiguous_accessory
	"glasses":       {SlotAmbiguousAccessory, ""},
	"eyepatch":      {SlotAmbiguousAccessory, ""},
	"hair_ribbon":   {SlotAmbiguousAccessory, ""},
	"hair_ornament": {SlotAmbiguousAccessory, ""},
	"choker":        {SlotAmbiguousAccessory, ""},
	"earrings":      {SlotAmbiguousAccessory, ""},
	// quality_noise_meta
	"masterpiece":  {SlotQualityNoiseMeta, ""},
	"best_quality": {SlotQualityNoiseMeta, ""},
	"highres":      {SlotQualityNoiseMeta, ""},
	"absurdres":    {SlotQualityNoiseMeta, ""},
	"watermark":    {SlotQualityNoiseMeta, ""},
	"signature":    {SlotQualityNoiseMeta, ""},
	"text":         {SlotQualityNoiseMeta, ""},
	"unfinished":   {SlotQualityNoiseMeta, ActionExcludeImage},
	"wip":          {SlotQualityNoiseMeta, ActionExcludeImage},
	"gender_swap":  {SlotQualityNoiseMeta, ActionExcludeImage},
}

func fallbackClassifyTag(tag string) (slot string, hint string, known bool) {
	if info, ok := builtinCriticalFallback[tag]; ok {
		return info.slot, info.hint, true
	}
	// Lexical fallback for hair/eye/body traits when offline pack is uninstalled.
	for _, suffix := range []string{"_hair", "_eyes", "_ears", "_tail", "_wings", "_horns", "_pupils", "_skin"} {
		if strings.HasSuffix(tag, suffix) {
			return SlotIdentityPermanent, "", false
		}
	}
	if strings.HasSuffix(tag, "_background") {
		return SlotEnvironmentLighting, "", false
	}
	return "", "", false
}

var errUnsafePath = errors.New("知识库路径不能包含符号链接或非普通文件")
