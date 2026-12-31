package agentcli

import (
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const redactedPlaceholder = "<已隐去>"

// forbiddenOwnLiterals must never appear in agent-visible help/guide/errors.
// They identify the current instance's own configuration, credential sources
// and removed flags; agent output only needs the work root and business data.
var forbiddenOwnLiterals = []string{
	"connector.json",
	"install.env",
	"secrets/pat.txt",
	`secrets\pat.txt`,
	"FEEDSTOCK_PAT_FILE",
	"FEEDSTOCK_PAT",
	"FEEDSTOCK_CONNECTOR_HOME",
	"--pat-file",
	"--pat",
	"--config",
	"--home",
	"ca trust",
	"ca_cert_file",
	"tls.key",
}

// redactor is the single centralized projection/desensitization point for all
// agent-visible output. It replaces:
//   - literals of the current instance's own secrets (PAT, connector
//     credential, CA certificate material) and the work-root paths that lead to
//     them, populated once the work root is loaded;
//   - forbidden own-configuration / removed-flag tokens that must never be
//     printed;
//   - any remaining business-credential shapes matched by secretPatterns.
//
// Applying it at print time (failures, preflight results) is defense in depth:
// messages should already be generic before reaching it.
type redactor struct {
	literals []string
}

func newRedactor() *redactor {
	r := &redactor{}
	r.literals = append(r.literals, forbiddenOwnLiterals...)
	r.sortLiterals()
	return r
}

// addOwnSecrets registers loaded instance values and their paths for scrubbing.
func (r *redactor) addOwnSecrets(workRoot *WorkRoot) {
	if r == nil || workRoot == nil {
		return
	}
	add := func(value string) {
		if len(value) >= 4 {
			r.literals = append(r.literals, value)
		}
	}
	add(workRoot.PAT)
	add(workRoot.Config.Credential)
	if len(workRoot.CAPEM) > 0 {
		add(string(workRoot.CAPEM))
		add(strings.TrimSpace(string(workRoot.CAPEM)))
		add("BEGIN CERTIFICATE")
		for _, line := range strings.Split(string(workRoot.CAPEM), "\n") {
			line = strings.TrimSpace(line)
			if len(line) >= 16 && !strings.HasPrefix(line, "-----") {
				add(line)
			}
		}
	}
	r.addWorkRootPaths(workRoot.Dir)
	r.sortLiterals()
}

// addWorkRootPaths registers the work-root directory and its instance paths so
// errors can never echo them. It never registers credentials.
func (r *redactor) addWorkRootPaths(root string) {
	if r == nil || root == "" || root == "/" || filepath.Dir(root) == root {
		return
	}
	pathLiterals := []string{
		root,
		filepath.Join(root, "connector.json"),
		filepath.Join(root, "secrets"),
		filepath.Join(root, "secrets", "pat.txt"),
	}
	for _, value := range pathLiterals {
		if len(value) >= 4 {
			r.literals = append(r.literals, value)
		}
	}
	r.sortLiterals()
}

func (r *redactor) sortLiterals() {
	// Replace longer literals first so "--pat-file" is not partially eaten by
	// "--pat" and full paths are replaced before their prefixes.
	sort.SliceStable(r.literals, func(i, j int) bool { return len(r.literals[i]) > len(r.literals[j]) })
}

// scrub removes own-instance secrets, forbidden own-config tokens, and
// business-credential shapes from text. It never introduces new content.
func (r *redactor) scrub(text string) string {
	if text == "" {
		return text
	}
	if r != nil {
		for _, literal := range r.literals {
			if literal != "" {
				text = strings.ReplaceAll(text, literal, redactedPlaceholder)
			}
		}
	}
	for _, item := range secretPatterns {
		text = item.pattern.ReplaceAllString(text, redactedPlaceholder)
	}
	return text
}

// safeDisplay returns a bounded, non-secret display form for business strings
// (field names, local paths) that preflight errors may reference. Any control
// characters, oversized values or business-credential shapes are redacted so
// matched content is never printed.
func safeDisplay(value string) string {
	if value == "" {
		return "<空>"
	}
	if stringHasControl(value) || utf8.RuneCountInString(value) > 200 {
		return redactedPlaceholder
	}
	for _, item := range secretPatterns {
		if item.pattern.MatchString(value) {
			return redactedPlaceholder
		}
	}
	for _, literal := range forbiddenOwnLiterals {
		if strings.Contains(value, literal) {
			return redactedPlaceholder
		}
	}
	return value
}
