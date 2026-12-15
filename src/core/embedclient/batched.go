package embedclient

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/original-coding/feedstock/src/core/app"
)

// EmbedBatched 通过任意 app.Embedder 获取文本向量，按 MaxBatch（≤64）分批调用，
// 合并结果并校验各批的模型元数据一致、向量数量/维度正确且为有限值。
//
// 任何失败都返回可识别错误：errors.Is(err, app.ErrEmbeddingUnavailable) 为 true，
// HTTP 层据此映射 503 service.unavailable；错误信息不包含文本内容或向量值。
//
// ingest/catalog/search 统一使用本函数，确保“每次调用 embedding 的文本数 ≤64”
// 且不同批之间不会混用不同模型版本的向量。
func EmbedBatched(ctx context.Context, embedder app.Embedder, texts []string) (app.EmbedResult, error) {
	if len(texts) == 0 {
		return app.EmbedResult{Vectors: [][]float32{}}, nil
	}
	if embedder == nil {
		return app.EmbedResult{}, fmt.Errorf("%w: embedder is not configured", app.ErrEmbeddingUnavailable)
	}

	var out app.EmbedResult
	out.Vectors = make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += MaxBatch {
		end := start + MaxBatch
		if end > len(texts) {
			end = len(texts)
		}
		batch := texts[start:end]
		res, err := embedder.Embed(ctx, batch)
		if err != nil {
			if errors.Is(err, app.ErrEmbeddingUnavailable) {
				return app.EmbedResult{}, err
			}
			return app.EmbedResult{}, fmt.Errorf("%w: %v", app.ErrEmbeddingUnavailable, err)
		}
		if err := validateEmbedResult(res, len(batch)); err != nil {
			return app.EmbedResult{}, fmt.Errorf("%w: %s", app.ErrEmbeddingUnavailable, err.Error())
		}
		if len(out.Vectors) == 0 {
			out.ModelID = res.ModelID
			out.ModelVersion = res.ModelVersion
			out.Dimension = res.Dimension
		} else if res.ModelID != out.ModelID || res.ModelVersion != out.ModelVersion || res.Dimension != out.Dimension {
			return app.EmbedResult{}, fmt.Errorf("%w: inconsistent model metadata across batches", app.ErrEmbeddingUnavailable)
		}
		out.Vectors = append(out.Vectors, res.Vectors...)
	}
	if len(out.Vectors) != len(texts) {
		return app.EmbedResult{}, fmt.Errorf("%w: vector count mismatch", app.ErrEmbeddingUnavailable)
	}
	return out, nil
}

func validateEmbedResult(res app.EmbedResult, wantCount int) error {
	if res.ModelID == "" {
		return errors.New("missing model_id")
	}
	if res.ModelVersion == "" {
		return errors.New("missing model_version")
	}
	if res.Dimension <= 0 {
		return errors.New("invalid dimension")
	}
	if len(res.Vectors) != wantCount {
		return fmt.Errorf("vector count %d does not match text count %d", len(res.Vectors), wantCount)
	}
	for i := range res.Vectors {
		if len(res.Vectors[i]) != res.Dimension {
			return fmt.Errorf("vector %d has dimension %d, want %d", i, len(res.Vectors[i]), res.Dimension)
		}
		for _, v := range res.Vectors[i] {
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return fmt.Errorf("vector %d contains non-finite value", i)
			}
		}
	}
	return nil
}
