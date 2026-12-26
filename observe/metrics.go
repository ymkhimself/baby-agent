// Adapted from study-baby-agent/ch11 for baby-agent (Apache-2.0).
package observe

import (
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics 汇集 /metrics 暴露的 HTTP、模型和工具指标。
// Counter 记录进程启动以来的累计值，Gauge 记录可增可减的当前值，
// Histogram 按区间统计样本分布。带 Vec 的类型为每组标签值分别维护一份指标。
type Metrics struct {
	// Requests 累计已处理的 HTTP 请求数，按请求方法、路由模板和 HTTP 状态码分组。
	// route 使用模板（如 /api/trace/:trace_id），未匹配路由时为 unmatched。
	Requests *prometheus.CounterVec

	// InFlight 当前正在处理的 HTTP 请求数。请求进入时加一，退出时减一。
	// SSE 连接在流式响应结束前一直计入并发数。
	InFlight prometheus.Gauge

	// Duration 记录 HTTP 请求处理耗时分布（秒），标签与 Requests 相同。
	// 对 SSE 请求，计时覆盖整个流式响应过程，包括多轮模型和工具调用。
	Duration *prometheus.HistogramVec

	// FirstToken 按 model 统计每次模型调用的首 Token 延迟分布（秒）。
	// 收到首个包含正文、推理内容或工具调用的流式片段时停止计时，跳过空片段。
	FirstToken *prometheus.HistogramVec

	// Tokens 累计模型返回的用量，按 model 和 type 分组。
	// prompt 表示输入 Token，completion 表示输出 Token，一轮对话中的多次调用分别累加。
	Tokens *prometheus.CounterVec

	// TokensPerSec 按 model 统计每次调用的平均输出速度分布（Token/秒）。
	// 用输出 Token 数除以流式生成秒数，通常扣除等待首 Token 的时间。
	TokensPerSec *prometheus.HistogramVec

	// ToolCalls 累计工具调用次数，按工具名 tool 和执行结果 status（ok 或 error）分组。
	// 找不到的工具统一标为 unknown，避免模型生成的任意名称产生大量时间序列。
	ToolCalls *prometheus.CounterVec

	// ToolDuration 记录单次工具查找和执行的耗时分布（秒），标签与 ToolCalls 相同。
	// 包含失败的调用，不含模型决定调用工具或分析工具结果的时间。
	ToolDuration *prometheus.HistogramVec
}

// NewMetrics 创建并注册指标。Buckets 指定直方图各桶的上界，桶计数是累积的。
// 例如耗时 0.3 秒的请求会计入上界为 0.5 秒及以上的所有桶。
func NewMetrics(registerer prometheus.Registerer) *Metrics {
	m := &Metrics{
		Requests:     prometheus.NewCounterVec(prometheus.CounterOpts{Name: "babyagent_http_requests_total", Help: "HTTP requests by method, route and status."}, []string{"method", "route", "status"}),
		InFlight:     prometheus.NewGauge(prometheus.GaugeOpts{Name: "babyagent_http_in_flight_requests", Help: "HTTP requests currently in flight."}),
		Duration:     prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "babyagent_http_request_duration_seconds", Help: "End-to-end HTTP request duration.", Buckets: []float64{.1, .5, 1, 3, 5, 10, 30, 60, 120, 300}}, []string{"method", "route", "status"}),
		FirstToken:   prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "babyagent_llm_first_token_duration_seconds", Help: "Time from LLM request to its first streamed token.", Buckets: []float64{.1, .5, 1, 3, 5, 10, 30}}, []string{"model"}),
		Tokens:       prometheus.NewCounterVec(prometheus.CounterOpts{Name: "babyagent_llm_tokens_total", Help: "LLM tokens consumed."}, []string{"model", "type"}),
		TokensPerSec: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "babyagent_llm_completion_tokens_per_second", Help: "Completion generation rate.", Buckets: []float64{1, 5, 10, 20, 40, 80, 160}}, []string{"model"}),
		ToolCalls:    prometheus.NewCounterVec(prometheus.CounterOpts{Name: "babyagent_tool_calls_total", Help: "Tool executions by outcome."}, []string{"tool", "status"}),
		ToolDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "babyagent_tool_duration_seconds", Help: "Tool execution duration.", Buckets: []float64{.01, .1, .5, 1, 3, 10, 30, 60}}, []string{"tool", "status"}),
	}
	registerer.MustRegister(m.Requests, m.InFlight, m.Duration, m.FirstToken, m.Tokens, m.TokensPerSec, m.ToolCalls, m.ToolDuration)
	return m
}

// ObserveLLM 在一次模型调用结束时记录延迟、用量和生成速度。
// 未观测到首 Token 时，firstToken 为零，调用方将总耗时作为 streaming 传入。
func (m *Metrics) ObserveLLM(model string, firstToken, streaming time.Duration, promptTokens, completionTokens int64) {
	if firstToken > 0 {
		m.FirstToken.WithLabelValues(model).Observe(firstToken.Seconds())
	}
	m.Tokens.WithLabelValues(model, "prompt").Add(float64(promptTokens))
	m.Tokens.WithLabelValues(model, "completion").Add(float64(completionTokens))
	// 没有有效生成时长或输出用量时，跳过速度样本，避免除零或误记为零速。
	if streaming > 0 && completionTokens > 0 {
		m.TokensPerSec.WithLabelValues(model).Observe(float64(completionTokens) / streaming.Seconds())
	}
}

func statusCode(code int) string { return strconv.Itoa(code) }
