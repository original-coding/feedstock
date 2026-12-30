//go:build embedweb

// Package webdist 提供中心 Web 静态资源：启用 embedweb 构建标签时在编译期把
// src/webdist/dist 下的 Vite 构建产物嵌入二进制；未启用时返回 nil，中心回退到
// WEB_DIST_DIR 磁盘目录（本地开发/测试）。
package webdist

import (
	"embed"
	"io/fs"
)

// dist 由镜像构建阶段从 web/dist 复制而来，不提交到仓库。
//
//go:embed all:dist
var assets embed.FS

// FS 返回以 dist/ 为根的只读资源树，供 SPA 静态服务使用。
func FS() fs.FS {
	sub, err := fs.Sub(assets, "dist")
	if err != nil {
		return nil
	}
	return sub
}
