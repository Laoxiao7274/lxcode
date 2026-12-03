// readonly.go 只读 bash（bash_readonly）：调研 Agent 的执行面。
//
// 为什么需要（2026-12 用户反馈）：调研 Agent 的白名单里没有 bash，于是它读不了
// 本地数据——查 SQLite 聚合统计跑不了 `sqlite3`、看历史跑不了 `git log`、文件
// 规模统计跑不了 `wc`，只能如实说「做不到」。而直接给它完整 bash 又等于把
// rm -rf / git push 一起交出去。
//
// 方案（用户评估后取「复用 bash 实现 + 命令级白名单校验」）：新增一个独立的
// **只读 bash 工具** `bash_readonly`，与 bash 共用同一个执行核（超时/进程树取消/
// 编码归一/输出截断），只在 Exec 前多做一道命令级校验：
//
//   - 判据是**白名单**（已知只读命令 + 少量命令的子命令/参数白名单），不是黑名单：
//     黑名单永远漏（`find -delete`、`git -c alias.x='!rm' x`、`sqlite3 .shell`），
//     而只读面的需求是收敛的（读文件/检索/查库/看历史）。
//   - **宁保守勿放过**：管道、子 shell、命令替换、重定向、后台任务、解释器一律拒绝
//     ——它们的实际行为无法静态判定。被拒时回填「为什么被拒 + 该派给谁」，
//     模型能据此换做法或如实上报，而不是反复重试。
//   - 判定只做一次（Exec 前），执行时不再二次猜。
//
// 为什么是独立工具而不是「strict 档把 bash 降级」：strict 的契约是「变更类工具
// 直接拒绝」（UI 文案：只读取和搜索，不改文件、不执行命令），把 bash 在 strict 下
// 悄悄变成只读会改掉这条已定语义；而独立工具的权限面写在 Agent 白名单里、写在
// 提示词的工具清单里，模型与用户都看得见。
package tools

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// readOnlyRejectHint 是被拒时给模型的出路（拒绝不是死路，模型要知道下一步）。
const readOnlyRejectHint = "本 Agent 是只读执行面：只允许读取类命令（ls / cat / grep / find / wc / git log / sqlite3 查询等）。" +
	"如需修改文件或执行构建/测试，请把这一步交回主 Agent 派给代码 Agent（coder）或测试 Agent（tester），并在结论里说明需要什么改动。"

// envAssignRe 匹配命令前缀的环境变量赋值（`FOO=1 cmd` 里的 `FOO=1`）。
var envAssignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// readOnlyCommands 是只读命令白名单（**不在表里的一律拒绝**）。
//
// 白名单而非黑名单的理由见文件头：只读面的需求收敛，而写操作的入口发散。
// 表里出现名字只说明「这个命令允许被调用」，参数层面的额外限制由
// readOnlySegmentViolation 逐个补（find/sort/git/sqlite3 都有自己的守卫）。
var readOnlyCommands = map[string]bool{
	// 文件与目录（只读）
	"ls": true, "dir": true, "cat": true, "head": true, "tail": true, "wc": true,
	"stat": true, "file": true, "tree": true, "du": true, "df": true, "pwd": true,
	"realpath": true, "basename": true, "dirname": true, "readlink": true,
	// 检索与文本处理（只读）
	"grep": true, "egrep": true, "fgrep": true, "rg": true, "find": true, "sed": true,
	"sort": true, "uniq": true, "cut": true, "tr": true, "comm": true, "join": true,
	"paste": true, "nl": true, "tac": true, "rev": true, "fold": true, "column": true,
	"diff": true, "cmp": true, "strings": true, "od": true, "xxd": true, "hexdump": true,
	"jq": true, "base64": true, "md5sum": true, "sha1sum": true, "sha256sum": true, "cksum": true,
	// 环境与系统信息（只读）
	"echo": true, "printf": true, "which": true, "whereis": true,
	"date": true, "uname": true, "whoami": true, "id": true, "hostname": true,
	"env": true, "printenv": true, "seq": true, "true": true,
	// 数据库与版本库（读查询，参数级守卫见下）
	"sqlite3": true, "git": true,
	// Windows 侧的只读等价物与 PowerShell 只读 cmdlet
	"findstr": true, "where": true, "cd": true, "set-location": true,
	"get-childitem": true, "gci": true, "get-content": true, "gc": true,
	"select-string": true, "sls": true, "get-item": true, "get-location": true,
	"measure-object": true, "select-object": true, "where-object": true,
	"sort-object": true, "format-table": true, "format-list": true,
	"get-process": true, "get-date": true, "write-output": true,
}

// dangerousEnvPrefixes 拦截可通过环境变量前缀劫持只读命令执行任意外部程序的绕过向量。
var dangerousEnvPrefixes = map[string]bool{
	"GIT_EXTERNAL_DIFF": true, "GIT_PAGER": true, "GIT_SSH_COMMAND": true, "GIT_SSH": true,
	"GIT_EDITOR": true, "GIT_SEQUENCE_EDITOR": true, "GIT_CONFIG_PARAMETERS": true,
	"GIT_CONFIG_COUNT": true, "GIT_EXEC_PATH": true, "GIT_ASKPASS": true,
	"LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "DYLD_INSERT_LIBRARIES": true,
	"PATH": true, "ENV": true, "BASH_ENV": true, "PROMPT_COMMAND": true, "IFS": true,
	"PAGER": true, "EDITOR": true, "VISUAL": true, "SHELL": true,
}

// readOnlyDeniedCommands 给出常见写操作命令的**拒绝理由**（比「不在白名单」更有用：
// 模型知道被拒的是哪一类操作，能立刻换做法）。
var readOnlyDeniedCommands = map[string]string{
	"rm": "删除文件", "rmdir": "删除目录", "del": "删除文件", "erase": "删除文件",
	"mv": "移动/重命名", "move": "移动/重命名", "cp": "复制（可能覆盖）", "copy": "复制（可能覆盖）",
	"mkdir": "创建目录", "md": "创建目录", "touch": "创建/修改文件时间戳",
	"chmod": "修改权限", "chown": "修改属主", "chgrp": "修改属组", "attrib": "修改文件属性",
	"ln": "创建链接", "truncate": "截断文件", "dd": "原始写盘", "tee": "写文件",
	"shred": "销毁文件", "install": "安装/写文件", "mkfifo": "创建管道文件", "mknod": "创建设备节点",
	"sudo": "提权执行", "su": "切换用户", "doas": "提权执行", "runas": "提权执行",
	"kill": "终止进程", "killall": "终止进程", "pkill": "终止进程", "taskkill": "终止进程",
	"shutdown": "关机", "reboot": "重启", "poweroff": "关机", "halt": "关机",
	"systemctl": "服务管理", "service": "服务管理", "sc": "服务管理", "net": "系统/网络配置",
	"reg": "改注册表", "regedit": "改注册表", "schtasks": "计划任务", "crontab": "计划任务", "at": "计划任务",
	"tar": "打包/解包", "zip": "压缩/解压", "unzip": "解压", "gzip": "压缩/解压", "gunzip": "解压",
	"7z": "压缩/解压", "xz": "压缩/解压",
	"curl": "下载（可能写文件/发写请求）", "wget": "下载（会写文件）",
	"ssh": "远程执行", "scp": "远程传输", "rsync": "同步（会写目标）", "sftp": "远程传输", "ftp": "远程传输",
	"eval": "动态执行", "exec": "动态执行", "source": "执行脚本", "xargs": "间接执行命令",
	"nohup": "后台常驻", "watch": "重复执行", "timeout": "间接执行命令",
	"sh": "解释器（脚本内容无法静态判定）", "bash": "解释器（脚本内容无法静态判定）",
	"zsh": "解释器", "dash": "解释器", "ksh": "解释器", "fish": "解释器", "csh": "解释器", "tcsh": "解释器",
	"cmd": "解释器（脚本内容无法静态判定）", "powershell": "解释器（脚本内容无法静态判定）",
	"pwsh":   "解释器（脚本内容无法静态判定）",
	"python": "解释器（脚本内容无法静态判定）", "python3": "解释器（脚本内容无法静态判定）",
	"py": "解释器", "perl": "解释器", "ruby": "解释器", "node": "解释器", "deno": "解释器",
	"bun": "解释器", "php": "解释器", "lua": "解释器",
	"awk": "文本处理但可执行任意写/系统调用", "gawk": "文本处理但可执行任意写/系统调用",
	"mawk": "文本处理但可执行任意写/系统调用",
	// 包管理与构建（写依赖树/产物，属于代码与测试 Agent 的活）
	"npm": "包管理", "npx": "包管理/执行任意包", "pnpm": "包管理", "yarn": "包管理",
	"pip": "包管理", "pip3": "包管理", "pipx": "包管理", "poetry": "包管理", "uv": "包管理",
	"brew": "包管理", "apt": "包管理", "apt-get": "包管理", "yum": "包管理", "dnf": "包管理",
	"pacman": "包管理", "apk": "包管理", "winget": "包管理", "choco": "包管理", "scoop": "包管理",
	"cargo": "构建/包管理", "rustup": "工具链管理", "gem": "包管理",
	"go": "构建/测试（属于代码与测试 Agent）", "make": "构建", "cmake": "构建", "ninja": "构建",
	"gradle": "构建", "mvn": "构建", "dotnet": "构建", "msbuild": "构建", "tsc": "编译",
}

// readOnlyViolation 返回拒绝理由（空串 = 放行）。这是 bash_readonly 唯一的判据。
func readOnlyViolation(command string) string {
	segs, reason := scanShellCommand(command)
	if reason != "" {
		return reason
	}
	for _, words := range segs {
		if r := readOnlySegmentViolation(words); r != "" {
			return r
		}
	}
	return ""
}

// toolNudgeHint 是 bash_readonly 放行路径的**反干扰回填**（2026-12 工具选择
// 引导修复的第 6 项）：命令首词是 grep/cat（含 egrep/fgrep）时，在结果前回填
// 一行「专用工具」指引——模型有 ripgrep/read_file 却走 bash grep/cat 的根因
// 是三层模型可见信号全缺席/反向（描述、守则、清单），这是执行时的第四层兜底。
//
// 为什么做成纯函数：判定可单测（命中词表、环境赋值前缀跳过），注入与否由调用方
// 的会话级状态决定——本函数不做任何状态记忆。
//
// 为什么只回填一次（调用方负责）：每个结果都回填会很吵，一个会话提示一次已足够
// 改向；重复防刷屏由会话级 nudgeState（见下）承担，本函数只回答「该不该提示」。
const toolNudgeHint = "[提示] 内容检索可用 ripgrep 工具（大仓库快、免 shell 转义、行号可直接引用）；读文件用 read_file。"

// toolNudgeCommands 是需要回填指引的首词（小写、去 .exe 后缀后比较）。
// 只列「有专用工具且被大量误用」的：grep 系（→ripgrep）与 cat（→read_file）。
// head/tail/ls 不列——它们没有一一对应的专用工具或并非高频误用。
var toolNudgeCommands = map[string]bool{
	"grep": true, "egrep": true, "fgrep": true, "cat": true,
}

// toolNudgeHintFor 判定一条命令是否该回填专用工具指引（纯函数，无状态）。
// 返回提示文本；空串 = 不提示。取**第一个**命中段（管道里两侧都是 grep 也只提
// 一次——文本相同，重复回填没有信息量）。
func toolNudgeHintFor(command string) string {
	segs, reason := scanShellCommand(command)
	if reason != "" {
		return "" // 会被拒绝的命令不提示（拒绝路径有自己的出路文案）
	}
	for _, words := range segs {
		i := 0
		for i < len(words) && envAssignRe.MatchString(words[i]) {
			i++ // 跳过前缀环境变量赋值（与 readOnlySegmentViolation 同款）
		}
		if i >= len(words) {
			continue
		}
		name := strings.ToLower(filepath.Base(words[i]))
		name = strings.TrimSuffix(name, ".exe")
		if toolNudgeCommands[name] {
			return toolNudgeHint
		}
	}
	return ""
}

// nudgeStateKey 是「本会话 bash_readonly 反干扰提示已给过」的 ctx 键。
type nudgeStateKey struct{}

// NudgeState 记「本会话已回填过专用工具指引」，保证每会话只提示一次。
//
// 为什么是会话级 ctx 注入态（与 ReadState / todo sink 同一套机制与理由）：
// 注册表是进程级单例，父子会话并存时「提示过没有」必须各算各的——调研子会话
// 第一次被提示不该让主会话失去提示资格，反之亦然。
//
// 并发：同一会话的工具调用可能并行，自带互斥。
type NudgeState struct {
	mu     sync.Mutex
	nudged bool
}

// NewNudgeState 创建一个空的会话级提示记录。
func NewNudgeState() *NudgeState { return &NudgeState{} }

// WithNudgeState 把会话级提示记录放进 ctx（nil = 不注入——单测直调时不注入，
// 退化为每个结果都提示，行为与没有会话状态时一致）。
func WithNudgeState(ctx context.Context, st *NudgeState) context.Context {
	if st == nil {
		return ctx
	}
	return context.WithValue(ctx, nudgeStateKey{}, st)
}

// nudgeStateFrom 取 ctx 里的会话级提示记录（nil = 未注入）。
func nudgeStateFrom(ctx context.Context) *NudgeState {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(nudgeStateKey{}).(*NudgeState)
	return st
}

// ShouldNudge 记录并返回「本会话是否该回填提示」：首次调用返回 true（调用方
// 回填），之后返回 false——一次会话一条提示，靠这个状态防刷屏。
//
// 为什么不是「按命令去重」（同一命令提示一次）：模型的误用形态是多样的
// （先 cat 再 grep），按命令去重会提示好几遍；目的是**改向**，一次足够。
func (s *NudgeState) ShouldNudge() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nudged {
		return false
	}
	s.nudged = true
	return true
}

// readOnlySegmentViolation 判定一条简单命令（已按管道/分号/子 shell 切开）。
func readOnlySegmentViolation(words []string) string {
	// 跳过前缀环境变量赋值，但拦截可劫持命令执行的危险环境变量
	i := 0
	for i < len(words) && envAssignRe.MatchString(words[i]) {
		k, _, _ := strings.Cut(words[i], "=")
		if dangerousEnvPrefixes[strings.ToUpper(k)] {
			return "环境变量 " + k + " 可劫持只读命令执行任意外部程序，只读模式不允许"
		}
		i++
	}
	if i >= len(words) {
		return ""
	}
	words = words[i:]
	name := strings.ToLower(filepath.Base(words[0]))
	name = strings.TrimSuffix(name, ".exe")
	args := words[1:]

	if reason, denied := readOnlyDeniedCommands[name]; denied {
		return "命令 " + words[0] + " 是「" + reason + "」类操作，只读模式不允许"
	}
	switch name {
	case "git":
		return gitViolation(args)
	case "sqlite3":
		return sqliteViolation(args)
	case "rg":
		return rgViolation(args)
	case "find":
		return findViolation(args)
	case "sed":
		return sedViolation(args)
	case "sort":
		return sortViolation(args)
	case "env":
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				return "env 带参数即间接执行命令（" + a + "），只读模式不允许"
			}
		}
		return ""
	}
	if !readOnlyCommands[name] {
		return "命令 " + words[0] + " 不在只读命令白名单内"
	}
	return ""
}

// rgViolation 拦截 ripgrep 可执行外部预处理器的危险选项。
func rgViolation(args []string) string {
	for _, a := range args {
		if a == "--pre" || strings.HasPrefix(a, "--pre=") ||
			a == "--pre-glob" || strings.HasPrefix(a, "--pre-glob=") ||
			a == "--hostname-bin" || strings.HasPrefix(a, "--hostname-bin=") {
			return "rg 的 " + a + " 可执行外部程序，只读模式不允许"
		}
	}
	return ""
}

// findViolation：find 的 -exec/-delete/-fprint 系列都能写或执行。
func findViolation(args []string) string {
	blocked := []string{"-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprintf", "-fls"}
	for _, a := range args {
		for _, b := range blocked {
			if a == b {
				return "find 的 " + b + " 会执行命令/删除或写文件，只读模式不允许"
			}
		}
	}
	return ""
}

// sedViolation：放行只读 sed（如 sed -n '1,80p'），严禁原地修改（-i）、外部脚本文件（-f）
// 及表达式内的写文件/执行命令（w/W/e）。
var sedWriteCmdRe = regexp.MustCompile(`(?i)(^|[;{\s0-9$,/!])(w|e)(\s|$)`)

func sedViolation(args []string) string {
	expectExpr := false
	seenExpr := false
	for _, a := range args {
		if expectExpr {
			expectExpr = false
			seenExpr = true
			if sedWriteCmdRe.MatchString(a) {
				return "sed 表达式含写文件或执行命令（w/e），只读模式不允许"
			}
			continue
		}
		if a == "-i" || strings.HasPrefix(a, "-i") || a == "--in-place" || strings.HasPrefix(a, "--in-place=") {
			return "sed 的 -i/--in-place 会原地改写文件，只读模式不允许"
		}
		if a == "-f" || strings.HasPrefix(a, "-f") || a == "--file" || strings.HasPrefix(a, "--file=") {
			return "sed 的 -f/--file 加载外部脚本无法静态判定，只读模式不允许"
		}
		if a == "-e" || a == "--expression" {
			expectExpr = true
			continue
		}
		if strings.HasPrefix(a, "-e") {
			seenExpr = true
			if sedWriteCmdRe.MatchString(a[2:]) {
				return "sed 表达式含写文件或执行命令（w/e），只读模式不允许"
			}
			continue
		}
		if strings.HasPrefix(a, "--expression=") {
			seenExpr = true
			if sedWriteCmdRe.MatchString(strings.TrimPrefix(a, "--expression=")) {
				return "sed 表达式含写文件或执行命令（w/e），只读模式不允许"
			}
			continue
		}
		if strings.HasPrefix(a, "-") {
			// 短选项组合如 -ni / -in
			if !strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], "if") {
				return "sed 选项 " + a + " 含写文件/外部脚本标志，只读模式不允许"
			}
			continue
		}
		if !seenExpr {
			seenExpr = true
			if sedWriteCmdRe.MatchString(a) {
				return "sed 表达式含写文件或执行命令（w/e），只读模式不允许"
			}
		}
	}
	return ""
}

// sortViolation：sort -o 直接写文件。
func sortViolation(args []string) string {
	for _, a := range args {
		if a == "-o" || strings.HasPrefix(a, "--output") {
			return "sort 的 -o/--output 会写文件，只读模式不允许"
		}
	}
	return ""
}

// gitReadOnlySubcommands 是 git 的只读子命令白名单（其余一律拒绝——写操作、别名、
// 管道执行都在「其余」里）。
var gitReadOnlySubcommands = map[string]bool{
	"log": true, "show": true, "diff": true, "status": true, "blame": true,
	"rev-parse": true, "rev-list": true, "ls-files": true, "ls-tree": true,
	"cat-file": true, "shortlog": true, "describe": true, "grep": true,
	"branch": true, "tag": true, "remote": true, "config": true, "reflog": true,
	"show-ref": true, "for-each-ref": true, "merge-base": true, "name-rev": true,
	"whatchanged": true, "count-objects": true, "diff-tree": true, "diff-index": true,
	"show-branch": true, "check-ignore": true, "check-attr": true, "symbolic-ref": true,
	"version": true, "help": true,
}

// gitReadValueFlags 是「带一个非开关参数、但本身只读」的 git 开关（branch/tag 的
// 过滤条件）。`git branch <name>` 会建分支，所以只认这些开关后面的参数。
var gitReadValueFlags = map[string]bool{
	"--contains": true, "--no-contains": true, "--merged": true, "--no-merged": true,
	"--points-at": true, "--sort": true, "--format": true, "--list": true, "-l": true,
	"--show-current": false, "--column": true, "--abbrev": true,
}

// gitViolation 判定一条 git 命令。三段：全局选项 → 子命令白名单 → 子命令参数。
func gitViolation(args []string) string {
	i := 0
	for i < len(args) {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			break
		}
		switch {
		case a == "-C" || a == "--git-dir" || a == "--work-tree" || a == "--namespace":
			i += 2 // 带一个目录参数
		case a == "--no-pager" || a == "--version" || a == "--help" || a == "-h":
			i++
		case strings.HasPrefix(a, "--git-dir=") || strings.HasPrefix(a, "--work-tree="):
			i++
		default:
			// -c/--config-env 可注入别名（`-c alias.x='!rm' x`）或分页器，
			// --exec-path 可换掉 git 的可执行目录——都不许。
			return "git 全局选项 " + a + " 不在只读白名单内"
		}
	}
	if i >= len(args) {
		return "" // 只有全局选项（如 git --version）
	}
	sub := args[i]
	rest := args[i+1:]
	if !gitReadOnlySubcommands[sub] {
		return "git " + sub + " 不是只读子命令（写操作/别名/未列入白名单）"
	}
	// 任何位置出现 --output 都是写文件（git log/diff 都支持）
	for _, a := range rest {
		if a == "--output" || strings.HasPrefix(a, "--output=") {
			return "git 的 --output 会写文件，只读模式不允许"
		}
	}
	switch sub {
	case "branch", "tag":
		return gitListRefsViolation(sub, rest)
	case "remote":
		if len(rest) == 0 {
			return ""
		}
		if rest[0] == "show" || rest[0] == "get-url" || strings.HasPrefix(rest[0], "-") {
			return ""
		}
		return "git remote " + rest[0] + " 会修改远端配置，只读模式不允许"
	case "config":
		for _, a := range rest {
			if a == "--list" || a == "-l" || strings.HasPrefix(a, "--get") {
				return ""
			}
		}
		return "git config 只在 --list/-l/--get 下只读；其余写法会写配置"
	case "reflog":
		if len(rest) > 0 && (rest[0] == "expire" || rest[0] == "delete") {
			return "git reflog " + rest[0] + " 会改写 reflog，只读模式不允许"
		}
	}
	return ""
}

// gitListRefsViolation：`git branch <name>` / `git tag <name>` 会创建引用；
// 只有「过滤参数跟在只读开关后面」的形态才放行。
func gitListRefsViolation(sub string, args []string) string {
	for i, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if i > 0 && gitReadValueFlags[args[i-1]] {
			continue
		}
		return "git " + sub + " " + a + " 会创建/改写引用，只读模式不允许"
	}
	return ""
}

// sqliteWriteRe 命中 SQL 里的写操作关键字（大小写不敏感）。
var sqliteWriteRe = regexp.MustCompile(`(?i)\b(insert|update|delete|drop|alter|create|attach|detach|vacuum|reindex|replace|begin|commit|rollback|savepoint|release|pragma)\b`)

// sqliteReadDotCommands 是允许的 sqlite3 点命令（读结构/设置输出格式）。
var sqliteReadDotCommands = map[string]bool{
	".tables": true, ".schema": true, ".indexes": true, ".indices": true, ".mode": true,
	".headers": true, ".width": true, ".databases": true, ".dump": true, ".timeout": true,
	".nullvalue": true, ".separator": true, ".show": true, ".stats": true, ".timer": true,
	".help": true, ".quit": true, ".exit": true,
}

// sqliteViolation 判定 sqlite3 调用：只放行查询（SQL 里不得有写关键字）、
// 只读点命令与 -readonly/-ro 开关。
func sqliteViolation(args []string) string {
	for _, a := range args {
		trimmed := strings.TrimSpace(a)
		la := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(trimmed, "."):
			cmdTok := la
			if idx := strings.IndexAny(cmdTok, " \t\r\n"); idx > 0 {
				cmdTok = cmdTok[:idx]
			}
			if !sqliteReadDotCommands[cmdTok] {
				return "sqlite3 点命令 " + cmdTok + " 会写库或执行外部命令（只允许 " +
					".tables/.schema/.indexes/.mode/.headers/.dump 等只读命令）"
			}
		case la == "-cmd" || strings.HasPrefix(la, "-cmd=") || la == "-init" || strings.HasPrefix(la, "-init"):
			return "sqlite3 的 " + a + " 会执行启动脚本/附加 SQL，只读模式不允许"
		case strings.HasPrefix(trimmed, "-"):
			continue
		default:
			if m := sqliteWriteRe.FindString(trimmed); m != "" {
				return "SQL 里含写操作关键字 " + strings.ToUpper(m) + "，只读模式只允许 SELECT/EXPLAIN 查询"
			}
		}
	}
	return ""
}

// scanShellCommand 把命令切成「简单命令的 token 序列」，并在切分过程中拒绝无法
// 静态判定的结构（重定向、命令替换、子 shell 之外的写入口）。
//
// 为什么要自己扫一遍而不是 strings.Fields：引号里的 `>` / `|` 是普通字符
// （`grep -r "a|b" .`），而引号外的它们才是操作符——直接按空白切会把两者混为一谈，
// 于是要么误放行（`ls; rm -rf x` 被当成一条命令）要么误拒绝。
func scanShellCommand(command string) ([][]string, string) {
	var (
		segs    [][]string
		words   []string
		word    strings.Builder
		hasWord bool
	)
	flushWord := func() {
		if hasWord {
			words = append(words, word.String())
			word.Reset()
			hasWord = false
		}
	}
	flushSegment := func() {
		flushWord()
		if len(words) > 0 {
			segs = append(segs, words)
			words = nil
		}
	}

	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch c {
		case '\'':
			hasWord = true
			for i++; i < len(runes); i++ {
				if runes[i] == '\'' {
					break
				}
				word.WriteRune(runes[i])
			}
		case '"':
			hasWord = true
			for i++; i < len(runes); i++ {
				if runes[i] == '\\' && i+1 < len(runes) {
					i++
					word.WriteRune(runes[i])
					continue
				}
				if runes[i] == '"' {
					break
				}
				if runes[i] == '$' && i+1 < len(runes) && runes[i+1] == '(' {
					return nil, "命令替换 $( ) 的内容无法静态判定，只读模式不允许"
				}
				if runes[i] == '`' {
					return nil, "反引号命令替换的内容无法静态判定，只读模式不允许"
				}
				word.WriteRune(runes[i])
			}
		case '\\':
			if i+1 < len(runes) {
				i++
				word.WriteRune(runes[i])
				hasWord = true
			}
		case ' ', '\t', '\r':
			flushWord()
		case '\n':
			flushSegment()
		case ';':
			flushSegment()
		case '&':
			if i+1 < len(runes) && runes[i+1] == '&' {
				flushSegment()
				i++
				continue
			}
			flushSegment() // 单个 & = 后台执行
		case '|':
			if i+1 < len(runes) && runes[i+1] == '|' {
				flushSegment()
				i++
				continue
			}
			flushSegment()
		case '(', ')':
			flushSegment() // 子 shell / 分组：切开后逐段判定
		case '<', '>':
			// 无害重定向放行（2026-12 用户反馈：调研 Agent 2,947 次调用死在
			// `2>/dev/null` 上——占 bash_readonly 拒绝量的 16.8%，错误榜第一名）：
			// 丢弃输出（>/dev/null）与流转（2>&1、1>&2、&>/dev/null）不落盘也不换
			// 输入源，静态可判定为只读；其余（> file、>> file、< file）仍一律拒绝。
			// 整个重定向 token 消费掉（不进 word——它是操作符不是命令参数）。
			// fd 前缀（`2>` 的 2）此刻在 word 缓冲里：紧邻 > 的纯数字 word 按
			// bash 分词规则是 fd 而不是命令参数——丢弃它，别让它混进下一个词。
			fdPrefix := hasWord && isAllDigits(word.String())
			end, reason := redirectScan(runes, i)
			if reason != "" {
				return nil, reason
			}
			if end <= i {
				return nil, "重定向（" + string(c) + "）会写文件或读非预期输入，只读模式不允许" +
					"（放行：>/dev/null、2>/dev/null、2>&1、&>/dev/null；其余会写文件）"
			}
			if fdPrefix {
				word.Reset()
				hasWord = false
			} else {
				flushWord()
			}
			i = end - 1 // for 循环的 i++ 会补上
			continue
		case '`':
			return nil, "反引号命令替换的内容无法静态判定，只读模式不允许"
		case '$':
			if i+1 < len(runes) && runes[i+1] == '(' {
				return nil, "命令替换 $( ) 的内容无法静态判定，只读模式不允许"
			}
			word.WriteRune(c)
			hasWord = true
		case '#':
			if !hasWord {
				// 注释到行尾（引号内的 # 已在上面的分支里被当作普通字符）
				for i < len(runes) && runes[i] != '\n' {
					i++
				}
				flushSegment()
			} else {
				word.WriteRune(c)
			}
		default:
			word.WriteRune(c)
			hasWord = true
		}
	}
	flushSegment()
	if len(segs) == 0 {
		return nil, "命令为空"
	}
	return segs, ""
}

// redirectScan 判定 runes[i] 起的重定向是否无害，返回 (end, 拒绝理由)。
//
// end > i = 无害，end 是重定向 token 之后的绝对下标（调用方跳到那里）；
// end == i（空 reason）= 写文件/换输入源（> file、>>、<），按原语义拒绝；
// reason 非空 = 结构上无法判定，直接拒绝。
//
// 放行面（每种形态都对应调研 Agent 的真实调用）：
//   - `>/dev/null`、`2>/dev/null`（含空格变体 `2> /dev/null`）——丢弃输出
//   - `2>&1`、`1>&2`、`>&1`——fd 间流转，不落盘（fd 数字紧邻 > 时在
//     word 缓冲里，由调用方按 fd 丢弃，这里只看 > 之后的部分）
//
// 两条防绕过纪律（bash 的分词规则与直觉不同，放宽前必须逐条对齐）：
//   - **裸数字目标是文件名不是 fd**：`>2` 会建文件 "2"，`>1file` 会建
//     "1file"——fd 复制只认 `>&N`（& 必须紧跟 >），所以 > 后的数字分支
//     只存在于 `>&` 形态里；
//   - **目标必须被分隔符终结**：`>/dev/nullfoo` 与 `>&1file` 都是合法 bash
//     写法且都落盘——放行的目标后面必须紧跟分隔符（空白/;/|/&/括号/换行/结尾），
//     否则按「写文件」拒绝。
//
// 拒绝面不动：`> file`、`>> file`、`< file`、`<<`（heredoc）、`&>file`（落盘）。
func redirectScan(runes []rune, i int) (int, string) {
	// isDelimAt 报告 j 是否越过 token 边界（j==len = 命令结尾，也算边界）
	isDelimAt := func(j int) bool {
		if j >= len(runes) {
			return true
		}
		switch runes[j] {
		case ' ', '\t', '\r', '\n', ';', '|', '&', '(', ')', '<', '>':
			return true
		}
		return false
	}
	isNullSinkAt := func(j int) (int, bool) {
		for _, sink := range []string{"/dev/null", "$null", "NUL", "nul"} {
			if j+len(sink) <= len(runes) && strings.EqualFold(string(runes[j:j+len(sink)]), sink) && isDelimAt(j+len(sink)) {
				return j + len(sink), true
			}
		}
		return 0, false
	}
	skipSpaces := func(j int) int {
		for j < len(runes) && (runes[j] == ' ' || runes[j] == '\t') {
			j++
		}
		return j
	}

	switch runes[i] {
	case '>':
		j := i + 1
		// `>>`（追加）恒为写文件——拒绝
		if j < len(runes) && runes[j] == '>' {
			return i, ""
		}
		// `>&N`：fd 复制（`>&1`、`>&2`）——N 后面必须被分隔符终结
		//（`>&1file` 是合法 bash 写法且写文件，不能按前缀放过）
		if j < len(runes) && runes[j] == '&' {
			j = skipSpaces(j + 1)
			if j < len(runes) && runes[j] >= '1' && runes[j] <= '2' && isDelimAt(j+1) {
				return j + 1, ""
			}
			return i, ""
		}
		// `>/dev/null` / `>$null` / `>NUL`（含空格变体）：丢弃输出
		j = skipSpaces(j)
		if end, ok := isNullSinkAt(j); ok {
			return end, ""
		}
		return i, ""
	case '<':
		// `<` 一律拒绝（读非预期输入；`<<` heredoc 结构更复杂）——
		// 拒绝面保持最小变化。
		return i, ""
	}
	return i, "无法解析的重定向结构"
}

// isAllDigits 报告 s 是否为纯数字（fd 前缀的判定口径）。丢弃的前提是整个
// 重定向本身已判定为无害，宽松一点不影响安全——误判的代价只是把一个数字
// 参数丢了（如 `rg 42` 的 42 紧邻 > 时本就不是 rg 的参数）。
func isAllDigits(s string) bool {
	if s == "" || len(s) > 2 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
