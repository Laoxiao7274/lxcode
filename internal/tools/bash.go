package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/moyunteng/lxcode/internal/jobs"
)

const (
	bashDefaultTimeout = 120 * time.Second
	bashMaxTimeout     = 600 * time.Second
	daemonStartupWait  = 2 * time.Second
	bashMaxOutput      = 32 * 1024
	bashMaxStdin       = 64 * 1024
)

type shellSpec struct {
	path       string
	name       string // "pwsh" | "powershell" | "sh"
	isPowerSh  bool
	isPwsh7    bool
}

var (
	selectShellOnce sync.Once
	cachedShell     shellSpec
)

// selectShell 按平台选择原生命令 shell（进程级 sync.Once 缓存，避免重复 PATH 扫描）：
//   - Windows：优先 PowerShell 7+（pwsh.exe），无则系统内置 Windows PowerShell 5.1（powershell.exe）；
//   - Unix：sh。
func selectShell() shellSpec {
	selectShellOnce.Do(func() {
		if runtime.GOOS == "windows" {
			if p, err := exec.LookPath("pwsh.exe"); err == nil {
				cachedShell = shellSpec{path: p, name: "pwsh", isPowerSh: true, isPwsh7: true}
				return
			}
			if p, err := exec.LookPath("powershell.exe"); err == nil {
				cachedShell = shellSpec{path: p, name: "powershell", isPowerSh: true, isPwsh7: false}
				return
			}
			cachedShell = shellSpec{path: "powershell.exe", name: "powershell", isPowerSh: true, isPwsh7: false}
			return
		}
		cachedShell = shellSpec{path: "sh", name: "sh"}
	})
	return cachedShell
}

// buildShellCmd 按平台与 shell 类型构造 exec.Cmd，PowerShell 统一注入 UTF-8 控制台编码避免中文乱码。
func buildShellCmd(ctx context.Context, sh shellSpec, command string) *exec.Cmd {
	if sh.isPowerSh {
		prelude := "$OutputEncoding = [Console]::OutputEncoding = [Console]::InputEncoding = [System.Text.Encoding]::UTF8; "
		return exec.CommandContext(ctx, sh.path,
			"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
			"-Command", prelude+command,
		)
	}
	return exec.CommandContext(ctx, sh.path, "-c", command)
}

// shellSyntaxHint 诚实告知模型当前真实 shell 与版本，避免语法盲试。
func shellSyntaxHint(sh shellSpec) string {
	if !sh.isPowerSh {
		return ""
	}
	if sh.isPwsh7 {
		return "注意：当前 Windows shell 为 PowerShell 7+（pwsh，已启用 UTF-8），支持 `&&` / `||` 与标准 PowerShell 语法；目录列表、文件读取和搜索优先使用 read_file / search / ripgrep。"
	}
	return "注意：当前 Windows shell 为 Windows PowerShell 5.1（已启用 UTF-8），**不支持 `&&` 和 `||`**（请用 `;` 或换行分隔命令，或用 `if ($?) { ... }`）；目录列表、文件读取和搜索优先使用 read_file / search / ripgrep。"
}

func bashDef(r *Registry) *Def { return newBashDef(r, false) }

const bashReadOnlyName = "bash_readonly"

func bashReadOnlyDef(r *Registry) *Def { return newBashDef(r, true) }

func newBashDef(r *Registry, readOnly bool) *Def {
	sh := selectShell()
	name := "bash"
	description := "在本机执行终端命令（" + sh.name + "），返回合并的 stdout/stderr 与退出码。" +
		"终端操作专用（git/npm/go/构建/测试/系统管理）；文件读写与搜索优先用 read_file / search / ripgrep / edit。" +
		"默认同步等待 120s（timeout_sec 上限 600s）；同步命令超时后不会强杀，而是自动转入后台任务并返回 job_id 与日志路径。" +
		"只有常驻服务（如 dev server）才设 background=true（会等待 2s 捕获启动日志后返回）。不要用 sleep 盲等。" +
		shellSyntaxHint(sh)
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"command": {"type": "string", "description": "要执行的命令；多行脚本可用 stdin 传入"},
			"cwd": {"type": "string", "description": "工作目录（绝对或相对会话工作目录，可选）；默认会话工作目录"},
			"stdin": {"type": "string", "description": "喂给命令的标准输入（可选，上限 64KB）"},
			"timeout_sec": {"type": "integer", "description": "同步等待超时秒数，默认 120，上限 600；超时后自动转为后台任务"},
			"background": {"type": "boolean", "description": "true = 启动常驻后台任务（daemon，如 dev server）；会先等 2s 捕获启动日志再返回 job_id 与日志路径"}
		},
		"required": ["command"]
	}`)
	if readOnly {
		name = bashReadOnlyName
		description = "在本机执行**只读**终端命令（" + sh.name + "），返回合并的 stdout/stderr 与退出码。" +
			"读文件/列目录用 read_file，内容检索用 ripgrep/search，查 SQLite 用 db_query；" +
			"本工具留给 git log/diff/status、统计、管道组合等场景。写操作会被拒绝。" +
			shellSyntaxHint(sh)
		schema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"command": {"type": "string", "description": "只读命令（如 git log --oneline -5 / git status）"},
			"cwd": {"type": "string", "description": "工作目录（绝对或相对会话工作目录，可选）"},
			"timeout_sec": {"type": "integer", "description": "超时秒数，默认 120，上限 600"}
		},
		"required": ["command"]
	}`)
	}
	return &Def{
		Name:        name,
		Description: description,
		Parameters:  schema,
		Risk:        riskOf(readOnly),
		Mutates:     !readOnly,
		ConfirmForced: func(ctx context.Context, args json.RawMessage) string {
			if readOnly {
				return ""
			}
			return bashHighRiskConfirm(args)
		},
		Confirm: func(ctx context.Context, args json.RawMessage) string {
			if readOnly {
				return ""
			}
			var a struct {
				Command         string `json:"command"`
				Cwd             string `json:"cwd"`
				Stdin           string `json:"stdin"`
				Background      bool   `json:"background"`
				RunInBackground bool   `json:"run_in_background"`
			}
			if err := json.Unmarshal(args, &a); err != nil || a.Command == "" {
				return "执行 shell 命令（参数不完整，建议拒绝）"
			}
			prompt := "将执行命令: " + a.Command
			if a.Cwd != "" {
				prompt += "\n工作目录: " + resolveToolPath(ctx, a.Cwd)
			}
			if a.Stdin != "" {
				prompt += fmt.Sprintf("\n标准输入: %d 字节\n%s", len(a.Stdin), clip(a.Stdin, 300))
			}
			if a.Background || a.RunInBackground {
				prompt += "\n（常驻后台运行：批准后等待 2s 捕获启动日志并返回 job_id）"
			}
			return prompt
		},
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a struct {
				Command         string `json:"command"`
				Cwd             string `json:"cwd"`
				Stdin           string `json:"stdin"`
				TimeoutSec      int    `json:"timeout_sec"`
				Background      bool   `json:"background"`
				RunInBackground bool   `json:"run_in_background"`
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			if strings.TrimSpace(a.Command) == "" {
				return "", fmt.Errorf("command 不能为空")
			}
			bg := a.Background || a.RunInBackground

			// 1. 只读校验必须最先执行（不能被任何前置分支绕过）
			if readOnly {
				if violation := readOnlyViolation(a.Command); violation != "" {
					return "", fmt.Errorf("%s。%s", violation, readOnlyRejectHint)
				}
				if a.Stdin != "" {
					return "", fmt.Errorf("只读模式不接受 stdin。%s", readOnlyRejectHint)
				}
				if bg {
					return "", fmt.Errorf("只读模式不支持后台任务。%s", readOnlyRejectHint)
				}
			}

			// 2. 纯 sleep 拦截（组合 sleep 仅记录提示，走统一的校验与执行路径）
			sleepHint := ""
			if !bg {
				if hint, blocked := pureSleepCommand(a.Command); blocked {
					return "", fmt.Errorf("已拒绝执行纯 sleep 命令（盲等烧轮次，不检查任何状态）。%s", hint)
				} else if hint != "" {
					sleepHint = hint
				}
			}

			// 3. 工作目录与 stdin 硬校验
			if a.Cwd != "" {
				cwd := resolveToolPath(ctx, a.Cwd)
				if !filepath.IsAbs(cwd) {
					var err error
					cwd, err = filepath.Abs(cwd)
					if err != nil {
						return "", fmt.Errorf("cwd 无法解析为绝对路径: %s (%v)", a.Cwd, err)
					}
				}
				st, err := os.Stat(cwd)
				if err != nil {
					return "", fmt.Errorf("cwd 不存在或不可访问: %s (%v)", cwd, err)
				}
				if !st.IsDir() {
					return "", fmt.Errorf("cwd 不是目录: %s", cwd)
				}
				a.Cwd = cwd
			} else if wd := WorkDir(ctx); wd != "" {
				a.Cwd = wd
			}
			if len(a.Stdin) > bashMaxStdin {
				return "", fmt.Errorf("stdin 超过 %dKB 上限（当前 %d 字节）", bashMaxStdin/1024, len(a.Stdin))
			}

			// 4. 后台 daemon 模式
			if bg {
				return startBackground(r, ctx, sh, a.Command, a.Cwd, a.Stdin, a.TimeoutSec)
			}

			// 5. 前台同步模式（超时自动转入后台，而非强杀）
			out, err := runForegroundBash(r, ctx, sh, a.Command, a.Cwd, a.Stdin, a.TimeoutSec, readOnly)
			if err != nil {
				return "", err
			}
			if sleepHint != "" {
				out = sleepHint + "\n" + out
			}
			if readOnly {
				if hint := toolNudgeHintFor(a.Command); hint != "" {
					if nudge := nudgeStateFrom(ctx); nudge == nil || nudge.ShouldNudge() {
						out = hint + "\n" + out
					}
				}
			}
			return out, nil
		},
	}
}

func riskOf(readOnly bool) RiskLevel {
	if readOnly {
		return RiskLow
	}
	return RiskHigh
}

func bashHighRiskConfirm(args json.RawMessage) string {
	var a struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(args, &a); err != nil || a.Command == "" {
		return ""
	}
	if pattern, hit := HighRiskBashCommand(a.Command); hit {
		return fmt.Sprintf("高危命令模式命中【%s】，将执行命令: %s\n此类命令模式可能造成不可逆影响，建议人工确认。", pattern, a.Command)
	}
	return ""
}

// runForegroundBash 同步执行命令：
//   - 在 timeout 内完成 → 返回完整输出与退出码；
//   - 用户主动取消 ctx → 立刻树杀子进程；
//   - 仅同步等待超时（且非只读且已装配 jobs.Manager）→ 不杀进程，平滑升级为受管后台任务并返回 job_id 与日志路径。
func runForegroundBash(r *Registry, parent context.Context, sh shellSpec, command, cwd, stdin string, timeoutSec int, readOnly bool) (string, error) {
	timeout := bashDefaultTimeout
	if timeoutSec > 0 {
		timeout = time.Duration(min(timeoutSec, int(bashMaxTimeout/time.Second))) * time.Second
	}
	mgr := r.getJobs()
	canPromote := !readOnly && mgr != nil

	// 若可升级为后台任务，进程生命周期挂在独立 procCtx 上（仅在用户取消或后续 job kill 时取消）；
	// 否则挂在带超时的 cctx 上直接终止。
	var procCtx context.Context
	var procCancel context.CancelFunc
	if canPromote {
		procCtx, procCancel = context.WithCancel(context.Background())
	} else {
		procCtx, procCancel = context.WithTimeout(parent, timeout)
	}

	cmd := buildShellCmd(procCtx, sh, command)
	if attr := noWindowAttr(); attr != nil {
		cmd.SysProcAttr = attr
	}
	configureProcTree(cmd)
	cmd.Cancel = func() error { return killProcessTree(cmd.Process) }
	cmd.WaitDelay = procKillGrace
	if cwd != "" {
		cmd.Dir = cwd
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}

	pw := &promotableWriter{}
	cmd.Stdout, cmd.Stderr = pw, pw
	if serr := cmd.Start(); serr != nil {
		procCancel()
		return execNote(procCtx, serr, timeout), nil
	}
	assignJobObject(cmd)

	if !canPromote {
		err := cmd.Wait()
		note := execNote(procCtx, err, timeout)
		procCancel()
		return formatForegroundOutput(pw.Bytes(), note), nil
	}

	// 可升级路径：在 goroutine 中等待进程结束，主路径 select 等结果 / 用户取消 / 同步超时。
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case err := <-waitCh:
		note := execNote(procCtx, err, timeout)
		procCancel()
		return formatForegroundOutput(pw.Bytes(), note), nil

	case <-parent.Done():
		procCancel()
		err := <-waitCh
		return formatForegroundOutput(pw.Bytes(), execNote(parent, err, timeout)), nil

	case <-timer.C:
		// 同步等待超时：不杀进程，平滑升级为受管后台任务！
		j, err := mgr.Start(jobs.Spec{
			Kind:           "bash",
			Label:          commandLabel(command),
			SessionID:      SessionID(parent),
			OwnerSessionID: OwnerSessionID(parent),
			Workspace:      Workspace(parent),
			Daemon:         false,
		})
		if err != nil {
			procCancel()
			werr := <-waitCh
			return formatForegroundOutput(pw.Bytes(), execNote(procCtx, werr, timeout)), nil
		}
		if cr, ok := j.(jobs.CancelRegistrar); ok {
			cr.SetCancel(procCancel)
		}
		j.RecordPid(cmd.Process.Pid)
		snapshot := pw.Promote(j)

		// 接管 waitCh 并在进程结束时 settle 后台任务
		go func() {
			defer settleOnPanic(j, procCancel)
			werr := <-waitCh
			ctxErr := procCtx.Err()
			procCancel()
			settleBackground(j, ctxErr, normalizeWaitErr(cmd, werr))
		}()

		tail := normalizeConsoleOutput(snapshot)
		if len(tail) > 4096 {
			cut := len(tail) - 4096
			for cut < len(tail) && (tail[cut]&0xC0) == 0x80 {
				cut++
			}
			tail = "…（前部省略）\n" + tail[cut:]
		}
		snap := j.Snapshot()
		var b strings.Builder
		fmt.Fprintf(&b, "命令运行超过 %s，已自动转入后台继续执行（未终止）。\n", timeout)
		fmt.Fprintf(&b, "job_id: %s\n", snap.ID)
		if snap.OutputPath != "" {
			fmt.Fprintf(&b, "完整日志: %s\n", snap.OutputPath)
		}
		b.WriteString("结束后系统会自动通知你；如需查看进度或停止，使用 job(action=\"status\"|\"kill\", job_id=\"" + snap.ID + "\")。\n")
		if strings.TrimSpace(tail) != "" {
			fmt.Fprintf(&b, "当前已捕获输出（尾部）:\n%s", tail)
		}
		return b.String(), nil
	}
}

func formatForegroundOutput(raw []byte, note string) string {
	result := normalizeConsoleOutput(raw)
	if len(result) > bashMaxOutput {
		result = truncateUTF8(result, bashMaxOutput) + "\n…（输出超 32KB 已截断）"
	}
	if result == "" && note == "" {
		return "（无输出，退出码 0）"
	}
	return result + note
}

func execNote(cctx context.Context, err error, timeout time.Duration) string {
	switch {
	case err == nil:
		return ""
	case cctx.Err() == context.DeadlineExceeded:
		return fmt.Sprintf("\n[超时：命令超过 %s 被终止（含它拉起的子进程）]", timeout)
	case cctx.Err() == context.Canceled:
		return "\n[已取消]"
	case errors.Is(err, exec.ErrWaitDelay):
		return "\n[输出管道被残留子进程占用，已停止读取]"
	default:
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Sprintf("\n[退出码 %d]", exitErr.ExitCode())
		}
		return "\n[启动失败: " + err.Error() + "]"
	}
}

// startBackground 启动常驻后台任务（Daemon=true），等待 2s 捕获启动日志或立即报错后返回。
func startBackground(r *Registry, parent context.Context, sh shellSpec, command, cwd, stdin string, timeoutSec int) (string, error) {
	mgr := r.getJobs()
	if mgr == nil {
		return "", fmt.Errorf("后台任务未装配（后端未初始化任务管理器）")
	}
	j, err := mgr.Start(jobs.Spec{
		Kind:           "bash",
		Label:          commandLabel(command),
		SessionID:      SessionID(parent),
		OwnerSessionID: OwnerSessionID(parent),
		Workspace:      Workspace(parent),
		Daemon:         true,
	})
	if err != nil {
		return "", fmt.Errorf("启动后台任务失败: %w", err)
	}
	base := context.Background()
	cctx, cancel := context.WithCancel(base)
	if timeoutSec > 0 {
		cctx, cancel = context.WithTimeout(base,
			time.Duration(min(timeoutSec, int(bashMaxTimeout/time.Second)))*time.Second)
	}
	cmd := buildShellCmd(cctx, sh, command)
	if attr := noWindowAttr(); attr != nil {
		cmd.SysProcAttr = attr
	}
	configureProcTree(cmd)
	cmd.Cancel = func() error { return killProcessTree(cmd.Process) }
	cmd.WaitDelay = procKillGrace
	if cwd != "" {
		cmd.Dir = cwd
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	cmd.Stdout, cmd.Stderr = j, j
	if cr, ok := j.(jobs.CancelRegistrar); ok {
		cr.SetCancel(cancel)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		j.Settle(jobs.StatusFailed, jobs.EndedSelf, "启动失败: "+err.Error())
		return "", fmt.Errorf("后台任务启动失败: %w", err)
	}
	assignJobObject(cmd)
	j.RecordPid(cmd.Process.Pid)

	settled := make(chan struct{})
	go func() {
		defer close(settled)
		defer settleOnPanic(j, cancel)
		waitAndSettle(j, cmd, cctx, cancel)
	}()

	// 等待 2s 观察常驻任务是否立即崩溃或已吐出启动 banner（端口/地址）
	waitTimer := time.NewTimer(daemonStartupWait)
	defer waitTimer.Stop()
	select {
	case <-settled:
	case <-waitTimer.C:
	case <-parent.Done():
	}

	data, _, snap, _ := mgr.Read(j.ID(), 0, 4096)
	banner := strings.TrimSpace(normalizeConsoleOutput([]byte(data)))
	var b strings.Builder
	if snap.Status.Terminal() {
		fmt.Fprintf(&b, "后台任务 %s 已在启动期结束（状态: %s，%s）。\n命令: %s", snap.ID, snap.Status, snap.Detail, commandLabel(command))
	} else {
		fmt.Fprintf(&b, "常驻后台任务已启动: %s (daemon)\n命令: %s\n", snap.ID, commandLabel(command))
		if snap.OutputPath != "" {
			fmt.Fprintf(&b, "完整日志: %s\n", snap.OutputPath)
		}
		fmt.Fprintf(&b, "使用 job(action=\"status\"|\"kill\", job_id=%q) 查看或停止。", snap.ID)
	}
	if banner != "" {
		fmt.Fprintf(&b, "\n启动输出:\n%s", banner)
	}
	return b.String(), nil
}

func waitAndSettle(j jobs.Job, cmd *exec.Cmd, cctx context.Context, cancel func()) {
	werr := cmd.Wait()
	ctxErr := cctx.Err()
	cancel()
	settleBackground(j, ctxErr, normalizeWaitErr(cmd, werr))
}

func settleOnPanic(j jobs.Job, cancel func()) {
	if r := recover(); r != nil {
		log.Printf("后台任务 %s 执行 goroutine panic（任务按失败收尾，进程继续运行）: %v\n%s",
			j.ID(), r, debug.Stack())
		cancel()
		j.Settle(jobs.StatusFailed, jobs.EndedSelf, fmt.Sprintf("任务执行发生内部错误: %v", r))
	}
}

func settleBackground(j jobs.Job, ctxErr, waitErr error) {
	by := j.Snapshot().EndedBy
	switch {
	case ctxErr == context.DeadlineExceeded:
		j.Settle(jobs.StatusKilled, jobs.EndedSelf, jobs.TimeoutDetail)
	case by != "":
		j.Settle(jobs.StatusKilled, by, "已取消")
	case waitErr == nil:
		j.Settle(jobs.StatusCompleted, jobs.EndedSelf, "退出码 0")
	default:
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			j.Settle(jobs.StatusFailed, jobs.EndedSelf, fmt.Sprintf("退出码 %d", exitErr.ExitCode()))
		} else {
			j.Settle(jobs.StatusFailed, jobs.EndedSelf, "启动失败: "+waitErr.Error())
		}
	}
}

func normalizeWaitErr(cmd *exec.Cmd, err error) error {
	if !errors.Is(err, exec.ErrWaitDelay) {
		return err
	}
	ps := cmd.ProcessState
	switch {
	case ps == nil:
		return err
	case ps.Success():
		return nil
	default:
		return &exec.ExitError{ProcessState: ps}
	}
}

func commandLabel(command string) string {
	s := strings.TrimSpace(command)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " …"
	}
	if s == "" {
		return "(空命令)"
	}
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}

func clip(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "\n…（已截断显示）"
}
