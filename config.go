package main

import "os"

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
