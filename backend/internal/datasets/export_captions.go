package datasets

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/knowledge"
)

// An absent track is significant too: a new overlay or sidecar on a pending
// item must not silently replace the preview, even when it emitted no file.
type trackSnapshot struct {
	Overlay int64  `json:"overlay,omitempty"`
	Version int64  `json:"version,omitempty"`
	Disk    string `json:"disk,omitempty"`
	Hash    string `json:"hash,omitempty"`
}

type captionSnapshot struct {
	Tags, Prose trackSnapshot
	ProseName   string       `json:"prose_name,omitempty"`
	ProseBytes  int64        `json:"prose_bytes,omitempty"`
	ProseHash   string       `json:"prose_hash,omitempty"`
	Metadata    *metadataRow `json:"metadata,omitempty"`
}

type metadataRow struct {
	Image   string `json:"image"`
	Tags    string `json:"tags"`
	Caption string `json:"caption"`
	Artist  string `json:"artist"`
	Rating  string `json:"rating"`
	SHA256  string `json:"sha256"`
}

type exportCaptions struct {
	snapshot                  captionSnapshot
	tags, prose, txt, sidecar string
	writeTxt                  bool
	blocker                   string
}

type exportReader struct {
	s         *Service
	datasetID string
	entityTag string
	options   Record
	anchors   map[string]bool
	pairs     gallerycatalog.AnnotationPairs
}

func (s *Service) newExportReader(datasetID string, options Record) *exportReader {
	return &exportReader{s: s, datasetID: datasetID, options: options, anchors: make(map[string]bool)}
}

// read is called under the source lock both during planning and after copying
// the image. The same output policy and track selection apply in both passes.
func (r *exportReader) read(ctx context.Context, m Record, assetID string) (exportCaptions, error) {
	var c exportCaptions
	o := r.options
	if o["include_captions"] != true {
		return c, nil
	}
	rows, err := r.s.deps.Store.QueryRows(ctx, `SELECT track,caption_text,row_version FROM dataset_captions WHERE dataset_id=? AND asset_id=? AND track IN ('tags','prose')`, r.datasetID, assetID)
	if err != nil {
		return c, err
	}
	overlays := map[string]Record{}
	for _, row := range rows {
		overlays[str(row["track"])] = row
	}
	var root *gallerycatalog.SafeRoot
	defer func() {
		if root != nil {
			root.Close()
		}
	}()
	image := str(m["relative_path"])
	stem := strings.TrimSuffix(image, filepath.Ext(image))
	readTrack := func(track, prefix, extension string, snap *trackSnapshot) (string, bool) {
		ov := overlays[track]
		if planned, ok := m[prefix+"_overlay_version"]; ok && num(planned) != num(ov["row_version"]) {
			return "", false
		}
		if ov != nil {
			text := str(ov["caption_text"])
			snap.Overlay = num(ov["row_version"])
			snap.Hash = hashBytes([]byte(text))
			return text, len(text) <= captionMaxBytes && utf8.ValidString(text)
		}
		switch m[prefix+"_state"] {
		case "invalid_encoding", "io_error", "pair_conflict":
			return "", false
		}
		if root == nil {
			root, err = gallerycatalog.OpenSafeRoot(str(m["root_path"]))
			if err != nil {
				return "", false
			}
			if unique, err := r.pairs.Unique(root, image); err != nil || !unique {
				return "", false
			}
		}
		path := stem + extension
		if rel := str(m[prefix+"_relative_path"]); rel != "" && rel != path {
			return "", false
		}
		data, disk, _, e := root.ReadVersion(path, captionMaxBytes)
		if e != nil || (data == nil) != (m[prefix+"_state"] == "missing") || !utf8.Valid(data) {
			return "", false
		}
		if data != nil {
			if hash := str(m[prefix+"_sha256"]); hash != "" && hashBytes(data) != hash {
				return "", false
			}
		}
		snap.Disk = disk
		snap.Version = num(m[prefix+"_version"])
		return strings.TrimPrefix(string(data), "\ufeff"), true
	}
	metadata := o["include_metadata_jsonl"] == true
	mode := str(o["caption_mode"])
	if mode != "tags_txt" || metadata {
		text, ok := readTrack("prose", "prose", ".caption", &c.snapshot.Prose)
		if !ok {
			c.blocker = "prose_unreadable"
			return c, nil
		}
		if strings.TrimSpace(text) != "" {
			c.prose = proseWithTrigger(text, o)
		}
	}
	if mode != "nl_txt" || metadata || c.prose == "" && o["missing_prose"] == "fallback_tags" {
		text, ok := readTrack("tags", "txt", ".txt", &c.snapshot.Tags)
		if !ok {
			c.blocker = "caption_unreadable"
			return c, nil
		}
		c.tags = transform(text, o)
	}
	if root != nil && root.AssertCurrent() != nil {
		c.blocker = "caption_unreadable"
		return c, nil
	}
	switch mode {
	case "separate_files":
		c.txt, c.sidecar = c.tags, c.prose
	case "tags_txt":
		c.txt = c.tags
	case "nl_txt":
		c.txt = c.prose
		if c.txt == "" {
			switch o["missing_prose"] {
			case "block":
				c.blocker = "missing_prose"
			case "empty":
				c.writeTxt = true
			case "fallback_tags":
				c.txt = c.tags
			}
		}
	case "hybrid_txt":
		tags := c.tags
		if o["hybrid_tags"] == "anchors_only" {
			tags, err = r.anchorTags(ctx, tags)
			if err != nil {
				return c, err
			}
		}
		c.txt = joinHybrid(tags, c.prose, o)
	}
	c.writeTxt = c.writeTxt || c.txt != ""
	return c, nil
}

func proseWithTrigger(text string, o Record) string {
	if trigger := str(o["trigger_word"]); trigger != "" {
		switch o["nl_trigger_placement"] {
		case "prefix":
			return trigger + " " + text
		case "suffix":
			return text + " " + trigger
		}
	}
	return text
}

func joinHybrid(tags, prose string, o Record) string {
	first, second := tags, prose
	if o["hybrid_order"] == "nl_first" {
		first, second = second, first
	}
	sep := "\n"
	if o["hybrid_separator"] == "period" {
		first = strings.Join(strings.Fields(first), " ")
		second = strings.Join(strings.Fields(second), " ")
		sep = ". "
		if last, _ := utf8.DecodeLastRuneInString(strings.TrimRight(first, "\"'”’」』)]")); strings.ContainsRune(".!?。！？…", last) {
			sep = " "
		}
	}
	if first == "" || second == "" {
		return first + second
	}
	return first + sep + second
}

// Match the desktop knowledgeTarget scope, including local OC cards.
func exportEntityTag(dataset Record) string {
	kind := str(dataset["kind"])
	if kind == "concept" {
		return ""
	}
	if kind == "style" {
		kind = "artist"
	}
	brief := object(object(dataset["config"])["brief"])
	entities, _ := brief["targetEntities"].([]any)
	for _, raw := range entities {
		entity := object(raw)
		if entity["kind"] == kind && str(entity["canonicalTag"]) != "" {
			return str(entity["canonicalTag"])
		}
	}
	if brief["unlistedOc"] == true {
		if trigger := str(dataset["trigger_word"]); trigger != "" {
			return trigger
		}
		return str(dataset["name"])
	}
	return ""
}

// Additional identity and medium terms from the desktop's knowledge-types.ts.
// Consult these only when ResolveTags has no slot, preserving personal overrides.
func builtinAnchor(canonical string) bool {
	switch canonical {
	case "heterochromia", "tareme", "tsurime", "twintails", "low_twintails", "ponytail", "high_ponytail", "side_ponytail",
		"braid", "twin_braids", "single_braid", "bob_cut", "hime_cut", "ahoge", "bangs", "blunt_bangs", "swept_bangs",
		"parted_bangs", "sidelocks", "hair_over_one_eye", "hair_bun", "double_bun", "tail", "horns", "wings", "halo", "fang",
		"fangs", "mole", "mole_under_eye", "mole_under_mouth", "freckles", "scar", "dark-skinned_female", "tan", "small_breasts",
		"medium_breasts", "large_breasts", "huge_breasts", "flat_chest", "sharp_teeth",
		"thin_lineart", "lineless", "lineart", "colored_lineart", "soft_shading", "heavy_shading", "watercolor", "oil_painting_(medium)",
		"oil_painting", "acrylic_paint_(medium)", "ink_(medium)", "colored_pencil_(medium)", "marker_(medium)", "pastel_(medium)",
		"gouache_(medium)", "impasto", "brushstrokes", "anime_coloring", "anime_style", "retro_artstyle", "1990s_(style)",
		"1980s_(style)", "2000s_(style)", "faux_traditional_media", "airbrush", "hatching_(texture)", "crosshatching", "screentone",
		"halftone", "paper_texture", "canvas_texture", "high_contrast", "muted_color", "pastel_colors", "vibrant_colors", "sepia",
		"limited_palette", "official_style", "official_art", "game_cg", "key_visual", "super_deformed", "3koma", "2koma", "silent_comic",
		"work_in_progress", "oekaki", "dot_art", "photo_(medium)", "grayscale":
		return true
	}
	return false
}
func (r *exportReader) anchorTags(ctx context.Context, cleaned string) (string, error) {
	if cleaned == "" {
		return "", nil
	}
	tags := strings.Split(cleaned, ", ")
	var unknown []string
	for _, tag := range tags {
		if _, found := r.anchors[tag]; !found {
			unknown = append(unknown, tag)
		}
	}
	var service *knowledge.Service
	if r.s.deps.Knowledge != nil {
		service = r.s.deps.Knowledge()
	}
	if service == nil {
		// ResolveTags also supplies the built-in ontology without a pack.
		service = &knowledge.Service{}
	}
	for len(unknown) != 0 {
		n := min(len(unknown), knowledge.MaxBatchResolveTags)
		resolved, err := service.ResolveTags(ctx, knowledge.ResolveTagsRequest{Tags: unknown[:n], DatasetID: r.datasetID, EntityTag: r.entityTag})
		if err != nil {
			return "", err
		}
		for _, tag := range resolved.Items {
			slot := tag.LoraSlot
			if slot == "" {
				switch tag.DanbooruCategory {
				case "artist", "style":
					slot = knowledge.SlotStyleMedium
				case "character":
					slot = knowledge.SlotIdentityPermanent
				}
			}
			if slot == "" {
				r.anchors[tag.Query] = builtinAnchor(tag.CanonicalTag)
			} else {
				r.anchors[tag.Query] = slot == knowledge.SlotIdentityPermanent || slot == knowledge.SlotStyleMedium
			}
		}
		unknown = unknown[n:]
	}
	trigger := NormalizeTag(str(r.options["trigger_word"]))
	kept := tags[:0]
	for _, tag := range tags {
		if r.anchors[tag] || NormalizeTag(tag) == trigger {
			kept = append(kept, tag)
		}
	}
	return strings.Join(kept, ", "), nil
}

func (p *exportPlan) addCaptions(item Record, stem string, c exportCaptions, prov gallerycatalog.AssetProvenance) {
	snap := c.snapshot
	if snap.Tags.Overlay != 0 {
		item["txt_source_relative_path"] = fmt.Sprintf("overlay:%d", snap.Tags.Overlay)
	} else if snap.Tags.Disk != "" && snap.Tags.Disk != gallerycatalog.MissingDiskVersion {
		item["txt_source_relative_path"] = gallerycatalog.CaptionRelativePath(str(item["source_relative_path"]))
	}
	if c.writeTxt {
		item["txt_output_relative_path"] = stem + ".txt"
		item["txt_size_bytes"] = int64(len(c.txt))
		item["txt_sha256"] = hashBytes([]byte(c.txt))
	}
	if c.sidecar != "" {
		snap.ProseName = stem + ".caption"
		snap.ProseBytes = int64(len(c.sidecar))
		snap.ProseHash = hashBytes([]byte(c.sidecar))
		item["prose_output_relative_path"] = snap.ProseName
		p.proseBytes += snap.ProseBytes
	}
	if p.options["include_metadata_jsonl"] == true {
		artist := prov.Author
		if artist == "" {
			artist = strings.Join(prov.Artists, ", ")
		}
		snap.Metadata = &metadataRow{Image: str(item["output_relative_path"]), Tags: c.tags, Caption: c.prose, Artist: artist, Rating: prov.Rating}
		// The worker fills in the 64 hex digits from the actual copied bytes.
		line, _ := json.Marshal(snap.Metadata)
		p.metadataBytes += int64(len(line) + 64 + 1)
	}
	if len(p.items) < previewLimit {
		for name, text := range map[string]string{"caption": c.txt, "prose": c.sidecar} {
			runes := []rune(text)
			item[name] = string(runes[:min(300, len(runes))])
		}
	}
	p.captions[str(item["asset_id"])] = snap
}
