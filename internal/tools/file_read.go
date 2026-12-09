package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

const (
	// readMaxBytes 是单次返回的字节上限：本地慢端点上下文有限，读太多会拖垮推理质量。
	readMaxBytes = 256 * 1024
	// readDefaultLines / readMaxLines 是行页大小：默认 800 行（覆盖绝大多数中等源码文件
	// 一次读完，减少无谓的分段调用），模型可用 limit 显式放大至 10000。
	readDefaultLines = 800
	readMaxLines     = 10000
	// readSniffBytes 是二进制嗅探窗口：文件开头这段里出现 NUL 就按二进制处理。
	readSniffBytes = 8192
)

// readFileDef：read_file，风险等级 低危（只读）。
//
// 为什么按行分页 + 带行号：模型改文件前必须先"看到真实内容"，而 256KB 一刀切的
// 字节截断有两个硬伤——截断后没法读到后半部分（没有续读入口），且截断点会落在
// 行中间产生语法碎片。行号则给了模型与用户共同的坐标系（"第 42 行"），也是
// 后续精确编辑的前提。二者都是主流 agent 的既定做法。
func readFileDef() *Def {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "要读取的文件路径（绝对或相对工作目录）"},
			"offset": {"type": "integer", "description": "起始行号（1 起，默认 1）"},
			"limit": {"type": "integer", "description": "最多读取行数（默认 800，上限 10000）"},
			"force": {"type": "boolean", "description": "确实需要再要一遍原文时置 true（跳过同区间重复读去重）"}
		},
		"required": ["path"]
	}`)
	return &Def{
		Name: "read_file",
		Description: fmt.Sprintf("读取文本文件内容，按行输出（每行前缀 `行号→`）。大文件用 offset/limit 分页，"+
			"单次默认最多 %d 行且不超过 %dKB；超出时会告诉你总行数与续读参数。"+
			"大文件定位特定符号/函数时，请先用 search / ripgrep 查行号再用 offset/limit 精准读取，避免逐页通读全文。"+
			"行号只是阅读坐标，原样写回文件是错误的（写入前请去掉行号）。"+
			"同一会话里对同一文件用**完全相同**的 offset/limit 重读、且文件没被改过时，只回一句摘要（内容未变）——"+
			"这时确实需要原文就加 force=true，或换区间读别的部分。",
			readDefaultLines, readMaxBytes/1024),
		Parameters: schema,
		Risk:       RiskLow,
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a struct {
				Path   string `json:"path"`
				Offset int    `json:"offset"`
				Limit  int    `json:"limit"`
				Force  bool   `json:"force"`
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			if a.Path == "" {
				return "", fmt.Errorf("path 不能为空")
			}
			if a.Offset < 0 || a.Limit < 0 {
				return "", fmt.Errorf("offset/limit 不能为负数（offset 从 1 开始）")
			}
			if a.Offset == 0 {
				a.Offset = 1
			}
			if a.Limit == 0 {
				a.Limit = readDefaultLines
			}
			if a.Limit > readMaxLines {
				a.Limit = readMaxLines
			}

			// 相对路径按会话工作目录解析（项目会话 = 项目根；未注入时
			// 行为同旧版——由 OS 按进程目录解析）
			path := resolveToolPath(ctx, a.Path)
			st, err := os.Stat(path)
			if err != nil {
				return "", fmt.Errorf("读取 %s 失败: %w", a.Path, err)
			}
			// 目录原生列举（不再让模型绕道 bash ls / dir，跨 Windows/Unix 一致）
			if st.IsDir() {
				return listDirectory(path, a.Path, a.Offset, a.Limit)
			}

			head, err := readHead(path)
			if err != nil {
				return "", fmt.Errorf("读取 %s 失败: %w", a.Path, err)
			}
			if isBinary(head) {
				return fmt.Sprintf("（二进制文件，未返回内容：%s，%d 字节。文本工具无法展示，"+
					"请用 bash 的 file/xxd/od 等命令按需查看）", a.Path, st.Size()), nil
			}

			// 会话级去重（2026-12）：同一文件、同一 offset/limit、且 mtime+size
			// 未变 → 回摘要而不是再灌一遍全文。模型重复读同一段（尤其大文件）
			// 是上下文里最纯粹的浪费，而它的收益为零：内容一个字都没变。
			// 只对**完全相同**的分页参数生效：换了区间说明它在读另一部分，
			// 那必须照常返回（模型可能是在拼接一个长文件）。
			// force=true 是模型显式要求的重读出口：去重是省上下文的默认行为，
			// 但「我就是要再确认一遍原文」是合法需求（例如它怀疑上一次被截断）。
			state := readStateFrom(ctx)
			step := state.NextStep()
			prior, seen := state.Peek(path)
			sameRange := seen && !a.Force && prior.Offset == a.Offset && prior.Limit == a.Limit
			if sameRange && prior.Size == st.Size() && prior.ModUnixNano == st.ModTime().UnixNano() {
				return fmt.Sprintf("内容未变（上次读取于第 %d 步，共 %d 行，区间 offset=%d limit=%d）。"+
					"如需完整内容请说明用途，或读取其他区间（换 offset/limit 即可）；"+
					"确实要重读这一段就加 force=true。",
					prior.Step, prior.TotalLines, a.Offset, a.Limit), nil
			}

			out, total, err := readLines(path, a.Offset, a.Limit)
			if err != nil {
				return "", err
			}
			state.Record(path, ReadObservation{
				Size: st.Size(), ModUnixNano: st.ModTime().UnixNano(),
				Offset: a.Offset, Limit: a.Limit, Step: step, TotalLines: total,
			})
			return out, nil
		},
	}
}

// readHead 读取文件开头一小段用于二进制嗅探（空文件返回 nil, nil）。
func readHead(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, readSniffBytes)
	n, err := f.Read(buf)
	if n > 0 {
		return buf[:n], nil
	}
	if err == io.EOF {
		return nil, nil
	}
	return nil, err
}

// isBinary 判定二进制：嗅探窗口内出现 NUL 字节（文本文件不会含 NUL）。
func isBinary(head []byte) bool {
	return bytes.IndexByte(head, 0) >= 0
}

// listDirectory 原生列目录（目录在前、文件在后，均按名称字典序排序，支持 offset/limit 分页）。
func listDirectory(absPath, displayPath string, offset, limit int) (string, error) {
	entries, err := os.ReadDir(absPath)
	if err != nil {
		return "", fmt.Errorf("读取目录 %s 失败: %w", displayPath, err)
	}
	sort.Slice(entries, func(i, j int) bool {
		di, dj := entries[i].IsDir(), entries[j].IsDir()
		if di != dj {
			return di
		}
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	total := len(entries)
	if total == 0 {
		return fmt.Sprintf("目录 %s 为空。", displayPath), nil
	}
	if offset > total {
		return fmt.Sprintf("（目录 %s 共 %d 项，offset=%d 超出范围；offset 从 1 开始）", displayPath, total, offset), nil
	}
	end := offset - 1 + limit
	if end > total {
		end = total
	}
	var b strings.Builder
	fmt.Fprintf(&b, "目录 %s（共 %d 项，显示第 %d-%d 项）：\n", displayPath, total, offset, end)
	for i := offset - 1; i < end; i++ {
		e := entries[i]
		name := e.Name()
		if e.IsDir() {
			fmt.Fprintf(&b, "%d→%s/\n", i+1, name)
		} else if info, err := e.Info(); err == nil {
			fmt.Fprintf(&b, "%d→%s (%s)\n", i+1, name, humanBytes(info.Size()))
		} else {
			fmt.Fprintf(&b, "%d→%s\n", i+1, name)
		}
		if b.Len() > readMaxBytes {
			end = i + 1
			break
		}
	}
	if end < total {
		fmt.Fprintf(&b, "\n…（剩余 %d 项，续读：offset=%d）", total-end, end+1)
	}
	return b.String(), nil
}

// readLines 按行流式分页读取（绝不把数百 MB 大文件一次性读入内存），返回带行号的文本与总行数。
func readLines(path string, offset, limit int) (string, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("读取 %s 失败: %w", path, err)
	}
	defer f.Close()
	st, _ := f.Stat()
	var fileSize int64
	if st != nil {
		fileSize = st.Size()
	}

	reader := bufio.NewReaderSize(f, 64*1024)
	var b strings.Builder
	total := 0
	shownEnd := 0
	end := offset - 1 + limit
	truncatedByBytes := false

	const largeFileEarlyStopBytes = 2 * 1024 * 1024 // >2MB 大文件读完请求区间后立即早停，避免白扫 200MB 到 EOF
	earlyStopped := false

	for {
		line, rerr := reader.ReadString('\n')
		if rerr != nil && rerr != io.EOF {
			return "", 0, fmt.Errorf("读取 %s 失败: %w", path, rerr)
		}
		if rerr == io.EOF && line == "" {
			break
		}
		total++
		if total >= offset && total <= end && !truncatedByBytes {
			clean := strings.TrimRight(line, "\r\n")
			if total == 1 {
				clean = strings.TrimPrefix(clean, "\xEF\xBB\xBF")
			}
			entry := fmt.Sprintf("%d→%s\n", total, clean)
			if b.Len()+len(entry) > readMaxBytes {
				if b.Len() == 0 {
					b.WriteString(truncateUTF8(entry, readMaxBytes))
					b.WriteString("\n…（单行内容过长，已按字符边界截断）")
					shownEnd = total
				}
				truncatedByBytes = true
			} else {
				b.WriteString(entry)
				shownEnd = total
			}
		}
		if fileSize > largeFileEarlyStopBytes && shownEnd > 0 && (total > end || truncatedByBytes) {
			earlyStopped = true
			break
		}
		if rerr == io.EOF {
			break
		}
	}

	if total == 0 {
		return "（文件为空）", 0, nil
	}
	if earlyStopped {
		fmt.Fprintf(&b, "\n…（大文件 %s 已读至第 %d 行后早停，续读：offset=%d）", humanBytes(fileSize), shownEnd, shownEnd+1)
		return b.String(), total, nil
	}
	if offset > total {
		return fmt.Sprintf("（文件共 %d 行，offset=%d 超出范围；offset 从 1 开始）", total, offset), total, nil
	}

	out := b.String()
	var notes []string
	if shownEnd < total {
		notes = append(notes, fmt.Sprintf("已显示第 %d-%d 行（共 %d 行）；续读：offset=%d",
			offset, shownEnd, total, shownEnd+1))
	}
	if fileSize > readMaxBytes {
		notes = append(notes, fmt.Sprintf("文件共 %d 字节（本次输出已限制在 %dKB 内）", fileSize, readMaxBytes/1024))
	}
	if len(notes) > 0 {
		out += "\n…（" + strings.Join(notes, "；") + "）"
	}
	return out, total, nil
}
