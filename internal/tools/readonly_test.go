// 只读 bash（bash_readonly）的判据钉子（2026-12 用户反馈：调研 Agent 没有
// 执行面，读不了本地数据——查 SQLite 聚合跑不了 sqlite3、看历史跑不了 git log）。
//
// 这一层是**唯一的安全边界**（只读工具没有确认门可依赖），所以放行的每一条
// 都要钉住，拒绝的每一类也都要钉住——放宽一条 = 调研 Agent 拿到一个写入口。
package tools

import (
	"context"
	"strings"
	"testing"
)

// TestBashReadOnlyDefShape：只读 bash 的工具声明——低危 + 不变更外部世界
// （strict 只读档据此放行）、无确认门（只读命令不该让用户逐条点确认）。
func TestBashReadOnlyDefShape(t *testing.T) {
	r := New()
	d, ok := r.Get(bashReadOnlyName)
	if !ok {
		t.Fatalf("注册表缺 %s（调研 Agent 的执行面）", bashReadOnlyName)
	}
	if d.Risk != RiskLow || d.Mutates {
		t.Fatalf("%s 应为低危 + 不变更外部世界（strict 只读档必须可用）: risk=%v mutates=%v",
			bashReadOnlyName, d.Risk, d.Mutates)
	}
	if p := d.Confirm(context.Background(), []byte(`{"command":"ls"}`)); p != "" {
		t.Fatalf("只读命令不该弹确认门: %q", p)
	}
	// 完整 bash 不受影响：仍是高危 + 变更 + 走确认门
	full, _ := r.Get("bash")
	if full.Risk != RiskHigh || !full.Mutates {
		t.Fatalf("完整 bash 应保持高危 + 变更: risk=%v mutates=%v", full.Risk, full.Mutates)
	}
	if p := full.Confirm(context.Background(), []byte(`{"command":"ls"}`)); !strings.Contains(p, "ls") {
		t.Fatalf("完整 bash 仍应走确认门: %q", p)
	}
}

// TestReadOnlyAllowsReadCommands：只读命令放行（含调研的真实需求：查库/看历史/
// 统计规模/管道过滤）。
func TestReadOnlyAllowsReadCommands(t *testing.T) {
	cases := []string{
		"ls -la",
		"cat README.md",
		"wc -l internal/*.go",
		"grep -rn \"timeout\" internal/",
		"find . -name '*.go'",
		"git log --oneline -5",
		"git diff HEAD~1 -- internal/agent",
		"git status",
		"git show HEAD:AGENTS.md",
		"git branch -a",
		"git tag --list",
		"git config --get user.name",
		"git remote -v",
		"sqlite3 sessions.db 'select count(*) from messages'",
		"sqlite3 -readonly sessions.db 'select role, count(*) from messages group by role'",
		"sqlite3 sessions.db .tables",
		"ls | grep go",                  // 管道：两侧都是只读命令
		"grep -rn 'a|b' .",              // 引号里的 | 是普通字符
		"FOO=1 ls",                      // 前缀环境变量赋值不是命令
		"cat a.txt; cat b.txt",          // 分号分段，两段都只读
		"sort -n counts.txt",            // 不带 -o 的排序只读
		"echo done",                     // 纯输出
		"git log --format='%h %s' -3",   // 引号参数里的 % 不影响判定
		"sqlite3 db 'select 1' .tables", // 查询 + 只读点命令
	}
	for _, c := range cases {
		if v := readOnlyViolation(c); v != "" {
			t.Errorf("只读命令应放行 %q，实际被拒: %s", c, v)
		}
	}
}

// TestReadOnlyRejectsWriteCommands：写操作与无法静态判定的结构一律拒绝。
func TestReadOnlyRejectsWriteCommands(t *testing.T) {
	cases := []struct {
		cmd  string
		want string // 拒绝理由里应出现的片段（让模型知道被拒的是哪一类）
	}{
		{"rm -rf build", "删除"},
		{"mv a.txt b.txt", "移动"},
		{"cp a.txt b.txt", "复制"},
		{"mkdir newdir", "创建目录"},
		{"touch a.txt", "创建/修改"},
		{"chmod +x run.sh", "权限"},
		{"echo hi > out.txt", "重定向"},
		{"cat a.txt >> b.txt", "重定向"},
		{"ls; rm -rf x", "删除"},
		{"bash -c 'rm -rf x'", "解释器"},
		{"sh script.sh", "解释器"},
		{"python tools.py", "解释器"},
		{"node build.mjs", "解释器"},
		{"powershell -Command Get-Process", "解释器"},
		{"sudo ls", "提权"},
		{"kill 1234", "终止进程"},
		{"curl https://example.com", "下载"},
		{"wget https://example.com/x", "下载"},
		{"npm install", "包管理"},
		{"go test ./...", "构建"},
		{"make build", "构建"},
		{"find . -delete", "-delete"},
		{"find . -exec rm {} ;", "-exec"},
		{"sort -o out.txt in.txt", "-o"},
		{"sed -i 's/a/b/' f.txt", "sed"},
		{"awk '{print}' f.txt", "awk"},
		{"ls $(rm -rf x)", "命令替换"},
		{"ls `rm -rf x`", "反引号"},
		{"xargs rm", "xargs"},
		{"eval 'rm x'", "动态执行"},
		{"git push", "不是只读子命令"},
		{"git commit -m x", "不是只读子命令"},
		{"git checkout main", "不是只读子命令"},
		{"git branch new-branch", "创建/改写引用"},
		{"git tag v1", "创建/改写引用"},
		{"git remote add origin url", "远端配置"},
		{"git config user.name x", "写配置"},
		{"git -c alias.x='!rm -rf y' x", "全局选项"},
		{"git log --output=out.txt", "--output"},
		{"sqlite3 db 'delete from messages'", "写操作关键字"},
		{"sqlite3 db 'DROP TABLE messages'", "写操作关键字"},
		{"sqlite3 db 'pragma journal_mode=wal'", "写操作关键字"},
		{"sqlite3 db .shell", "点命令"},
		{"sqlite3 db .output /tmp/x", "点命令"},
		{"unknowncmd --flag", "不在只读命令白名单内"},
	}
	for _, c := range cases {
		v := readOnlyViolation(c.cmd)
		if v == "" {
			t.Errorf("写操作/不可判定结构应被拒 %q", c.cmd)
			continue
		}
		if !strings.Contains(v, c.want) {
			t.Errorf("%q 的拒绝理由应含 %q（模型要知道被拒的是哪一类），实际: %s", c.cmd, c.want, v)
		}
	}
}

// TestReadOnlyRedirectMatrix：无害重定向放行矩阵（2026-12 P1：`2>/dev/null`
// 占 bash_readonly 拒绝量的 16.8%，错误榜第一名）。放行的每一种形态都钉住——
// 放宽一条 = 调研 Agent 拿到一个写入口，所以拒绝面同样逐条钉住。
func TestReadOnlyRedirectMatrix(t *testing.T) {
	allowed := []string{
		"grep -rn pattern . 2>/dev/null",
		"grep -rn pattern . 2> /dev/null", // 空格变体
		"grep -rn pattern . >/dev/null",
		"grep -rn pattern . > /dev/null",
		"grep -rn pattern . 2>&1", // stderr 并进 stdout（流转，不落盘）
		"grep -rn pattern . 1>&2",
		"grep -rn pattern . >&1",          // csh 风格
		"grep -rn pattern . 2>&1 | wc -l", // 与只读管道组合
		"ls 2>/dev/null; ls /",            // 与分号组合
		"find . -name '*.go' 2>/dev/null", // 真实被拒案例的形态
	}
	for _, c := range allowed {
		if v := readOnlyViolation(c); v != "" {
			t.Errorf("无害重定向应放行 %q，实际被拒: %s", c, v)
		}
	}
	rejected := []struct {
		cmd  string
		want string
	}{
		{"echo hi > out.txt", "重定向"},
		{"cat a.txt >> b.txt", "重定向"},     // 追加仍是写
		{"grep x . 2>&1 >file", "重定向"},    // 流转之后落盘——组合不豁免
		{"grep x . >2", "重定向"},            // 裸数字目标是文件名不是 fd
		{"grep x . >/dev/nullfoo", "重定向"}, // 目标未被分隔符终结 = 另一个文件
		{"grep x . >&1file", "重定向"},
		{"grep x . &>out.txt", "重定向"}, // 合并重定向到真文件 = 落盘
		{"cat < /etc/passwd", "重定向"},  // 换输入源
		{"cat <secret.txt", "重定向"},
		{"ls 2> err.log", "重定向"},
	}
	for _, c := range rejected {
		v := readOnlyViolation(c.cmd)
		if v == "" {
			t.Errorf("写文件/换输入源的重定向应被拒 %q", c.cmd)
			continue
		}
		if !strings.Contains(v, c.want) {
			t.Errorf("%q 的拒绝理由应含 %q，实际: %s", c.cmd, c.want, v)
		}
	}
}

// TestBashReadOnlyExecutesAndRejects：端到端——只读工具真能跑只读命令，
// 写命令被拒且回填「出路」（告诉模型该派给谁）。
func TestBashReadOnlyExecutesAndRejects(t *testing.T) {
	skipWithoutSh(t)
	r := New()
	ctx := context.Background()

	out := r.Execute(ctx, call(bashReadOnlyName, `{"command":"echo readonly-ok"}`))
	if !strings.Contains(out, "readonly-ok") {
		t.Fatalf("只读 bash 应能执行 echo: %q", out)
	}

	rejected := r.Execute(ctx, call(bashReadOnlyName, `{"command":"echo x > written.txt"}`))
	if !strings.Contains(rejected, "错误") || !strings.Contains(rejected, "只读") {
		t.Fatalf("写命令应被拒绝: %q", rejected)
	}
	if !strings.Contains(rejected, "代码 Agent") {
		t.Fatalf("拒绝理由应给出路（该派给谁）: %q", rejected)
	}

	// 后台任务在只读面上一律拒绝（生命周期与输出无法静态判定）
	bg := r.Execute(ctx, call(bashReadOnlyName, `{"command":"echo x","run_in_background":true}`))
	if !strings.Contains(bg, "错误") || !strings.Contains(bg, "后台") {
		t.Fatalf("只读面不支持后台任务: %q", bg)
	}

	// stdin 是第二条输入通道：`sqlite3 db` + stdin 里的写语句会绕过参数校验
	viaStdin := r.Execute(ctx, call(bashReadOnlyName, `{"command":"cat","stdin":"delete from messages"}`))
	if !strings.Contains(viaStdin, "错误") || !strings.Contains(viaStdin, "stdin") {
		t.Fatalf("只读面不接受 stdin: %q", viaStdin)
	}
}

// TestBashReadOnlyBlocksStdinSmuggling：stdin 走私——`sqlite3 db`（不带 SQL 参数）
// + stdin 里的写语句是绕过参数校验的最短路径，必须被拒。
func TestBashReadOnlyBlocksStdinSmuggling(t *testing.T) {
	r := New()
	// 命令本身通过白名单（sqlite3 只带库名），写操作藏在 stdin 里
	got := r.Execute(context.Background(),
		call(bashReadOnlyName, `{"command":"sqlite3 db.sqlite","stdin":"delete from messages;"}`))
	if !strings.Contains(got, "错误") || !strings.Contains(got, "stdin") {
		t.Fatalf("stdin 走私应被拒: %q", got)
	}
}

// TestFullBashStillUnrestricted：完整 bash 不受只读判据影响（写命令照常执行，
// 确认门由 agent 的权限档负责）——防止把只读校验误挂到共用执行核上。
func TestFullBashStillUnrestricted(t *testing.T) {
	skipWithoutSh(t)
	r := New()
	dir := t.TempDir()
	ctx := WithWorkDir(context.Background(), dir)
	out := r.Execute(ctx, call("bash", `{"command":"echo written > out.txt"}`))
	if strings.Contains(out, "错误") {
		t.Fatalf("完整 bash 的写命令不该被只读判据拦下: %q", out)
	}
}

// TestToolNudgeHintFor：放行路径的反干扰回填（2026-12 工具选择引导修复第 6 项）
// 的判定纯函数——grep 系/cat 命中回填、其他命令不回填、环境赋值前缀不影响、
// 会被拒绝的命令不提示（拒绝路径有自己的出路文案）。
func TestToolNudgeHintFor(t *testing.T) {
	hits := []string{
		"grep -rn pattern .",
		"grep -rn pattern . 2>/dev/null", // 无害重定向放行形态
		"cat README.md",
		"EGREP pattern .",    // 大小写归一
		"grep.exe pattern .", // .exe 后缀
		"FOO=1 grep -n x .",  // 环境赋值前缀
		"cat a.txt | wc -l",  // 管道里的 grep/cat
		"git log | grep fix", // 管道第二段命中
		"grep a .; grep b .", // 多段命中只提一次（文本相同无信息量）
	}
	for _, c := range hits {
		if got := toolNudgeHintFor(c); got != toolNudgeHint {
			t.Errorf("命令 %q 应回填专用工具指引，实际: %q", c, got)
		}
	}
	misses := []string{
		"ls -la",
		"wc -l internal/*.go",
		"git log --oneline -5",
		"sqlite3 db 'select 1'",
		"jq . data.json",
		"rg pattern .", // 已经在用 rg，不提示
		"echo hi",
		"ls | head -5",
	}
	for _, c := range misses {
		if got := toolNudgeHintFor(c); got != "" {
			t.Errorf("命令 %q 不应回填提示，实际: %q", c, got)
		}
	}
	// 会被拒绝的命令不提示（走拒绝路径的出路文案）
	if got := toolNudgeHintFor("grep x . > out.txt"); got != "" {
		t.Errorf("会被拒绝的重定向命令不应提示: %q", got)
	}
}

// TestNudgeStateOncePerSession：会话级一次性——首次 true，之后恒 false；
// nil 状态恒 false（未注入 = 调用方退化行为，但 nil 不该崩）。
func TestNudgeStateOncePerSession(t *testing.T) {
	s := NewNudgeState()
	if !s.ShouldNudge() {
		t.Fatal("首次调用应返回 true（该回填）")
	}
	for i := 0; i < 3; i++ {
		if s.ShouldNudge() {
			t.Fatalf("第 %d 次调用应返回 false（每会话只回填一次）", i+2)
		}
	}
	var nilState *NudgeState
	if nilState.ShouldNudge() {
		t.Fatal("nil 状态应返回 false")
	}
}

// TestBashReadOnlyNudgeEndToEnd：端到端——grep 命令的结果前有指引，第二次
// 同类调用不再有（会话级一次）；ls 不触发。
func TestBashReadOnlyNudgeEndToEnd(t *testing.T) {
	skipWithoutSh(t)
	r := New()
	ctx := context.Background()

	out := r.Execute(ctx, call(bashReadOnlyName, `{"command":"echo grep-result"}`))
	if strings.Contains(out, "ripgrep") {
		t.Fatalf("echo 不应触发指引: %q", out)
	}

	st := NewNudgeState()
	ctx = WithNudgeState(ctx, st)
	// grep 命中：提示在结果前（文件不存在也能拿到提示——回填不依赖命令成功）。
	first := r.Execute(ctx, call(bashReadOnlyName, `{"command":"grep -c pattern no-such-file.txt"}`))
	if !strings.Contains(first, "ripgrep") {
		t.Fatalf("grep 命中应回填指引: %q", first)
	}
	second := r.Execute(ctx, call(bashReadOnlyName, `{"command":"cat no-such-file.txt"}`))
	if strings.Contains(second, "ripgrep") {
		t.Fatalf("同会话第二次命中不应再回填（防刷屏）: %q", second)
	}
}

// TestReadOnlySedPolicy：sed 只读切片放行，就地写/脚本文件/写文件或命令执行子指令拒绝。
func TestReadOnlySedPolicy(t *testing.T) {
	allowed := []string{
		"sed -n '1,20p' README.md",
		"sed -n '10,30p' internal/store/store.go | head -5",
		"sed 's/foo/bar/g' README.md",
		"sed -e '1,5p' -n README.md",
	}
	for _, cmd := range allowed {
		if msg := readOnlyViolation(cmd); msg != "" {
			t.Errorf("只读 sed %q 应放行，却被拒: %s", cmd, msg)
		}
	}
	denied := []string{
		"sed -i 's/a/b/' a.txt",
		"sed -i.bak 's/a/b/' a.txt",
		"sed -ni '1,5p' a.txt",
		"sed --in-place 's/a/b/' a.txt",
		"sed -f script.sed a.txt",
		"sed '1w out.txt' a.txt",
		"sed '1W out.txt' a.txt",
		"sed '1e id' a.txt",
		"sed 's/a/b/e' a.txt",
		"sed 's/a/b/w out.txt' a.txt",
	}
	for _, cmd := range denied {
		if msg := readOnlyViolation(cmd); msg == "" {
			t.Errorf("带写入/执行语义的 sed %q 应被拒，却放行了", cmd)
		}
	}
}
