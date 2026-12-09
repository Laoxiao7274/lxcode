package project

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEphemeralWorktreeCleanMergeAndConflictPreservation(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	if _, err := gitOutputCtx(ctx, repo, "init"); err != nil {
		t.Skipf("git 不可用: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gitOutputCtx(ctx, repo, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitOutputCtx(ctx, repo, "-c", "user.name=test", "-c", "user.email=test@local", "commit", "-m", "init"); err != nil {
		t.Fatal(err)
	}

	// 1. 干净合回（修改已有文件 + 新建文件）
	wt, err := CreateEphemeralWorktree(ctx, repo, "clean-1")
	if err != nil {
		t.Fatalf("CreateEphemeralWorktree 失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "hello.txt"), []byte("line1\nline2-edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "added.txt"), []byte("new-file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := wt.CollectAndMergeBack(ctx)
	if !rep.Merged || rep.Conflict {
		t.Fatalf("应干净合回主工作区: %+v", rep)
	}
	got, _ := os.ReadFile(filepath.Join(repo, "hello.txt"))
	if strings.ReplaceAll(string(got), "\r\n", "\n") != "line1\nline2-edited\n" {
		t.Fatalf("主工作区文件内容未同步: %q", string(got))
	}
	gotAdded, _ := os.ReadFile(filepath.Join(repo, "added.txt"))
	if strings.ReplaceAll(string(gotAdded), "\r\n", "\n") != "new-file\n" {
		t.Fatalf("主工作区新建文件未同步: %q", string(gotAdded))
	}

	// 2. 冲突保护：主工作区与 worktree 同时改同一行 → 保留快照分支，不写脏主工作区
	if _, err := gitOutputCtx(ctx, repo, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitOutputCtx(ctx, repo, "-c", "user.name=test", "-c", "user.email=test@local", "commit", "-m", "base2"); err != nil {
		t.Fatal(err)
	}
	wt2, err := CreateEphemeralWorktree(ctx, repo, "conflict-1")
	if err != nil {
		t.Fatalf("CreateEphemeralWorktree 2 失败: %v", err)
	}
	_ = os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("main-change\nline2-edited\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wt2.Path, "hello.txt"), []byte("wt-change\nline2-edited\n"), 0o644)
	rep2 := wt2.CollectAndMergeBack(ctx)
	if !rep2.Conflict || !strings.HasPrefix(rep2.Branch, "lxcode-wt/") {
		t.Fatalf("冲突场景应保留分支并报告 Conflict: %+v", rep2)
	}
}
