// Package embedclient 实现 feedstock embedding 服务的 HTTP 客户端，供 T05 的
// 索引与检索调用。契约见 spec/openapi/embedding-v1.yaml 与 notes/implementation.md 第 2、5 节。
//
// 约定：
//   - POST {base}/v1/embed，请求 {"schema_version":"1","texts":[...]}；
//   - texts 自动按 ≤64 项分批并保持顺序；
//   - 超时、网络错误、非 2xx、响应结构不合法均返回包装 app.ErrEmbeddingUnavailable 的错误，
//     HTTP 层（Server.writeError）自动映射为 503 service.unavailable；
//   - 日志与错误信息不包含文本内容或向量值。
package embedclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/original-coding/feedstock/src/core/app"
)

// MaxBatch 是单次请求允许的最大文本数（与 embedding 服务契约一致）。
const MaxBatch = 64

// 响应体读取上限，避免异常大响应耗尽内存。
const maxResponseBytes = 64 << 20

// Client 是 embedding HTTP 客户端，实现 app.Embedder。
type Client struct {
	baseURL    string
	httpClient *http.Client
	maxBatch   int
	logger     *slog.Logger
}

// 编译期断言。
var _ app.Embedder = (*Client)(nil)

// New 创建客户端。baseURL 形如 http://embedding:8080；timeout ≤0 时使用 app.DefaultEmbeddingTimeout。
func New(baseURL string, timeout time.Duration, logger *slog.Logger) *Client {
	if timeout <= 0 {
		timeout = app.DefaultEmbeddingTimeout
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{Timeout: timeout},
		maxBatch:   MaxBatch,
		logger:     logger,
	}
}

// NewFromConfig 使用中心配置创建客户端。
func NewFromConfig(cfg *app.Config, logger *slog.Logger) *Client {
	url := app.DefaultEmbeddingURL
	timeout := app.DefaultEmbeddingTimeout
	if cfg != nil {
		if cfg.EmbeddingURL != "" {
			url = cfg.EmbeddingURL
		}
		if cfg.EmbeddingTimeout > 0 {
			timeout = cfg.EmbeddingTimeout
		}
	}
	return New(url, timeout, logger)
}

type embedRequest struct {
	SchemaVersion string   `json:"schema_version"`
	Texts         []string `json:"texts"`
}

type embedResponse struct {
	SchemaVersion string      `json:"schema_version"`
	ModelID       string      `json:"model_id"`
	ModelVersion  string      `json:"model_version"`
	Dimension     int         `json:"dimension"`
	Vectors       [][]float32 `json:"vectors"`
}

// Embed 获取文本向量。空输入直接返回空结果（不调用服务）。
// 任何失败都返回可识别错误：errors.Is(err, app.ErrEmbeddingUnavailable) 为 true。
func (c *Client) Embed(ctx context.Context, texts []string) (app.EmbedResult, error) {
	if len(texts) == 0 {
		return app.EmbedResult{Vectors: [][]float32{}}, nil
	}
	if c.baseURL == "" {
		return app.EmbedResult{}, fmt.Errorf("%w: embedding URL is not configured", app.ErrEmbeddingUnavailable)
	}
	if c.maxBatch <= 0 {
		c.maxBatch = MaxBatch
	}

	var out app.EmbedResult
	out.Vectors = make([][]float32, 0, len(texts))
	started := time.Now()
	batches := 0
	for start := 0; start < len(texts); start += c.maxBatch {
		end := start + c.maxBatch
		if end > len(texts) {
			end = len(texts)
		}
		batch := texts[start:end]
		res, err := c.embedBatch(ctx, batch)
		if err != nil {
			c.logger.Warn("embedding request failed",
				"batches_done", batches, "batch_size", len(batch), "error", err.Error(), "duration_ms", time.Since(started).Milliseconds())
			return app.EmbedResult{}, err
		}
		if batches == 0 {
			out.ModelID = res.ModelID
			out.ModelVersion = res.ModelVersion
			out.Dimension = res.Dimension
		} else if res.ModelID != out.ModelID || res.ModelVersion != out.ModelVersion || res.Dimension != out.Dimension {
			return app.EmbedResult{}, fmt.Errorf("%w: inconsistent model metadata across batches", app.ErrEmbeddingUnavailable)
		}
		out.Vectors = append(out.Vectors, res.Vectors...)
		batches++
	}
	if len(out.Vectors) != len(texts) {
		return app.EmbedResult{}, fmt.Errorf("%w: vector count mismatch", app.ErrEmbeddingUnavailable)
	}
	c.logger.Debug("embedding request completed",
		"texts", len(texts), "batches", batches, "dimension", out.Dimension,
		"model_id", out.ModelID, "model_version", out.ModelVersion, "duration_ms", time.Since(started).Milliseconds())
	return out, nil
}

func (c *Client) embedBatch(ctx context.Context, batch []string) (embedResponse, error) {
	body, err := json.Marshal(embedRequest{SchemaVersion: "1", Texts: batch})
	if err != nil {
		return embedResponse{}, fmt.Errorf("%w: encode request: %v", app.ErrEmbeddingUnavailable, err)
	}
	url := c.baseURL + "/v1/embed"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return embedResponse{}, fmt.Errorf("%w: build request: %v", app.ErrEmbeddingUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// 不包含文本；err 可能是超时或连接错误。
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return embedResponse{}, fmt.Errorf("%w: request timed out or canceled", app.ErrEmbeddingUnavailable)
		}
		return embedResponse{}, fmt.Errorf("%w: request failed: %v", app.ErrEmbeddingUnavailable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 丢弃错误体（可能含上游细节），只保留状态码；不回显文本。
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return embedResponse{}, fmt.Errorf("%w: embedding service returned status %d", app.ErrEmbeddingUnavailable, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return embedResponse{}, fmt.Errorf("%w: read response: %v", app.ErrEmbeddingUnavailable, err)
	}
	if len(raw) > maxResponseBytes {
		return embedResponse{}, fmt.Errorf("%w: response is too large", app.ErrEmbeddingUnavailable)
	}
	var parsed embedResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return embedResponse{}, fmt.Errorf("%w: invalid response JSON", app.ErrEmbeddingUnavailable)
	}
	if err := validateResponse(&parsed, len(batch)); err != nil {
		return embedResponse{}, fmt.Errorf("%w: %s", app.ErrEmbeddingUnavailable, err.Error())
	}
	return parsed, nil
}

func validateResponse(r *embedResponse, wantCount int) error {
	if r.SchemaVersion != "1" {
		return errors.New("unsupported or missing schema_version")
	}
	if strings.TrimSpace(r.ModelID) == "" {
		return errors.New("missing model_id")
	}
	if strings.TrimSpace(r.ModelVersion) == "" {
		return errors.New("missing model_version")
	}
	if r.Dimension <= 0 {
		return errors.New("invalid dimension")
	}
	if len(r.Vectors) != wantCount {
		return fmt.Errorf("vector count %d does not match text count %d", len(r.Vectors), wantCount)
	}
	for i := range r.Vectors {
		if len(r.Vectors[i]) != r.Dimension {
			return fmt.Errorf("vector %d has dimension %d, want %d", i, len(r.Vectors[i]), r.Dimension)
		}
		for _, v := range r.Vectors[i] {
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return fmt.Errorf("vector %d contains non-finite value", i)
			}
		}
	}
	return nil
}
