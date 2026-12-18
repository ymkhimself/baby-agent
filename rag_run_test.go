package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ymkhimself/baby-agent/config"
	"github.com/ymkhimself/baby-agent/rag"
)

// memoryVectorStore 是 rag.VectorStore 的内存实现，用于在不依赖 PostgreSQL
// 的情况下跑通 runWith 的完整链路。
type memoryVectorStore struct {
	mu        sync.Mutex
	docs      map[string][]rag.VectorPoint
	indexedAt map[string]time.Time
}

func newMemoryVectorStore() *memoryVectorStore {
	return &memoryVectorStore{
		docs:      make(map[string][]rag.VectorPoint),
		indexedAt: make(map[string]time.Time),
	}
}

func (s *memoryVectorStore) InsertBatch(_ context.Context, vps []rag.VectorPoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, vp := range vps {
		id := vp.Chunk.Meta.DocumentID
		s.docs[id] = append(s.docs[id], vp)
		s.indexedAt[id] = time.Now()
	}
	return nil
}

func (s *memoryVectorStore) ReplaceDocument(_ context.Context, documentID string, vps []rag.VectorPoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(vps) == 0 {
		delete(s.docs, documentID)
		delete(s.indexedAt, documentID)
		return nil
	}
	s.docs[documentID] = append([]rag.VectorPoint(nil), vps...)
	s.indexedAt[documentID] = time.Now()
	return nil
}

func (s *memoryVectorStore) Search(_ context.Context, queryVector rag.Vector, limit int) ([]rag.VectorPointResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []rag.VectorPointResult
	for _, points := range s.docs {
		for _, vp := range points {
			out = append(out, rag.VectorPointResult{
				VectorPoint: vp,
				Score:       cosine(queryVector, vp.Vector),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func cosine(a, b rag.Vector) float32 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	var dot, na, nb float64
	for i := 0; i < n; i++ {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return float32(dot / (math.Sqrt(na) * math.Sqrt(nb)))
}

func (s *memoryVectorStore) DeleteByDocument(_ context.Context, documentID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.docs, documentID)
	delete(s.indexedAt, documentID)
	return nil
}

func (s *memoryVectorStore) GetDocumentIndexedTime(_ context.Context, documentID string) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.indexedAt[documentID], nil
}

func (s *memoryVectorStore) Clear(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.docs = make(map[string][]rag.VectorPoint)
	s.indexedAt = make(map[string]time.Time)
	return nil
}

func (s *memoryVectorStore) Close() error { return nil }

func (s *memoryVectorStore) chunkCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, points := range s.docs {
		n += len(points)
	}
	return n
}

type fakeCounters struct {
	embedCalls  atomic.Int32
	rerankCalls atomic.Int32
	lastTopN    atomic.Int32
}

// newFakeRAGServices 起一个本地假服务，同时充当 embedding 与 rerank 端点。
// 向量按关键词生成，让语义搜索的结果可预期。
func newFakeRAGServices(t *testing.T) (rag.EmbeddingService, rag.RerankServiceInterface, *fakeCounters) {
	t.Helper()
	counters := &fakeCounters{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/embeddings"):
			var req struct {
				Input any `json:"input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode embedding request: %v", err)
				return
			}
			texts := make([]string, 0)
			switch v := req.Input.(type) {
			case string:
				texts = append(texts, v)
			case []any:
				for _, item := range v {
					texts = append(texts, item.(string))
				}
			default:
				t.Errorf("unexpected input type %T", req.Input)
				return
			}
			counters.embedCalls.Add(1)

			data := make([]map[string]any, len(texts))
			for i, text := range texts {
				data[i] = map[string]any{
					"object": "embedding", "index": i, "embedding": fakeEmbed(text),
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list", "model": "fake", "data": data,
			})

		case strings.HasSuffix(r.URL.Path, "/rerank"):
			var req struct {
				Query     string   `json:"query"`
				Documents []string `json:"documents"`
				TopN      int      `json:"top_n"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode rerank request: %v", err)
				return
			}
			counters.rerankCalls.Add(1)
			counters.lastTopN.Store(int32(req.TopN))

			type scored struct {
				index int
				score float64
			}
			q := fakeEmbed(req.Query)
			ranked := make([]scored, len(req.Documents))
			for i, doc := range req.Documents {
				v := fakeEmbed(doc)
				for j := range q {
					ranked[i].score += q[j] * v[j]
				}
				ranked[i].index = i
			}
			sort.Slice(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
			if req.TopN > 0 && len(ranked) > req.TopN {
				ranked = ranked[:req.TopN]
			}
			results := make([]map[string]any, 0, len(ranked))
			for _, item := range ranked {
				results = append(results, map[string]any{
					"index": item.index, "relevance_score": item.score,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "fake", "results": results,
			})

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	modelCfg := config.ModelConfig{BaseURL: srv.URL + "/v1", ApiKey: "test", Model: "fake"}
	return *rag.NewEmbeddingService(rag.NewEmbeddingConfig(modelCfg, 0)),
		rag.NewRerankService(modelCfg), counters
}

func fakeEmbed(text string) []float64 {
	v := []float64{0.01, 0.01, 0.01, 0.01}
	lower := strings.ToLower(text)
	for i, kw := range []string{"alpha", "beta", "gamma", "delta"} {
		if strings.Contains(lower, kw) {
			v[i] = 1
		}
	}
	return v
}

func TestRunWithFakeServices(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("alpha payment service\nbeta retry logic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("gamma cache layer\ndelta invalidation\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := newMemoryVectorStore()
	embedService, rerankService, counters := newFakeRAGServices(t)

	err := runWith(
		context.Background(),
		config.RAGConfig{
			ChunkerType: rag.ChunkerTypeLine,
			MaxLines:    1,
			MaxChars:    200,
			TopK:        2,
			Concurrency: 2,
		},
		dir, "alpha", store, embedService, rerankService,
	)
	if err != nil {
		t.Fatalf("runWith: %v", err)
	}

	if got := store.chunkCount(); got != 4 {
		t.Fatalf("indexed chunks = %d, want 4", got)
	}
	if got := counters.rerankCalls.Load(); got != 1 {
		t.Fatalf("rerank calls = %d, want 1", got)
	}
	if got := counters.lastTopN.Load(); got != 2 {
		t.Fatalf("rerank top_n = %d, want 2", got)
	}
	// 两文件并发索引，各自 1 个 batch（按文件替换索引），再加 query 的单条嵌入。
	if got := counters.embedCalls.Load(); got != 3 {
		t.Fatalf("embedding calls = %d, want 3 (two batches + one query)", got)
	}
}
