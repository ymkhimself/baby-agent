package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func execEdit(t *testing.T, path, before, after string, occurrence int) (string, error) {
	t.Helper()
	args, err := json.Marshal(EditToolParam{
		Path: path, Before: before, After: after, Occurrence: occurrence,
	})
	if err != nil {
		t.Fatal(err)
	}
	return NewEditTool().Execute(context.Background(), string(args))
}

// 场景 1：CRLF 文件 + LLM 传 LF + 手抄时行尾空格和空行数对不上（日志里的典型失败）
func TestEdit_CRLFAndLooseMatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "README.md")
	original := "## 项目结构\r\n\r\n```\r\n暂未完成   \r\n\r\n\r\n## 工具列表\r\n"
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	got, err := execEdit(t, path,
		"## 项目结构\n\n```\n暂未完成\n\n## 工具列表",
		"## 项目结构\n\n新的内容\n\n---", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	t.Logf("result: %s", got)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	gotContent := string(data)
	if !strings.Contains(gotContent, "新的内容") || strings.Contains(gotContent, "工具列表") {
		t.Fatalf("unexpected content: %q", gotContent)
	}
	if strings.Count(gotContent, "\n") != strings.Count(gotContent, "\r\n") {
		t.Fatalf("line endings should stay CRLF: %q", gotContent)
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("backup file should be cleaned up: %v", err)
	}
}

// 场景 2：真的抄错字时，错误信息要回显原文，让模型下一轮能照抄
func TestEdit_TypoGivesSuggestion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(path, []byte("line one\nkeep this line\nline three\n"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := execEdit(t, path, "keep ths line", "changed", 0)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "keep this line") {
		t.Fatalf("error should show the real text, got: %v", err)
	}
	t.Logf("error: %v", err)
}

// 场景 3：多处匹配时报错并给行号；用 occurrence 可以指定第几处
func TestEdit_Occurrence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.txt")
	original := "foo\nbar\nfoo\nbar\n"
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := execEdit(t, path, "foo", "FOO", 0)
	if err == nil || !strings.Contains(err.Error(), "line 1") || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("expected line numbers in error, got: %v", err)
	}
	t.Logf("error: %v", err)

	if _, err := execEdit(t, path, "foo", "FOO", 2); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "foo\nbar\nFOO\nbar\n" {
		t.Fatalf("unexpected content: %q", string(data))
	}
}

// 场景 4：空 after 表示删除
func TestEdit_Delete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.txt")
	if err := os.WriteFile(path, []byte("keep\nDELETE ME\nend\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := execEdit(t, path, "DELETE ME\n", "", 0); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "keep\nend\n" {
		t.Fatalf("unexpected content: %q", string(data))
	}
}

func TestEdit_DescriptionWarnsVerbatim(t *testing.T) {
	info := NewEditTool().Info()
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "VERBATIM") {
		t.Fatalf("tool description should warn about verbatim copying: %s", raw)
	}
}
