package main

import (
	"testing"

	"github.com/ymkhimself/baby-agent/config"
)

func TestMockCases(t *testing.T) {
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			r := evaluate(c, mockClient(c.script), config.ModelConfig{Model: "mock"})
			if !r.Passed || r.Loops != len(c.script) {
				t.Fatalf("unexpected result: %+v", r)
			}
		})
	}
}

func TestRejectWriteBeforeRead(t *testing.T) {
	c := cases[2]
	// 结果和回答都正确，仍然应当发现模型漏掉了写入前的读取。
	r := evaluate(c, mockClient(c.script[1:]), config.ModelConfig{Model: "mock"})
	if r.Passed || len(r.Failures) != 1 || r.Failures[0] != "预期工具顺序 [read write]" {
		t.Fatalf("unexpected result: %+v", r)
	}
}
