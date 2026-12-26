package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/ymkhimself/baby-agent/agent"
	"github.com/ymkhimself/baby-agent/config"
	ctxengine "github.com/ymkhimself/baby-agent/context"
	"github.com/ymkhimself/baby-agent/mcp"
	"github.com/ymkhimself/baby-agent/memory"
	"github.com/ymkhimself/baby-agent/observe"
	"github.com/ymkhimself/baby-agent/server"
	"github.com/ymkhimself/baby-agent/skill"
	"github.com/ymkhimself/baby-agent/storage"
	"github.com/ymkhimself/baby-agent/tool"
	"github.com/ymkhimself/baby-agent/util"
)

func main() {
	_ = godotenv.Load()

	appConf, err := config.LoadAppConfig("config.json")
	if err != nil {
		log.Fatalf("Failed to config.json: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	mcpServerMap, err := mcp.LoadServerConfig("mcp-server.json")
	if err != nil {
		fmt.Fprintf(os.Stderr, "load mcp-server.json: %v\n", err)
	}
	providers := make([]agent.ToolProvider, 0, len(mcpServerMap))
	for name, serverConfig := range mcpServerMap {
		client := mcp.NewClient(name, serverConfig)
		if err := client.RefreshTools(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "start MCP server %s: %v\n", name, err)
			_ = client.Close()
			continue
		}
		defer client.Close()
		providers = append(providers, client)
	}
	cancel()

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

	shellTool, shellWarn := tool.CreateShellTool(util.GetWorkspaceDir())
	if shellWarn != nil {
		log.Printf("WARNING: %v", shellWarn)
	}

	shutdown, err := observe.InitTracer(context.Background(), "baby-agent")
	if err != nil {
		log.Fatalf("init tracer: %v", err)
	}
	defer func() {
		flushCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := shutdown(flushCtx); err != nil {
			log.Printf("shutdown tracer: %v", err)
		}
	}()
	metrics := observe.NewMetrics(prometheus.DefaultRegisterer)
	systemPrompt := strings.ReplaceAll(agent.CodingAgentSystemPrompt, "{shell}", shellTool.ShellDescription())
	runner := agent.New(appConf.LLMProviders.FrontModel, systemPrompt, []tool.Tool{
		shellTool,
		tool.NewLoadStorageTool(store),
		&tool.LoadSkill{},
	}, providers, contextEngine, metrics)

	gormDB, err := server.InitDB("babyagent.db")
	if err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer func() {
		if err := server.CloseDB(gormDB); err != nil {
			log.Printf("Failed to close database: %v", err)
		}
	}()

	s := server.NewServer(gormDB, runner)
	router := server.NewRouter(s, metrics)
	stopCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: ":8080", Handler: router}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("Server failed: %v", err)
		}
	case <-stopCtx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("shutdown server: %v", err)
		}
	}
}
