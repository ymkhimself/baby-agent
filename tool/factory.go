package tool

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

func checkDockerAvailable() bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "ps")
	err := cmd.Run()
	return err == nil
}

type ShellTool interface {
	Tool
	ShellDescription() string
}

func CreateShellTool(workspaceDir string) (ShellTool, error) {
	if !checkDockerAvailable() {
		return NewLocalShellTool(), errors.New("docker unavailable; falling back to host shell (no sandbox isolation)")
	}
	if workspaceDir == "" {
		return NewLocalShellTool(), errors.New("workspace dir is empty; falling back to host shell (no sandbox isolation)")
	}
	return NewDockerShellTool("", workspaceDir), nil
}
