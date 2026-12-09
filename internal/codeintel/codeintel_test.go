package codeintel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildRepoMapPageRankOrdersCoreFilesFirst(t *testing.T) {
	dir := t.TempDir()
	// core.go 被 a.go 与 b.go 共同引用，应排在 PageRank 前列
	mustWrite(t, filepath.Join(dir, "core.go"), `package demo

type Engine struct{}

func NewEngine() *Engine { return &Engine{} }
`)
	mustWrite(t, filepath.Join(dir, "a.go"), `package demo

func RunA() { _ = NewEngine() }
`)
	mustWrite(t, filepath.Join(dir, "b.go"), `package demo

func RunB() { _ = NewEngine() }
`)
	mustWrite(t, filepath.Join(dir, "ui.ts"), `export function renderDashboard(id: string) { return id }
export interface DashboardProps { id: string }
`)

	out, err := BuildRepoMap(dir, RepoMapOptions{MaxChars: 4000})
	if err != nil {
		t.Fatalf("BuildRepoMap 失败: %v", err)
	}
	if !strings.Contains(out, "core.go") || !strings.Contains(out, "NewEngine") || !strings.Contains(out, "renderDashboard") {
		t.Fatalf("Repo Map 缺少核心符号:\n%s", out)
	}
	// core.go 被 2 个文件引用，应排在 a.go 之前
	if strings.Index(out, "core.go") > strings.Index(out, "a.go") {
		t.Fatalf("被多处引用的 core.go 应排在 a.go 之前:\n%s", out)
	}
}

func mustWrite(t *testing.T, p, body string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
