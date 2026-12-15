package captions

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"ldos/backend/internal/gallerycatalog"
)

type ProseImportOptions struct {
	Path          string `json:"path"`
	Format        string `json:"format"`
	IncludeLayout bool   `json:"include_layout"`
	DryRun        *bool  `json:"dry_run"`
	PreviewToken  string `json:"preview_token"`
}

type proseInput struct {
	name, text string
}

type importData struct {
	inputs        []proseInput
	layoutSkipped int
	tagsSkipped   int
	bytes         int
}

const maxImportBytes = 128 << 20

func (d *importData) add(name, text string) error {
	if !validProse(text) || strings.TrimSpace(text) == "" || !utf8.ValidString(name) || name == "" || strings.ContainsRune(name, 0) {
		return Fail(422, "invalid_prose", "描述不能为空，需使用 UTF-8 编码且单条不超过 1 MiB")
	}
	d.bytes += len(text) + len(name)
	if d.bytes > maxImportBytes || len(d.inputs) >= 50000 {
		return Fail(422, "import_too_large", "一次最多导入 5 万条、128 MiB 描述")
	}
	d.inputs = append(d.inputs, proseInput{name, text})
	return nil
}

func (d *importData) directory(ctx context.Context, root *gallerycatalog.SafeRoot, dir, ext string) error {
	entries, err := root.ReadDir(dir)
	if err != nil {
		return Fail(422, "invalid_import_path", "无法安全读取所选目录")
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(dir, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 {
			return Fail(422, "unsafe_import_path", "导入目录含符号链接，请选择仅含普通文件的目录")
		}
		if entry.IsDir() {
			if entry.Name() == ".ldos" {
				continue
			}
			if err := d.directory(ctx, root, path, ext); err != nil {
				return err
			}
			continue
		}
		if !strings.EqualFold(filepath.Ext(path), ext) {
			continue
		}
		raw, _, _, err := root.ReadVersion(path, maxProseBytes)
		if err != nil || raw == nil {
			return Fail(422, "invalid_import_file", "无法读取描述，请检查文件类型、权限和大小（单条不超过 1 MiB）")
		}
		if err := d.add(path, strings.TrimPrefix(string(raw), "\ufeff")); err != nil {
			return err
		}
	}
	return nil
}

func (d *importData) jsonl(ctx context.Context, root *gallerycatalog.SafeRoot, name string, includeLayout bool) error {
	f, err := root.Open(name)
	if err != nil {
		return Fail(422, "invalid_import_path", "无法安全读取所选 JSONL 文件")
	}
	defer f.Close()
	limited := &io.LimitedReader{R: f, N: maxImportBytes + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(nil, 4*maxProseBytes)
	for line := 1; scanner.Scan(); line++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw := scanner.Bytes()
		if line == 1 {
			raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var row struct {
			Image   string `json:"image"`
			Caption string `json:"caption"`
			Format  string `json:"output_format"`
		}
		if !utf8.Valid(raw) || json.Unmarshal(raw, &row) != nil || !gallerycatalog.SupportedImage(row.Image) || filepath.IsAbs(row.Image) {
			return Fail(422, "invalid_import_record", fmt.Sprintf("第 %d 行需要相对图片路径和有效的 UTF-8 描述", line))
		}
		switch row.Format {
		case "layout":
			if !includeLayout {
				d.layoutSkipped++
				continue
			}
		case "nl", "":
		case "tags":
			d.tagsSkipped++
			continue
		default:
			return Fail(422, "invalid_import_record", fmt.Sprintf("第 %d 行的标注类型未知", line))
		}
		// LabelFlow writes image paths relative to the JSONL, often with ../ .
		// Treat them strictly as matching keys. Never open a file named by a record.
		if err := d.add(filepath.Clean(row.Image), row.Caption); err != nil {
			return err
		}
	}
	if scanner.Err() != nil || limited.N == 0 {
		return Fail(422, "invalid_import_file", "JSONL 读取失败、单行过长或总大小超过 128 MiB")
	}
	return nil
}

func readProseInputs(ctx context.Context, o ProseImportOptions) (importData, error) {
	var d importData
	path := o.Path
	if o.DryRun == nil || !filepath.IsAbs(path) || len(path) > 4096 || filepath.Clean(path) == "/" || strings.ContainsRune(path, 0) {
		return d, Fail(422, "invalid_import_path", "请选择要导入的本地目录或文件")
	}
	switch o.Format {
	case "caption", "txt":
	case "jsonl":
		if !strings.EqualFold(filepath.Ext(path), ".jsonl") {
			return d, Fail(422, "invalid_import_path", "请选择 .jsonl 文件")
		}
		path = filepath.Dir(path)
	default:
		return d, Fail(422, "validation_error", "请选择 .caption、.txt 或 JSONL")
	}
	root, err := gallerycatalog.OpenSafeRoot(path)
	if err != nil {
		return d, Fail(422, "invalid_import_path", "无法安全打开导入目录")
	}
	defer root.Close()
	if o.Format == "jsonl" {
		err = d.jsonl(ctx, root, filepath.Base(o.Path), o.IncludeLayout)
	} else {
		err = d.directory(ctx, root, "", "."+o.Format)
	}
	if err != nil {
		return d, err
	}
	if root.AssertCurrent() != nil {
		return d, Fail(409, "import_changed", "导入目录已变化，请重新预览")
	}
	return d, nil
}

func withoutExtension(path string) string { return strings.TrimSuffix(path, filepath.Ext(path)) }

// Directory labels do not identify an image extension. JSONL entries do.
// Resolve exact paths first and allow only one-to-one basename fallbacks.
func (d importData) match(members []Row, jsonl bool) (map[string]string, int, int) {
	byPath, byStem := map[string][]string{}, map[string][]string{}
	for _, m := range members {
		name, id := Text(m["relative_path"]), Text(m["asset_id"])
		stem := filepath.Base(withoutExtension(name))
		if !jsonl {
			name = withoutExtension(name)
		}
		byPath[name] = append(byPath[name], id)
		byStem[stem] = append(byStem[stem], id)
	}
	sourceCount := map[string]int{}
	for _, r := range d.inputs {
		sourceCount[filepath.Base(withoutExtension(r.name))]++
	}
	matched := map[string]string{}
	duplicates := map[string]bool{}
	unmatched, ambiguous := 0, 0
	for _, r := range d.inputs {
		name := r.name
		if !jsonl {
			name = withoutExtension(name)
		}
		ids := byPath[name]
		if len(ids) == 0 {
			stem := filepath.Base(withoutExtension(r.name))
			ids = byStem[stem]
			if len(ids) == 0 {
				unmatched++
				continue
			}
			if sourceCount[stem] != 1 {
				ambiguous++
				continue
			}
		}
		if len(ids) != 1 {
			ambiguous++
			continue
		}
		id := ids[0]
		if _, exists := matched[id]; exists || duplicates[id] {
			if exists {
				delete(matched, id)
				ambiguous++
			}
			duplicates[id] = true
			ambiguous++
			continue
		}
		matched[id] = r.text
	}
	return matched, unmatched, ambiguous
}

func (s *Service) ImportProse(ctx context.Context, id string, o ProseImportOptions) (Row, error) {
	ctx, done, err := s.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	if _, err = s.dataset(ctx, id); err != nil {
		return nil, err
	}
	data, err := readProseInputs(ctx, o)
	if err != nil {
		return nil, err
	}
	owner := captionOwner{id: id, prose: true}
	unlock := s.lock(id)
	defer unlock()
	members, err := s.deps.StageInput(ctx, id, "export")
	if err != nil {
		return nil, err
	}
	matched, unmatched, ambiguous := data.match(members, o.Format == "jsonl")
	ids := make([]string, 0, len(matched))
	for aid := range matched {
		ids = append(ids, aid)
	}
	slices.Sort(ids)
	p, err := s.makePlan(ctx, owner, ids, func(aid string, _ []string) []string { return owner.parts(matched[aid]) }, nil)
	if err != nil {
		return nil, err
	}
	// Recompute the same mapping, text and target versions on apply. No server-side
	// preview state or stale client-provided paths are needed.
	h := sha256.New()
	enc := json.NewEncoder(h)
	enc.Encode([]any{id, o.Path, o.Format, o.IncludeLayout, unmatched, ambiguous, data.layoutSkipped, data.tagsSkipped, p.skipped})
	for _, v := range p.items {
		enc.Encode([]any{v.id, v.entry.DiskVersion, v.after})
	}
	token := hex.EncodeToString(h.Sum(nil))
	if !*o.DryRun && token != o.PreviewToken {
		return nil, Fail(409, "import_changed", "描述文件或目标标注已变化，请重新预览")
	}
	result, err := s.execute(ctx, owner, p, "ops", Row{"action": "import", "format": o.Format, "asset_count": len(ids)}, *o.DryRun, 20)
	if err != nil {
		return nil, err
	}
	result["preview_token"], result["unmatched_count"], result["ambiguous_count"], result["layout_skipped"] = token, unmatched, ambiguous, data.layoutSkipped
	result["tags_skipped"] = data.tagsSkipped
	return result, nil
}
