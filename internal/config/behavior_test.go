package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBehaviorDefaultOnMissing(t *testing.T) {
	b := LoadBehavior(filepath.Join(t.TempDir(), "behavior.json"))
	if b.TodoPrompt != TodoPromptStrict {
		t.Fatalf("文件缺失应回落默认 strict，got %q", b.TodoPrompt)
	}
}

func TestBehaviorRoundtrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "behavior.json")
	if err := SaveBehavior(path, Behavior{TodoPrompt: TodoPromptNormal}); err != nil {
		t.Fatalf("SaveBehavior: %v", err)
	}
	if b := LoadBehavior(path); b.TodoPrompt != TodoPromptNormal {
		t.Fatalf("往返不一致：want normal, got %q", b.TodoPrompt)
	}
	if err := SaveBehavior(path, Behavior{TodoPrompt: TodoPromptOff}); err != nil {
		t.Fatalf("SaveBehavior: %v", err)
	}
	if b := LoadBehavior(path); b.TodoPrompt != TodoPromptOff {
		t.Fatalf("往返不一致：want off, got %q", b.TodoPrompt)
	}
}

func TestBehaviorCorruptFallsBackToDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "behavior.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b := LoadBehavior(path); b.TodoPrompt != TodoPromptStrict {
		t.Fatalf("损坏文件应回落默认 strict，got %q", b.TodoPrompt)
	}
}

func TestBehaviorInvalidFieldFallsBackToDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "behavior.json")
	raw, _ := json.Marshal(map[string]string{"todoPrompt": "aggressive"})
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if b := LoadBehavior(path); b.TodoPrompt != TodoPromptStrict {
		t.Fatalf("非法档位应回落默认 strict，got %q", b.TodoPrompt)
	}
}

func TestSaveBehaviorNormalizesEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "behavior.json")
	if err := SaveBehavior(path, Behavior{}); err != nil {
		t.Fatalf("SaveBehavior: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var b Behavior
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	if b.TodoPrompt != TodoPromptStrict {
		t.Fatalf("空值落盘应归一为 strict，got %q", b.TodoPrompt)
	}
}

// 热加载语义：读侧每次现读文件——外部（设置页 set 或手改）改完磁盘，
// 下一次 LoadBehavior（= 下一轮 chat.send）就是新值，不需要重启或重开会话。
func TestBehaviorHotReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "behavior.json")
	if err := SaveBehavior(path, Behavior{TodoPrompt: TodoPromptStrict}); err != nil {
		t.Fatal(err)
	}
	if b := LoadBehavior(path); b.TodoPrompt != TodoPromptStrict {
		t.Fatalf("初始应为 strict，got %q", b.TodoPrompt)
	}
	// 模拟手改磁盘（不经 SaveBehavior——reloadLoop 检测的就是这种）
	if err := os.WriteFile(path, []byte(`{"todoPrompt":"off"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if b := LoadBehavior(path); b.TodoPrompt != TodoPromptOff {
		t.Fatalf("热加载后应为 off，got %q", b.TodoPrompt)
	}
}

// 流式 idle 看门狗阈值（2026-12 busy 假死链批）：指针三态——键缺席 = 默认
// （保守 5 分钟，长思考模型的合法事件间隔在分钟级）、显式 0 = 关闭、负值回落
// 默认。server 的每轮现读共用 StreamIdleTimeout 这一份口径。
func TestBehaviorStreamIdleTimeout(t *testing.T) {
	// 键缺席（nil）= 默认阈值
	if got := (Behavior{}).Normalized().StreamIdleTimeout(); got != StreamIdleTimeoutDefault {
		t.Fatalf("键缺席应回落默认 %d，得到 %d", StreamIdleTimeoutDefault, got)
	}
	// 显式 0 = 不启用（用户主动关掉护栏——读侧不得擅自复活）
	zero := 0
	if got := (Behavior{StreamIdleTimeoutMinutes: &zero}).Normalized().StreamIdleTimeout(); got != 0 {
		t.Fatalf("显式 0 应保持 0（不启用），得到 %d", got)
	}
	// 负值 = 填错，回落默认
	neg := -3
	if got := (Behavior{StreamIdleTimeoutMinutes: &neg}).Normalized().StreamIdleTimeout(); got != StreamIdleTimeoutDefault {
		t.Fatalf("负值应回落默认，得到 %d", got)
	}
	// 显式值原样生效
	v := 15
	if got := (Behavior{StreamIdleTimeoutMinutes: &v}).StreamIdleTimeout(); got != 15 {
		t.Fatalf("显式 15 应原样生效，得到 %d", got)
	}
}
