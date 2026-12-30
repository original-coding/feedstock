//go:build embedweb

package webdist

import (
	"io/fs"
	"testing"
)

// TestFSEnabledWithTag 确认启用 embedweb 时返回以 dist/ 为根的资源树，
// 且包含 SPA 入口 index.html。
func TestFSEnabledWithTag(t *testing.T) {
	assets := FS()
	if assets == nil {
		t.Fatal("FS() 在启用 embedweb 标签时不应返回 nil")
	}
	if _, err := fs.Stat(assets, "index.html"); err != nil {
		t.Fatalf("嵌入资源缺少 index.html: %v", err)
	}
}
