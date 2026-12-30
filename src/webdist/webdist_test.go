//go:build !embedweb

package webdist

import "testing"

// TestFSDisabledByDefault 确认默认构建（未带 embedweb 标签）不嵌入 Web 资源，
// 使 go build ./... / go test ./... 不依赖 web/dist。
func TestFSDisabledByDefault(t *testing.T) {
	if FS() != nil {
		t.Fatal("FS() 在未启用 embedweb 标签时应返回 nil")
	}
}
