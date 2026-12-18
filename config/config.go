package config

import (
	"encoding/json"
	"fmt"
	"os"
)

type AppConfig struct {
	LLMProviders struct {
		FrontModel  ModelConfig `json:"front_model"`
		BackModel   ModelConfig `json:"back_model"`
		EmbedModel  ModelConfig `json:"embed_model"`
		RerankModel ModelConfig `json:"rerank_model"`
	} `json:"llm_providers"`

	// PGVector 对应 config.json 的 "pgvector" 段，由使用者自行填写。
	PGVector PGVectorConfig `json:"pgvector"`

	// RAG 索引与检索的运行参数，均可选，未填时由调用方使用默认值。
	RAG RAGConfig `json:"rag"`
}

// RAGConfig 索引与检索的运行参数。
//
// 这些值不属于数据库连接本身，但决定了怎么往 db 里写、写多少：
// ChunkerType 支持 "line" / "paragraph"，MaxLines / MaxChars 交给 rag.NewChunker
// 做默认值兜底；TopK 是语义搜索返回条数，Concurrency 是索引文件时的并发文件数。
type RAGConfig struct {
	ChunkerType string `json:"chunker_type"` // line / paragraph，默认 line
	MaxLines    int    `json:"max_lines"`
	MaxChars    int    `json:"max_chars"`
	TopK        int    `json:"top_k"`
	Concurrency int    `json:"concurrency"`
}

// PGVectorConfig pgvector 向量库连接配置。
//
// DSN 非空时优先使用，格式例如：
// "host=127.0.0.1 port=5432 user=postgres password=... dbname=babyagent sslmode=disable"
// 未填 DSN 时使用 Host/Port/User/Password/Database 分散字段，Port 为 0 按 5432 处理。
// Dimension 为 0 时由 db 包使用 rag.DefaultDimensions；它必须与 embed_model
// 实际输出的维度一致，否则写入时会报 dimension mismatch。
type PGVectorConfig struct {
	DSN      string `json:"dsn"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	Database string `json:"database"`

	Dimension int `json:"dimension"`
}

// DSNString 返回可直接传给 db.Config.DSN 的连接串。
func (c PGVectorConfig) DSNString() string {
	if c.DSN != "" {
		return c.DSN
	}
	port := c.Port
	if port <= 0 {
		port = 5432
	}
	return fmt.Sprintf(
		"host=%s port=%d user=%s password=%s dbname=%s sslmode=disable",
		c.Host, port, c.User, c.Password, c.Database,
	)
}

// IsConfigured 判断是否填了足以建立连接的配置。
func (c PGVectorConfig) IsConfigured() bool {
	return c.DSN != "" || (c.Host != "" && c.Database != "")
}

type ModelConfig struct {
	BaseURL string `json:"base_url"`
	ApiKey  string `json:"api_key"`
	Model   string `json:"model"`

	ContextWindow int `json:"context_window"`
	// ExtraBody is merged into every request body. It lets providers expose
	// non-standard switches (for example {"thinking": {"type": "disabled"}})
	// without teaching the rest of the code about vendor-specific fields.
	ExtraBody map[string]any `json:"extra_body,omitempty"`
}

func NewModelConfig() *ModelConfig {
	return &ModelConfig{
		BaseURL:       getEnvDefault("OPENAI_BASE_URL", "https://api.openai.com/v1"),
		ApiKey:        getEnvDefault("OPENAI_API_KEY", ""),
		Model:         getEnvDefault("OPENAI_MODEL", "gpt-5.2"),
		ContextWindow: 200000,
	}
}

func getEnvDefault(key, defaultValue string) string {
	// Empty values (e.g. `KEY=` in .env.example) intentionally fall back to the
	// default, so copying the example file and only filling the API key works.
	if value, ok := os.LookupEnv(key); ok && value != "" {
		return value
	}
	return defaultValue
}

func LoadAppConfig(path string) (AppConfig, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return AppConfig{}, err
	}
	var config AppConfig
	err = json.Unmarshal(content, &config)
	if err != nil {
		return AppConfig{}, err
	}
	return config, nil
}
