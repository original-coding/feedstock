//go:build windows

package mcp

import "os"

// checkDownloadDirPlatform 在 Windows 上跳过 POSIX 属主/模式位检查；
// 目录访问控制由用户配置目录与 ACL 管理（见契约 3.4、7.4）。
func checkDownloadDirPlatform(info os.FileInfo) error { return nil }
