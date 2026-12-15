package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
)

// BootstrapAdmin 首次部署时创建预置 admin：
//   - 已存在同名用户时不重建/不重置密码，也不覆盖密码文件；
//   - 初始密码来自 ADMIN_INITIAL_PASSWORD，否则随机生成（满足密码策略）；
//   - 写入 ADMIN_PASSWORD_FILE（0600，原子写，仅文件路径进日志，绝不打印密码）；
//   - password_change_required=true，首次登录必须改密；is_admin=true。
//
// 返回 created 表示本次是否新建了 admin。
func BootstrapAdmin(ctx context.Context, pool *pgxpool.Pool, clock app.Clock, cfg *app.Config, logger *slog.Logger) (bool, error) {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discardWriter{}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	if cfg == nil {
		return false, errors.New("bootstrap: config is nil")
	}
	if strings.TrimSpace(cfg.AdminUsername) == "" {
		return false, errors.New("bootstrap: ADMIN_USERNAME must not be empty")
	}

	// 已有 admin（同名用户）→ 不重建、不重置。
	var existing uuid.UUID
	err := pool.QueryRow(ctx, `SELECT user_id FROM users WHERE username = $1`, cfg.AdminUsername).Scan(&existing)
	if err == nil {
		logger.Info("bootstrap: admin already exists; skipping", "username", cfg.AdminUsername)
		return false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("bootstrap: check existing admin: %w", err)
	}

	if err := cfg.ValidateAdminInitialPassword(); err != nil {
		return false, fmt.Errorf("bootstrap: %w", err)
	}
	password := cfg.AdminInitialPassword
	generated := false
	if password == "" {
		password, err = GeneratePassword()
		if err != nil {
			return false, fmt.Errorf("bootstrap: generate initial password: %w", err)
		}
		generated = true
	}
	hash, err := HashPassword(password)
	if err != nil {
		return false, fmt.Errorf("bootstrap: hash initial password: %w", err)
	}
	now := app.NowUTC(clock)
	tag, err := pool.Exec(ctx, `
INSERT INTO users (user_id, username, display_name, password_hash, is_admin, enabled, password_change_required, created_at, updated_at)
VALUES ($1, $2, $3, $4, true, true, true, $5, $5)
ON CONFLICT (username) DO NOTHING`,
		uuid.New(), cfg.AdminUsername, "Administrator", hash, now)
	if err != nil {
		return false, fmt.Errorf("bootstrap: insert admin: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// 并发启动时另一个实例已创建；不覆盖密码文件。
		logger.Info("bootstrap: admin created concurrently; skipping", "username", cfg.AdminUsername)
		return false, nil
	}

	// 写入密码文件（0600，原子写）。生成密码时写文件失败必须报错，否则密码丢失。
	if cfg.AdminPasswordFile != "" {
		if err := writePasswordFile(cfg.AdminPasswordFile, password); err != nil {
			return false, fmt.Errorf("bootstrap: write admin password file %q: %w", cfg.AdminPasswordFile, err)
		}
		logger.Info("bootstrap: created initial admin",
			"username", cfg.AdminUsername,
			"password_file", cfg.AdminPasswordFile,
			"generated", generated)
	} else {
		logger.Info("bootstrap: created initial admin (no ADMIN_PASSWORD_FILE configured)",
			"username", cfg.AdminUsername, "generated", generated)
	}
	return true, nil
}

// writePasswordFile 原子写入初始密码文件：同目录临时文件（0600）→ fsync → rename。
func writePasswordFile(path, password string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".feedstock-admin-password-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.WriteString(password + "\n"); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	// 目录 fsync（尽力而为；某些文件系统不支持）。
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return os.Chmod(path, 0o600)
}
