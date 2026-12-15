// Package canonical 实现快照规范化与快照 hash（spec/canonicalization.md，算法
// `sha256-jcs-v1`）。
//
// 规范化快照由且仅由以下内容组成：
//   - project：name、summary、按 UTF-8 字节序排序的 tags（保留重复，不 trim、不改大小写、
//     不做 Unicode 归一化）；
//   - files：按 path 的 UTF-8 字节序排序，每项含 path、content_hash、summary、classification。
//
// 规范化 JSON 使用 RFC 8785 JSON Canonicalization Scheme（JCS）序列化：
//   - 对象键按 UTF-16 code unit 排序；
//   - 字符串使用 ECMAScript JSON.stringify 语义的最少转义（只转义 `"`、`\` 与控制字符，
//     非 ASCII 字符按 UTF-8 原样输出；不转义 `<`、`>`、`&`、U+2028/U+2029）；
//   - 无多余空白，UTF-8 编码。
//
// 快照 hash = SHA-256(canonical_json 的 UTF-8 字节)，编码为 64 位小写十六进制字符串。
//
// 注意：规范化快照只包含字符串、数组与对象；MarshalJCS 仅支持这些值（以及 null/bool），
// 不支持数字，因为快照结构不包含数字且 JS 数字序列化规则不在本包范围内。
package canonical

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"unicode/utf16"
	"unicode/utf8"
)

// Algorithm 是快照 hash 算法标识（与 spec/canonicalization.md、snapshot-manifest.json 一致）。
const Algorithm = "sha256-jcs-v1"

// Project 是进入快照 hash 的项目字段。
type Project struct {
	Name    string   `json:"name"`
	Summary string   `json:"summary"`
	Tags    []string `json:"tags"`
}

// File 是进入快照 hash 的文件字段（classification 为解析后的密级）。
type File struct {
	Path           string `json:"path"`
	ContentHash    string `json:"content_hash"`
	Summary        string `json:"summary"`
	Classification string `json:"classification"`
}

// Snapshot 是规范化后的快照：tags 与 files 已按 UTF-8 字节序升序排序。
type Snapshot struct {
	Project Project `json:"project"`
	Files   []File  `json:"files"`
}

// Canonicalize 返回规范化快照副本：tags 与 files 按 UTF-8 字节序升序排序；
// 文本值原样保留（不 trim、不改大小写、不去重），输入切片不被修改。
func Canonicalize(project Project, files []File) (Snapshot, error) {
	if err := validateText(project.Name, "project.name"); err != nil {
		return Snapshot{}, err
	}
	if err := validateText(project.Summary, "project.summary"); err != nil {
		return Snapshot{}, err
	}
	tags := make([]string, len(project.Tags))
	for i, tag := range project.Tags {
		if err := validateText(tag, fmt.Sprintf("project.tags[%d]", i)); err != nil {
			return Snapshot{}, err
		}
		tags[i] = tag
	}
	sort.SliceStable(tags, func(i, j int) bool { return tags[i] < tags[j] })

	out := make([]File, len(files))
	for i, f := range files {
		if err := validateText(f.Path, fmt.Sprintf("files[%d].path", i)); err != nil {
			return Snapshot{}, err
		}
		if err := validateText(f.ContentHash, fmt.Sprintf("files[%d].content_hash", i)); err != nil {
			return Snapshot{}, err
		}
		if err := validateText(f.Summary, fmt.Sprintf("files[%d].summary", i)); err != nil {
			return Snapshot{}, err
		}
		if err := validateText(f.Classification, fmt.Sprintf("files[%d].classification", i)); err != nil {
			return Snapshot{}, err
		}
		out[i] = f
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })

	return Snapshot{
		Project: Project{Name: project.Name, Summary: project.Summary, Tags: tags},
		Files:   out,
	}, nil
}

// CanonicalJSON 返回规范化快照的 JCS canonical JSON（UTF-8 字节）。
func (s Snapshot) CanonicalJSON() ([]byte, error) {
	// 防御：即使调用方手工构造 Snapshot，也按规范重新排序/拷贝后再编码。
	canon, err := Canonicalize(s.Project, s.Files)
	if err != nil {
		return nil, err
	}
	tags := make([]any, len(canon.Project.Tags))
	for i, t := range canon.Project.Tags {
		tags[i] = t
	}
	files := make([]any, len(canon.Files))
	for i, f := range canon.Files {
		files[i] = map[string]any{
			"path":           f.Path,
			"content_hash":   f.ContentHash,
			"summary":        f.Summary,
			"classification": f.Classification,
		}
	}
	value := map[string]any{
		"project": map[string]any{
			"name":    canon.Project.Name,
			"summary": canon.Project.Summary,
			"tags":    tags,
		},
		"files": files,
	}
	return MarshalJCS(value)
}

// CanonicalSnapshotHash 规范化快照并计算 SHA-256 hash。
//
// 返回 canonicalJSON（规范化的 JCS UTF-8 字节）与 64 位小写十六进制 snapshot hash。
// 输入含非法 UTF-8 时返回错误（不做静默替换）。
func CanonicalSnapshotHash(project Project, files []File) (canonicalJSON []byte, hash string, err error) {
	snapshot, err := Canonicalize(project, files)
	if err != nil {
		return nil, "", err
	}
	canonicalJSON, err = snapshot.CanonicalJSON()
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(canonicalJSON)
	return canonicalJSON, hex.EncodeToString(sum[:]), nil
}

// MarshalJCS 按 RFC 8785 序列化由 nil、bool、string、[]any、map[string]any 组成的值。
//
// 支持的值类型与快照结构一致；数字等其它类型返回错误（快照 hash 输入不含数字）。
func MarshalJCS(value any) ([]byte, error) {
	var buf bytes.Buffer
	if err := marshalJCS(&buf, value); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func marshalJCS(buf *bytes.Buffer, value any) error {
	switch v := value.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if v {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case string:
		if err := writeJCSString(buf, v); err != nil {
			return err
		}
	case []any:
		buf.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := marshalJCS(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		if err := validateKeys(keys); err != nil {
			return err
		}
		sort.Slice(keys, func(i, j int) bool { return compareUTF16(keys[i], keys[j]) < 0 })
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJCSString(buf, k); err != nil {
				return err
			}
			buf.WriteByte(':')
			if err := marshalJCS(buf, v[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("canonical: unsupported JCS value type %T", value)
	}
	return nil
}

func validateKeys(keys []string) error {
	for _, k := range keys {
		if !utf8.ValidString(k) {
			return errors.New("canonical: object key is not valid UTF-8")
		}
	}
	return nil
}

func validateText(s, field string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("canonical: %s is not valid UTF-8", field)
	}
	return nil
}

// writeJCSString 按 ECMAScript JSON.stringify 语义写出字符串：
// 仅转义 `"`、`\` 与控制字符 U+0000..U+001F（\b \t \n \f \r 或 \u00xx，小写十六进制），
// 其余字符（含非 ASCII、`<`、`>`、`&`、U+2028、U+2029）按 UTF-8 原样输出。
func writeJCSString(buf *bytes.Buffer, s string) error {
	if !utf8.ValidString(s) {
		return errors.New("canonical: string is not valid UTF-8")
	}
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r < 0x20 {
				const hexDigits = "0123456789abcdef"
				buf.WriteString(`\u00`)
				buf.WriteByte(hexDigits[(r>>4)&0x0f])
				buf.WriteByte(hexDigits[r&0x0f])
				continue
			}
			buf.WriteRune(r)
		}
	}
	buf.WriteByte('"')
	return nil
}

// compareUTF16 按 UTF-16 code unit 序列比较两个字符串（RFC 8785 对象键排序规则）。
func compareUTF16(a, b string) int {
	ua := utf16.Encode([]rune(a))
	ub := utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] < ub[i] {
			return -1
		}
		if ua[i] > ub[i] {
			return 1
		}
	}
	switch {
	case len(ua) < len(ub):
		return -1
	case len(ua) > len(ub):
		return 1
	default:
		return 0
	}
}
