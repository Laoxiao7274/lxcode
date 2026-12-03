// sleepguard.go —— 纯 sleep / Start-Sleep 硬拦与等待纪律指引。
package tools

import (
	"regexp"
	"strings"
)

const sleepJobWaitHint = "等待纪律：不要写纯 sleep/Start-Sleep 盲等。\n" +
	"- 常规构建/测试/脚本直接同步执行即可（默认等待 120s，可设 timeout_sec 最长 600s；超时后会自动转入后台任务）；\n" +
	"- 已有后台任务用 job(action=\"status\", job_id=…) 查看状态与最新输出，结束后系统会自动通知；\n" +
	"- 常驻服务（dev server 等）才用 background=true 启动。"

const sleepComboHint = "[等待纪律] 命令里带 sleep：常规构建/测试请直接同步执行（默认 120s，上限 600s）；已有后台任务请用 job(action=\"status\") 查询，不要用 sleep 预估等待时长。"

// pureSleepCommand 判定命令是否实质为纯 sleep / Start-Sleep。
func pureSleepCommand(command string) (hint string, blocked bool) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return "", false
	}
	core := strings.TrimSpace(StripTrailingEcho(cmd))
	if core == "" {
		return "", false
	}
	if IsPureSleep(core) {
		return sleepJobWaitHint, true
	}
	if !containsSleepToken(core) || pollLoopRe.MatchString(core) {
		return "", false
	}
	return sleepComboHint, false
}

// StripTrailingEcho 去掉尾随的 echo / Write-Output 段，返回核心命令。
func StripTrailingEcho(cmd string) string {
	for {
		i := strings.LastIndexAny(cmd, ";&")
		if i < 0 {
			return cmd
		}
		tail := strings.TrimSpace(cmd[i+1:])
		if tail == "" {
			cmd = strings.TrimRight(cmd[:i], ";& \t\n")
			continue
		}
		lower := strings.ToLower(tail)
		if lower == "echo" || strings.HasPrefix(lower, "echo ") || strings.HasPrefix(lower, "echo\t") ||
			lower == "write-output" || strings.HasPrefix(lower, "write-output ") {
			cmd = cmd[:i]
			continue
		}
		return cmd
	}
}

var (
	sleepCmdRe = regexp.MustCompile(`(?i)^(?:env\s+\S+=\S+\s+)*(?:sleep|start-sleep)(?:\s+-\S+)*(?:\s+(\d+(?:\.\d+)?)([a-z]?))+$`)
	sleepToken = regexp.MustCompile(`(?i)(?:^|[;&|\s(])(?:sleep|start-sleep)(?:$|[;&|\s)])`)
	pollLoopRe = regexp.MustCompile(`(?i)\b(?:while|until)\b[\s\S]*\b(?:do|\{)\b[\s\S]*\b(?:done|\})\b`)
)

// IsPureSleep 判断核心命令是否就是一条 sleep / Start-Sleep。
func IsPureSleep(core string) bool {
	return sleepCmdRe.MatchString(core)
}

func containsSleepToken(core string) bool {
	return sleepToken.MatchString(core)
}
