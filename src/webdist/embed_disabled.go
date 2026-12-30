//go:build !embedweb

// Package webdist 提供中心 Web 静态资源：启用 embedweb 构建标签时在编译期把
// src/webdist/dist 下的 Vite 构建产物嵌入二进制；未启用时返回 nil，中心回退到
// WEB_DIST_DIR 磁盘目录（本地开发/测试）。
package webdist

import "io/fs"

// FS 在未启用 embedweb 时返回 nil。
func FS() fs.FS { return nil }
