// 目录种子（工具/模块/Agent）的注入与增量同步。
// 为什么需要增量同步：种子只在库空时整套注入的话，代码修好了种子、老库永远吃不到
// （用户报告过「给了 ripgrep，模型答注册表没有」）。三条纪律：custom=0 按代码更新全字段、
// custom=1 一律不碰、不删除（避免动到白名单可能引用的行）。
package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/moyunteng/lxcode/internal/sessiondata"
)

func (s *Store) initAgents() error {
	if _, err := s.db.Exec(agentSchema); err != nil {
		return fmt.Errorf("初始化目录表失败: %w", err)
	}
	// 列级迁移（旧库升级，幂等，照 store.go 既有写法）：内置 Agent 定义的 hash
	// 热更新（2026-10）需要两列——seed_hash 记「这行内容对应哪个版本的种子」，
	// user_modified 记「用户在界面上改过没有」（置 1 后热更新永远跳过这行）。
	// 新库 CREATE 后紧接着 ALTER 补上，老库靠 ALTER 升级——两列对两个路径都就位。
	for _, col := range []string{
		`ALTER TABLE agents ADD COLUMN seed_hash TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE agents ADD COLUMN user_modified INTEGER NOT NULL DEFAULT 0`,
		// 工具的 Mutates 声明（2026-12 P5）：strict 只读档按声明判定「执行是否
		// 变更外部世界」。默认 1 = 保持既有行为（未声明的 binary 工具按变更处理）；
		// 只有确证只读的工具（种子里的 ripgrep）写 0。
		`ALTER TABLE tools ADD COLUMN mutates INTEGER NOT NULL DEFAULT 1`,
	} {
		if _, err := s.db.Exec(col); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return fmt.Errorf("迁移 agents 表失败: %w", err)
		}
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM agents`).Scan(&n); err != nil {
		return fmt.Errorf("查 agents 行数失败: %w", err)
	}
	now := nowNano()
	if n > 0 {
		// 老库：先把改过名的工具 id 迁过来（幂等，见 migration.go），再同步目录种子
		//（不碰 Agent 名单——主 Agent 的委派名单等字段用户可改，覆盖就是吃掉用户的配置）
		if err := s.migrateDispatchToolID(); err != nil {
			return err
		}
		return s.syncCatalogSeeds(now)
	}
	// 首次：整套种子（内容对齐前端 agent-seeds.ts 的目录部分；演示 Agent 名单
	// 只给主 Agent + 一个子 Agent——真实后端不该替用户预置一堆）
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开种子事务失败: %w", err)
	}
	defer tx.Rollback()
	for _, t := range seedTools {
		if err := insertTool(tx, t, now); err != nil {
			return err
		}
	}
	for _, m := range seedModules {
		if err := insertModule(tx, m, now); err != nil {
			return err
		}
	}
	for _, a := range seedAgents {
		if err := insertAgent(tx, a, now); err != nil {
			return err
		}
		// 新库种子行直接带上当前种子的 hash：下次 Open 的热更新拿它当「已是最新」的
		// 快路径（内容对比都不用做）。
		if err := setSeedHash(tx, a.ID, seedHashOf(a)); err != nil {
			return err
		}
	}
	// 新库直接落到最新迁移版本（无需对全新库重跑历史一次性迁移）。
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v060ToolsV5MigrationVersion)); err != nil {
		return fmt.Errorf("写新库版本号失败: %w", err)
	}
	return tx.Commit()
}

func (s *Store) syncCatalogSeeds(now string) error {
	var dbVer int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&dbVer); err != nil {
		return fmt.Errorf("读库版本失败: %w", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开种子同步事务失败: %w", err)
	}
	defer tx.Rollback()
	for _, t := range seedTools {
		if err := upsertSeedTool(tx, t, now); err != nil {
			return err
		}
	}
	// 清理已下线的空占位内置工具（如空 command 的 browser）与退役的 bash_readonly
	if _, err := tx.Exec(`DELETE FROM tools WHERE id = 'browser' AND custom = 0 AND trim(command) = ''`); err != nil {
		return fmt.Errorf("清理空占位工具 browser 失败: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM tools WHERE id = 'bash_readonly' AND custom = 0`); err != nil {
		return fmt.Errorf("清理已退役工具 bash_readonly 失败: %w", err)
	}
	for _, m := range seedModules {
		if err := upsertSeedModule(tx, m, now); err != nil {
			return err
		}
	}
	if err := ensureSeedAgents(tx, now); err != nil {
		return err
	}
	// 一次性 V3 升级迁移（PRAGMA user_version < 4，包含历史 V2 跳级兼容）：
	// 移除 bash_readonly（全库含自定义 Agent 自动平滑替换为 bash + job），
	// 给 main 补齐轻量只读核对工具与 session_fact，给 researcher/coder/tester 升级 V3 提示词、
	// 工作流与 session_fact/session_search，同时完整保留用户绑定的 model、enabled、
	// 额外工具（ssh_hosts / MCP / 自定义工具）与自定义委派目标。
	if dbVer < agentSeedsV3MigrationVersion {
		if err := migrateAgentSeedsV3(tx, now); err != nil {
			return err
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, agentSeedsV3MigrationVersion)); err != nil {
			return fmt.Errorf("写 V3 迁移版本号失败: %w", err)
		}
	}
	// 一次性 V4 升级迁移（PRAGMA user_version < 5）：给已有库的 main 补齐只读交付工具
	// share_file 与 read_image（不触碰用户绑定的 model 与其他工具）。
	if dbVer < mainShareToolsV4MigrationVersion {
		if err := migrateMainShareToolsV4(tx, now); err != nil {
			return err
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, mainShareToolsV4MigrationVersion)); err != nil {
			return fmt.Errorf("写 V4 迁移版本号失败: %w", err)
		}
	}
	// 一次性 V5 升级迁移（PRAGMA user_version < 6）：给老库的 main/coder/researcher/tester
	// 补齐 v0.6.0 架构级新工具（repo_map / code_intel / tool_search / memory / task_board / agent_message），
	// 完整保留用户已绑定的 model 与其他工具。
	if dbVer < v060ToolsV5MigrationVersion {
		if err := migrateV060ToolsV5(tx, now); err != nil {
			return err
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v060ToolsV5MigrationVersion)); err != nil {
			return fmt.Errorf("写 V5 迁移版本号失败: %w", err)
		}
	}
	// 内置 Agent 定义的 hash 热更新：升级改了 seed 后，user_modified=0 的行自动跟上。
	if err := syncSeedAgentDefs(tx, now); err != nil {
		return err
	}
	if err := topUpMainDelegates(tx, now); err != nil {
		return err
	}
	if err := topUpSeedAgents(tx, now); err != nil {
		return err
	}
	if err := migrateLegacyJobTools(tx, now); err != nil {
		return err
	}
	return tx.Commit()
}

// migrateAgentSeedsV3 一次性把存量老库升级到 V3 定义（PRAGMA user_version = 4）：
//   - 内置种子 Agent 升级到 V3 工具白名单、工作流与反幻觉提示词，同时保留 model、enabled、
//     用户额外工具（ssh_hosts / MCP / 自定义工具）与自定义委派目标；
//   - 全库（含用户自建 Agent）自动将已退役的 bash_readonly 平滑替换为 bash + job；
//   - 清理无人引用的旧混装模块 lazy-senior-dev。
func migrateAgentSeedsV3(tx *sql.Tx, now string) error {
	legacyDrop := map[string]bool{
		"wait": true, "job_output": true, "job_list": true, "job_kill": true, "browser": true, "bash_readonly": true,
	}
	researcherForbidden := map[string]bool{
		"edit": true, "write_file": true,
	}
	seedIDs := map[string]bool{}
	for _, seed := range seedAgents {
		seedIDs[seed.ID] = true
		var rawTools, rawDelegates string
		err := tx.QueryRow(`SELECT tools, delegates FROM agents WHERE id = ?`, seed.ID).Scan(&rawTools, &rawDelegates)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return fmt.Errorf("V3 迁移读 Agent %s 失败: %w", seed.ID, err)
		}
		// 合并工具：以 V3 种子白名单为基座，保留用户手动额外加的工具（如 ssh_hosts、MCP 等）
		mergedTools := append([]string(nil), seed.Tools...)
		for _, t := range decodeStrList(rawTools) {
			if legacyDrop[t] || slices.Contains(mergedTools, t) {
				continue
			}
			if seed.ID == "researcher" && researcherForbidden[t] {
				continue
			}
			mergedTools = append(mergedTools, t)
		}
		// 主 Agent 保留用户额外自建的委派目标（非空时合并，空名单则保留用户清空意图）
		mergedDelegates := seed.Delegates
		if seed.IsMain {
			curDel := decodeStrList(rawDelegates)
			if len(curDel) == 0 {
				mergedDelegates = []string{}
			} else {
				mergedDelegates = append([]string(nil), seed.Delegates...)
				for _, d := range curDel {
					if !slices.Contains(mergedDelegates, d) {
						mergedDelegates = append(mergedDelegates, d)
					}
				}
			}
		}
		toolsJSON, _ := json.Marshal(mergedTools)
		skillsJSON, _ := json.Marshal(seed.Skills)
		delegatesJSON, _ := json.Marshal(mergedDelegates)
		hasExtra := len(mergedTools) != len(seed.Tools) || len(mergedDelegates) != len(seed.Delegates)
		userMod := 0
		if hasExtra {
			userMod = 1
		}
		if _, err := tx.Exec(`UPDATE agents
			SET name=?, desc=?, color=?, tools=?, workflow=?, skills=?, delegates=?, approval=?, prompt=?, protocol=?, seed_hash=?, user_modified=?, updated_at=?
			WHERE id=?`,
			seed.Name, seed.Desc, seed.Color, string(toolsJSON), seed.Workflow, string(skillsJSON),
			string(delegatesJSON), seed.Approval, seed.Prompt, seed.Protocol, seedHashOf(seed), userMod, now, seed.ID); err != nil {
			return fmt.Errorf("V3 迁移更新 Agent %s 失败: %w", seed.ID, err)
		}
	}

	// 用户自建 Agent：若白名单里含已退役的 bash_readonly，平滑替换为 bash (+ job)。
	type customRow struct {
		id  string
		raw string
	}
	var customHits []customRow
	rows, err := tx.Query(`SELECT id, tools FROM agents WHERE tools LIKE '%bash_readonly%'`)
	if err != nil {
		return fmt.Errorf("V3 迁移扫描自定义 Agent 失败: %w", err)
	}
	for rows.Next() {
		var r customRow
		if err := rows.Scan(&r.id, &r.raw); err != nil {
			rows.Close()
			return fmt.Errorf("V3 迁移读取自定义 Agent 失败: %w", err)
		}
		if !seedIDs[r.id] {
			customHits = append(customHits, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("V3 迁移遍历自定义 Agent 失败: %w", err)
	}
	for _, r := range customHits {
		cur := decodeStrList(r.raw)
		next := make([]string, 0, len(cur)+1)
		replaced := false
		for _, t := range cur {
			if t == "bash_readonly" {
				replaced = true
				if !slices.Contains(next, "bash") {
					next = append(next, "bash")
				}
				continue
			}
			if !slices.Contains(next, t) {
				next = append(next, t)
			}
		}
		if !replaced {
			continue
		}
		if !slices.Contains(next, "job") {
			next = append(next, "job")
		}
		enc, _ := json.Marshal(next)
		if _, err := tx.Exec(`UPDATE agents SET tools=?, updated_at=? WHERE id=?`, string(enc), now, r.id); err != nil {
			return fmt.Errorf("V3 迁移更新自定义 Agent %s 失败: %w", r.id, err)
		}
	}

	// 仅在没有任何 Agent 引用 lazy-senior-dev 时删除该旧内置模块（保护用户自建 Agent）
	var refCount int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM agents WHERE workflow = 'lazy-senior-dev'`).Scan(&refCount); err != nil {
		return fmt.Errorf("检查 lazy-senior-dev 引用失败: %w", err)
	}
	if refCount == 0 {
		if _, err := tx.Exec(`DELETE FROM modules WHERE id = 'lazy-senior-dev' AND custom = 0`); err != nil {
			return fmt.Errorf("清理旧模块 lazy-senior-dev 失败: %w", err)
		}
	}
	return nil
}

// migrateMainShareToolsV4 一次性给老库（PRAGMA user_version < 5）的 main 补齐
// 只读交付工具 share_file 与 read_image（不触碰用户绑定的 model 与其他工具）。
func migrateMainShareToolsV4(tx *sql.Tx, now string) error {
	var rawTools string
	err := tx.QueryRow(`SELECT tools FROM agents WHERE id = 'main'`).Scan(&rawTools)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("V4 迁移读 main 工具失败: %w", err)
	}
	list := decodeStrList(rawTools)
	changed := false
	for _, need := range []string{"read_image", "share_file"} {
		if !slices.Contains(list, need) {
			list = append(list, need)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	enc, _ := json.Marshal(list)
	if _, err := tx.Exec(`UPDATE agents SET tools=?, updated_at=? WHERE id='main'`, string(enc), now); err != nil {
		return fmt.Errorf("V4 迁移更新 main 工具失败: %w", err)
	}
	return nil
}

// migrateV060ToolsV5 一次性给老库（PRAGMA user_version < 6）的内置核心 Agent 补齐
// v0.6.0 新工具（不触碰用户绑定的 model、enabled 与其他自定义工具）。
func migrateV060ToolsV5(tx *sql.Tx, now string) error {
	additions := map[string][]string{
		"main":       {"repo_map", "code_intel", "tool_search", "memory", "task_board", "agent_message"},
		"coder":      {"repo_map", "code_intel", "tool_search", "memory", "task_board", "agent_message"},
		"researcher": {"repo_map", "code_intel", "tool_search", "memory", "task_board", "agent_message"},
		"tester":     {"code_intel", "tool_search", "memory", "task_board", "agent_message"},
	}
	for id, needs := range additions {
		var rawTools string
		err := tx.QueryRow(`SELECT tools FROM agents WHERE id = ?`, id).Scan(&rawTools)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return fmt.Errorf("V5 迁移读 %s 工具失败: %w", id, err)
		}
		list := decodeStrList(rawTools)
		changed := false
		for _, need := range needs {
			if !slices.Contains(list, need) {
				list = append(list, need)
				changed = true
			}
		}
		if !changed {
			continue
		}
		enc, _ := json.Marshal(list)
		if _, err := tx.Exec(`UPDATE agents SET tools=?, updated_at=? WHERE id=?`, string(enc), now, id); err != nil {
			return fmt.Errorf("V5 迁移更新 %s 工具失败: %w", id, err)
		}
	}
	return nil
}

var seedDelegatesBaseline = []string{"coder"}

// seedNonDelegatable 是**不被主 Agent 委派**的种子子 Agent：它们由其他 producer
// 拉起（合并进程拉起 merger），不进主 Agent 的委派名单——列进去会让主 Agent 以为
// 自己能派活给一个后台进程（选人信号里凭空多出一个不可用的目标）。
var seedNonDelegatable = map[string]bool{"merger": true}

func ensureSeedAgents(exec execer, now string) error {
	for _, a := range seedAgents {
		var n int
		if err := exec.QueryRow(`SELECT COUNT(*) FROM agents WHERE id = ?`, a.ID).Scan(&n); err != nil {
			return fmt.Errorf("查种子 Agent %s 失败: %w", a.ID, err)
		}
		if n > 0 {
			continue // 已有行：交给 syncSeedAgentDefs 按 hash 决定要不要更新
		}
		if err := insertAgent(exec, a, now); err != nil {
			return err
		}
		// 新补的种子行带上当前种子的 hash（与首建库同口径）。
		if err := setSeedHash(exec, a.ID, seedHashOf(a)); err != nil {
			return err
		}
	}
	return nil
}

func topUpMainDelegates(exec execer, now string) error {
	var delegates string
	err := exec.QueryRow(`SELECT delegates FROM agents WHERE is_main = 1`).Scan(&delegates)
	if err == sql.ErrNoRows {
		return nil // 没有主 Agent（半截库）：不制造结构，交给正常写路径
	}
	if err != nil {
		return fmt.Errorf("查主 Agent 委派名单失败: %w", err)
	}
	current := decodeStrList(delegates)
	if !containsAll(current, seedDelegatesBaseline) {
		return nil // 用户动过这份名单（删过种子子 Agent）：一律不碰
	}
	added := false
	for _, a := range seedAgents {
		// 候选 = 非 main 的种子 Agent（merger 由 producer 拉起，见
		// seedNonDelegatable）。可委派能力归主 Agent（它自带 Delegates），
		// 这里的「主 Agent 的名单该有哪些子 Agent」不随委派能力判定维度变
		// ——种子子 Agent 是委派目标，不是委派方，它们的 Delegates 恒空。
		if a.IsMain || seedNonDelegatable[a.ID] || slices.Contains(current, a.ID) {
			continue
		}
		current = append(current, a.ID)
		added = true
	}
	if !added {
		return nil // 已是最新：幂等，不写库（也不动 updated_at）
	}
	next, err := json.Marshal(current)
	if err != nil {
		return fmt.Errorf("序列化委派名单失败: %w", err)
	}
	if _, err := exec.Exec(`UPDATE agents SET delegates=?, updated_at=? WHERE is_main = 1`, string(next), now); err != nil {
		return fmt.Errorf("补主 Agent 委派名单失败: %w", err)
	}
	return nil
}

// seedAgentBaseline 是**上一版**某个种子子 Agent 的白名单与职责描述快照：只用来
// 判断用户动没动过（新增种子内容时，把上一版的值留在这里）。
//
// 为什么需要基线：Agent 名单走的是「只插缺失、绝不 UPDATE 已有行」的同步
// （见 ensureSeedAgents），库里没有「改没改过」的标记——所以只能拿上一版
// 种子值当基线：仍等于基线 → 没被动过 → 可以补；不等 → 用户改过 → 一律不碰。
type seedAgentBaseline struct {
	Tools []string // 上一版工具白名单
	Desc  string   // 上一版职责描述（主 Agent 的选人信号）
}

var seedAgentBaselines = map[string]seedAgentBaseline{
	// 本版（2026-12 用户反馈「调研 Agent 读不了本地文件」）给调研 Agent 补了
	// **bash_readonly**（只读执行面，见 tools/readonly.go），并把职责描述改写成
	// 「一眼能区分」的版本（点明只读 bash 能查库/看历史、不改任何文件）。基线是
	// 上一版的白名单与描述——老库里没动过这两处的 researcher 由此吃到新工具与
	// 新描述；用户改过的一律不碰。
	// 本版（2026-12 用户拍板）给调研 Agent 补了 **db_query**（只读查询工具：
	// mode=ro 结构性保证，替代 sqlite3 命令行拼装——readonly.go 的 SQL 关键字
	// 判据会把 replace() 这类纯函数误拒）。基线仍是上一版（bash_readonly 之前）
	// 的白名单——topUp 只加不减，bash_readonly 与 db_query 都会补上；用户动过
	// 白名单的行照旧不碰。
	"researcher": {
		Tools: []string{"read_file", "search", "session_search", "ripgrep", "web_search", "web_fetch"},
		Desc:  "代码库与资料勘察：全文检索、历史会话、联网搜索与抓取网页正文、跨文件脉络梳理，只给结论与出处。",
	},
	// 本版给合并 Agent 补了 ask_user（确认门的「提问」形态：冲突抉择向用户提问），
	// 职责描述里同步点明「冲突抉择可向用户提问」。基线是上一版的白名单与描述——
	// 老库里没动过这两处的 merger 由此吃到新工具与新描述；动过的行照旧不碰。
	"merger": {
		Tools: []string{"read_file", "search", "edit", "write_file", "bash"},
		Desc:  "把会话分支的改动汇总到集成分支：处理冲突、跑构建测试，如实报告结果。",
	},
	// 本版给代码/测试 Agent 补了 share_file（附件展示通道：把工作目录里的产物
	// 共享到对话，前端渲染缩略图/文件卡），职责描述里同步点明「能把产物文件
	// 共享到对话」——主 Agent 的选人信号按描述逐字生成，漏了它就不知道
	// 「给用户看个文件」该派给谁（web_search 栽过的那一跤）。基线是上一版的
	// 白名单与描述——老库里没动过这两处的 coder/tester 由此吃到新工具与新描述；
	// 动过的行照旧不碰（用户在编辑器里自己勾）。
	// 本版给代码/测试 Agent 补了 read_image（视觉读图通道：读工作目录里的图片
	// 给视觉模型看，llm.ImageRef 通道），职责描述里同步点明「能读图片内容（视觉）」
	// ——主 Agent 的选人信号按描述逐字生成。基线上移到上一版（含 share_file、
	// 不含 read_image）：老库里没动过这两处的 coder/tester 由此吃到新工具与新描述；
	// 动过的行照旧不碰（用户在编辑器里自己勾）。
	// 本版（2026-12 用户拍板）改了代码 Agent 的职责边界：**只写代码，不跑测试**
	// ——测试与验证归测试 Agent。基线是上一版的描述（含「跑构建测试」），所以
	// 老库里没动过 desc 的 coder 会吃到新描述；用户自己改过的一律不碰。
	// 本版（2026-12）把 coder/tester 的职责边界写得更硬：描述里点明「不跑测试」
	// /「不做只读调研」/「不改实现」，主 Agent 按描述选人时不再把三类活混派。
	// 基线是上一版的描述，老库里没动过 desc 的 coder/tester 由此吃到新描述；
	// 用户自己改过的一律不碰。
	"coder": {
		Tools: []string{"read_file", "search", "edit", "write_file", "bash", "todo", "share_file"},
		Desc:  "编码实现与重构：读写代码、产出可验证的改动（改完只确认能编译/无语法错误，测试交给测试 Agent），能把产物文件共享到对话、能读图片内容（视觉）。",
	},
	// 测试 Agent 的描述同步改了（写明「代码 Agent 交回的改动由你验收」）：基线
	// 保持上一版，老库里没动过 desc 的 tester 由此吃到新描述。
	"tester": {
		Tools: []string{"read_file", "search", "edit", "write_file", "bash", "todo", "share_file"},
		Desc:  "验证与测试：跑构建与测试（代码 Agent 交回的改动由你验收）、按验收标准补用例，如实回传失败与复现命令，能把产物文件共享到对话、能读图片内容（视觉）。",
	},
}

// topUpSeedAgents 给种子子 Agent 补上本版**新增**的东西：工具白名单里缺的
// 工具、职责描述里本版新增的能力说明。
//
// 为什么需要（与 topUpMainDelegates 是同一件事的另一半）：白名单漏了，用户在
// Agent 编辑器里根本勾不上这个工具；职责描述漏了，主 Agent 的选人信号里就没有
// 这项能力——工具与白名单都到位了，能力照样等于不存在（web_search 栽过）。
// 为什么不是无条件补：白名单是用户可改的字段（真实库里就有用户动过的行），
// 无条件补会把用户删掉的工具每次 Open 都塞回去——那是吃掉用户的编辑。所以只在
// 该字段仍等于上一版基线时才补；用户动过就完全不碰。
// 为什么跳过主 Agent：它的工具是结构性的（只有 agent_dispatch），不参与补种。
func topUpSeedAgents(exec execer, now string) error {
	byID := map[string]sessiondata.AgentDef{}
	for _, a := range seedAgents {
		byID[a.ID] = a
	}
	for id, base := range seedAgentBaselines {
		seed, ok := byID[id]
		if !ok {
			continue // 种子里没有这个 Agent（基线留错了 id）：不动
		}
		if seed.IsMain {
			continue // 主 Agent 的工具是结构性的
		}
		var tools, desc string
		err := exec.QueryRow(`SELECT tools, desc FROM agents WHERE id = ?`, id).Scan(&tools, &desc)
		if err == sql.ErrNoRows {
			continue // 行还没插进来：ensureSeedAgents 会补行
		}
		if err != nil {
			return fmt.Errorf("查 Agent %s 失败: %w", id, err)
		}
		current := decodeStrList(tools)
		if containsAll(current, base.Tools) {
			// 没被动过：补上本版新增的工具（只加不减——基线里的一个都不能丢）
			added := current
			for _, t := range seed.Tools {
				if !slices.Contains(added, t) {
					added = append(added, t)
				}
			}
			if len(added) != len(current) {
				encoded, err := json.Marshal(added)
				if err != nil {
					return fmt.Errorf("序列化 Agent %s 工具白名单失败: %w", id, err)
				}
				if _, err := exec.Exec(`UPDATE agents SET tools=?, updated_at=? WHERE id = ?`, string(encoded), now, id); err != nil {
					return fmt.Errorf("补 Agent %s 工具白名单失败: %w", id, err)
				}
			}
		}
		// 描述同理：只在仍等于上一版基线时才补（用户改过就不碰）
		if base.Desc != "" && desc == base.Desc && seed.Desc != desc {
			if _, err := exec.Exec(`UPDATE agents SET desc=?, updated_at=? WHERE id = ?`, seed.Desc, now, id); err != nil {
				return fmt.Errorf("补 Agent %s 职责描述失败: %w", id, err)
			}
		}
	}
	return nil
}

// agentSeedFingerprint 是内置 Agent 定义里**全部可编辑字段**的稳定指纹载体
//（Name/Desc/Prompt/Tools/Workflow/Skills/Delegates/Approval/Color/Model）。
// 用 struct 而不是 map 做 JSON 序列化：encoding/json 对 struct 按字段声明顺序
// 输出（固定），map 的遍历顺序虽经按键排序也稳定，但 struct 在编译期就锁死了
// 字段集合——新增参与对比的字段必须显式改这里，不会静默漏掉。含切片不可用
// == 直接比较，判等走「序列化 → hash」这条管道（seedHashOf）。
// agentSeedFingerprint 包含全部由种子定义托管的字段（不含用户运行偏好 Model / Enabled，
// 但包含 Protocol 以确保内置协议更新也能热同步）。
type agentSeedFingerprint struct {
	Name      string   `json:"name"`
	Desc      string   `json:"desc"`
	Prompt    string   `json:"prompt"`
	Protocol  string   `json:"protocol"`
	Tools     []string `json:"tools"`
	Workflow  string   `json:"workflow"`
	Skills    []string `json:"skills"`
	Delegates []string `json:"delegates"`
	Approval  string   `json:"approval"`
	Color     string   `json:"color"`
}

func seedFingerprintOf(a sessiondata.AgentDef) agentSeedFingerprint {
	return agentSeedFingerprint{
		Name: a.Name, Desc: a.Desc, Prompt: a.Prompt, Protocol: a.Protocol,
		Tools: a.Tools, Workflow: a.Workflow, Skills: a.Skills, Delegates: a.Delegates,
		Approval: a.Approval, Color: a.Color,
	}
}

// seedHashOf 对种子定义计算稳定 hash（sha256，前缀标明算法便于将来更换）。
// 稳定性保证：fingerprint 是纯 struct，encoding/json 按字段声明顺序序列化——
// 同一内容必得同一 hash，不依赖任何运行期遍历顺序。
func seedHashOf(a sessiondata.AgentDef) string {
	b, err := json.Marshal(seedFingerprintOf(a))
	if err != nil {
		return "" // 不可达：字段全是 string/[]string，序列化不会失败
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b))
}

// syncSeedAgentDefs 内置 Agent 定义的 hash 热更新（2026-10，用户拍板）：升级改了
// seedAgents（比如 merger 的提示词、给某个子 Agent 加了工具）之后，老库里没被
// 用户改过的行自动跟上——每次 Open 的种子同步里对比当前定义是否最新，不是最新
// 就更新，老库因此不再停留在旧版提示词上（「0.1.3 缺更新器」那一类坑的补法）。
//
// 逐行判定：
//   - user_modified=1 → 跳过（尊重用户自定义，一个字段都不碰）；
//   - seed_hash == 当前种子 hash → 已是最新：不动库（连 updated_at 都不碰）；
//   - 其余（seed_hash 为空的老行第一次遇到 / hash 落后）→ 内容指纹对比裁决：
//       内容已一致 → 只补 hash（不值得为它伪造一次「更新」）；
//       内容有差 → **整条更新**（含 Prompt）+ 写新 hash。
//
// 为什么内容对比是最终裁决而不是只比 hash：seed_hash 为空的老行，内容可能本来
// 就与当前种子一致——只比 hash 会把这些行误判成需要更新，平白制造一次写库。
// hash 是快路径与版本记录，指纹对比才是正确性裁决。
// enabled/is_main/custom 不参与：用户禁用过的 Agent 不会被热更新重新启用，
// 结构标记不归种子管。
func syncSeedAgentDefs(exec execer, now string) error {
	for _, seed := range seedAgents {
		var hash string
		var userModified int
		err := exec.QueryRow(`SELECT seed_hash, user_modified FROM agents WHERE id = ?`, seed.ID).Scan(&hash, &userModified)
		if err == sql.ErrNoRows {
			continue // 行还没插进来：ensureSeedAgents 刚补过（带 hash），到不了这里
		}
		if err != nil {
			return fmt.Errorf("查种子 Agent %s 失败: %w", seed.ID, err)
		}
		if userModified == 1 {
			continue // 用户改过：热更新永远跳过（user_modified 存在的全部意义）
		}
		want := seedHashOf(seed)
		if hash == want {
			continue // 已是最新：不动库
		}
		row, err := queryAgentRow(exec, seed.ID)
		if err != nil {
			return fmt.Errorf("读种子 Agent %s 失败: %w", seed.ID, err)
		}
		if seedHashOf(row) == want {
			// 内容已是最新（老行第一次遇到 hash 列）：只补 hash。用 hash 判内容
			// 一致——指纹经固定字段顺序的 JSON 序列化后再 sha256，hash 相等 ⇔
			// 序列化结果相等（[]string 不可用 == 直接比较，走同一条序列化管道）。
			if err := setSeedHash(exec, seed.ID, want); err != nil {
				return err
			}
			continue
		}
		if err := updateSeedAgentDef(exec, seed, want, now); err != nil {
			return err
		}
	}
	return nil
}

// queryAgentRow 读一条 Agent 行的可编辑字段（指纹对比用）。
func queryAgentRow(exec execer, id string) (sessiondata.AgentDef, error) {
	var a sessiondata.AgentDef
	var tools, skills, delegates string
	err := exec.QueryRow(`SELECT name, desc, color, model, tools, workflow, skills, delegates, approval, prompt, protocol FROM agents WHERE id = ?`, id).
		Scan(&a.Name, &a.Desc, &a.Color, &a.Model, &tools, &a.Workflow, &skills, &delegates, &a.Approval, &a.Prompt, &a.Protocol)
	if err != nil {
		return sessiondata.AgentDef{}, err
	}
	a.Tools = decodeStrList(tools)
	a.Skills = decodeStrList(skills)
	a.Delegates = decodeStrList(delegates)
	return a, nil
}

// setSeedHash 写一行种子 hash（只动 seed_hash——补 hash 不是内容变更，不碰 updated_at）。
func setSeedHash(exec execer, id, hash string) error {
	if _, err := exec.Exec(`UPDATE agents SET seed_hash = ? WHERE id = ?`, hash, id); err != nil {
		return fmt.Errorf("写 Agent %s 种子 hash 失败: %w", id, err)
	}
	return nil
}

// updateSeedAgentDef 更新种子托管字段并写新 hash；保留用户的 model / enabled / custom 配置。
func updateSeedAgentDef(exec execer, seed sessiondata.AgentDef, hash, now string) error {
	tools, _ := json.Marshal(seed.Tools)
	skills, _ := json.Marshal(seed.Skills)
	delegates, _ := json.Marshal(seed.Delegates)
	res, err := exec.Exec(`UPDATE agents SET name=?, desc=?, color=?, tools=?, workflow=?, skills=?, delegates=?, approval=?, prompt=?, protocol=?, seed_hash=?, updated_at=? WHERE id=?`,
		seed.Name, seed.Desc, seed.Color, string(tools), seed.Workflow, string(skills), string(delegates), seed.Approval, seed.Prompt, seed.Protocol, hash, now, seed.ID)
	if err != nil {
		return fmt.Errorf("热更新 Agent %s 失败: %w", seed.ID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("热更新 Agent %s 失败: 行不存在", seed.ID)
	}
	return nil
}

// migrateLegacyJobTools 把旧版 job_output/job_list/job_kill/wait 合并迁移为统一 job 工具，
// 并确保任意拥有 bash 权限的 Agent 自动具备 job 工具（包括历史老库与 user_modified=1 行）。
func migrateLegacyJobTools(tx *sql.Tx, now string) error {
	for _, legacy := range []string{"job_output", "job_list", "job_kill", "wait"} {
		if _, err := tx.Exec(`DELETE FROM tools WHERE id = ? AND custom = 0`, legacy); err != nil {
			return fmt.Errorf("清理旧内置工具 %s 失败: %w", legacy, err)
		}
	}
	rows, err := tx.Query(`SELECT id, tools FROM agents`)
	if err != nil {
		return fmt.Errorf("扫描 Agent 工具白名单失败: %w", err)
	}
	type agentToolsRow struct {
		id    string
		tools []string
	}
	var updates []agentToolsRow
	legacySet := map[string]bool{"job_output": true, "job_list": true, "job_kill": true, "wait": true}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		cur := decodeStrList(raw)
		var next []string
		hasBash, hasJob, changed := false, false, false
		for _, t := range cur {
			if t == "bash" {
				hasBash = true
			}
			if legacySet[t] {
				changed = true
				if !hasJob {
					next = append(next, "job")
					hasJob = true
				}
				continue
			}
			if t == "job" {
				if hasJob {
					changed = true
					continue
				}
				hasJob = true
			}
			next = append(next, t)
		}
		if hasBash && !hasJob {
			next = append(next, "job")
			changed = true
		}
		if changed {
			updates = append(updates, agentToolsRow{id: id, tools: next})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range updates {
		b, _ := json.Marshal(u.tools)
		if _, err := tx.Exec(`UPDATE agents SET tools=?, updated_at=? WHERE id=?`, string(b), now, u.id); err != nil {
			return fmt.Errorf("迁移 Agent %s 的 job 工具失败: %w", u.id, err)
		}
	}
	return nil
}

// boolPtr 是 Mutates 声明的字面量助手（种子数据里 *bool 无法直接取址）。
func boolPtr(b bool) *bool { return &b }

func containsAll(list, want []string) bool {
	for _, w := range want {
		if !slices.Contains(list, w) {
			return false
		}
	}
	return true
}

func upsertSeedTool(exec execer, t sessiondata.ToolSpec, now string) error {
	var custom int
	err := exec.QueryRow(`SELECT custom FROM tools WHERE id = ?`, t.ID).Scan(&custom)
	if err == sql.ErrNoRows {
		return insertTool(exec, t, now)
	}
	if err != nil {
		return fmt.Errorf("查种子工具 %s 失败: %w", t.ID, err)
	}
	if custom != 0 {
		return nil // 用户自建或改过的行：不碰
	}
	params, err := json.Marshal(t.Params)
	if err != nil {
		return fmt.Errorf("序列化工具参数失败: %w", err)
	}
	if _, err := exec.Exec(`UPDATE tools SET desc=?, risk=?, source=?, params=?, doc=?, server=?, command=?, example=?, package_file=?, mutates=?, updated_at=? WHERE id=?`,
		t.Desc, t.Risk, t.Source, string(params), t.Doc, t.Server, t.Command, t.Example, t.PackageFile, mutatesFlag(t.Mutates), now, t.ID); err != nil {
		return fmt.Errorf("同步种子工具 %s 失败: %w", t.ID, err)
	}
	return nil
}

func upsertSeedModule(exec execer, m sessiondata.ModuleSpec, now string) error {
	var custom int
	err := exec.QueryRow(`SELECT custom FROM modules WHERE id = ?`, m.ID).Scan(&custom)
	if err == sql.ErrNoRows {
		return insertModule(exec, m, now)
	}
	if err != nil {
		return fmt.Errorf("查种子模块 %s 失败: %w", m.ID, err)
	}
	if custom != 0 {
		return nil
	}
	if _, err := exec.Exec(`UPDATE modules SET desc=?, kind=?, body=?, updated_at=? WHERE id=?`,
		m.Desc, m.Kind, m.Body, now, m.ID); err != nil {
		return fmt.Errorf("同步种子模块 %s 失败: %w", m.ID, err)
	}
	return nil
}

func insertAgent(exec execer, a sessiondata.AgentDef, now string) error {
	tools, _ := json.Marshal(a.Tools)
	skills, _ := json.Marshal(a.Skills)
	delegates, _ := json.Marshal(a.Delegates)
	custom := 1
	if a.IsMain {
		custom = 0 // 主 Agent 是结构性的（不可删不可自建第二个）
	}
	enabled, isMain := 0, 0
	if a.Enabled {
		enabled = 1
	}
	if a.IsMain {
		isMain = 1
	}
	_, err := exec.Exec(`INSERT INTO agents
		(id, name, desc, color, model, tools, workflow, skills, delegates, approval, enabled, is_main, prompt, protocol, custom, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.Name, a.Desc, a.Color, a.Model, string(tools), a.Workflow, string(skills), string(delegates), a.Approval, enabled, isMain, a.Prompt, a.Protocol, custom, now, now)
	if err != nil {
		return fmt.Errorf("写入 Agent %s 失败: %w", a.ID, err)
	}
	return nil
}

func insertModule(exec execer, m sessiondata.ModuleSpec, now string) error {
	custom := 1
	if !m.Custom {
		custom = 0
	}
	_, err := exec.Exec(`INSERT INTO modules (id, desc, kind, body, custom, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
		m.ID, m.Desc, m.Kind, m.Body, custom, now, now)
	if err != nil {
		return fmt.Errorf("写入模块 %s 失败: %w", m.ID, err)
	}
	return nil
}

func insertTool(exec execer, t sessiondata.ToolSpec, now string) error {
	params, err := json.Marshal(t.Params)
	if err != nil {
		return fmt.Errorf("序列化工具参数失败: %w", err)
	}
	custom := 1
	if !t.Custom {
		custom = 0
	}
	_, err = exec.Exec(`INSERT INTO tools
		(id, desc, risk, source, params, doc, server, command, example, package_file, mutates, custom, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.Desc, t.Risk, t.Source, string(params), t.Doc, t.Server, t.Command, t.Example, t.PackageFile, mutatesFlag(t.Mutates), custom, now, now)
	if err != nil {
		return fmt.Errorf("写入工具 %s 失败: %w", t.ID, err)
	}
	return nil
}
