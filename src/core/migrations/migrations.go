// Package migrations 内嵌中心数据库迁移 SQL 文件。
//
// 迁移文件按文件名（版本号）升序执行，由 src/core/store 的 Migrate 负责记录到
// schema_migrations；新增迁移时在此目录加入 `000N_*.sql` 即可。
package migrations

import "embed"

// FS 包含本目录下全部 *.sql 迁移文件。
//
//go:embed *.sql
var FS embed.FS
