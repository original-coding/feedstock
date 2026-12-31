package agentguide

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

const (
	maxGuideBytes = 8 * 1024
	maxGuideLines = 100
)

// TestGuideTextIsEmbeddedSource guards the single-source rule: the text returned
// by Text() must be exactly the bytes of guide.md (no second copy in Go).
func TestGuideTextIsEmbeddedSource(t *testing.T) {
	raw, err := os.ReadFile("guide.md")
	if err != nil {
		t.Fatalf("read guide.md: %v", err)
	}
	if Text() != string(raw) {
		t.Fatalf("agentguide.Text() must return the embedded guide.md bytes")
	}
}

func TestGuideContent(t *testing.T) {
	text := Text()
	if strings.TrimSpace(text) == "" {
		t.Fatal("guide must not be empty")
	}

	// Size and line budget: concise, self-contained guide, not a copy of docs/data-governance.md.
	if len(text) > maxGuideBytes {
		t.Errorf("guide is %d bytes; budget is %d", len(text), maxGuideBytes)
	}
	lines := strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
	if lines > maxGuideLines {
		t.Errorf("guide has %d lines; budget is %d", lines, maxGuideLines)
	}

	// Seven blocks required by spec §3.4.
	for _, heading := range []string{
		"## 1. 范围",
		"## 2. 前置/实例",
		"## 3. 流程",
		"## 4. 硬约束",
		"## 5. 命令",
		"## 6. 错误/停止",
		"## 7. 自身凭据边界",
	} {
		if !strings.Contains(text, heading) {
			t.Errorf("guide is missing required section %q", heading)
		}
	}

	// Required content for completing an ingest without reading other docs.
	for _, needle := range []string{
		"feedstock 数据接入",
		"feedstock_get_ingest_work_root",
		"feedstock-connector-agent --work-root <work_root>",
		"feedstock-connector-agent guide",
		"validate",
		"ingest",
		"content_hash",
		"L1",
		"L2",
		"discoverability",
		"完整快照",
		"业务凭据",
		"敏感信息",
		"原文样本",
		"download",
	} {
		if !strings.Contains(text, needle) {
			t.Errorf("guide is missing required keyword %q", needle)
		}
	}

	// Own-credential/config/CA boundary: none of the current instance's own
	// credential, configuration, CA or removed-tool references may appear.
	// Business credential rules (业务凭据/私钥/ticket) are allowed above.
	forbiddenLiterals := []string{
		"secrets/pat.txt", "connector.json", "install.env",
		"--pat", "--pat-file", "--config", "--home",
		"FEEDSTOCK_PAT", "ca trust", "ca_cert_file", "tls.key",
		"无需部署 CA", "无需 CA",
		"feedstock-connector-download", "feedstock-connector-ingest", "feedstock-connector ca",
		".agents/skills", "data-governance/SKILL",
	}
	lower := strings.ToLower(text)
	for _, bad := range forbiddenLiterals {
		if strings.Contains(lower, strings.ToLower(bad)) {
			t.Errorf("guide must not contain own-credential/config or removed-tool reference %q", bad)
		}
	}
	for _, pattern := range []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bPAT\b`),
		regexp.MustCompile(`(?i)\bCA\b`),
		regexp.MustCompile(`(?i)\bsecrets\b`),
		regexp.MustCompile(`(?i)\bskill\b`),
	} {
		if loc := pattern.FindStringIndex(text); loc != nil {
			t.Errorf("guide contains forbidden own-credential pattern %q", text[loc[0]:loc[1]])
		}
	}
}
