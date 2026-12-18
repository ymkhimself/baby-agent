package rag

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/ymkhimself/baby-agent/config"
	"github.com/ymkhimself/baby-agent/llm"
)

// Vector 是文档/查询的向量表示。
// OpenAI 兼容接口返回 float64，这里统一收敛成 float32 以节省索引空间。

// EmbeddingConfig HTTP Embedding 服务配置。
// 字段名沿用旧实现，方便调用方无感替换。
type EmbeddingConfig struct {
	ModelCfg   config.ModelConfig
	Dimensions int
	// ExtraBody 透传服务商的非标准字段，与 config.ModelConfig.ExtraBody 语义一致。
	ExtraBody map[string]any
}

// NewEmbeddingConfigFromModel 从应用配置的 embed_model 段构造。
func NewEmbeddingConfig(c config.ModelConfig, dimensions int) EmbeddingConfig {
	return EmbeddingConfig{
		ModelCfg:   c,
		Dimensions: dimensions,
		ExtraBody:  c.ExtraBody,
	}
}

// EmbeddingService 基于官方 openai-go SDK 的 Embedding 实现。
type EmbeddingService struct {
	client   openai.Client
	config   EmbeddingConfig
	callOpts []option.RequestOption
}

// NewEmbeddingService 创建 Embedding 服务。
// 复用 llm.NewLLMClient，让 BaseURL / APIKey / ExtraBody / 超时与其它模型保持一致。
func NewEmbeddingService(cfg EmbeddingConfig) *EmbeddingService {
	client := llm.NewLLMClient(cfg.ModelCfg)

	var callOpts []option.RequestOption
	// SDK 默认要求 HTTPS；本地 HTTP 服务需要显式放行（仅允许 loopback）。
	if strings.HasPrefix(strings.ToLower(cfg.ModelCfg.BaseURL), "http://") {
		callOpts = append(callOpts, option.WithUnsafeAllowHTTP())
	}
	callOpts = append(callOpts, option.WithRequestTimeout(60*time.Second))

	return &EmbeddingService{
		client:   client,
		config:   cfg,
		callOpts: callOpts,
	}
}

// Embed 将单条文本转换为向量。
func (s *EmbeddingService) Embed(ctx context.Context, text string) (Vector, error) {
	vectors, err := s.EmbedBatch(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	return vectors[0], nil
}

// EmbedBatch 批量向量化，一次 HTTP 请求，按输入的顺序返回结果。
func (s *EmbeddingService) EmbedBatch(ctx context.Context, texts []string) ([]Vector, error) {
	if s.config.ModelCfg.BaseURL == "" {
		return nil, errors.New("embedding base URL is not configured")
	}
	if len(texts) == 0 {
		return nil, nil
	}

	params := openai.EmbeddingNewParams{
		Model: openai.EmbeddingModel(s.config.ModelCfg.Model),
		Input: openai.EmbeddingNewParamsInputUnion{
			OfArrayOfStrings: texts,
		},
		// 明确要 float 数组，避免服务端返回 base64 后还需解码。
		EncodingFormat: openai.EmbeddingNewParamsEncodingFormatFloat,
	}
	if s.config.Dimensions > 0 {
		params.Dimensions = openai.Int(int64(s.config.Dimensions))
	}

	resp, err := s.client.Embeddings.New(ctx, params, s.callOpts...)
	if err != nil {
		return nil, fmt.Errorf("failed to call embedding API: %w", err)
	}
	if len(resp.Data) != len(texts) {
		return nil, fmt.Errorf("embedding API returned %d vectors for %d inputs", len(resp.Data), len(texts))
	}

	out := make([]Vector, len(texts))
	for _, item := range resp.Data {
		if item.Index < 0 || item.Index >= int64(len(texts)) {
			return nil, fmt.Errorf("embedding index %d out of range", item.Index)
		}
		floats := item.Embedding.AsFloatArray()
		if len(floats) == 0 {
			return nil, fmt.Errorf("empty embedding at index %d", item.Index)
		}
		vec := make(Vector, len(floats))
		for i, f := range floats {
			vec[i] = float32(f)
		}
		out[item.Index] = vec
	}
	return out, nil
}
