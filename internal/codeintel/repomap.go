// Package codeintel 提供零外部向量库、零 CGO 的代码结构智能：
//  1. Tree/AST + PageRank Repo Map（repomap.go）：按文件引用关系排序核心文件与符号签名，
//     为大模型提供约 1.5k token 的高密度仓库骨架地图（增量 mtime 缓存）；
//  2. 原生 LSP 客户端桥接（lsp.go）：直连本机 gopls / typescript-language-server /
//     pyright / rust-analyzer，提供精确的定义跳转、引用查找、符号列表与改后即时诊断。
package codeintel

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
)

const (
	maxRepoMapFiles     = 1500
	maxRepoMapFileBytes = 256 * 1024
	defaultRepoMapChars = 6000
	maxRepoMapChars     = 24000
)

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, "out": true, "target": true, "release": true,
	".gradle": true, ".idea": true, ".vscode": true, "__pycache__": true,
	".next": true, ".nuxt": true, ".cache": true, "bin": true,
	"win-unpacked": true, ".venv": true, "venv": true,
	"renderer": true, "testdata": true, "assets": true,
	".lxcode": true, "coverage": true, "downloads": true,
}

type fileIndex struct {
	mtimeNano int64
	size      int64
	defs      []symbolDef
	refs      map[string]struct{}
}

type symbolDef struct {
	name string
	sig  string
	line int
}

var (
	repoCacheMu sync.RWMutex
	repoCache   = map[string]fileIndex{}
)

// RepoMapOptions 控制 Repo Map 的聚焦范围与输出预算。
type RepoMapOptions struct {
	SubPath    string   // 可选子目录（相对 workDir）
	FocusFiles []string // 可选优先加权的文件路径（如正在修改的文件）
	MaxChars   int      // 输出字符上限（默认 6000，上限 24000）
}

// BuildRepoMap 构建按 PageRank 排序的高密度仓库结构地图（纯 Go + 增量 mtime 缓存）。
func BuildRepoMap(workDir string, opts RepoMapOptions) (string, error) {
	if strings.TrimSpace(workDir) == "" {
		return "", fmt.Errorf("工作目录为空")
	}
	root := workDir
	if sub := strings.TrimSpace(opts.SubPath); sub != "" {
		if filepath.IsAbs(sub) {
			root = filepath.Clean(sub)
		} else {
			root = filepath.Clean(filepath.Join(workDir, sub))
		}
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", fmt.Errorf("目录不可访问: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s 不是目录", root)
	}

	maxChars := opts.MaxChars
	if maxChars <= 0 {
		maxChars = defaultRepoMapChars
	}
	if maxChars > maxRepoMapChars {
		maxChars = maxRepoMapChars
	}

	type fileJob struct {
		path      string
		rel       string
		ext       string
		lang      string
		mtimeNano int64
		size      int64
	}
	var jobs []fileJob

	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if p != root && (skipDirs[name] || (strings.HasPrefix(name, ".") && name != ".")) {
				return fs.SkipDir
			}
			return nil
		}
		if len(jobs) >= maxRepoMapFiles {
			return fs.SkipAll
		}
		ext := strings.ToLower(filepath.Ext(p))
		if !isSupportedCodeExt(ext) {
			return nil
		}
		// 跳过测试文件以把有限 token 预算留给生产代码骨架（除非显式指定子目录含少量文件）。
		base := strings.ToLower(d.Name())
		if strings.HasSuffix(base, "_test.go") || strings.HasSuffix(base, ".test.ts") ||
			strings.HasSuffix(base, ".test.tsx") || strings.HasSuffix(base, ".spec.ts") ||
			strings.HasSuffix(base, ".test.mjs") || strings.HasSuffix(base, "test.kt") {
			return nil
		}
		fi, serr := d.Info()
		if serr != nil || fi.Size() <= 0 || fi.Size() > maxRepoMapFileBytes {
			return nil
		}
		rel, rerr := filepath.Rel(workDir, p)
		if rerr != nil {
			rel = p
		}
		rel = filepath.ToSlash(rel)
		jobs = append(jobs, fileJob{
			path:      p,
			rel:       rel,
			ext:       ext,
			lang:      langFamily(ext),
			mtimeNano: fi.ModTime().UnixNano(),
			size:      fi.Size(),
		})
		return nil
	})

	totalScanned := len(jobs)
	if totalScanned == 0 {
		return fmt.Sprintf("（目录 %s 中未发现可索引的源码符号）", root), nil
	}

	// 并行解析文件（复用 mtime+size 增量缓存）
	type scannedFile struct {
		rel  string
		lang string
		idx  fileIndex
	}
	parsed := make([]fileIndex, totalScanned)
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}
	if totalScanned < workers {
		workers = totalScanned
	}
	jobCh := make(chan int, totalScanned)
	for i := range jobs {
		jobCh <- i
	}
	close(jobCh)
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for i := range jobCh {
				j := jobs[i]
				parsed[i] = parseOrCachedFile(j.path, j.ext, j.mtimeNano, j.size)
			}
		}()
	}
	wg.Wait()

	files := make([]scannedFile, 0, totalScanned)
	for i, j := range jobs {
		idx := parsed[i]
		if len(idx.defs) > 0 || len(idx.refs) > 0 {
			files = append(files, scannedFile{rel: j.rel, lang: j.lang, idx: idx})
		}
	}

	if len(files) == 0 {
		return fmt.Sprintf("（目录 %s 中未发现可索引的源码符号）", root), nil
	}

	// 建立 (语言族, 符号名) → 定义它的文件下标 映射：
	// 同语言建边避免 Kotlin/Go/TS 之间同名通用方法（如 add/render/snapshot）互相污染图。
	type symKey struct {
		lang string
		name string
	}
	symOwners := map[symKey][]int{}
	for i, f := range files {
		seen := map[string]bool{}
		for _, def := range f.idx.defs {
			if !isDistinctiveSymbol(def.name) || seen[def.name] {
				continue
			}
			seen[def.name] = true
			k := symKey{lang: f.lang, name: def.name}
			symOwners[k] = append(symOwners[k], i)
		}
	}

	// 构图：同语言文件 file i 引用了 file j 定义的区分性符号 → 有向边 i -> j
	n := len(files)
	outEdges := make([][]int, n)
	inDegree := make([]int, n)
	for i, f := range files {
		edgeSet := map[int]struct{}{}
		for ref := range f.idx.refs {
			owners := symOwners[symKey{lang: f.lang, name: ref}]
			if len(owners) == 0 || len(owners) > 6 {
				continue // 定义在 >6 个文件里的通用名不建图边
			}
			for _, j := range owners {
				if j != i {
					edgeSet[j] = struct{}{}
				}
			}
		}
		if len(edgeSet) > 0 {
			edges := make([]int, 0, len(edgeSet))
			for j := range edgeSet {
				edges = append(edges, j)
				inDegree[j]++
			}
			outEdges[i] = edges
		}
	}

	// 个性化 PageRank（15 轮迭代，对 FocusFiles 给予 4x 跳转权重）
	focusSet := map[string]bool{}
	for _, ff := range opts.FocusFiles {
		norm := filepath.ToSlash(strings.TrimSpace(ff))
		if norm != "" {
			focusSet[norm] = true
		}
	}
	baseWeight := make([]float64, n)
	weightSum := 0.0
	for i, f := range files {
		w := 1.0
		if focusSet[f.rel] {
			w = 4.0
		}
		baseWeight[i] = w
		weightSum += w
	}
	rank := make([]float64, n)
	nextRank := make([]float64, n)
	for i := range rank {
		rank[i] = baseWeight[i] / weightSum
	}
	const damping = 0.85
	for iter := 0; iter < 15; iter++ {
		dangling := 0.0
		for i := range nextRank {
			nextRank[i] = (1.0 - damping) * (baseWeight[i] / weightSum)
			if len(outEdges[i]) == 0 {
				dangling += rank[i]
			}
		}
		if dangling > 0 {
			for i := range nextRank {
				nextRank[i] += damping * dangling * (baseWeight[i] / weightSum)
			}
		}
		for i, edges := range outEdges {
			if len(edges) == 0 {
				continue
			}
			share := damping * rank[i] / float64(len(edges))
			for _, j := range edges {
				nextRank[j] += share
			}
		}
		copy(rank, nextRank)
	}

	// 按 PageRank 降序排列（同分按路径稳定排序，确保 KV 缓存友好）
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		ia, ib := order[a], order[b]
		if math.Abs(rank[ia]-rank[ib]) > 1e-9 {
			return rank[ia] > rank[ib]
		}
		return files[ia].rel < files[ib].rel
	})

	// 按预算打包输出
	var b strings.Builder
	fmt.Fprintf(&b, "# Repo Map（索引 %d 个核心源码文件，按 PageRank 架构中心度排序）\n", totalScanned)
	shownFiles := 0
	for _, idx := range order {
		f := files[idx]
		if len(f.idx.defs) == 0 {
			continue
		}
		var block strings.Builder
		fmt.Fprintf(&block, "\n## %s", f.rel)
		if inDegree[idx] > 0 {
			fmt.Fprintf(&block, " (被 %d 个文件引用)", inDegree[idx])
		}
		block.WriteByte('\n')
		maxDefs := 14
		if len(f.idx.defs) < maxDefs {
			maxDefs = len(f.idx.defs)
		}
		for k := 0; k < maxDefs; k++ {
			d := f.idx.defs[k]
			fmt.Fprintf(&block, "  L%d: %s\n", d.line, d.sig)
		}
		if len(f.idx.defs) > maxDefs {
			fmt.Fprintf(&block, "  … 另有 %d 个符号\n", len(f.idx.defs)-maxDefs)
		}
		if b.Len()+block.Len() > maxChars {
			break
		}
		b.WriteString(block.String())
		shownFiles++
	}
	if shownFiles < len(files) {
		fmt.Fprintf(&b, "\n（已按预算展示前 %d/%d 个高权重文件；可用 sub_path 参数深入指定目录）", shownFiles, len(files))
	}
	return b.String(), nil
}

func isSupportedCodeExt(ext string) bool {
	switch ext {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".kt", ".java", ".py", ".rs", ".c", ".h", ".cpp", ".hpp":
		return true
	default:
		return false
	}
}

func parseOrCachedFile(path, ext string, mtimeNano, size int64) fileIndex {
	repoCacheMu.RLock()
	if ent, ok := repoCache[path]; ok && ent.mtimeNano == mtimeNano && ent.size == size {
		repoCacheMu.RUnlock()
		return ent
	}
	repoCacheMu.RUnlock()

	raw, err := os.ReadFile(path)
	if err != nil {
		return fileIndex{mtimeNano: mtimeNano, size: size}
	}
	var idx fileIndex
	if ext == ".go" {
		idx = parseGoFile(path, raw)
	} else {
		idx = parseGenericFile(string(raw), ext)
	}
	idx.mtimeNano = mtimeNano
	idx.size = size

	repoCacheMu.Lock()
	if len(repoCache) >= 4000 {
		repoCache = make(map[string]fileIndex, 512)
	}
	repoCache[path] = idx
	repoCacheMu.Unlock()
	return idx
}

func parseGoFile(path string, src []byte) fileIndex {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		return parseGenericFile(string(src), ".go")
	}
	idx := fileIndex{refs: make(map[string]struct{}, 32)}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			pos := fset.Position(d.Pos()).Line
			sig := formatGoFuncSig(d)
			idx.defs = append(idx.defs, symbolDef{name: d.Name.Name, sig: sig, line: pos})
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					pos := fset.Position(ts.Pos()).Line
					kind := "type"
					switch ts.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
					}
					idx.defs = append(idx.defs, symbolDef{
						name: ts.Name.Name,
						sig:  fmt.Sprintf("type %s %s", ts.Name.Name, kind),
						line: pos,
					})
				}
			}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && len(id.Name) >= 3 {
			idx.refs[id.Name] = struct{}{}
		}
		return true
	})
	return idx
}

func formatGoFuncSig(d *ast.FuncDecl) string {
	var b strings.Builder
	b.WriteString("func ")
	if d.Recv != nil && len(d.Recv.List) > 0 {
		b.WriteByte('(')
		b.WriteString(exprShort(d.Recv.List[0].Type))
		b.WriteString(") ")
	}
	b.WriteString(d.Name.Name)
	b.WriteByte('(')
	if d.Type.Params != nil {
		parts := make([]string, 0, len(d.Type.Params.List))
		for _, field := range d.Type.Params.List {
			t := exprShort(field.Type)
			if len(field.Names) == 0 {
				parts = append(parts, t)
			} else {
				for _, nm := range field.Names {
					parts = append(parts, nm.Name+" "+t)
				}
			}
		}
		b.WriteString(strings.Join(parts, ", "))
	}
	b.WriteByte(')')
	if d.Type.Results != nil && len(d.Type.Results.List) > 0 {
		parts := make([]string, 0, len(d.Type.Results.List))
		for _, field := range d.Type.Results.List {
			parts = append(parts, exprShort(field.Type))
		}
		if len(parts) == 1 {
			b.WriteString(" " + parts[0])
		} else {
			b.WriteString(" (" + strings.Join(parts, ", ") + ")")
		}
	}
	return clipSig(b.String())
}

func exprShort(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return "*" + exprShort(t.X)
	case *ast.SelectorExpr:
		return exprShort(t.X) + "." + t.Sel.Name
	case *ast.ArrayType:
		return "[]" + exprShort(t.Elt)
	case *ast.MapType:
		return "map[" + exprShort(t.Key) + "]" + exprShort(t.Value)
	case *ast.InterfaceType:
		return "any"
	case *ast.FuncType:
		return "func(...)"
	case *ast.ChanType:
		return "chan " + exprShort(t.Value)
	case *ast.Ellipsis:
		return "..." + exprShort(t.Elt)
	default:
		return "_"
	}
}

var (
	reTSDef = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?(function|class|interface|type|enum|const)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reKtDef = regexp.MustCompile(`^\s*(?:(?:public|internal|private|open|abstract|sealed|data|suspend|override|inline)\s+)*(class|interface|object|enum\s+class|fun)\s+(?:<[^>]+>\s+)?([A-Za-z_][A-Za-z0-9_]*)`)
	rePyDef = regexp.MustCompile(`^(?:async\s+)?(def|class)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRsDef = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(fn|struct|enum|trait|type|impl)\s+([A-Za-z_][A-Za-z0-9_]*)`)
)

func langFamily(ext string) string {
	switch ext {
	case ".go":
		return "go"
	case ".ts", ".tsx", ".js", ".jsx", ".mjs":
		return "js"
	case ".kt", ".java":
		return "jvm"
	case ".py":
		return "py"
	case ".rs":
		return "rs"
	default:
		return "c"
	}
}

var stopSymbols = map[string]bool{
	"add": true, "get": true, "set": true, "run": true, "new": true,
	"render": true, "snapshot": true, "close": true, "start": true, "stop": true,
	"reset": true, "clear": true, "parse": true, "write": true, "read": true,
	"load": true, "save": true, "open": true, "send": true, "list": true,
	"find": true, "check": true, "match": true, "count": true, "index": true,
	"value": true, "state": true, "error": true, "build": true, "apply": true,
	"merge": true, "split": true, "update": true, "delete": true, "create": true,
	"remove": true, "format": true, "string": true, "length": true, "filter": true,
	"handle": true, "status": true, "result": true, "output": true, "config": true,
	"entry": true, "items": true, "model": true, "title": true, "init": true,
	"main": true, "push": true, "copy": true, "clone": true, "emit": true,
	"call": true, "exec": true, "wait": true, "done": true, "next": true,
	"prev": true, "size": true, "name": true, "type": true, "kind": true,
	"path": true, "data": true, "info": true, "text": true, "body": true,
	"line": true, "file": true, "node": true, "root": true, "lock": true,
	"ping": true, "hash": true, "keys": true, "test": true, "mock": true,
	"wrap": true, "encode": true, "decode": true, "append": true, "insert": true,
	"select": true, "query": true, "fetch": true, "watch": true, "flush": true,
	"clean": true, "trim": true, "join": true, "bind": true, "warn": true,
	"debug": true, "print": true, "show": true, "hide": true, "focus": true,
	"click": true, "draw": true, "notify": true, "cancel": true, "abort": true,
	"retry": true, "sleep": true, "poll": true, "step": true, "turn": true,
	"pause": true, "resume": true, "connect": true, "token": true, "setup": true,
	"cache": true, "prune": true, "verify": true, "valid": true, "empty": true,
	"ready": true, "active": true, "closed": true, "default": true, "helper": true,
	"utils": true, "types": true, "events": true, "hooks": true, "props": true,
	"params": true, "flags": true, "rules": true, "patch": true, "diff": true,
	"delta": true, "chunk": true, "block": true, "batch": true, "stream": true,
	"equals": true, "tostring": true, "hashcode": true, "valueof": true,
}

func isDistinctiveSymbol(name string) bool {
	if len(name) < 4 {
		return false
	}
	lower := strings.ToLower(name)
	// 纯小写短词/常见动词（如 add/render/snapshot/update）容易产生跨模块假引用边；
	// 导出类型名（如 Server/Store/Session/Registry）保留高权重。
	isUpperStart := name[0] >= 'A' && name[0] <= 'Z'
	if !isUpperStart && len(name) < 5 {
		return false
	}
	if stopSymbols[lower] {
		return false
	}
	return true
}

// scanIdents 以零正则字节扫描提取源码中的标识符集合，比 regexp.FindAllString 快 50x+。
func scanIdents(src string, refs map[string]struct{}) {
	n := len(src)
	i := 0
	for i < n {
		c := src[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_' {
			start := i
			i++
			for i < n {
				ch := src[i]
				if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_' {
					i++
				} else {
					break
				}
			}
			if i-start >= 4 {
				refs[src[start:i]] = struct{}{}
			}
		} else {
			i++
		}
	}
}

func parseGenericFile(src, ext string) fileIndex {
	idx := fileIndex{refs: make(map[string]struct{}, 64)}
	lines := strings.Split(src, "\n")
	var re *regexp.Regexp
	switch ext {
	case ".ts", ".tsx", ".js", ".jsx", ".mjs":
		re = reTSDef
	case ".kt", ".java":
		re = reKtDef
	case ".py":
		re = rePyDef
	case ".rs":
		re = reRsDef
	default:
		re = reTSDef
	}
	for i, line := range lines {
		if m := re.FindStringSubmatch(line); m != nil {
			// TS/JS 中 const 只保留导出或箭头函数/组件定义，过滤普通局部常量噪声
			if m[1] == "const" && !strings.Contains(line, "export ") && !strings.Contains(line, "=>") {
				continue
			}
			idx.defs = append(idx.defs, symbolDef{
				name: m[2],
				sig:  clipSig(strings.TrimSpace(line)),
				line: i + 1,
			})
		}
	}
	scanIdents(src, idx.refs)
	return idx
}

func clipSig(s string) string {
	s = strings.TrimRight(s, "{ ")
	r := []rune(s)
	if len(r) <= 100 {
		return s
	}
	return string(r[:100]) + "…"
}
