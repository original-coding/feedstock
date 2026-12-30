package main

import (
	_ "embed"
	"strings"
)

// appVersion is the single source for the connector application version.
// The release version is appVersion + "-" + the first 9 characters of the build commit.
//
//go:embed VERSION
var appVersionFile string

var (
	appVersion = strings.TrimSpace(appVersionFile)
	appCommit  = "unknown"
)

func releaseVersion() string {
	version := strings.TrimSpace(appVersion)
	commit := strings.TrimSpace(appCommit)
	if commit == "" || commit == "unknown" {
		return version
	}
	if len(commit) > 9 {
		commit = commit[:9]
	}
	return version + "-" + commit
}
