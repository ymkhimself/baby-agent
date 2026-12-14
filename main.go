package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/joho/godotenv"
	"github.com/ymkhimself/baby-agent/tool"
)

func main() {
	_ = godotenv.Load()

	modelConfig := NewModelConfig()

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

	agent := NewAgent(modelConfig, CodingAgentSystemPrompt, []tool.Tool{
		tool.NewBashTool(),
		// tool.NewWriteTool(),
		// tool.NewReadTool(),
		// tool.NewEditTool(),
	}, mcpClients)

	log.SetOutput(io.Discard)
	p := tea.NewProgram(NewModel(agent, modelConfig.Model))
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "TUI failed: %v\n", err)
		os.Exit(1)
	}
}
