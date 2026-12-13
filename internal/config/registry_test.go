package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestRegistry 构造一个落在临时目录里的空注册表（config/ 目录尚不存在，
// 覆盖"首次运行 + 父目录缺失"路径）。
func newTestRegistry(t *testing.T) (*Registry, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config", "models.json")
	r, err := Load(path)
	if err != nil {
		t.Fatalf("Load 空注册表: %v", err)
	}
	return r, path
}

func sampleModel(id string) ModelConfig {
	return ModelConfig{
		ID:              id,
		BaseURL:         "http://127.0.0.1:8080/v1",
		Model:           id + "-q4_k_m",
		ContextWindow:   32768,
		MaxOutputTokens: 8192,
		Enabled:         true,
	}
}

func TestCRUD(t *testing.T) {
	r, path := newTestRegistry(t)

	if err := r.Add(sampleModel("a")); err != nil {
		t.Fatalf("Add a: %v", err)
	}
	if err := r.Add(sampleModel("b")); err != nil {
		t.Fatalf("Add b: %v", err)
	}

	got := r.List()
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("List 顺序不符（应按添加顺序）: %+v", got)
	}

	m, ok := r.Get("a")
	if !ok || m.Model != "a-q4_k_m" {
		t.Fatalf("Get a: %+v ok=%v", m, ok)
	}
	if _, ok := r.Get("ghost"); ok {
		t.Fatal("Get 不存在的模型应返回 false")
	}

	// 删除中间条目后顺序保持稳定
	if err := r.Remove("a"); err != nil {
		t.Fatalf("Remove a: %v", err)
	}
	got = r.List()
	if len(got) != 1 || got[0].ID != "b" {
		t.Fatalf("删除后 List 不符: %+v", got)
	}

	upd := sampleModel("b")
	upd.DisplayName = "B 改名"
	upd.Enabled = false
	if err := r.Update(upd); err != nil {
		t.Fatalf("Update b: %v", err)
	}
	if m, _ := r.Get("b"); m.DisplayName != "B 改名" || m.Enabled {
		t.Fatalf("Update 未生效: %+v", m)
	}
	if err := r.Update(sampleModel("ghost")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("更新不存在的条目应报 ErrNotFound, got %v", err)
	}

	// 变更即落盘：重载后状态保持
	r2, err := Load(path)
	if err != nil {
		t.Fatalf("重载: %v", err)
	}
	if m, ok := r2.Get("b"); !ok || m.DisplayName != "B 改名" || m.Enabled {
		t.Fatalf("持久化丢失: %+v ok=%v", m, ok)
	}
	if _, ok := r2.Get("a"); ok {
		t.Fatal("已删除的 a 不应持久化")
	}
}

func TestAddDuplicateID(t *testing.T) {
	r, _ := newTestRegistry(t)
	if err := r.Add(sampleModel("dup")); err != nil {
		t.Fatalf("首次 Add: %v", err)
	}
	if err := r.Add(sampleModel("dup")); !errors.Is(err, ErrDuplicateID) {
		t.Fatalf("重复 Add 应报 ErrDuplicateID, got %v", err)
	}
}

func TestValidate(t *testing.T) {
	r, _ := newTestRegistry(t)
	cases := []struct {
		name string
		mut  func(*ModelConfig)
		want string // 错误信息须包含的子串
	}{
		{"id 为空", func(m *ModelConfig) { m.ID = "" }, "id"},
		{"model 为空", func(m *ModelConfig) { m.Model = "" }, "model"},
		{"base_url 无 scheme", func(m *ModelConfig) { m.BaseURL = "127.0.0.1:8080" }, "base_url"},
		{"base_url 非 http 协议", func(m *ModelConfig) { m.BaseURL = "ftp://x/v1" }, "base_url"},
		{"base_url 无 host", func(m *ModelConfig) { m.BaseURL = "http://" }, "base_url"},
		{"format 非法", func(m *ModelConfig) { m.Format = "gemini" }, "format"},
		{"max_output 等于 context_window", func(m *ModelConfig) { m.MaxOutputTokens = 32768 }, "context_window"},
		{"context_window 为负", func(m *ModelConfig) { m.ContextWindow = -1 }, "负数"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := sampleModel("v")
			c.mut(&m)
			err := r.Add(m)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Add 应报含 %q 的错误, got %v", c.want, err)
			}
			if len(r.List()) != 0 {
				t.Fatal("校验失败的 Add 不应留下状态")
			}
		})
	}
}

func TestFormatNormalize(t *testing.T) {
	r, _ := newTestRegistry(t)
	m := sampleModel("fmt")
	m.Format = "" // 空 = openai，落盘归一化
	if err := r.Add(m); err != nil {
		t.Fatalf("Add: %v", err)
	}
	got, _ := r.Get("fmt")
	if got.Format != FormatOpenAI {
		t.Fatalf("空 format 应归一为 openai, got %q", got.Format)
	}
}

func TestRemoveRoleReferenced(t *testing.T) {
	r, _ := newTestRegistry(t)
	if err := r.Add(sampleModel("m1")); err != nil {
		t.Fatal(err)
	}
	if err := r.SetRole(RoleDefault, "m1"); err != nil {
		t.Fatal(err)
	}
	err := r.Remove("m1")
	if !errors.Is(err, ErrRoleInUse) {
		t.Fatalf("被角色引用时删除应报 ErrRoleInUse, got %v", err)
	}
	if !strings.Contains(err.Error(), RoleDefault) {
		t.Fatalf("错误应包含引用角色名: %v", err)
	}
	// 解绑后可删
	if err := r.SetRole(RoleDefault, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove("m1"); err != nil {
		t.Fatalf("解绑后删除: %v", err)
	}
}

func TestSetRole(t *testing.T) {
	r, _ := newTestRegistry(t)
	if err := r.Add(sampleModel("m1")); err != nil {
		t.Fatal(err)
	}
	if err := r.Add(sampleModel("m2")); err != nil {
		t.Fatal(err)
	}

	if err := r.SetRole("chat", "m1"); !errors.Is(err, ErrUnknownRole) {
		t.Fatalf("未知角色应报 ErrUnknownRole, got %v", err)
	}
	if err := r.SetRole(RoleVision, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("绑定不存在的模型应报 ErrNotFound, got %v", err)
	}

	disabled := sampleModel("m3")
	disabled.Enabled = false
	if err := r.Add(disabled); err != nil {
		t.Fatal(err)
	}
	if err := r.SetRole(RoleVision, "m3"); err == nil || !strings.Contains(err.Error(), "禁用") {
		t.Fatalf("禁用模型绑定角色应报错, got %v", err)
	}

	if err := r.SetRole(RoleVision, "m2"); err != nil {
		t.Fatalf("正常绑定: %v", err)
	}
	m, err := r.ModelForRole(RoleVision)
	if err != nil || m.ID != "m2" {
		t.Fatalf("ModelForRole: %+v err=%v", m, err)
	}

	if err := r.SetRole(RoleFast, "m1"); err != nil {
		t.Fatalf("绑定 RoleFast 失败: %v", err)
	}
	fm, err := r.ModelForRole(RoleFast)
	if err != nil || fm.ID != "m1" {
		t.Fatalf("ModelForRole(RoleFast): %+v err=%v", fm, err)
	}
	if err := r.SetRole(RoleFast, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ModelForRole(RoleFast); err == nil || !strings.Contains(err.Error(), "未绑定") {
		t.Fatalf("解绑 RoleFast 后应报未绑定, got %v", err)
	}

	// 解绑
	if err := r.SetRole(RoleVision, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ModelForRole(RoleVision); err == nil || !strings.Contains(err.Error(), "未绑定") {
		t.Fatalf("解绑后 ModelForRole 应报未绑定, got %v", err)
	}
	if _, err := r.ModelForRole("bogus"); !errors.Is(err, ErrUnknownRole) {
		t.Fatalf("未知角色应报 ErrUnknownRole, got %v", err)
	}
}

func TestRoleBindingsRoundTrip(t *testing.T) {
	r, path := newTestRegistry(t)
	if err := r.Add(sampleModel("m1")); err != nil {
		t.Fatal(err)
	}
	if err := r.SetRole(RoleDefault, "m1"); err != nil {
		t.Fatal(err)
	}
	r2, err := Load(path)
	if err != nil {
		t.Fatalf("重载: %v", err)
	}
	b := r2.RoleBindings()
	if b[RoleDefault] != "m1" || b[RoleVision] != "" {
		t.Fatalf("角色绑定 round-trip 不符: %+v", b)
	}
}

func TestLoadMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "no-such-dir", "models.json")
	r, err := Load(path)
	if err != nil {
		t.Fatalf("文件不存在应返回空注册表: %v", err)
	}
	if len(r.List()) != 0 {
		t.Fatal("应为空注册表")
	}
}

func TestLoadCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "JSON") {
		t.Fatalf("坏 JSON 应报错, got %v", err)
	}
}

func TestLoadBadVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	if err := os.WriteFile(path, []byte(`{"version":99,"models":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "版本") {
		t.Fatalf("版本不符应报错, got %v", err)
	}
}

func TestLoadRoleDangling(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	body := `{"version":1,"models":[{"id":"m","base_url":"http://x/v1","model":"m","enabled":true}],"roles":{"default":"ghost"}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("悬空角色引用应报错并指出模型 id, got %v", err)
	}
}

func TestLoadDuplicateID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	body := `{"version":1,"models":[{"id":"m","base_url":"http://x/v1","model":"m"},{"id":"m","base_url":"http://x/v1","model":"m"}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("重复 id 应报错, got %v", err)
	}
}

func TestAtomicWriteNoLeftovers(t *testing.T) {
	r, path := newTestRegistry(t)
	for i := 0; i < 5; i++ {
		if err := r.Add(sampleModel(fmt.Sprintf("m%d", i))); err != nil {
			t.Fatalf("Add m%d: %v", i, err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}
	// 落盘内容是带版本字段的合法 JSON
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f registryFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("落盘内容不是合法 JSON: %v", err)
	}
	if f.Version != fileVersion || len(f.Models) != 5 {
		t.Fatalf("落盘内容不符: version=%d models=%d", f.Version, len(f.Models))
	}
}

func TestReload(t *testing.T) {
	r, path := newTestRegistry(t)
	if err := r.Add(sampleModel("m1")); err != nil {
		t.Fatal(err)
	}

	// 模拟"手改文件"：m1 + m2 落盘
	other, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Add(sampleModel("m2")); err != nil {
		t.Fatal(err)
	}

	// Reload 应看到外部变更
	if err := r.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if len(r.List()) != 2 {
		t.Fatalf("Reload 后应看到 2 个模型, got %d", len(r.List()))
	}

	// 文件损坏：Reload 报错且旧状态保留（降级可用）
	if err := os.WriteFile(path, []byte("bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.Reload(); err == nil {
		t.Fatal("坏文件 Reload 应报错")
	}
	if len(r.List()) != 2 {
		t.Fatalf("Reload 失败后应保留旧状态, got %d", len(r.List()))
	}
}

func TestSnapshotChangesOnConnectionFields(t *testing.T) {
	r, _ := newTestRegistry(t)
	m := sampleModel("m1")
	m.Provider = "prov"
	m.DisplayName = "显示名"
	m.APIKey = "sk-secret"
	if err := r.Add(m); err != nil {
		t.Fatal(err)
	}
	base := r.Snapshot()

	// 改连接字段（api_key / base_url / enabled / format / 能力声明）→ 摘要必须变
	cases := []struct {
		name string
		mut  func(*ModelConfig)
	}{
		{"api_key 轮换", func(x *ModelConfig) { x.APIKey = "sk-other" }},
		{"api_key 清空", func(x *ModelConfig) { x.APIKey = "" }},
		{"base_url", func(x *ModelConfig) { x.BaseURL = "http://127.0.0.1:9999/v1" }},
		{"enabled", func(x *ModelConfig) { x.Enabled = false }},
		{"format", func(x *ModelConfig) { x.Format = FormatAnthropic }},
		{"capabilities", func(x *ModelConfig) { x.Capabilities.Reasoning = true }},
		{"display_name", func(x *ModelConfig) { x.DisplayName = "改个名" }},
		{"display_name 清空", func(x *ModelConfig) { x.DisplayName = "" }},
		{"model", func(x *ModelConfig) { x.Model = "other-q5" }},
		{"context_window", func(x *ModelConfig) { x.ContextWindow = 65536 }},
		{"max_output_tokens", func(x *ModelConfig) { x.MaxOutputTokens = 4096 }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cur, _ := r.Get("prov::m1")
			c.mut(&cur)
			if err := r.Update(cur); err != nil {
				t.Fatalf("Update: %v", err)
			}
			if r.Snapshot() == base {
				t.Fatalf("改 %s 后摘要不变（漏字段）", c.name)
			}
			// 还原：重加回原条目，恢复基线
			orig := m
			if err := r.Update(orig); err != nil {
				t.Fatalf("还原: %v", err)
			}
			if r.Snapshot() != base {
				t.Fatalf("还原后摘要应回到基线: %s", r.Snapshot())
			}
		})
	}

	// UpdatedAt 变化不该让摘要抖动（它不进展示）
	cur, _ := r.Get("prov::m1")
	cur.UpdatedAt = cur.UpdatedAt.Add(1 << 20)
	if err := r.Update(cur); err != nil {
		t.Fatal(err)
	}
	if r.Snapshot() != base {
		t.Fatal("UpdatedAt 不应影响摘要")
	}
}

func TestSnapshotOmitsKey(t *testing.T) {
	r, _ := newTestRegistry(t)
	m := sampleModel("m1")
	m.APIKey = "sk-super-secret-value"
	if err := r.Add(m); err != nil {
		t.Fatal(err)
	}
	s := r.Snapshot()
	if strings.Contains(s, "sk-super-secret-value") {
		t.Fatalf("摘要泄漏了 api_key 明文: %s", s)
	}
	if !strings.Contains(s, ":k=") {
		t.Fatalf("摘要应记 api_key（哈希形态）: %s", s)
	}
}

func TestSnapshotRoleBindings(t *testing.T) {
	r, _ := newTestRegistry(t)
	if err := r.Add(sampleModel("m1")); err != nil {
		t.Fatal(err)
	}
	base := r.Snapshot()
	if err := r.SetRole(RoleDefault, "m1"); err != nil {
		t.Fatal(err)
	}
	if r.Snapshot() == base {
		t.Fatal("改角色绑定后摘要应变化")
	}
}
