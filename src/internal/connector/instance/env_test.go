package instance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadEnvFileAndQuote(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.env")
	content := "\ufeff# comment\r\n" +
		"PLAIN=value\r\n" +
		"QUOTED=\"a b\\\"c\\\\d$$e\"\r\n" +
		"SINGLE='x y'\r\n" +
		"SPACED =  padded value  \r\n" +
		"DUP=first\r\nDUP=second\r\n" +
		"INVALID LINE\r\n" +
		"bad-key=ignored\r\n" +
		"EMPTY=\r\n"
	writeTestFile(t, path, content, 0o600)
	env, err := readEnvFile(path)
	if err != nil {
		t.Fatalf("readEnvFile: %v", err)
	}
	if env["PLAIN"] != "value" {
		t.Errorf("PLAIN = %q", env["PLAIN"])
	}
	if env["QUOTED"] != `a b"c\d$e` {
		t.Errorf("QUOTED = %q", env["QUOTED"])
	}
	if env["SINGLE"] != "x y" {
		t.Errorf("SINGLE = %q", env["SINGLE"])
	}
	if env["SPACED"] != "padded value" {
		t.Errorf("SPACED = %q", env["SPACED"])
	}
	if env["DUP"] != "first" {
		t.Errorf("DUP = %q (first should win)", env["DUP"])
	}
	if _, ok := env["bad-key"]; ok {
		t.Errorf("invalid key accepted")
	}
	if env["EMPTY"] != "" {
		t.Errorf("EMPTY = %q", env["EMPTY"])
	}
	// Quote/unquote round trip.
	for _, value := range []string{"simple", "with space", `quote"inside`, `back\slash`, "dollar$sign", "", "tab\there"} {
		quoted := envFileQuote(value)
		roundTripPath := filepath.Join(dir, "roundtrip.env")
		writeTestFile(t, roundTripPath, "K="+quoted+"\n", 0o600)
		parsed, err := readEnvFile(roundTripPath)
		if err != nil {
			t.Fatalf("roundtrip read: %v", err)
		}
		if parsed["K"] != value {
			t.Errorf("roundtrip %q -> %q -> %q", value, quoted, parsed["K"])
		}
	}
	// Invalid UTF-8 rejected.
	badPath := filepath.Join(dir, "bad.env")
	if err := os.WriteFile(badPath, []byte{0xff, 0xfe, '=', 'x'}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readEnvFile(badPath); err == nil {
		t.Errorf("invalid UTF-8 env file accepted")
	}
}

func TestSetEnvFileValuePreservesFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "install.env")
	writeTestFile(t, path, "\ufeff# header\r\nINSTALL_FORMAT=1\r\nMCP_PORT=9045\r\nSOURCE_VERSION=1.0.0\r\n", 0o644)
	if err := setEnvFileValue(path, "MCP_PORT", "20005"); err != nil {
		t.Fatalf("setEnvFileValue: %v", err)
	}
	raw, _ := os.ReadFile(path)
	text := string(raw)
	if !strings.HasPrefix(text, "\ufeff# header\r\n") {
		t.Errorf("BOM/comments not preserved: %q", text)
	}
	if !strings.Contains(text, "MCP_PORT=20005\r\n") {
		t.Errorf("MCP_PORT not updated: %q", text)
	}
	if !strings.Contains(text, "SOURCE_VERSION=1.0.0\r\n") {
		t.Errorf("other lines lost: %q", text)
	}
	if strings.Count(text, "MCP_PORT=") != 1 {
		t.Errorf("duplicate MCP_PORT: %q", text)
	}
	// Append missing key.
	if err := setEnvFileValue(path, "CA_TRUST_STATE", "skipped"); err != nil {
		t.Fatalf("append: %v", err)
	}
	raw, _ = os.ReadFile(path)
	if !strings.Contains(string(raw), "CA_TRUST_STATE=skipped\r\n") {
		t.Errorf("key not appended: %q", raw)
	}
	// LF-only file stays LF-only.
	lfPath := filepath.Join(dir, "lf.env")
	writeTestFile(t, lfPath, "A=1\n", 0o644)
	if err := setEnvFileValue(lfPath, "B", "2"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(lfPath)
	if string(raw) != "A=1\nB=2\n" {
		t.Errorf("LF file content = %q", raw)
	}
}

func TestParsePointerAndSmallHelpers(t *testing.T) {
	cases := []struct {
		raw     string
		want    string
		wantErr string
	}{
		{"/opt/feedstock\n", "/opt/feedstock", ""},
		{"/opt/feedstock", "/opt/feedstock", ""},
		{"", "", "为空"},
		{"\n", "", "为空"},
		{"relative/path\n", "", "绝对路径"},
		{"/a\n/b\n", "", "单行"},
		{"/a\r\n", "", "单行"},
		{"/a\x00b", "", "NUL"},
		{"/a\tb", "", "单行"},
	}
	for _, tc := range cases {
		got, err := parsePointerContent([]byte(tc.raw), "/ptr")
		if tc.wantErr == "" {
			if err != nil || got != tc.want {
				t.Errorf("parsePointerContent(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("parsePointerContent(%q) err = %v; want %q", tc.raw, err, tc.wantErr)
		}
	}
	if p, ok := parsePortString("9044"); !ok || p != 9044 {
		t.Errorf("parsePortString valid failed")
	}
	for _, bad := range []string{"", "0", "65536", "abc", "-1", "90 44"} {
		if _, ok := parsePortString(bad); ok {
			t.Errorf("parsePortString(%q) accepted", bad)
		}
	}
	if n, ok := parseNonNegativeInt("0"); !ok || n != 0 {
		t.Errorf("parseNonNegativeInt(0) failed")
	}
	if _, ok := parseNonNegativeInt("-1"); ok {
		t.Errorf("parseNonNegativeInt(-1) accepted")
	}
	if got := tailText("a\nb\nc\n", 2); got != "b\nc\n" {
		t.Errorf("tailText = %q", got)
	}
	if got := tailText("a\nb", 0); got != "" {
		t.Errorf("tailText 0 = %q", got)
	}
}

func TestPathHelpers(t *testing.T) {
	if got := stripTrailingSlashes("/a/b///"); got != "/a/b" {
		t.Errorf("stripTrailingSlashes = %q", got)
	}
	if got := normalizeCmdline(`C:\A\b`); !strings.Contains(got, "/") {
		t.Errorf("normalizeCmdline did not convert separators: %q", got)
	}
	if !envTruthy("1") || !envTruthy("TRUE") || envTruthy("0") || envTruthy("") {
		t.Errorf("envTruthy wrong")
	}
}
