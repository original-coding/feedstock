package mcp

import (
	"strings"
	"testing"
)

func TestResolveDownloadFilenameSources(t *testing.T) {
	const fid = "9c8b7a65-4321-4fed-8cba-0123456789ab"
	cases := []struct {
		name   string
		header string
		path   string
		want   string
		wantOK bool
	}{
		{"filename star", `attachment; filename*=UTF-8''annual-summary.pdf`, "ignored/x.txt", "annual-summary.pdf", true},
		{"filename star utf8", `attachment; filename*=UTF-8''%E5%B9%B4%E5%BA%A6%E6%8A%A5%E5%91%8A.pdf`, "", "年度报告.pdf", true},
		{"filename star language", `attachment; filename*=utf-8'en'report%20v2.pdf`, "", "report v2.pdf", true},
		{"star priority over plain", `attachment; filename="plain.txt"; filename*=UTF-8''star.txt`, "p.txt", "star.txt", true},
		{"plain fallback when star charset unsupported", `attachment; filename="plain.txt"; filename*=ISO-8859-1''other.txt`, "p.txt", "plain.txt", true},
		{"star bad percent falls back to plain", `attachment; filename="plain.txt"; filename*=UTF-8''bad%ZZ.txt`, "", "plain.txt", true},
		{"star bad utf8 falls back to plain", `attachment; filename="plain.txt"; filename*=UTF-8''%FF%FE.txt`, "", "plain.txt", true},
		{"star decode failure falls back to path", `attachment; filename*=UTF-8''bad%ZZ`, "dir/path-name.pdf", "path-name.pdf", true},
		{"plain only", `attachment; filename="plain.txt"`, "dir/other.txt", "plain.txt", true},
		{"quoted semicolon", `attachment; filename="a;b.txt"`, "", "a;b.txt", true},
		{"escaped quote", `attachment; filename="a\"b.txt"`, "", `a"b.txt`, true},
		{"no header uses path basename", ``, "reports/2026/annual-summary.pdf", "annual-summary.pdf", true},
		{"path backslash basename", ``, `a\b\c.pdf`, "c.pdf", true},
		{"path dotdot segments only basename", ``, "a/../b.pdf", "b.pdf", true},
		{"path control stripped", ``, "dir/a\x00b\x1fc.pdf", "abc.pdf", true},
		{"path trailing dots trimmed", ``, "dir/name...", "name", true},
		{"fallback for unusable path", ``, "dir/", "file-" + fid, true},
		{"fallback for reserved path", ``, "dir/CON.txt", "file-" + fid, true},
		{"fallback for temp prefix path", ``, "dir/.feedstock-tmp-abc", "file-" + fid, true},
		{"fallback when no header/path", ``, "", "file-" + fid, true},
		{"fallback lowercases file id", ``, "", "file-" + fid, true},
		{"empty star fails rather than falls back", `attachment; filename*=UTF-8''; filename="fallback.txt"`, "p.txt", "", false},
		{"traversal plain slash", `attachment; filename="../../escape.txt"`, "ok.txt", "", false},
		{"traversal star encoded slash", `attachment; filename*=UTF-8''..%2F..%2Fescape.txt`, "ok.txt", "", false},
		{"traversal star encoded backslash", `attachment; filename*=UTF-8''..%5C..%5Cescape.txt`, "ok.txt", "", false},
		{"traversal plain backslash", `attachment; filename="..\\..\\escape.txt"`, "ok.txt", "", false},
		{"plain dot", `attachment; filename="."`, "ok.txt", "", false},
		{"plain dotdot", `attachment; filename=".."`, "ok.txt", "", false},
		{"plain empty", `attachment; filename=""`, "ok.txt", "", false},
		{"plain slash", `attachment; filename="a/b.txt"`, "ok.txt", "", false},
		{"plain temp prefix", `attachment; filename=".feedstock-tmp-abc"`, "ok.txt", "", false},
		{"plain backslash empty segment", `attachment; filename="a\\\\b.txt"`, "ok.txt", "", false},
		{"plain backslash dot segment", `attachment; filename="a\\.\\..\\x"`, "ok.txt", "", false},
		{"plain backslash trailing dotdot", `attachment; filename="x\\.."`, "ok.txt", "", false},
		{"plain backslash trailing temp prefix", `attachment; filename="a\\.feedstock-tmp-x"`, "ok.txt", "", false},
		{"plain control nul", "attachment; filename=\"a\x00b\"", "ok.txt", "", false},
		{"plain control newline", "attachment; filename=\"a\nb\"", "ok.txt", "", false},
		{"plain control del", "attachment; filename=\"a\x7fb\"", "ok.txt", "", false},
		{"plain invalid utf8", "attachment; filename=\"a\xffb\"", "ok.txt", "", false},
		{"report..pdf allowed", `attachment; filename="report..pdf"`, "", "report..pdf", true},
		{"trailing dots removed", `attachment; filename="report.pdf..."`, "", "report.pdf", true},
		{"trailing spaces removed", `attachment; filename="report.pdf   "`, "", "report.pdf", true},
		{"leading/trailing whitespace trimmed", "attachment; filename=\"  foo.txt  \"", "", "foo.txt", true},
		{"escaped backslash path ok", `attachment; filename="a\\b.txt"`, "", "b.txt", true},
		{"reserved CON falls back to path", `attachment; filename="CON"`, "dir/file.txt", "file.txt", true},
		{"reserved CON.txt falls back", `attachment; filename="CON.txt"`, "dir/", "file-" + fid, true},
		{"reserved com1 falls back", `attachment; filename="com1.pdf"`, "", "file-" + fid, true},
		{"reserved LPT9 falls back", `attachment; filename="LPT9"`, "", "file-" + fid, true},
		{"reserved NUL falls back", `attachment; filename="NUL"`, "", "file-" + fid, true},
		{"not reserved CONSOLE", `attachment; filename="CONSOLE.txt"`, "", "CONSOLE.txt", true},
		{"not reserved COM0", `attachment; filename="COM0.txt"`, "", "COM0.txt", true},
		{"dots-only falls back to path", `attachment; filename="..."`, "dir/path.pdf", "path.pdf", true},
		{"malformed quote falls back to path", `attachment; filename="unterminated`, "dir/path.pdf", "path.pdf", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveDownloadFilename(tc.header, tc.path, fid)
			if tc.wantOK {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if got != tc.want {
					t.Fatalf("filename = %q, want %q", got, tc.want)
				}
			} else {
				if err == nil {
					t.Fatalf("filename = %q, want path-invalid error", got)
				}
			}
		})
	}
}

func TestResolveDownloadFilenameLongNames(t *testing.T) {
	const fid = "9c8b7a65-4321-4fed-8cba-0123456789ab"
	// 250 个中文字符 = 750 字节；按 UTF-8 边界截断到 ≤200 字节。
	long := strings.Repeat("年", 250)
	got, err := resolveDownloadFilename(`attachment; filename*=UTF-8''`+long, "", fid)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) > 200 || !strings.HasPrefix(long, got) || got == "" {
		t.Fatalf("long UTF-8 name truncated badly: len=%d", len(got))
	}
	if len(got) != 198 { // 66 * 3 bytes
		t.Fatalf("len(got) = %d, want 198", len(got))
	}

	// 截断后以点结尾时应再次去除尾随点。
	edge := strings.Repeat("a", 199) + ".b"
	got, err = resolveDownloadFilename(`attachment; filename="`+edge+`"`, "", fid)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 199 || strings.HasSuffix(got, ".") {
		t.Fatalf("edge truncation = %q (len=%d)", got, len(got))
	}

	// 路径来源的超长文件名同样截断。
	path := "dir/" + strings.Repeat("文", 300)
	got, err = resolveDownloadFilename("", path, fid)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) == 0 || len(got) > 200 {
		t.Fatalf("path-derived long name = len %d", len(got))
	}
}

func TestParseContentDispositionBasics(t *testing.T) {
	star, plain, ok := parseContentDisposition(`attachment; filename="a.txt"; filename*=UTF-8''b.txt`)
	if !ok || star == nil || *star != "b.txt" || plain == nil || *plain != "a.txt" {
		t.Fatalf("parsed star=%v plain=%v ok=%v", star, plain, ok)
	}
	// 非法 charset 的 filename* 不产生 star，但 plain 仍可用。
	star, plain, ok = parseContentDisposition(`attachment; filename="a.txt"; filename*=ISO-8859-1''b.txt`)
	if !ok || star != nil || plain == nil || *plain != "a.txt" {
		t.Fatalf("bad charset parsed star=%v plain=%v ok=%v", star, plain, ok)
	}
	if _, _, ok := parseContentDisposition(`attachment; filename="unterminated`); ok {
		t.Fatalf("unterminated quote should not parse")
	}
}
