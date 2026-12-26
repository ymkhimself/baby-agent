package tool

import (
	"context"
	"strings"
	"testing"
)

func TestWindowsPowerShell7(t *testing.T) {
	shell := NewLocalShellTool()
	out, err := shell.Execute(context.Background(), `{"command":"Write-Output $PSVersionTable.PSVersion.Major && Write-Output '中文'"}`)
	if err != nil || strings.Join(strings.Fields(out), " ") != "7 中文" {
		t.Fatalf("PowerShell output = %q, error = %v", out, err)
	}
	out, err = shell.Execute(context.Background(), `{"command":"Write-Output 'failed'; exit 3"}`)
	if err == nil || !strings.Contains(out, "failed") {
		t.Fatalf("expected failure with output, got %q, %v", out, err)
	}
}
