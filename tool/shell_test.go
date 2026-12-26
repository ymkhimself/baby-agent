package tool

import "testing"

func TestShellToolRegistration(t *testing.T) {
	for _, shell := range []ShellTool{NewLocalShellTool(), NewDockerShellTool("", t.TempDir())} {
		fn := shell.Info().OfFunction
		if shell.ToolName() != "shell" || fn == nil || fn.Function.Name != shell.ToolName() {
			t.Errorf("%T must register as shell", shell)
		}
	}
}
