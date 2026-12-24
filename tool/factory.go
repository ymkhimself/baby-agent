package tool

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

func checkDockerAvaliable() bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "ps")
	err := cmd.Run()
	return err == nil
}

func CreateBashTool(workspaceDir string) (Tool, error) {
	if !checkDockerAvaliable() {
		return NewBashTool(), errors.New("docker unavailable; falling back to host bash (no sandbox isolation)")
	}
	if workspaceDir == "" {
		return NewBashTool(), errors.New("workspace dir is empty; falling back to host bash (no sandbox isolation)")
	}
	return NewDockerBashTool("", workspaceDir), nil
}
