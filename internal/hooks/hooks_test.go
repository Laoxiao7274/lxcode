package hooks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunnerPreToolBlockAndPostFeedback(t *testing.T) {
	dir := t.TempDir()
	hookDir := filepath.Join(dir, ".lxcode")
	if err := os.MkdirAll(hookDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := `{
		"PreToolUse": [
			{"matcher": "bash", "command": "echo forbidden-command 1>&2 && exit 2", "timeoutSec": 5}
		],
		"PostToolUse": [
			{"matcher": "edit|write_file", "command": "echo lint-ok-from-hook", "timeoutSec": 5}
		]
	}`
	if err := os.WriteFile(filepath.Join(hookDir, "hooks.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}

	r := NewRunner("")
	// PreToolUse 命中 bash → exit 2 硬拦截
	res := r.Run(context.Background(), Payload{
		Event:    EventPreToolUse,
		WorkDir:  dir,
		ToolName: "bash",
	})
	if !res.Blocked || !strings.Contains(res.Reason, "forbidden-command") {
		t.Fatalf("PreToolUse 应拦截 bash: %+v", res)
	}

	// PreToolUse 未命中 read_file → 放行
	okRes := r.Run(context.Background(), Payload{
		Event:    EventPreToolUse,
		WorkDir:  dir,
		ToolName: "read_file",
	})
	if okRes.Blocked {
		t.Fatalf("read_file 不应被 bash 规则拦截: %+v", okRes)
	}

	// PostToolUse 命中 edit + 内置 PostEditHook 诊断回调
	r.RegisterPostEdit(func(_ context.Context, _ string, fp string) string {
		if strings.HasSuffix(fp, "demo.go") {
			return "[实时诊断] demo.go:12 undefined: foo"
		}
		return ""
	})
	postRes := r.Run(context.Background(), Payload{
		Event:     EventPostToolUse,
		WorkDir:   dir,
		ToolName:  "edit",
		Arguments: `{"path":"demo.go"}`,
	})
	if !strings.Contains(postRes.Feedback, "lint-ok-from-hook") || !strings.Contains(postRes.Feedback, "undefined: foo") {
		t.Fatalf("PostToolUse 应同时合并外部 Hook 与内置诊断反馈: %q", postRes.Feedback)
	}
}
