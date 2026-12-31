package mcp

import (
	"os"
	"path/filepath"
	"unicode"
)

const (
	// workRootEnvVar optionally injects the host ingest work root. Container
	// instances receive the host data directory through this variable; standalone
	// and Windows installs derive the work root from the MCP data directory.
	workRootEnvVar = "FEEDSTOCK_CONNECTOR_WORK_ROOT"
	// containerDataDir is the in-container data directory. It is never a valid
	// host work root, because the host cannot reach it.
	containerDataDir = "/data"
)

// validateWorkRootPath validates a candidate host work root. It must be a
// non-empty absolute path without control characters that does not clean to the
// in-container /data directory; the cleaned path is returned. Existence is not
// checked: the MCP process may not need to read the host directory itself, and
// the agent CLI validates it when it runs.
func validateWorkRootPath(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	cleaned := filepath.Clean(raw)
	if !filepath.IsAbs(cleaned) || cleaned == containerDataDir {
		return "", false
	}
	return cleaned, true
}

// resolveWorkRoot determines the host ingest work root for this instance. It
// reads only the explicit override, FEEDSTOCK_CONNECTOR_WORK_ROOT and dataDir;
// it never reads install.env, instance pointers, the PAT or the CA. The bool is
// false when the work root is unavailable: the override/env value is invalid
// (including one that cleans to /data), or dataDir is the in-container /data
// directory without an env override. An invalid non-empty env value never falls
// back to dataDir.
func resolveWorkRoot(dataDir string, override *string) (string, bool) {
	if override != nil {
		return validateWorkRootPath(*override)
	}
	if envRoot := os.Getenv(workRootEnvVar); envRoot != "" {
		return validateWorkRootPath(envRoot)
	}
	if filepath.Clean(dataDir) == containerDataDir {
		return "", false
	}
	return validateWorkRootPath(dataDir)
}
