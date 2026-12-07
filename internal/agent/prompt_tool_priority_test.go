// 工具优先级纪律的钉子（2026-12 工具选择引导修复）。
//
// 为什么钉在守则层与工具摘要层：模型有 ripgrep 却用 bash grep、有专用工具却走
// bash 的根因是三层模型可见信号全缺席/反向（工具描述、systemPromptTools 摘要、
// 全局守则）——修复把优先级写进这三层，本文件钉住守则层与摘要层不在场就报错。
// 描述层（tools/bash.go 与 store 种子）的断言在各自包里。
package agent

import (
	"strings"
	"testing"

	"github.com/moyunteng/lxcode/internal/tools"
)

// TestToolPriorityRuleInGlobalFooter：全局守则必须有「专用工具优先」条目，
// 且三档 todo 模式下都在场（它插在 todo 占位之后，off 档编号顺延不影响在场）。
func TestToolPriorityRuleInGlobalFooter(t *testing.T) {
	for _, footer := range []string{
		systemPromptFooter("strict"), systemPromptFooter("normal"), systemPromptFooter("off"),
	} {
		if !strings.Contains(footer, "有专用工具的场景必须用专用工具") {
			t.Fatalf("守则缺少工具优先级纪律条目: %q", footer)
		}
		if !strings.Contains(footer, "bash 只做终端操作与专用工具覆盖不了的组合场景") {
			t.Fatalf("守则的工具优先级条目应给 bash 划定兜底定位: %q", footer)
		}
	}
}

// TestToolPriorityAcrossVisibleLayers：内核注册表里的模型可见文本同源——
// bash 的定位收窄到「终端操作」，已彻底移除 bash_readonly；
// ripgrep 是 binary 工具（Desc 来自目录种子，经 CustomDef 同步），它的优先级句
// 断言在 store 层（TestSeedToolDescriptionsGuideToolChoice）。
func TestToolPriorityAcrossVisibleLayers(t *testing.T) {
	r := tools.New()
	if _, ok := r.Get("bash_readonly"); ok {
		t.Fatal("bash_readonly 已退役，不应继续注册")
	}
	bash, ok := r.Get("bash")
	if !ok {
		t.Fatal("注册表缺 bash")
	}
	if !strings.Contains(bash.Description, "终端操作专用") {
		t.Errorf("bash 的 Description 应收窄到终端操作定位: %q", bash.Description)
	}
	if _, ok := systemPromptTools["bash_readonly"]; ok {
		t.Error("systemPromptTools 不应残留 bash_readonly")
	}
}
