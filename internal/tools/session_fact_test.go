package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
)

type memFactStore struct {
	facts []SessionFact
}

func (m *memFactStore) List() ([]SessionFact, error) {
	return append([]SessionFact(nil), m.facts...), nil
}

func (m *memFactStore) Upsert(items []SessionFact) ([]SessionFact, error) {
	for _, it := range items {
		replaced := false
		for i := range m.facts {
			if m.facts[i].Key == it.Key {
				m.facts[i] = it
				replaced = true
				break
			}
		}
		if !replaced {
			m.facts = append(m.facts, it)
		}
	}
	return m.List()
}

func (m *memFactStore) Delete(key string) ([]SessionFact, error) {
	kept := m.facts[:0]
	for _, f := range m.facts {
		if f.Key != key {
			kept = append(kept, f)
		}
	}
	m.facts = kept
	return m.List()
}

func TestSessionFactToolCRUD(t *testing.T) {
	r := New()
	d, ok := r.Get(SessionFactToolName)
	if !ok {
		t.Fatalf("应注册 %s", SessionFactToolName)
	}
	if d.Risk != RiskLow || d.Mutates {
		t.Fatalf("%s 应为低危只读工作记忆工具，实际 Risk=%v Mutates=%v", SessionFactToolName, d.Risk, d.Mutates)
	}

	fs := &memFactStore{}
	ctx := WithFactStore(context.Background(), fs)
	exec := func(args string) string {
		var c llm.ToolCall
		c.Function.Name = SessionFactToolName
		c.Function.Arguments = args
		return r.Execute(ctx, c)
	}

	if out := exec(`{"action":"list"}`); !strings.Contains(out, "为空") {
		t.Fatalf("初始应为空: %s", out)
	}

	out := exec(`{"action":"set","key":"androidType.V2","value":"25号端口","source":"api.go:42","verified":true}`)
	if !strings.Contains(out, "[已实证] androidType.V2: 25号端口") || !strings.Contains(out, "api.go:42") {
		t.Fatalf("单条写入格式不对: %s", out)
	}

	out = exec(`{"action":"set","items":[{"key":"androidType.V3","value":"未知","verified":false},{"key":"androidType.V2","value":"25号端口(更新)","source":"api.go:45"}]}`)
	if !strings.Contains(out, "[未证实/待核实] androidType.V3: 未知") || !strings.Contains(out, "25号端口(更新)") {
		t.Fatalf("批量写入/更新不对: %s", out)
	}
	if len(fs.facts) != 2 {
		t.Fatalf("同名 key 应覆盖而非重复，实际 %d 条: %+v", len(fs.facts), fs.facts)
	}

	out = exec(`{"action":"delete","key":"androidType.V3"}`)
	if !strings.Contains(out, "已删除") || strings.Contains(out, "androidType.V3: 未知") {
		t.Fatalf("删除失败: %s", out)
	}
	if len(fs.facts) != 1 || fs.facts[0].Key != "androidType.V2" {
		t.Fatalf("删除后剩余不对: %+v", fs.facts)
	}
	_ = sessiondata.FormatSessionFacts(fs.facts)
}
