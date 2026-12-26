package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/shared"
)

type LocalShellTool struct{}

func NewLocalShellTool() *LocalShellTool {
	return &LocalShellTool{}
}

type ShellToolParam struct {
	Command string `json:"command"`
}

func (t *LocalShellTool) ToolName() string {
	return AgentToolShell
}

func (t *LocalShellTool) ShellDescription() string {
	if runtime.GOOS == "windows" {
		return "Commands run directly on the Windows host in PowerShell 7 (pwsh.exe), without sandbox isolation. Use PowerShell 7 syntax such as Get-ChildItem -Force and $env:PATH. Pipeline chains with && and || are supported."
	}
	return "Commands run directly on the host in POSIX sh, without sandbox isolation. Use POSIX shell syntax."
}

func (t *LocalShellTool) Info() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        string(AgentToolShell),
		Description: openai.String(t.ShellDescription()),
		Parameters: openai.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The command to execute in the configured shell",
				},
			},
			"required": []string{"command"},
		},
	})
}

func (t *LocalShellTool) Execute(ctx context.Context, argumentsInJSON string) (string, error) {
	p := ShellToolParam{}
	err := json.Unmarshal([]byte(argumentsInJSON), &p)
	if err != nil {
		return "", err
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		const requirePS7 = "if ($PSVersionTable.PSVersion.Major -ne 7) { throw 'PowerShell 7 is required' }\n"
		cmd = exec.CommandContext(ctx, "pwsh.exe", "-NoLogo", "-NoProfile", "-NonInteractive",
			"-Command", requirePS7+p.Command)
	} else {
		// Linux/macOS: use POSIX sh (more universal than assuming bash exists)
		cmd = exec.CommandContext(ctx, "sh", "-c", p.Command)
	}

	output, err := cmd.CombinedOutput()
	if err != nil {
		// Return stdout/stderr even on failure: the model needs the compiler or
		// shell message to fix its next attempt.
		return string(output), fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
	}
	return string(output), nil
}
