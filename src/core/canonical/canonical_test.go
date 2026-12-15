package canonical

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// 固定向量文件是跨语言（Go 中心 / TS 连接器 / Python 契约测试）共享的唯一事实源。
const fixturePath = "../../../spec/fixtures/snapshot-hash-v1.json"

type fixtureVector struct {
	ID                string   `json:"id"`
	Input             vectorIn `json:"input"`
	CanonicalSnapshot vectorIn `json:"canonical_snapshot"`
	CanonicalJSON     string   `json:"canonical_json"`
	SnapshotHash      string   `json:"snapshot_hash"`
}

type vectorIn struct {
	Project Project `json:"project"`
	Files   []File  `json:"files"`
}

type fixtureDoc struct {
	Algorithm string          `json:"algorithm"`
	Vectors   []fixtureVector `json:"vectors"`
}

func loadFixture(t *testing.T) fixtureDoc {
	t.Helper()
	raw, err := os.ReadFile(filepath.FromSlash(fixturePath))
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixturePath, err)
	}
	var doc fixtureDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if doc.Algorithm != Algorithm {
		t.Fatalf("fixture algorithm=%q want %q", doc.Algorithm, Algorithm)
	}
	if len(doc.Vectors) != 2 {
		t.Fatalf("fixture vectors=%d want 2", len(doc.Vectors))
	}
	return doc
}

// TestSnapshotHashVectors 是 Go 侧跨语言向量门禁：`go test ./src/core/canonical/`。
func TestSnapshotHashVectors(t *testing.T) {
	doc := loadFixture(t)
	for _, vec := range doc.Vectors {
		vec := vec
		t.Run(vec.ID, func(t *testing.T) {
			canonicalJSON, hash, err := CanonicalSnapshotHash(vec.Input.Project, vec.Input.Files)
			if err != nil {
				t.Fatalf("CanonicalSnapshotHash: %v", err)
			}
			if string(canonicalJSON) != vec.CanonicalJSON {
				t.Errorf("canonical_json mismatch\n got: %s\nwant: %s", canonicalJSON, vec.CanonicalJSON)
			}
			if hash != vec.SnapshotHash {
				t.Errorf("snapshot_hash mismatch: got %s want %s", hash, vec.SnapshotHash)
			}
			if len(hash) != 64 {
				t.Errorf("hash length=%d want 64", len(hash))
			}

			// 规范化结果应与 fixture 的 canonical_snapshot 完全一致（tags/files 排序后的结构）。
			snap, err := Canonicalize(vec.Input.Project, vec.Input.Files)
			if err != nil {
				t.Fatalf("Canonicalize: %v", err)
			}
			if !reflect.DeepEqual(snap.Project, vec.CanonicalSnapshot.Project) {
				t.Errorf("canonical project mismatch\n got: %+v\nwant: %+v", snap.Project, vec.CanonicalSnapshot.Project)
			}
			if !reflect.DeepEqual(snap.Files, vec.CanonicalSnapshot.Files) {
				t.Errorf("canonical files mismatch\n got: %+v\nwant: %+v", snap.Files, vec.CanonicalSnapshot.Files)
			}

			// Snapshot.CanonicalJSON 与包级函数结果一致。
			direct, err := snap.CanonicalJSON()
			if err != nil {
				t.Fatalf("Snapshot.CanonicalJSON: %v", err)
			}
			if string(direct) != vec.CanonicalJSON {
				t.Errorf("Snapshot.CanonicalJSON mismatch\n got: %s\nwant: %s", direct, vec.CanonicalJSON)
			}
		})
	}
}

// TestSnapshotHashOrderIndependent 验证输入标签顺序与文件顺序不影响规范化结果与 hash。
func TestSnapshotHashOrderIndependent(t *testing.T) {
	doc := loadFixture(t)
	for _, vec := range doc.Vectors {
		vec := vec
		t.Run(vec.ID, func(t *testing.T) {
			shuffledProject := Project{
				Name:    vec.Input.Project.Name,
				Summary: vec.Input.Project.Summary,
				Tags:    reverseStrings(vec.Input.Project.Tags),
			}
			shuffledFiles := make([]File, len(vec.Input.Files))
			for i := range vec.Input.Files {
				shuffledFiles[i] = vec.Input.Files[len(vec.Input.Files)-1-i]
			}
			canonicalJSON, hash, err := CanonicalSnapshotHash(shuffledProject, shuffledFiles)
			if err != nil {
				t.Fatalf("CanonicalSnapshotHash: %v", err)
			}
			if string(canonicalJSON) != vec.CanonicalJSON {
				t.Errorf("shuffled canonical_json mismatch\n got: %s\nwant: %s", canonicalJSON, vec.CanonicalJSON)
			}
			if hash != vec.SnapshotHash {
				t.Errorf("shuffled snapshot_hash mismatch: got %s want %s", hash, vec.SnapshotHash)
			}
			// 输入切片不得被修改。
			if !reflect.DeepEqual(vec.Input.Project.Tags, reverseStrings(shuffledProject.Tags)) {
				t.Errorf("CanonicalSnapshotHash mutated input tags")
			}
		})
	}
}

func reverseStrings(in []string) []string {
	out := make([]string, len(in))
	for i := range in {
		out[i] = in[len(in)-1-i]
	}
	return out
}

// TestCanonicalizePreservesTextAndDuplicates 验证不 trim、不改大小写、不做 Unicode 归一化、
// 不去重；tags/files 分别按 UTF-8 字节序排序。
func TestCanonicalizePreservesTextAndDuplicates(t *testing.T) {
	project := Project{
		Name:    " Alpha ",
		Summary: "e\u0301 summary",
		Tags:    []string{"b", "a", "b", "A", " b "},
	}
	files := []File{
		{Path: "z.md", ContentHash: strings.Repeat("a", 64), Summary: "Z", Classification: "L1"},
		{Path: "a.md", ContentHash: strings.Repeat("b", 64), Summary: "A", Classification: "L2"},
	}
	snap, err := Canonicalize(project, files)
	if err != nil {
		t.Fatalf("Canonicalize: %v", err)
	}
	// UTF-8 字节序：" b " (space) < "A" < "a" < "b" < "b"（重复保留）。
	wantTags := []string{" b ", "A", "a", "b", "b"}
	if !reflect.DeepEqual(snap.Project.Tags, wantTags) {
		t.Errorf("tags=%q want %q", snap.Project.Tags, wantTags)
	}
	if snap.Project.Name != " Alpha " || snap.Project.Summary != "e\u0301 summary" {
		t.Errorf("text values must be preserved verbatim: %+v", snap.Project)
	}
	if snap.Files[0].Path != "a.md" || snap.Files[1].Path != "z.md" {
		t.Errorf("files not sorted by path: %+v", snap.Files)
	}
	// 输入切片不得被修改。
	if project.Tags[0] != "b" || files[0].Path != "z.md" {
		t.Errorf("Canonicalize mutated input slices")
	}
}

// TestTagsUseUTF8ByteOrder 验证 tags 排序按 UTF-8 字节序（非 UTF-16 code unit 序）。
// U+E000 的 UTF-8 首字节为 0xEE，U+10000 的 UTF-8 首字节为 0xF0，因此 U+E000 在前；
// 而 UTF-16 键排序下 U+10000 的代理对 0xD800 小于 0xE000，顺序相反。
func TestTagsUseUTF8ByteOrder(t *testing.T) {
	snap, err := Canonicalize(Project{
		Name: "p", Summary: "s", Tags: []string{"\U00010000", "\uE000"},
	}, nil)
	if err != nil {
		t.Fatalf("Canonicalize: %v", err)
	}
	want := []string{"\uE000", "\U00010000"}
	if !reflect.DeepEqual(snap.Project.Tags, want) {
		t.Errorf("tags=%q want %q", snap.Project.Tags, want)
	}
}

// TestMarshalJCSStringEscaping 验证字符串转义符合 RFC 8785 / ECMAScript JSON.stringify：
// 只转义 `"`、`\` 与控制字符；不转义 `<`、`>`、`&`、U+2028/U+2029；非 ASCII 原样输出。
func TestMarshalJCSStringEscaping(t *testing.T) {
	input := "a\"b\\c\n\t\r\b\f\x00\x1f<>&\u2028中文"
	got, err := MarshalJCS(input)
	if err != nil {
		t.Fatalf("MarshalJCS: %v", err)
	}
	want := `"a\"b\\c\n\t\r\b\f\u0000\u001f<>&` + "\u2028中文\""
	if string(got) != want {
		t.Errorf("escaped string mismatch\n got: %s\nwant: %s", got, want)
	}
}

// TestMarshalJCSKeyOrderUTF16 验证对象键按 UTF-16 code unit 排序（RFC 8785），
// 与 tags 的 UTF-8 字节序规则不同。
func TestMarshalJCSKeyOrderUTF16(t *testing.T) {
	value := map[string]any{
		"\uE000":     "bmp",
		"\U00010000": "astral",
		"b":          "ascii-b",
		"a":          "ascii-a",
	}
	got, err := MarshalJCS(value)
	if err != nil {
		t.Fatalf("MarshalJCS: %v", err)
	}
	// UTF-16 code units: "a"(0x61) < "b"(0x62) < U+10000(0xD800 0xDC00) < U+E000(0xE000)。
	want := `{"a":"ascii-a","b":"ascii-b","` + "\U00010000" + `":"astral","` + "\uE000" + `":"bmp"}`
	if string(got) != want {
		t.Errorf("key order mismatch\n got: %s\nwant: %s", got, want)
	}
}

// TestMarshalJCSStructure 验证数组、null、bool、空集合的规范化输出。
func TestMarshalJCSStructure(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{name: "null", value: nil, want: "null"},
		{name: "bool", value: true, want: "true"},
		{name: "empty array", value: []any{}, want: "[]"},
		{name: "empty object", value: map[string]any{}, want: "{}"},
		{name: "nested", value: map[string]any{"b": []any{false, nil, "x"}, "a": map[string]any{"z": "y"}}, want: `{"a":{"z":"y"},"b":[false,null,"x"]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := MarshalJCS(tc.value)
			if err != nil {
				t.Fatalf("MarshalJCS: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("got %s want %s", got, tc.want)
			}
		})
	}
}

// TestCanonicalizeEmptyCollections 验证空 tags/files 序列化为 []（而非 null），
// 避免与省略字段产生歧义。
func TestCanonicalizeEmptyCollections(t *testing.T) {
	canonicalJSON, hash, err := CanonicalSnapshotHash(Project{Name: "p", Summary: "s"}, nil)
	if err != nil {
		t.Fatalf("CanonicalSnapshotHash: %v", err)
	}
	want := `{"files":[],"project":{"name":"p","summary":"s","tags":[]}}`
	if string(canonicalJSON) != want {
		t.Errorf("canonical_json=%s want %s", canonicalJSON, want)
	}
	if len(hash) != 64 {
		t.Errorf("hash length=%d want 64", len(hash))
	}
}

// TestCanonicalizeRejectsInvalidUTF8 验证非法 UTF-8 返回错误，不做静默替换。
func TestCanonicalizeRejectsInvalidUTF8(t *testing.T) {
	if _, _, err := CanonicalSnapshotHash(Project{Name: "bad\xff", Summary: "s"}, nil); err == nil {
		t.Errorf("expected error for invalid UTF-8 project name")
	}
	if _, _, err := CanonicalSnapshotHash(Project{Name: "p", Summary: "s", Tags: []string{"\xff"}}, nil); err == nil {
		t.Errorf("expected error for invalid UTF-8 tag")
	}
	if _, err := MarshalJCS(map[string]any{"\xff": "v"}); err == nil {
		t.Errorf("expected error for invalid UTF-8 key")
	}
}
