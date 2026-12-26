package tool

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/shared"
)

const (
	DefaultSandboxContainer = "babyagent-sandbox"
	DefaultSandboxImage     = "alpine:3.19"
)

var invalidContainerChars = regexp.MustCompile(`[^a-z0-9_.-]+`)

func generateContainerName(workspaceDir string) string {
	abs, err := filepath.Abs(workspaceDir)
	if err != nil {
		abs = workspaceDir
	}
	projectName := strings.ToLower(filepath.Base(abs))
	projectName = invalidContainerChars.ReplaceAllString(projectName, "-")
	projectName = strings.Trim(projectName, "-_.")
	if projectName == "" || projectName == "." {
		projectName = "workspace"
	}

	sum := sha256.Sum256([]byte(abs))
	return fmt.Sprintf("%s-%s-%x", DefaultSandboxContainer, projectName, sum[:4])
}

type DockerShellTool struct {
	containerName string
	image         string
	workspaceDir  string

	mu      sync.Mutex
	started bool
}

func NewDockerShellTool(containerName, workspaceDir string) *DockerShellTool {
	if containerName == "" {
		containerName = generateContainerName(workspaceDir)
	}
	return &DockerShellTool{
		containerName: containerName,
		image:         DefaultSandboxImage,
		workspaceDir:  workspaceDir,
	}
}

func (t *DockerShellTool) ShellDescription() string {
	return "Commands run in Alpine Linux sh inside Docker. Use POSIX sh syntax and Linux paths. The host workspace is mounted read-write at /workspace."
}

func (t *DockerShellTool) Info() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        string(AgentToolShell),
		Description: openai.String(t.ShellDescription()),
		Parameters: openai.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The sh command to execute in the sandbox",
				},
			},
			"required": []string{"command"},
		},
	})
}

func (t *DockerShellTool) ToolName() string {
	return AgentToolShell
}

func (t *DockerShellTool) Execute(ctx context.Context, argumentsInJSON string) (string, error) {
	p := ShellToolParam{}
	err := json.Unmarshal([]byte(argumentsInJSON), &p)
	if err != nil {
		return "", err
	}
	if err := t.ensureStarted(ctx); err != nil {
		return "", fmt.Errorf("failed to start sandbox container: %w", err)
	}

	cmd := exec.CommandContext(ctx, "docker", "exec", t.containerName, "sh", "-c", p.Command)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return string(output), fmt.Errorf("docker exec failed: %w", err)
	}
	return string(output), nil
}

func (t *DockerShellTool) ensureStarted(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.started {
		return nil
	}
	if err := t.ensureSandboxContainer(ctx); err != nil {
		return err
	}
	t.started = true
	return nil
}
func (t *DockerShellTool) ensureSandboxContainer(ctx context.Context) error {
	startCmd := exec.CommandContext(ctx, "docker", "start", t.containerName)
	if startCmd.Run() == nil {
		return nil
	}
	createCmd := exec.CommandContext(ctx, "docker", "run", "-d",
		"--name", t.containerName,
		"--restart", "unless-stopped",
		"-v", t.workspaceDir+":/workspace:rw",
		"-w", "/workspace",
		t.image,
		"sleep", "infinity")
	output, err := createCmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to create sandbox container: %s: %w", string(output), err)
	}
	return nil
}
