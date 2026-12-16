package llm

import (
	"sort"
	"time"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/ymkhimself/baby-agent/config"
)

func NewLLMClient(modelConfig config.ModelConfig) openai.Client {
	opts := []option.RequestOption{
		option.WithBaseURL(modelConfig.BaseURL),
		option.WithAPIKey(modelConfig.ApiKey),
		option.WithRequestTimeout(2 * time.Minute),
		option.WithHeader("X-Title", "BabyAgent"),
		option.WithHeader("HTTP-Referer", "https://github.com/ymkhimself/baby-agent"),
	}

	keys := make([]string, 0, len(modelConfig.ExtraBody))
	for k := range modelConfig.ExtraBody {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		opts = append(opts, option.WithJSONSet(k, modelConfig.ExtraBody[k]))
	}

	return openai.NewClient(opts...)
}