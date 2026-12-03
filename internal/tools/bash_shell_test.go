// bash 工具的原生 shell 选择与语法提示测试。
package tools

import (
	"runtime"
	"strings"
	"testing"
)

func TestSelectShellNativePlatform(t *testing.T) {
	sh := selectShell()
	if runtime.GOOS == "windows" {
		if !sh.isPowerSh {
			t.Fatalf("Windows 应选择 PowerShell（pwsh 或 powershell），得到 %+v", sh)
		}
		if sh.name != "pwsh" && sh.name != "powershell" {
			t.Fatalf("未知的 Windows shell 名称: %q", sh.name)
		}
		return
	}
	if sh.isPowerSh || sh.name != "sh" {
		t.Fatalf("Unix 应选择 sh，得到 %+v", sh)
	}
}

func TestShellSyntaxHintForPowerShell51(t *testing.T) {
	hint := shellSyntaxHint(shellSpec{path: "powershell.exe", name: "powershell", isPowerSh: true, isPwsh7: false})
	for _, want := range []string{"PowerShell 5.1", "UTF-8", "&&"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("PS 5.1 提示缺少 %q: %s", want, hint)
		}
	}
}

func TestShellSyntaxHintForPwsh7(t *testing.T) {
	hint := shellSyntaxHint(shellSpec{path: "pwsh.exe", name: "pwsh", isPowerSh: true, isPwsh7: true})
	for _, want := range []string{"PowerShell 7+", "UTF-8", "&&"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("pwsh 7+ 提示缺少 %q: %s", want, hint)
		}
	}
}

func TestBashDescriptionMatchesSelectedShell(t *testing.T) {
	d := bashDef(New())
	sh := selectShell()
	if !strings.Contains(d.Description, sh.name) {
		t.Fatalf("描述应点名实际 shell %q: %s", sh.name, d.Description)
	}
}
