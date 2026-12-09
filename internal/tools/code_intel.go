package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/moyunteng/lxcode/internal/codeintel"
)

const (
	RepoMapToolName   = "repo_map"
	CodeIntelToolName = "code_intel"
)

func repoMapDef() *Def {
	return &Def{
		Name: RepoMapToolName,
		Description: "生成当前代码仓库的结构骨架地图（按 AST/符号引用图的 PageRank 中心度排序，增量 mtime 缓存、零向量库）。" +
			"初探大型代码库或梳理模块依赖时优先调用一次，即可看清最核心文件与关键函数/类型签名，大幅减少盲目 grep。",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"sub_path": { "type": "string", "description": "可选：只扫描指定子目录（相对项目根，如 \"internal/agent\" 或 \"frontend/src\"）" },
				"focus_files": { "type": "array", "items": { "type": "string" }, "description": "可选：优先加权的相关文件路径，PageRank 会围绕这些文件聚焦" },
				"max_chars": { "type": "integer", "description": "可选：输出字符上限（默认 6000，上限 24000）" }
			}
		}`),
		Risk:    RiskLow,
		Mutates: false,
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				SubPath    string   `json:"sub_path"`
				FocusFiles []string `json:"focus_files"`
				MaxChars   int      `json:"max_chars"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			wd := WorkDir(ctx)
			if wd == "" {
				return "", fmt.Errorf("当前会话未绑定工作目录，无法生成 Repo Map")
			}
			return codeintel.BuildRepoMap(wd, codeintel.RepoMapOptions{
				SubPath:    p.SubPath,
				FocusFiles: p.FocusFiles,
				MaxChars:   p.MaxChars,
			})
		},
	}
}

func codeIntelDef(r *Registry) *Def {
	return &Def{
		Name: CodeIntelToolName,
		Description: "通过本地 LSP 语言服务器（gopls / typescript-language-server / pyright / rust-analyzer）执行精确代码结构分析：" +
			"definition（跳定义）、references（查全部精确引用）、hover（查类型与文档）、symbols（文件符号树）、workspace_symbols（工作区符号搜）、diagnostics（实时编译诊断）。" +
			"做跨文件重构、改函数签名或查编译错误时优先于盲目 grep。",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": { "type": "string", "enum": ["definition", "references", "hover", "symbols", "workspace_symbols", "diagnostics"], "description": "要执行的 LSP 能力" },
				"file": { "type": "string", "description": "目标文件路径（相对工作目录或绝对路径；除 workspace_symbols 外必填）" },
				"line": { "type": "integer", "description": "1-based 行号（definition/references/hover 必填）" },
				"col": { "type": "integer", "description": "1-based 列号（definition/references/hover 必填）" },
				"query": { "type": "string", "description": "符号搜索词（仅 workspace_symbols 使用）" }
			},
			"required": ["action"]
		}`),
		Risk:    RiskLow,
		Mutates: false,
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Action string `json:"action"`
				File   string `json:"file"`
				Line   int    `json:"line"`
				Col    int    `json:"col"`
				Query  string `json:"query"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			wd := WorkDir(ctx)
			if wd == "" {
				return "", fmt.Errorf("当前会话未绑定工作目录，无法运行 LSP")
			}
			mgr := r.getLSPManager()
			if mgr == nil {
				return "", fmt.Errorf("LSP 管理器未装配")
			}
			p.Action = strings.TrimSpace(p.Action)
			if (p.Action == "definition" || p.Action == "references" || p.Action == "hover") && (p.File == "" || p.Line <= 0) {
				return "", fmt.Errorf("%s 需要提供 file 与 1-based line（及可选 col）", p.Action)
			}
			if p.Col <= 0 {
				p.Col = 1
			}
			return mgr.Query(ctx, wd, p.Action, p.File, p.Line, p.Col, p.Query)
		},
	}
}
