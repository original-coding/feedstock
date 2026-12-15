package embedclient

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/original-coding/feedstock/src/core/app"
)

type stubEmbedder struct {
	calls   [][]string
	results func(batch []string) (app.EmbedResult, error)
}

func (s *stubEmbedder) Embed(_ context.Context, texts []string) (app.EmbedResult, error) {
	s.calls = append(s.calls, append([]string(nil), texts...))
	return s.results(texts)
}

func TestEmbedBatchedSplitsAtMaxBatch(t *testing.T) {
	texts := make([]string, MaxBatch+3)
	for i := range texts {
		texts[i] = "t"
	}
	stub := &stubEmbedder{results: func(batch []string) (app.EmbedResult, error) {
		vecs := make([][]float32, len(batch))
		for i := range vecs {
			vecs[i] = []float32{1, 0}
		}
		return app.EmbedResult{ModelID: "m", ModelVersion: "v1", Dimension: 2, Vectors: vecs}, nil
	}}
	res, err := EmbedBatched(context.Background(), stub, texts)
	if err != nil {
		t.Fatalf("EmbedBatched: %v", err)
	}
	if len(stub.calls) != 2 || len(stub.calls[0]) != MaxBatch || len(stub.calls[1]) != 3 {
		t.Fatalf("calls sizes=%v want [64 3]", callSizes(stub.calls))
	}
	if len(res.Vectors) != len(texts) || res.ModelID != "m" || res.Dimension != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func callSizes(calls [][]string) []int {
	out := make([]int, len(calls))
	for i, c := range calls {
		out[i] = len(c)
	}
	return out
}

func TestEmbedBatchedErrors(t *testing.T) {
	ctx := context.Background()

	// 空输入不调用 embedder。
	stub := &stubEmbedder{results: func(batch []string) (app.EmbedResult, error) {
		t.Errorf("embedder must not be called for empty input")
		return app.EmbedResult{}, nil
	}}
	if res, err := EmbedBatched(ctx, stub, nil); err != nil || len(res.Vectors) != 0 {
		t.Fatalf("empty input: res=%+v err=%v", res, err)
	}

	// 任意错误统一包装为 ErrEmbeddingUnavailable（503）。
	stub = &stubEmbedder{results: func(batch []string) (app.EmbedResult, error) {
		return app.EmbedResult{}, errors.New("boom")
	}}
	if _, err := EmbedBatched(ctx, stub, []string{"x"}); !errors.Is(err, app.ErrEmbeddingUnavailable) {
		t.Fatalf("expected ErrEmbeddingUnavailable, got %v", err)
	}

	// 模型元数据跨批不一致。
	n := 0
	stub = &stubEmbedder{results: func(batch []string) (app.EmbedResult, error) {
		n++
		ver := "v1"
		if n > 1 {
			ver = "v2"
		}
		vecs := make([][]float32, len(batch))
		for i := range vecs {
			vecs[i] = []float32{1, 0}
		}
		return app.EmbedResult{ModelID: "m", ModelVersion: ver, Dimension: 2, Vectors: vecs}, nil
	}}
	many := make([]string, MaxBatch+1)
	if _, err := EmbedBatched(ctx, stub, many); !errors.Is(err, app.ErrEmbeddingUnavailable) {
		t.Fatalf("expected ErrEmbeddingUnavailable for metadata mismatch, got %v", err)
	}

	// 向量维度不匹配 / 非有限值。
	bad := []struct {
		name string
		res  app.EmbedResult
	}{
		{name: "count", res: app.EmbedResult{ModelID: "m", ModelVersion: "v1", Dimension: 2, Vectors: [][]float32{}}},
		{name: "dimension", res: app.EmbedResult{ModelID: "m", ModelVersion: "v1", Dimension: 2, Vectors: [][]float32{{1, 0, 0}}}},
		{name: "nan", res: app.EmbedResult{ModelID: "m", ModelVersion: "v1", Dimension: 2, Vectors: [][]float32{{float32(math.NaN()), 0}}}},
	}
	for _, tc := range bad {
		stub = &stubEmbedder{results: func(batch []string) (app.EmbedResult, error) { return tc.res, nil }}
		if _, err := EmbedBatched(ctx, stub, []string{"x"}); !errors.Is(err, app.ErrEmbeddingUnavailable) {
			t.Errorf("%s: expected ErrEmbeddingUnavailable, got %v", tc.name, err)
		}
	}
}
