package main

import (
	"context"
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
	"github.com/ymkhimself/baby-agent/memory"
	"github.com/ymkhimself/baby-agent/storage"
	"github.com/ymkhimself/baby-agent/tool"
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
	
	homeStorage := storage.NewFileSystemStorage(filepath.Join(GetHomeDir(), ".babyagent"))
	workspaceStorage := storage.NewFileSystemStorage(filepath.Join(GetWorkspaceDir(), ".babyagent"))
	memoryUpdater := memory.NewLLMMemoryUpdater(appConf.LLMProviders.BackModel)
	multiLevelMemory, err := memory.NewMultiLevelMemory(homeStorage, workspaceStorage, memoryUpdater)
	contextEngine := ctxengine.NewContextEngine(policies, multiLevelMemory)
	agent := NewAgent(appConf.LLMProviders.FrontModel, CodingAgentSystemPrompt, []tool.Tool{
		tool.NewBashTool(),
		// tool.NewWriteTool(),
		// tool.NewReadTool(),
		// tool.NewEditTool(),
		tool.NewLoadStorageTool(store),
	}, mcpClients, contextEngine)

	log.SetOutput(io.Discard)
	p := tea.NewProgram(NewModel(agent, appConf.LLMProviders.FrontModel.Model))
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "TUI failed: %v\n", err)
		os.Exit(1)
	}
}