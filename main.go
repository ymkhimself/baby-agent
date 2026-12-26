package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/ymkhimself/baby-agent/config"
	ctxengine "github.com/ymkhimself/baby-agent/context"
	"github.com/ymkhimself/baby-agent/memory"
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
	mcpServerMap, err := LoadMcpServerConfig("mcp-server.json")
	if err != nil {
		fmt.Fprintf(os.Stderr, "load mcp-server.json: %v\n", err)
	}
	mcpClients := make([]*McpClient, 0)
	for name, serverConfig := range mcpServerMap {
		client := NewMcpToolProvider(name, serverConfig)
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

	shellTool, shellWarn := tool.CreateShellTool(util.GetWorkspaceDir())
	if shellWarn != nil {
		log.Printf("WARNING: %v", shellWarn)
	}

	systemPrompt := strings.ReplaceAll(CodingAgentSystemPrompt, "{shell}", shellTool.ShellDescription())
	agent := NewAgent(appConf.LLMProviders.FrontModel, systemPrompt, []tool.Tool{
		shellTool,
		tool.NewLoadStorageTool(store),
		&tool.LoadSkill{},
	}, mcpClients, contextEngine)

	gormDB, err := server.InitDB("babyagent.db")
	if err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer func() {
		if err := server.CloseDB(gormDB); err != nil {
			log.Printf("Failed to close database: %v", err)
		}
	}()

	s := server.NewServer(gormDB, agent)
	router := server.NewRouter(s)

	if err := router.Run(":8080"); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}
