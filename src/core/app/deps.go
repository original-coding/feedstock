package app

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/policy"
)

// EmbedResult 是 embedding 服务一次（可能分批）调用后的结果。
// Vectors 与输入 texts 等长、顺序一致；每个向量长度等于 Dimension。
type EmbedResult struct {
	ModelID      string
	ModelVersion string
	Dimension    int
	Vectors      [][]float32
}

// Embedder 是中心获取文本向量的抽象。生产实现为 *embedclient.Client；
// 测试使用 fake（见 tests/center/harness_test.go）。
type Embedder interface {
	Embed(ctx context.Context, texts []string) (EmbedResult, error)
}

// ErrEmbeddingUnavailable 表示 embedding 服务不可用、超时、返回非 2xx 或响应不合法。
// HTTP 层应映射为 503 service.unavailable（T05 通过 writeError 自动映射）。
var ErrEmbeddingUnavailable = errors.New("embedding service unavailable")

// Deps 是中心各层共享的依赖集合。T05/T06 的 handler 通过 Server 访问这些依赖
// （s.deps）以及 s.loadGrants / s.writeError 等辅助方法。
type Deps struct {
	Config   *Config
	Pool     *pgxpool.Pool
	Clock    Clock
	Audit    *audit.Writer
	Policy   *policy.Engine
	Embedder Embedder
	Logger   *slog.Logger
}

// LoggerOr 返回配置的 logger；未配置时返回丢弃输出的 logger。
func (d *Deps) LoggerOr() *slog.Logger {
	if d != nil && d.Logger != nil {
		return d.Logger
	}
	return slog.New(slog.NewTextHandler(discardWriter{}, &slog.HandlerOptions{Level: slog.LevelError}))
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
