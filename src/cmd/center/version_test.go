package main

import "testing"

func TestReleaseVersionUsesShortCommit(t *testing.T) {
	oldVersion, oldCommit := appVersion, appCommit
	t.Cleanup(func() {
		appVersion, appCommit = oldVersion, oldCommit
	})

	appVersion = "1.2.3"
	appCommit = "0123456789abcdef0123456789abcdef01234567"
	if got := releaseVersion(); got != "1.2.3-012345678" {
		t.Fatalf("releaseVersion() = %q, want %q", got, "1.2.3-012345678")
	}

	appCommit = "unknown"
	if got := releaseVersion(); got != "1.2.3" {
		t.Fatalf("releaseVersion() without commit = %q, want %q", got, "1.2.3")
	}
}
