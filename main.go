package main

import (
	"context"
	"log"

	"github.com/joho/godotenv"
	"github.com/ymkhimself/baby-agent/tool"
)

func main() {
	_ = godotenv.Load()

	query := "帮我做一下修改，我要求README.md这个文件的项目结构部分改成: 暂时没有项目结构，后续添加"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	modelConfig := NewModelConfig()
	agent := NewAgent(modelConfig, CodingAgentSystemPrompt, []tool.Tool{
		tool.NewBashTool(),
		tool.NewWriteTool(),
		tool.NewReadTool(),
		tool.NewEditTool(),
	})
	result, err := agent.Run(ctx, query)
	if err != nil {
		log.Printf("agent run error:%v", err)
		return
	}
	log.Printf("agent result:%v", result)

}
