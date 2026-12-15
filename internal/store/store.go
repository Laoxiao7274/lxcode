// Package store 实现会话的磁盘持久化：SQLite 单库（modernc.org/sqlite 纯 Go——
// 无 CGO，符合仓库 FFI 禁令；性能足够且 WAL 模式下已提交事务断电不丢）。
//
// 为什么从初版 JSONL 切到 SQLite（2026-12 用户拍板）：
//   - compaction（历史摘要改写）在 append-only 格式上只能整文件重写；
//   - 语义记忆/向量检索（FTS5/sqlite-vec）规划在同库扩展，避免会话与记忆
//     两个存储并存的分裂；
//   - List/Latest/Search 从全目录逐文件读降为 SQL 查询；
//   - 会话重命名/归档是 UPDATE 而不是文件改名。
//
// 崩溃安全：WAL 模式 + synchronous=NORMAL——已提交事务不丢；modernc 纯 Go
// 实现无进程内崩溃面，进程被杀 = 连接断开 = WAL 回放，语义与文件版一致。
//
// 本文件只留「打开/关闭 + 库结构 + 类型」；会话、消息、项目、搜索按域拆到
// sessions.go / messages.go / projects.go / search.go（同包多文件，见 AGENTS.md §四）。

package store

import (
	crand "crypto/rand"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/moyunteng/lxcode/internal/sessiondata"

	_ "modernc.org/sqlite" // 纯 Go SQLite 驱动（注册 database/sql 接口）
)

// schema 是库结构（幂等建表）。seq 显式保序——JSONL 的行序语义显式化；
// title 在写入时维护（首条 user 消息），List 不再逐行全读。
// workspace 列经 ALTER 兼容追加（旧库升级不炸：已存在时忽略错误）。
const schema = `
CREATE TABLE IF NOT EXISTS sessions (
  id         TEXT PRIMARY KEY,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  title      TEXT NOT NULL DEFAULT '',
  archived   INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS messages (
  session_id    TEXT NOT NULL,
  seq           INTEGER NOT NULL,
  role          TEXT NOT NULL,
  content       TEXT NOT NULL DEFAULT '',
  reasoning     TEXT NOT NULL DEFAULT '',
  reasoning_sig TEXT NOT NULL DEFAULT '',
  tool_calls    TEXT NOT NULL DEFAULT '[]', -- llm.ToolCall 数组 JSON
  tool_call_id  TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (session_id, seq),
  FOREIGN KEY (session_id) REFERENCES sessions(id)
);
CREATE INDEX IF NOT EXISTS idx_sessions_updated ON sessions(updated_at DESC, archived);
CREATE TABLE IF NOT EXISTS timers (
  job_id          TEXT PRIMARY KEY,
  session_id      TEXT NOT NULL,
  owner_session_id TEXT NOT NULL DEFAULT '',
  workspace       TEXT NOT NULL DEFAULT '',
  label           TEXT NOT NULL DEFAULT '',
  note            TEXT NOT NULL,
  due_at          TEXT NOT NULL,
  done            INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS projects (
  id         TEXT PRIMARY KEY,
  name       TEXT NOT NULL,
  path       TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL
);
`

// SessionMeta 是会话列表的条目（resume 选择器的数据源）。
type SessionMeta = sessiondata.SessionMeta

// Store 管理单个 SQLite 库（sessions 目录下的 sessions.db）。
type Store struct {
	db  *sql.DB
	dir string // 会话数据库所在目录；worktree 工作目录放在其独立子目录
	// treeMigrated 报告本库是否已跑过会话树迁移（parent_seq 链式回填）。
	// 读路径（pathRows）据它决定「按 leaf 回溯」还是「回落旧的整表 surface」——
	// 未迁移的库必须与今天逐字节一致（老库打开不炸）。**不靠数据指纹猜**：
	// 「所有 parent_seq 都是 0」既可能是没迁移，也可能是一条刚建的会话。
	treeMigrated bool
	// mu 只保护 Create 的 id 生成竞态；数据库自身并发由
	// 连接池 + WAL + busy_timeout 保证。
	mu sync.Mutex
	// ftsReady 标记 SQLite FTS5 trigram 虚拟表已建好并完成存量同步（Search 走 FTS5 索引快路径）。
	ftsReady atomic.Bool
	ftsWG    sync.WaitGroup
	// stats 是 SessionStatsOf 的会话级缓存（见 stats.go——失效点只有
	// AppendMsg / AppendCheckpoint 两个 INSERT 写点）。nil = 未初始化，
	// 首次写入时惰性建。
	stats *statsCache
	// extraToolRefCheck 是 RemoveTool 的**库外引用检查**注入口（server 装配层
	// 注入，nil = 跳过）：tools 表的引用面（agents 表白名单）库内可查，但
	// config/assistant.json 的助手工具绑定（tools 数组，条目粒度）在磁盘上
	// ——store 不知道配置路径，经这个口把「工具被助手绑定就拒删」补进同一
	// 道闸。返回非 nil = 删除被拒（错误文案原样上报）。
	extraToolRefCheck func(toolID string) error
}

// SetExtraToolRefCheck 注入 RemoveTool 的库外引用检查（server 装配层调用一次；
// 并发纪律：装配期写一次、运行期只读——与注册表注入槽同一条惯例）。
func (s *Store) SetExtraToolRefCheck(fn func(toolID string) error) {
	s.extraToolRefCheck = fn
}

// Open 打开（必要时创建）会话库：建目录、建表、开 WAL。
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建会话目录 %s 失败: %w", dir, err)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("解析会话目录失败: %w", err)
	}
	// DSN 参数：WAL（读写不互斥、断电回放）；busy_timeout 防 SQLITE_BUSY
	// （连接池多连接下的写争用）；_txlock=immediate 让事务开始即取写锁——
	// 默认的延迟升级（deferred→写时升级）在两个事务同时升级时会立刻
	// SQLITE_BUSY 不等 busy_timeout（实测 TestConcurrentAppend 踩过），
	// immediate 模式下等待语义才真正生效。_pragma 每连接生效故写在 DSN 里。
	dsn := "file:" + filepath.ToSlash(filepath.Join(dir, "sessions.db")) +
		"?_txlock=immediate" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=busy_timeout(5000)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=foreign_keys(ON)" +
		"&_pragma=cache_size(-8192)" +
		"&_pragma=temp_store(MEMORY)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开会话库失败: %w", err)
	}
	// 连接池上限：SQLite 单写者，但 WAL 下**读不阻塞写、读与读天然并行**——
	// SetMaxIdleConns 与 MaxOpenConns 对齐，避免连接反复关闭重建导致每连接页缓存丢失。
	db.SetMaxOpenConns(16)
	db.SetMaxIdleConns(16)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化会话表失败: %w", err)
	}
	if _, err := db.Exec(memorySchemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化长期记忆表失败: %w", err)
	}
	// 列级迁移（旧库升级）：sessions.workspace 追加列。重复执行报 duplicate
	// column 是预期——忽略即可（幂等）。
	if _, err := db.Exec(`ALTER TABLE sessions ADD COLUMN workspace TEXT NOT NULL DEFAULT ''`); err != nil {
		if !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("迁移会话表失败: %w", err)
		}
	}
	// 子会话（2026-09-22）：派发给子 Agent 的任务开一个**独立会话**——自己的行 +
	// 自己的消息历史 + 自己的压缩检查点，靠 parent_id 挂回父会话。于是：
	//   - 子 Agent 的进度天然可续（历史在库里，续跑附着同一个 id 继续跑）；
	//   - 压缩同款（子会话就是会话，走同一套检查点/影子区间）；
	//   - parent_id = '' 的是顶层会话（用户自己的会话），List/Latest 只认它们，
	//     否则重启会恢复到子会话、侧栏会被子会话淹没。
	for _, col := range []string{
		`ALTER TABLE sessions ADD COLUMN parent_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sessions ADD COLUMN agent_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sessions ADD COLUMN dispatch_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sessions ADD COLUMN worktree_path TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sessions ADD COLUMN worktree_branch TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sessions ADD COLUMN worktree_base TEXT NOT NULL DEFAULT ''`,
		// 上下文占用测量（2026-09-30）：每轮主轮的真实用量落在这里，后端重启后打开
		// 旧会话仍能显示占用——原先只在内存里，重启后旧会话的指示器就是空的（用户实测）。
		// 空串 = 从没跑过主轮（老会话）→ 调用方按已加载的历史回落估算，而不是当成 0。
		`ALTER TABLE sessions ADD COLUMN context_usage TEXT NOT NULL DEFAULT ''`,
		// 会话级审批档（2026-12）：权限档是**会话的状态**不是请求的参数——用户中途
		// 改档（chat.approval）后重启，打开同一条会话还得是改后的档。空串 = 没落过
		// （老会话/默认档）→ 恢复时回落 behavior 默认档。
		`ALTER TABLE sessions ADD COLUMN approval TEXT NOT NULL DEFAULT ''`,
		// 任务清单快照（todo 契约，2026-12）：清单是**会话的状态**不是事件流——
		// 每次 todo 调用全量替换后落一份 JSON 快照，重启恢复读回（计划条还在、
		// 模型下一轮还能感知残留）。事件级溯源不需要：todo 的每次调用本来就在
		// messages 历史里（session_search 可搜），再记一份是纯冗余。
		// 空串 = 无清单（老会话/从没建过）。
		`ALTER TABLE sessions ADD COLUMN todos TEXT NOT NULL DEFAULT ''`,
		// 会话选中的模型（2026-12 模型作用域修复）：模型选择是**会话的状态**——
		// 用户在会话 A 里切到模型 X 后重启，打开 A 还得是 X。原先选择只能改全局
		// default 角色（role.set），一个会话切模型所有会话跟着变。空串 = 没选过
		//（老会话/新会话）→ 恢复时回落 Agent 绑定与 default 角色。
		`ALTER TABLE sessions ADD COLUMN model TEXT NOT NULL DEFAULT ''`,
		// 输入草稿（2026-12 草稿持久化）：Composer 里未发送的文本是**会话的状态**——
		// 切会话/重启/换端（壳↔手机）回来草稿还在。空串 = 没存过草稿 → chat.history
		// 的 draft 键缺席，前端回落本地内存记账（桌面端原有的纯内存层保留）。
		`ALTER TABLE sessions ADD COLUMN draft TEXT NOT NULL DEFAULT ''`,
		// 会话树（docs/session-tree.md §A.1，批次 1）：
		//   leaf_seq = 当前叶指针。**0 = 合法状态「空路径」**（用户回到了第一条消息
		//     之前 / 新会话还没发消息），**不是「未知」**——把两者混起来会让「撤回第一条
		//     消息」在下次 Load 时整个失效（历史全回来）。未知态由 PRAGMA user_version
		//     的迁移标记区分（见 store.Open 里的 treeSchemaVersion）。
		//   leaf_len = 当前路径的节点数（侧栏「消息数」的新口径）。为什么落列：分支之后
		//     「全表数 − 影子数」不再等于路径长度（废弃分支的行也在表里）。增量维护点
		//     三处：AppendMsg +1、AppendCheckpoint 重算（形状变了且叶可能不在尾部，
		//     增量硬算会漂移）、SetLeaf 重算。
		`ALTER TABLE sessions ADD COLUMN leaf_seq INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE sessions ADD COLUMN leaf_len INTEGER NOT NULL DEFAULT 0`,
		// 子会话的快照归属（docs/session-tree.md §C.2.1，批次 3）：
		//   child_owner_id  = 回滚的发起方（沿 parent_id 上溯到顶的顶层会话 id）；
		//   child_owner_seq = 上一次派发它时，**父会话那条 dispatch 消息的 seq**
		//                     （每次派发重写——续跑按本次派发算，见 §C.5.1 边界①）。
		// 空串 / 0 = 老会话或顶层会话（调用方回落「自己就是 owner」）。
		// 注意这只是**默认值/兜底**：写入点的权威 owner 由 ctx 注入（§C.2.1）。
		`ALTER TABLE sessions ADD COLUMN child_owner_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sessions ADD COLUMN child_owner_seq INTEGER NOT NULL DEFAULT 0`,
		// 会话域标记（助手模式 P0）：main = 用户侧栏的普通会话；assistant =
		// 助手域会话（通用助理，不进 List()/Latest()——主空间只出 main 域）。
		// DEFAULT 'main' = 存量行与零值全部落在主空间，零迁移语义。
		`ALTER TABLE sessions ADD COLUMN space TEXT NOT NULL DEFAULT 'main'`,
		// 共享事实账本（多 Agent 防失忆）：挂在顶层 owner 会话上，父会话与全部子会话读写同一份
		// JSON 数组（key/value/source/verified），上下文压缩后依然保留。
		`ALTER TABLE sessions ADD COLUMN facts TEXT NOT NULL DEFAULT ''`,
		// 长任务目标模式（/goal）：保存不可变终极目标、里程碑与自动换段进度 JSON，
		// 脱离压缩链路持久化（重启/换段后依然保留）。
		`ALTER TABLE sessions ADD COLUMN goal TEXT NOT NULL DEFAULT ''`,
		// 会话级推理强度（effort）：每个会话独立持久化（minimal/low/medium/high），
		// 空串 = 未显式设置（读侧回落默认 medium）。
		`ALTER TABLE sessions ADD COLUMN effort TEXT NOT NULL DEFAULT ''`,
	} {
		if _, err := db.Exec(col); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("迁移会话表失败: %w", err)
		}
	}
	// 子会话索引：按父查子（归档级联、将来的子会话列表）
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_sessions_parent ON sessions(parent_id)`); err != nil {
		db.Close()
		return nil, fmt.Errorf("建子会话索引失败: %w", err)
	}
	// 域标记索引（助手模式 P0）：主空间 List/Latest 的 space='main' 过滤 +
	// 助手域的 AssistantSessions 列举共用。
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_sessions_space ON sessions(space)`); err != nil {
		db.Close()
		return nil, fmt.Errorf("建会话域索引失败: %w", err)
	}
	// 压缩检查点的影子区间（2026-09-22）：checkpoint=1 的行是一条摘要检查点，
	// 它替换（影子）当前历史里的一段——权威判定是 `shadowed_seqs`（被影子行的 seq
	// 集合）；`shadow_start_seq/shadow_end_seq` 只记这段在**历史位置**上的首尾，供对账，
	// 回放不读它们（中间段影子的 seq 集合可以是不连续的，区间形式表达不了）。
	// 被影子的原文**不删**——翻旧账仍可查（Search 照旧搜全量日志），
	// 只是历史回放（Load/Latest）跳过它们。
	// 每轮生成的簿记（2026-09-30）：首 token 延迟 / 总耗时 / 输出 token / 实际用的
	// 模型。为什么落库而不是只放内存：用户刷新后这些数字不能消失——而本仓库已经为
	// "live 与 replay 两条路径不一致"吃过三次亏（子 Agent 卡退化、两条路径分叉、seq
	// 只在一条路径上）。落库后 chat.history 回放与 chat.done 实时是同一份数字。
	// 零值 = 未知（工具轮没有首 token / provider 不回报用量），回读时原样保留。
	for _, col := range []string{
		`ALTER TABLE messages ADD COLUMN checkpoint INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN shadow_start_seq INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN shadow_end_seq INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN shadowed_seqs TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE messages ADD COLUMN first_token_ms INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN duration_ms INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN model TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE messages ADD COLUMN usage_tokens INTEGER NOT NULL DEFAULT 0`,
		// 输入侧用量三桶（2026-09-30）：会话统计的折叠输入——缓存命中率与计费口径
		// 都要它们，而 usage_tokens 是**输出**（生成速度的分母）。老行恒 0（未知），
		// 那正是诚实的值：那时候的适配器根本没解析缓存字段。
		`ALTER TABLE messages ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN cache_read_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN cache_write_tokens INTEGER NOT NULL DEFAULT 0`,
		// notice（2026-09-30）：这条 user 消息是**注入的提示条**（重复调用提醒 /
		// 后台任务通告），不是用户说的话。会话统计的「轮数」按它排除——前缀匹配
		// 在 Go 侧做不了（RepeatNoticePrefix 在 agent、JobNoticePrefix 在 protocol，
		// 而 store 谁都不能 import：分层规则），所以把判定**记在写边界**。
		`ALTER TABLE messages ADD COLUMN notice INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN segment_break INTEGER NOT NULL DEFAULT 0`,
		// usage_split（2026-09-30）：这一行的用量是**拆分口径**（usage_tokens 真的是
		// 输出、输入侧三桶另记）。本功能上线前的行是另一种口径——那时 usage_tokens 装的是
		// provider 的 total_tokens（输入+输出）——混算会把生成速度报得离谱（实测 687.8 tok/s）。
		// 为什么用写边界的一位标记而不是"输入桶为 0"去猜：猜在"端点只报 completion_tokens
		// 不报 prompt_tokens"时会把新行误判成老行（少显示）。ALTER 的 DEFAULT 0 正好把
		// 所有**已存在的行**标成老口径（它们确实是旧二进制写的），新写入一律置 1。
		`ALTER TABLE messages ADD COLUMN usage_split INTEGER NOT NULL DEFAULT 0`,
		// interrupted（2026-12）：这一步**没有完整跑完**（用户中断 / 流中断 / 本轮
		// 生成失败）。agent 在轮的错误出口给这条 assistant 消息盖章；数字本身
		//（first_token_ms / duration_ms / usage 四桶）照常落库——「这轮跑到一半断了，
		// 跑了多久/断了前吐了多少」是历史展示的有效观测。但**会话统计的折叠把整行
		// 排除**（stats.go）：半截轮的耗时（不等 LLM 响应完就断）与不完整的用量会把
		// 「模型时间/速度」拉偏成另一件事——对齐 DSH 的「取消的 step 不产出统计」。
		// 写边界的一位标记（与 notice / usage_split 同一套做法）：判定在 agent 的
		// 错误出口，store 谁都不能 import agent（分层规则）。DEFAULT 0 = 老行与
		// 正常行，零迁移；旧二进制写的行也取 0（正常口径，如实）。
		`ALTER TABLE messages ADD COLUMN interrupted INTEGER NOT NULL DEFAULT 0`,
		// images（图片批次 A）：这条消息携带的图片**文件引用**（JSON 数组
		// [{"path":"<相对路径>","mime":"image/png"}]）。恒存引用不存 base64——
		// base64 入库会撑爆 SQLite 行、每次全量历史重复传输、上下文估算失真
		//（2026-10 用户拍板）。老行默认 '' = 无图（零影响）。
		`ALTER TABLE messages ADD COLUMN images TEXT NOT NULL DEFAULT ''`,
		// attachments（附件展示通道，2026-12）：这条消息携带的附件**引用 + 展示
		// 元数据**（JSON 数组 [{"path","name","size","mime","kind","caption"}]）。
		// 与 images 的分工：images 服务视觉请求（模型要看到图），attachments 服务
		// **前端渲染**（缩略图卡/文件卡，实时与回放同一份）。user 消息（用户发的
		// 图/文件）与 tool 消息（share_file 共享的文件）都写。老行默认 '' = 无附件
		//（老历史的附件卡由前端从消息文本的「[附件]」行与 images 引用回落解析）。
		`ALTER TABLE messages ADD COLUMN attachments TEXT NOT NULL DEFAULT ''`,
		// 会话树（docs/session-tree.md §A.1①，批次 1）：消息级父指针。
		// 命名为 parent_seq（不是 parent_id）：它与主键 (session_id, seq) 的 seq 同域，
		// 而 sessions.parent_id 是**会话级**父子（子 Agent = 独立会话）——两个 parent
		// 必须一眼分得开。0 = root（首条消息 / 被压缩到开头的检查点）。
		// 存量回填按 surface 顺序（含检查点接入树），见 tree.go 的 migrateSessionTree。
		`ALTER TABLE messages ADD COLUMN parent_seq INTEGER NOT NULL DEFAULT 0`,
		// 本轮实际发给 LLM 的推理强度（仅当模型支持 reasoning 且实际携带时非空；老行默认 ''）。
		`ALTER TABLE messages ADD COLUMN effort TEXT NOT NULL DEFAULT ''`,
	} {
		if _, err := db.Exec(col); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("迁移消息表失败: %w", err)
		}
	}
	// 压缩检查点部分索引（2026-10，性能审查 P1-1 的配套）：surfaceCounts 的影子
	// 扣减只扫检查点行，部分索引让它免于全表扫——53k 行的库上无索引时这条查询
	// 实测 ~67ms（modernc 是纯 Go 驱动，逐行扫的代价比 C SQLite 高一个量级），
	// 建索引后 ~0.1ms。老库打开时一次性建（一次全表扫，之后增量为零成本）。
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_messages_checkpoint ON messages(session_id) WHERE checkpoint = 1`); err != nil {
		db.Close()
		return nil, fmt.Errorf("建检查点索引失败: %w", err)
	}
	// 会话统计覆盖索引（含 segment_break 列，与 stats.go 聚合查询严格对齐）：
	// 旧索引 idx_messages_stats 缺少 segment_break 导致回表扫数 MB 正文页，升级为 v2 并清旧索引。
	if _, err := db.Exec(`DROP INDEX IF EXISTS idx_messages_stats`); err != nil {
		db.Close()
		return nil, fmt.Errorf("清理旧统计索引失败: %w", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_messages_stats_v2 ON messages(session_id, interrupted, role, checkpoint, notice, segment_break, usage_split, first_token_ms, duration_ms, usage_tokens, input_tokens, cache_read_tokens, cache_write_tokens)`); err != nil {
		db.Close()
		return nil, fmt.Errorf("建统计覆盖索引失败: %w", err)
	}
	// /clear 分界线部分索引：99% 普通会话无分界线，ListSegments 借此 O(1) 走零 CTE 快路径。
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_messages_segbreak ON messages(session_id, seq) WHERE segment_break = 1`); err != nil {
		db.Close()
		return nil, fmt.Errorf("建对话段分界索引失败: %w", err)
	}
	// 高频会话列表、工作区与定时器组合索引。
	for _, ddl := range []string{
		`CREATE INDEX IF NOT EXISTS idx_sessions_list ON sessions(space, parent_id, archived, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_workspace ON sessions(workspace, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_timers_session ON timers(session_id, done)`,
		`CREATE INDEX IF NOT EXISTS idx_timers_owner ON timers(owner_session_id, done)`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			db.Close()
			return nil, fmt.Errorf("建高频查询索引失败: %w", err)
		}
	}
	// 会话树的父指针索引（docs/session-tree.md §A.1，批次 1）：chat.tree 按父查子、
	// 以及将来「某节点有几个分支」都要它。老库打开时一次性建（一次全表扫）。
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_messages_parent ON messages(session_id, parent_seq)`); err != nil {
		db.Close()
		return nil, fmt.Errorf("建父指针索引失败: %w", err)
	}
	// 文件快照（docs/session-tree.md §A.1④ + §C，批次 3）：一行 = 一次写操作**之前**的
	// 文件状态（+ 之后的期望状态，冲突检测用）。blob 落磁盘（<sessions>/fileblobs/<sha256>，
	// 与 attachments 同一先例），表里只存 hash 引用。
	//
	// 为什么 owner_* 两列而不是只有 session_id/seq（§C.2.1）：子会话的 seq 是它自己的
	// 序号空间，与父会话不可比；回滚切段只能用**父会话的** seq。所以：
	//   session_id/seq       = 谁写的、在它自己的哪条消息下（追溯/对账用）；
	//   owner_session_id/seq = 这笔账记在谁的头上、哪一轮之后（**回滚切段用**）。
	// 合并成一个字段的话，「子会话内部定位」与「父会话回滚定位」必有一个做不到。
	//
	// before_hash 为空 = 写之前文件不存在（新建）→ 回滚 = 删掉这个文件；
	// after_hash  为空 = 写之后文件不存在（删除类写，当前工具没有，留给将来）。
	// skipped=1 = 没抓内容（超大 / 二进制）：只记「这里发生过写」，回滚时如实报 skipped。
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS file_snapshots (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id       TEXT    NOT NULL,
  seq              INTEGER NOT NULL,
  owner_session_id TEXT    NOT NULL DEFAULT '',
  owner_seq        INTEGER NOT NULL DEFAULT 0,
  tool_call_id     TEXT    NOT NULL DEFAULT '',
  path             TEXT    NOT NULL,
  before_hash      TEXT    NOT NULL DEFAULT '',
  after_hash       TEXT    NOT NULL DEFAULT '',
  size             INTEGER NOT NULL DEFAULT 0,
  skipped          INTEGER NOT NULL DEFAULT 0,
  skip_reason      TEXT    NOT NULL DEFAULT '',
  created_at       TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_snapshots_path ON file_snapshots(session_id, path, seq);
CREATE INDEX IF NOT EXISTS idx_snapshots_blob ON file_snapshots(before_hash);
CREATE INDEX IF NOT EXISTS idx_snapshots_owner ON file_snapshots(owner_session_id, owner_seq);
CREATE INDEX IF NOT EXISTS idx_snapshots_owner_path ON file_snapshots(owner_session_id, path, owner_seq);
`); err != nil {
		db.Close()
		return nil, fmt.Errorf("建文件快照表失败: %w", err)
	}
	st := &Store{db: db, dir: absDir, stats: newStatsCache()}
	// 会话树的存量迁移（parent_seq 链式回填 + leaf_seq/leaf_len 定值）。
	// 幂等靠 PRAGMA user_version；**失败则整体回滚并让 Open 报错**（不留半迁移状态）。
	if err := st.migrateSessionTree(); err != nil {
		db.Close()
		return nil, err
	}
	// Agent 注册表与拓展目录（M1——四张表 + 首次种子，幂等）
	if err := st.initAgents(); err != nil {
		db.Close()
		return nil, err
	}
	// FTS5 trigram 全文检索索引（best-effort：不影响冷启动，大库后台回填，小/空库瞬时就绪）。
	st.initFTS5()
	return st, nil
}

// initFTS5 初始化 messages_fts(trigram) 虚拟表与增量触发器；建表失败时静默降级全表扫。
func (s *Store) initFTS5() {
	const ddl = `
CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
  content,
  content='messages',
  content_rowid='rowid',
  tokenize='trigram'
);
CREATE TRIGGER IF NOT EXISTS messages_fts_ai AFTER INSERT ON messages BEGIN
  INSERT INTO messages_fts(rowid, content) VALUES (new.rowid, new.content);
END;
CREATE TRIGGER IF NOT EXISTS messages_fts_ad AFTER DELETE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, content) VALUES('delete', old.rowid, old.content);
END;
CREATE TRIGGER IF NOT EXISTS messages_fts_au AFTER UPDATE OF content ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, content) VALUES('delete', old.rowid, old.content);
  INSERT INTO messages_fts(rowid, content) VALUES (new.rowid, new.content);
END;`
	if _, err := s.db.Exec(ddl); err != nil {
		log.Printf("初始化 FTS5 全文索引跳过（降级全表扫）: %v", err)
		return
	}
	var msgCount int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM messages`).Scan(&msgCount); err != nil {
		return
	}
	if msgCount == 0 {
		s.ftsReady.Store(true)
		return
	}
	// 检查 FTS5 索引是否已同步过存量数据（通过 messages_fts_docsize 快速计数）。
	var ftsCount int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM messages_fts_docsize`).Scan(&ftsCount); err == nil && ftsCount >= msgCount {
		s.ftsReady.Store(true)
		return
	}
	if msgCount <= 5000 {
		if _, err := s.db.Exec(`INSERT INTO messages_fts(messages_fts) VALUES('rebuild')`); err == nil {
			s.ftsReady.Store(true)
		}
		return
	}
	// 大库异步回填，避免阻塞启动；Close 会等待完成再关库。
	s.ftsWG.Add(1)
	go func() {
		defer s.ftsWG.Done()
		if _, err := s.db.Exec(`INSERT INTO messages_fts(messages_fts) VALUES('rebuild')`); err != nil {
			log.Printf("后台回填 FTS5 全文索引失败（降级全表扫）: %v", err)
			return
		}
		s.ftsReady.Store(true)
	}()
}

// Close 关闭库连接（进程退出/测试清理时调用；幂等）。退出前顺手做一次 WAL 截断检查点，
// 避免长期运行后 sessions.db-wal 留在磁盘上膨胀到数百 MB。
func (s *Store) Close() error {
	s.ftsWG.Wait()
	if s.db != nil {
		// 先缩掉多余空闲连接，避免同进程其他池连接持 WAL 读锁拖慢 TRUNCATE checkpoint。
		s.db.SetMaxIdleConns(1)
		_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	return s.db.Close()
}

// CheckpointWAL 执行 WAL checkpoint 并尽量截断 WAL 文件体积（控制 sessions.db-wal 膨胀）。
func (s *Store) CheckpointWAL() error {
	_, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// newSessionID 生成会话 id：时间戳前缀 + 随机后缀防碰撞。
func newSessionID() string {
	return time.Now().Format("20060102-150405") + "-" + randomSuffix()
}

func randomSuffix() string {
	b := make([]byte, 2)
	if _, err := crand.Read(b); err != nil {
		return "0000" // 退化路径：crypto 失败极罕见，时间戳本身已近唯一
	}
	return fmt.Sprintf("%x", b)
}
