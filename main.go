package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/joho/godotenv"
	"github.com/ymkhimself/baby-agent/config"
	ctxengine "github.com/ymkhimself/baby-agent/context"
	"github.com/ymkhimself/baby-agent/db"
	"github.com/ymkhimself/baby-agent/index"
	"github.com/ymkhimself/baby-agent/memory"
	"github.com/ymkhimself/baby-agent/rag"
	"github.com/ymkhimself/baby-agent/skill"
	"github.com/ymkhimself/baby-agent/storage"
	"github.com/ymkhimself/baby-agent/tool"
	"github.com/ymkhimself/baby-agent/util"
)

func main() {
	_ = godotenv.Load()

	// // RAG 链路的独立测试入口，不启动 TUI、不接入 agent。
	// // 用法：go run . rag-test [目录] [查询]
	// if len(os.Args) > 1 && os.Args[1] == "rag-test" {
	// 	if err := ragTestMain(); err != nil {
	// 		fmt.Fprintf(os.Stderr, "rag-test failed: %v\n", err)
	// 		os.Exit(1)
	// 	}
	// 	return
	// }

	appConf, err := config.LoadAppConfig("config.json")
	if err != nil {
		log.Fatalf("Failed to config.json: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	mcpServerMap, err := LoadMcpServerConfig("mcp-server.json")
	if err != nil {
		fmt.Fprintf(os.Stderr, "load mcp-server.json: %v\n", err)
	}
	mcpClients := make([]*McpClient, 0)
	for name, server := range mcpServerMap {
		client := NewMcpToolProvider(name, server)
		if err := client.RefreshTools(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "start MCP server %s: %v\n", name, err)
			_ = client.Close()
			continue
		}
		mcpClients = append(mcpClients, client)
	}
	cancel()
	defer func() {
		for _, client := range mcpClients {
			_ = client.Close()
		}
	}()

	// 创建上下文引擎和 policy
	store := storage.NewMemoryStorage()
	summarizer := ctxengine.NewLLMSummarizer(appConf.LLMProviders.BackModel, 200)

	policies := []ctxengine.Policy{
		ctxengine.NewOffloadPolicy(store, 0.4, 0, 100),
		ctxengine.NewSummaryPolicy(summarizer, 10, 20, 0.6),
		ctxengine.NewTruncatePolicy(0, 0.85),
	}

	homeStorage := storage.NewFileSystemStorage(filepath.Join(util.GetHomeDir(), ".babyagent"))
	workspaceStorage := storage.NewFileSystemStorage(filepath.Join(util.GetWorkspaceDir(), ".babyagent"))
	memoryUpdater := memory.NewLLMMemoryUpdater(appConf.LLMProviders.BackModel)
	multiLevelMemory, err := memory.NewMultiLevelMemory(homeStorage, workspaceStorage, memoryUpdater)
	if err != nil {
		log.Fatalf("Failed to create multi-level memory: %v", err)
	}
	skillManager := skill.NewManager()
	if err := skillManager.LoadAll(); err != nil {
		log.Printf("Failed to load skills: %v", err)
	}
	contextEngine := ctxengine.NewContextEngine(policies, multiLevelMemory, skillManager)

	confirmConfig := ToolConfirmConfig{
		RequireConfirmTools: map[string]bool{
			"bash": true, // bash 命令需要确认
		},
	}

	bashTool, bashWarn := tool.CreateBashTool(util.GetWorkspaceDir())
	if bashWarn != nil {
		log.Printf("WARNING: %v", bashWarn)
	}

	agent := NewAgent(appConf.LLMProviders.FrontModel, CodingAgentSystemPrompt, confirmConfig, []tool.Tool{
		bashTool,
		tool.NewLoadStorageTool(store),
		&tool.LoadSkill{},
	}, mcpClients, contextEngine)

	log.SetOutput(io.Discard)
	p := tea.NewProgram(NewModel(agent, appConf.LLMProviders.FrontModel.Model))
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "TUI failed: %v\n", err)
		os.Exit(1)
	}
}

const defaultRAGQuery = "索引器是如何跳过未修改文件的"

// ragTestMain 是测试用的 main 入口：只跑索引 + 语义搜索，不碰 agent。
func ragTestMain() error {

	rootPath := "/home/kk/workspace/kk-notes"
	if rootPath == "" {
		rootPath = "."
	}
	query := "基于 Kubernetes 的云原生 eBPF 程序编排框架 有啥要求呢"
	if query == "" {
		query = defaultRAGQuery
	}
	if len(os.Args) > 2 {
		rootPath = os.Args[2]
	}
	if len(os.Args) > 3 {
		query = os.Args[3]
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	return run(ctx, rootPath, query)
}

// run 索引 rootPath 下的文本文件，再对 query 做一次语义搜索并打印结果。
// 依赖全部从 config.json 构造，可直接放进任意测试用的 main() 里调用。
func run(ctx context.Context, rootPath, query string) error {
	appConf, err := config.LoadAppConfig("config.json")
	if err != nil {
		return fmt.Errorf("load config.json: %w", err)
	}
	if !appConf.PGVector.IsConfigured() {
		return fmt.Errorf(`pgvector 未配置：请在 config.json 的 "pgvector" 段填写 dsn 或 host/database`)
	}

	// 不向 embedding 服务传 dimensions，先探测实际输出维度，避免与建表维度不一致。
	embedService := rag.NewEmbeddingService(rag.NewEmbeddingConfig(appConf.LLMProviders.EmbedModel, appConf.PGVector.Dimension))
	probe, err := embedService.Embed(ctx, "dimension probe")
	if err != nil {
		return fmt.Errorf("probe embedding dimension: %w", err)
	}
	dimension := len(probe)
	if dimension == 0 {
		return fmt.Errorf("embedding service returned an empty vector")
	}
	if want := appConf.PGVector.Dimension; want > 0 && want != dimension {
		return fmt.Errorf(
			"config pgvector.dimension=%d, but embed_model returns %d dimensions; align them",
			want, dimension,
		)
	}

	store, err := db.NewPGVectorStore(db.Config{
		DSN:       appConf.PGVector.DSNString(),
		Dimension: dimension,
	})
	if err != nil {
		return fmt.Errorf("connect pgvector: %w", err)
	}
	defer store.Close()

	rerankService := rag.NewRerankService(appConf.LLMProviders.RerankModel)

	fmt.Printf("索引目录: %s\n查询: %s\n向量维度: %d\n\n", rootPath, query, dimension)
	return runWith(ctx, appConf.RAG, rootPath, query, store, *embedService, rerankService)
}

// runWith 是 run 的可注入版本，测试时可以用假服务和内存向量库跑通链路。
func runWith(
	ctx context.Context,
	ragCfg config.RAGConfig,
	rootPath, query string,
	store rag.VectorStore,
	embedService rag.EmbeddingService,
	rerankService rag.RerankServiceInterface,
) error {
	chunkerType := ragCfg.ChunkerType
	if chunkerType == "" {
		chunkerType = rag.ChunkerTypeLine
	}
	concurrency := ragCfg.Concurrency
	if concurrency <= 0 {
		concurrency = 4
	}
	topK := ragCfg.TopK
	if topK <= 0 {
		topK = 5
	}

	indexer := index.NewIndexer(index.IndexerConfig{
		RootPath:    rootPath,
		ChunkerType: chunkerType,
		MaxLines:    ragCfg.MaxLines,
		MaxChars:    ragCfg.MaxChars,
	}, store, embedService)

	result, err := indexer.IndexConcurrent(ctx, concurrency)
	if err != nil {
		return fmt.Errorf("index failed: %w", err)
	}
	fmt.Printf(
		"索引完成: 总文件 %d / 成功 %d / 跳过 %d / 重建 %d / 失败 %d / chunk %d / 耗时 %s\n",
		result.TotalFiles, result.SuccessFiles, result.SkippedFiles,
		result.ReindexedFiles, result.FailedFiles, result.TotalChunks, result.Duration,
	)
	for _, e := range result.Errors {
		fmt.Printf("  索引错误: %v\n", e)
	}
	if result.TotalChunks == 0 {
		return fmt.Errorf("没有产出任何 chunk，检查索引目录 %q", rootPath)
	}

	searchTool := tool.NewSemanticSearchTool(embedService, store, rerankService)
	args, err := json.Marshal(map[string]any{"query": query, "top_k": topK})
	if err != nil {
		return err
	}
	out, err := searchTool.Execute(ctx, string(args))
	if err != nil {
		return fmt.Errorf("semantic search failed: %w", err)
	}
	fmt.Println("\n" + out)
	return nil
}
