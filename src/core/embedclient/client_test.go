package embedclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/original-coding/feedstock/src/core/app"
)

func TestEmbedBatchesAndPreservesOrder(t *testing.T) {
	var mu sync.Mutex
	var batchSizes []int
	var textsSeen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embed" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req struct {
			SchemaVersion string   `json:"schema_version"`
			Texts         []string `json:"texts"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.SchemaVersion != "1" {
			t.Errorf("schema_version=%q", req.SchemaVersion)
		}
		mu.Lock()
		batchSizes = append(batchSizes, len(req.Texts))
		textsSeen = append(textsSeen, req.Texts...)
		mu.Unlock()
		vectors := make([][]float32, len(req.Texts))
		for i := range req.Texts {
			vec := make([]float32, 4)
			idx := 0
			for _, c := range req.Texts[i] {
				idx += int(c)
			}
			vec[0] = float32(idx)
			vectors[i] = vec
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"schema_version": "1",
			"model_id":       "test-model",
			"model_version":  "v1",
			"dimension":      4,
			"vectors":        vectors,
		})
	}))
	defer srv.Close()

	texts := make([]string, 130)
	for i := range texts {
		texts[i] = "text-" + string(rune('a'+i%26)) + "-" + itoa(i)
	}
	c := New(srv.URL, 2*time.Second, nil)
	res, err := c.Embed(context.Background(), texts)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if res.ModelID != "test-model" || res.ModelVersion != "v1" || res.Dimension != 4 {
		t.Fatalf("unexpected metadata: %+v", res)
	}
	if len(res.Vectors) != len(texts) {
		t.Fatalf("vectors=%d want %d", len(res.Vectors), len(texts))
	}
	mu.Lock()
	defer mu.Unlock()
	wantSizes := []int{64, 64, 2}
	if len(batchSizes) != len(wantSizes) {
		t.Fatalf("batch sizes=%v want %v", batchSizes, wantSizes)
	}
	for i := range wantSizes {
		if batchSizes[i] != wantSizes[i] {
			t.Errorf("batch %d size=%d want %d", i, batchSizes[i], wantSizes[i])
		}
	}
	for i := range textsSeen {
		if textsSeen[i] != texts[i] {
			t.Fatalf("text order changed at %d: %q vs %q", i, textsSeen[i], texts[i])
		}
	}
	// 顺序校验：每个向量第 0 维是对应文本字符码之和。
	for i, text := range texts {
		sum := 0
		for _, c := range text {
			sum += int(c)
		}
		if res.Vectors[i][0] != float32(sum) {
			t.Fatalf("vector %d mismatch: got %v want %d", i, res.Vectors[i][0], sum)
		}
	}
}

func TestEmbedEmptyInputSkipsHTTP(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()
	c := New(srv.URL, time.Second, nil)
	res, err := c.Embed(context.Background(), nil)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if called {
		t.Error("empty input must not call the embedding service")
	}
	if len(res.Vectors) != 0 {
		t.Errorf("vectors=%d want 0", len(res.Vectors))
	}
}

func TestEmbedFailureMapping(t *testing.T) {
	good := map[string]any{
		"schema_version": "1", "model_id": "m", "model_version": "v", "dimension": 2,
		"vectors": [][]float32{{1, 0}},
	}
	cases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"status 503", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"service.unavailable"}`))
		}},
		{"status 422", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"code":"validation.failed"}`))
		}},
		{"invalid json", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`not-json`))
		}},
		{"wrong schema", func(w http.ResponseWriter, r *http.Request) {
			bad := map[string]any{"schema_version": "2", "model_id": "m", "model_version": "v", "dimension": 2, "vectors": [][]float32{{1, 0}}}
			_ = json.NewEncoder(w).Encode(bad)
		}},
		{"vector count mismatch", func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema_version": "1", "model_id": "m", "model_version": "v", "dimension": 2,
				"vectors": [][]float32{{1, 0}, {0, 1}},
			})
		}},
		{"vector dimension mismatch", func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema_version": "1", "model_id": "m", "model_version": "v", "dimension": 3,
				"vectors": [][]float32{{1, 0}},
			})
		}},
		{"missing model", func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema_version": "1", "model_version": "v", "dimension": 2,
				"vectors": [][]float32{{1, 0}},
			})
		}},
		{"nan value", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"schema_version":"1","model_id":"m","model_version":"v","dimension":1,"vectors":[[1e999]]}`))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			c := New(srv.URL, time.Second, nil)
			_, err := c.Embed(context.Background(), []string{"hello"})
			if err == nil {
				t.Fatal("expected error")
			}
			if !errors.Is(err, app.ErrEmbeddingUnavailable) {
				t.Fatalf("error should wrap ErrEmbeddingUnavailable, got %v", err)
			}
			if got := err.Error(); len(got) > 0 && contains(got, "hello") {
				t.Fatalf("error must not echo input text: %q", got)
			}
		})
	}
	_ = good
}

func TestEmbedTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
	}))
	defer srv.Close()
	c := New(srv.URL, 50*time.Millisecond, nil)
	_, err := c.Embed(context.Background(), []string{"hello"})
	if !errors.Is(err, app.ErrEmbeddingUnavailable) {
		t.Fatalf("expected ErrEmbeddingUnavailable on timeout, got %v", err)
	}
}

func TestEmbedInconsistentModelAcrossBatches(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		model := "m1"
		if n > 1 {
			model = "m2"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"schema_version": "1", "model_id": model, "model_version": "v", "dimension": 1,
			"vectors": make([][]float32, 64),
		})
	}))
	defer srv.Close()
	texts := make([]string, 65)
	for i := range texts {
		texts[i] = "x"
	}
	// 第一批 64 个向量都要是维度 1；构造 64 个 [0]。
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		model := "m1"
		if n > 1 {
			model = "m2"
		}
		vecs := make([][]float32, 0, 64)
		for i := 0; i < 64; i++ {
			vecs = append(vecs, []float32{0})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"schema_version": "1", "model_id": model, "model_version": "v", "dimension": 1,
			"vectors": vecs,
		})
	})
	c := New(srv.URL, time.Second, nil)
	if _, err := c.Embed(context.Background(), texts); !errors.Is(err, app.ErrEmbeddingUnavailable) {
		t.Fatalf("expected ErrEmbeddingUnavailable on inconsistent metadata, got %v", err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
