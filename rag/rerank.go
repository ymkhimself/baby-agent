package rag

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/ymkhimself/baby-agent/config"
	"github.com/ymkhimself/baby-agent/llm"
)

type RerankServiceInterface interface {
	Rerank(ctx context.Context, query string, candidates []Chunk) ([]Chunk, error)
	RerankTopN(ctx context.Context, query string, candidates []Chunk, topN int) ([]Chunk, error)
}

type RerankConfig struct {
	modelCfg config.ModelConfig
}

type RerankService struct {
	client   openai.Client
	config   RerankConfig
	callOpts []option.RequestOption
}

func NewRerankService(modelCfg config.ModelConfig) *RerankService {
	client := llm.NewLLMClient(modelCfg)

	var callOpts []option.RequestOption
	// SDK 默认要求 HTTPS；本地 HTTP 服务需要显式放行（仅允许 loopback）。
	if strings.HasPrefix(strings.ToLower(modelCfg.BaseURL), "http://") {
		callOpts = append(callOpts, option.WithUnsafeAllowHTTP())
	}
	callOpts = append(callOpts, option.WithRequestTimeout(60*time.Second))

	return &RerankService{
		client:   client,
		config:   RerankConfig{modelCfg: modelCfg},
		callOpts: callOpts,
	}
}

// rerankRequest /rerank 请求体（OpenRouter / Cohere 风格）。
type rerankRequest struct {
	Model     string   `json:"model"`
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	TopN      int      `json:"top_n,omitempty"`
}

// rerankResult 单条重排结果，index 指向请求 documents 中的下标。
type rerankResult struct {
	Index          int     `json:"index"`
	RelevanceScore float64 `json:"relevance_score"`
	Document       struct {
		Text string `json:"text"`
	} `json:"document"`
}

type rerankResponse struct {
	Results []rerankResult `json:"results"`
	Model   string         `json:"model"`
	Usage   struct {
		SearchUnits int `json:"search_units"`
		TotalTokens int `json:"total_tokens"`
	} `json:"usage"`
}

// Rerank 对候选文档进行重排序，按相关性从高到低返回全部候选。
func (s *RerankService) Rerank(ctx context.Context, query string, candidates []Chunk) ([]Chunk, error) {
	return s.rerank(ctx, query, candidates, 0)
}

// RerankTopN 只取相关性最高的 topN 条；topN <= 0 等价于 Rerank。
// 服务端截断可以少传结果、降低延迟，topN 超过候选数时自动收敛为候选数。
func (s *RerankService) RerankTopN(ctx context.Context, query string, candidates []Chunk, topN int) ([]Chunk, error) {
	return s.rerank(ctx, query, candidates, topN)
}

func (s *RerankService) rerank(ctx context.Context, query string, candidates []Chunk, topN int) ([]Chunk, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	if s.config.modelCfg.BaseURL == "" {
		return nil, fmt.Errorf("rerank base URL is not configured")
	}
	if s.config.modelCfg.Model == "" {
		return nil, fmt.Errorf("rerank model is not configured")
	}

	documents := make([]string, len(candidates))
	for i, c := range candidates {
		documents[i] = c.Content
	}
	req := rerankRequest{
		Model:     s.config.modelCfg.Model,
		Query:     query,
		Documents: documents,
	}
	if topN > 0 {
		req.TopN = topN
		if req.TopN > len(candidates) {
			req.TopN = len(candidates)
		}
	}

	// openai-go 没有 /rerank 资源，用通用 Post 打这个非标准端点，
	// 仍然复用 client 的 BaseURL、鉴权、自定义头、重试与超时配置。
	// 接收 []byte 后自行 Unmarshal：SDK 的结构体解码要求响应带
	// application/json 头，部分本地/第三方服务并不规范。
	var raw []byte
	if err := s.client.Post(ctx, "rerank", req, &raw, s.callOpts...); err != nil {
		return nil, fmt.Errorf("failed to call rerank API: %w", err)
	}
	var resp rerankResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("failed to decode rerank response: %w", err)
	}
	if len(resp.Results) == 0 {
		return nil, fmt.Errorf("rerank API returned no results")
	}

	// results 已按相关性降序；按 index 映射回原 Chunk，保留 Meta 信息。
	out := make([]Chunk, 0, len(resp.Results))
	seen := make(map[int]bool, len(resp.Results))
	for _, r := range resp.Results {
		if r.Index < 0 || r.Index >= len(candidates) {
			return nil, fmt.Errorf("rerank result index %d out of range", r.Index)
		}
		if seen[r.Index] {
			continue
		}
		seen[r.Index] = true
		out = append(out, candidates[r.Index])
	}
	return out, nil
}
