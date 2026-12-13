// 种子数据（首次建库注入；内容与前端 agent-seeds.ts 的目录部分对齐——
// 演示 Agent 名单后端给主 + 代码 + 调研 + 测试 + lxagent（配置维护）五个
// 可委派项，外加合并进程拉起的 merger（不进委派名单）；其余（审查、运维）
// 是前端演示专属，真实后端不替用户预置）。
// 新增种子 Agent 的落地纪律见 catalog_seeds.go 的 syncCatalogSeeds：缺失才插入，
// 已有行一律不碰——老库因此也能吃到，而用户的编辑不会被覆盖。
package store

import "github.com/moyunteng/lxcode/internal/sessiondata"

var seedTools = []sessiondata.ToolSpec{
	{
		ID: "read_file", Desc: "按行读取文件（分页、256KB 上限）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{{Name: "path", Type: "string", Required: true, Desc: "文件路径（相对会话工作目录）"}, {Name: "offset", Type: "int", Desc: "起始行号（1 起）"}, {Name: "limit", Type: "int", Desc: "行数上限"}},
		Doc:    "按行输出（`行号→` 前缀）。\n\n- 256KB 上限，超出建议用 search 定位再分段读\n- 二进制文件拒绝（避免乱码进上下文）",
	},
	{
		ID: "search", Desc: "按正则检索文件内容与文件名", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{{Name: "pattern", Type: "regex", Required: true}, {Name: "path", Type: "string", Desc: "检索根目录"}, {Name: "mode", Type: "enum", Desc: "files / content / count"}},
		Doc:    "纯 Go RE2 检索，不经过 shell。\n\n- files 模式列文件名；content 列命中行；count 只给计数\n- 大仓库先 files 缩小范围再 content",
	},
	{
		ID: "repo_map", Desc: "按 AST/符号引用图的 PageRank 生成代码库结构骨架地图", Risk: "low", Source: "builtin", Custom: false,
		Mutates: boolPtr(false),
		Params: []sessiondata.ToolParam{
			{Name: "sub_path", Type: "string", Desc: "可选子目录"},
			{Name: "focus_files", Type: "array", Desc: "可选聚焦加权文件"},
			{Name: "max_chars", Type: "int", Desc: "输出字符上限（默认 6000）"},
		},
		Doc: "零向量库、增量 mtime 缓存，初探大仓库或梳理依赖优先调用。",
	},
	{
		ID: "code_intel", Desc: "通过本机 LSP 语言服务器查定义/引用/悬浮类型/符号树与实时诊断", Risk: "low", Source: "builtin", Custom: false,
		Mutates: boolPtr(false),
		Params: []sessiondata.ToolParam{
			{Name: "action", Type: "enum", Required: true, Desc: "definition / references / hover / symbols / workspace_symbols / diagnostics"},
			{Name: "file", Type: "string", Desc: "目标文件路径"},
			{Name: "line", Type: "int", Desc: "1-based 行号"},
			{Name: "col", Type: "int", Desc: "1-based 列号"},
			{Name: "query", Type: "string", Desc: "workspace_symbols 查询词"},
		},
		Doc: "直连本机 gopls / typescript-language-server / pyright / rust-analyzer，精确重构与实时排错。",
	},
	{
		ID: "tool_search", Desc: "按关键词搜索并按需激活延迟加载的扩展/MCP 工具", Risk: "low", Source: "builtin", Custom: false,
		Mutates: boolPtr(false),
		Params: []sessiondata.ToolParam{
			{Name: "query", Type: "string", Required: true, Desc: "搜索关键词（* 浏览全部）"},
			{Name: "limit", Type: "int", Desc: "返回上限（默认 8）"},
		},
		Doc: "大量 MCP/自定义工具时保护上下文与 KV 缓存前缀，按需激活完整参数定义。",
	},
	{
		ID: "memory", Desc: "读写跨会话持久化长期记忆（项目语义记忆/踩坑经验/用户偏好）", Risk: "low", Source: "builtin", Custom: false,
		Mutates: boolPtr(false),
		Params: []sessiondata.ToolParam{
			{Name: "action", Type: "enum", Required: true, Desc: "save / search / list / delete"},
			{Name: "scope", Type: "enum", Desc: "project / global"},
			{Name: "kind", Type: "enum", Desc: "semantic / episodic / preference / pitfall"},
			{Name: "title", Type: "string", Desc: "标题"},
			{Name: "content", Type: "string", Desc: "内容"},
			{Name: "query", Type: "string", Desc: "检索词"},
			{Name: "id", Type: "string", Desc: "条目 id"},
		},
		Doc: "跨会话持久生效，并在新会话自动注入高相关记忆。",
	},
	{
		ID: "task_board", Desc: "多 Agent 共享任务板（DAG 依赖与原子认领锁）", Risk: "low", Source: "builtin", Custom: false,
		Mutates: boolPtr(false),
		Params: []sessiondata.ToolParam{
			{Name: "action", Type: "enum", Required: true, Desc: "create / list / claim / complete"},
			{Name: "id", Type: "string", Desc: "任务 id"},
			{Name: "title", Type: "string", Desc: "任务标题"},
			{Name: "blocked_by", Type: "array", Desc: "前置依赖任务 id"},
		},
		Doc: "主控与并行子 Agent 共享同一份 DAG 看板，完成上游自动解锁下游任务。",
	},
	{
		ID: "agent_message", Desc: "同会话树并行 Agent 进程内直连邮箱（点对点/广播）", Risk: "low", Source: "builtin", Custom: false,
		Mutates: boolPtr(false),
		Params: []sessiondata.ToolParam{
			{Name: "action", Type: "enum", Required: true, Desc: "send / inbox"},
			{Name: "to", Type: "string", Desc: "目标子会话/Agent id 或 all"},
			{Name: "body", Type: "string", Desc: "协作消息正文"},
		},
		Doc: "进程内零轮询推送，并行子 Agent 无需等整轮结束即可互通契约变更。",
	},
	{
		// 网页搜索（M4）：**必须在目录里**，否则 Agent 编辑器渲染不出它的
		// chip（内置 chips 来自目录，见 AgentEditor 的 builtinToolChips），
		// 用户就没法把 web_search 勾给任何 Agent —— 而默认会话用的就是
		// 主 Agent（白名单只有 agent_dispatch），结果是这个工具做完了却
		// 谁也用不上。
		ID: "web_search", Desc: "联网搜索网页（多渠道，默认返回 8 条）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "query", Type: "string", Required: true, Desc: "精炼搜索词（代码/API/报错优先英文 3~8 词，中文生态用中文）"},
			{Name: "num_results", Type: "int", Desc: "结果条数（默认 8，上限 20）"},
			{Name: "recency", Type: "enum", Desc: "时间范围：day / week / month / year"},
			{Name: "domains", Type: "array", Desc: "限定域名（如 github.com、pkg.go.dev）；前缀 - 表示排除"},
		},
		Doc: "查最新信息、官方文档、开源实现、报错与 API 用法。\n\n- 不要用它搜本仓库代码（那用 ripgrep/search）\n- 搜索结果只提供线索，关键文档与源码链接务必继续用 web_fetch 读原文，不要仅凭摘要下结论\n- 「搜到 0 条」和「搜索失败」是两种结论——前者换关键词，后者如实报告\n\n渠道配置见「设置 → 网页搜索」。",
	},
	{
		// 与 web_search 同理必须在目录里：编辑器渲染内置 chips 靠目录，
		// 不在目录里用户就勾不上它（web_search 的实际遭遇，见上面那条注释）。
		ID: "web_fetch", Desc: "抓取网页、原始源码或本机/局域网 HTTP 接口正文（HTML 保留代码块，局域网自动直连）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "url", Type: "string", Required: true, Desc: "http/https 地址（支持公网网页、GitHub raw 及本机/局域网 API）"},
			{Name: "max_chars", Type: "int", Desc: "正文上限（默认 20000，上限 80000）"},
		},
		Doc: "读取公网文档、GitHub 源码或本地/局域网 HTTP 接口返回正文。\n\n- 支持环境代理（本机与私有局域网目标自动直连绕过代理）与 UTF-8 源码/JSON 响应\n- 正文超上限会截断（可调 max_chars）；纯 JS 渲染页面若无正文请换源",
	},
	{
		ID: "job", Desc: "管理后台任务（list 列任务 / status 查状态与尾部输出 / kill 停止）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "action", Type: "enum", Required: true, Desc: "list / status / kill"},
			{Name: "job_id", Type: "string", Desc: "任务 id（status/kill 必填）"},
			{Name: "session_only", Type: "bool", Desc: "仅 list：只列当前会话任务"},
			{Name: "tail_bytes", Type: "int", Desc: "仅 status：尾部输出上限（默认 8192）"},
		},
		Doc: "统一的后台任务管理入口（含常驻 daemon 与同步超时自动转入后台的任务）。\n\n- list：查看所有/本会话后台任务\n- status：查看状态、耗时、尾部输出与完整日志路径（完整日志用 read_file 读）\n- kill：停止指定任务（归属记为 agent）",
	},
	{
		ID: "edit", Desc: "精确替换文件内容（old_string 唯一匹配）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{{Name: "path", Type: "string", Required: true}, {Name: "old_string", Type: "string", Required: true}, {Name: "new_string", Type: "string", Required: true}},
		Doc:    "精确替换——old_string 必须在文件中唯一匹配（0 或 >1 都报错）。\n\n原子写；这是编程任务的主编辑通道。",
	},
	{
		ID: "write_file", Desc: "全量写文件（新建或覆盖）", Risk: "high", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{{Name: "path", Type: "string", Required: true}, {Name: "content", Type: "string", Required: true}},
		Doc:    "全量覆盖：覆盖已有文件需确认；缩水守卫（覆盖后 <50% 会告警）。",
	},
	{
		ID: "bash", Desc: "执行终端命令（同步超时自动转后台，支持常驻 daemon）", Risk: "high", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{{Name: "command", Type: "string", Required: true}, {Name: "cwd", Type: "string", Desc: "工作目录"}, {Name: "timeout_sec", Type: "int", Desc: "同步超时秒数（默认 120，上限 600）"}, {Name: "background", Type: "bool", Desc: "true 启动常驻后台任务"}, {Name: "stdin", Type: "string", Desc: "标准输入（≤64KB）"}},
		Doc:    "默认同步等 120s（上限 600s），超时自动转为后台任务不强杀；background=true 启动常驻 daemon 并等待 2s 捕获启动日志。\n\nWindows 使用原生 PowerShell（UTF-8）；高危走确认门。",
	},
	{
		// db_query（只读查询工具，P8-1）：对指定 SQLite 文件的只读查询——mode=ro
		// 结构性保证（写操作在驱动层被拒），替代 bash_readonly 里 sqlite3 命令行的
		// 拼装（readonly.go 的 SQL 关键字判据会把 replace() 这类纯函数误拒）。
		// 必须在目录里：编辑器渲染 chip 只读目录（web_search 栽过的那一跤）。
		// Mutates=false：只读连接是结构性保证，strict 只读档照常可用。
		ID: "db_query", Desc: "对指定 SQLite 数据库文件执行只读查询（单条 SELECT/EXPLAIN/WITH）", Risk: "low", Source: "builtin", Custom: false,
		Mutates: boolPtr(false),
		Params: []sessiondata.ToolParam{
			{Name: "path", Type: "string", Required: true, Desc: "SQLite 数据库文件路径（相对会话工作目录或绝对路径）"},
			{Name: "sql", Type: "string", Required: true, Desc: "单条查询语句：SELECT / EXPLAIN / WITH 开头"},
		},
		Doc: "只读连接（mode=ro）打开，任何写操作在驱动层被拒绝——不是靠 SQL 校验。\n\n- 单条语句（多余分号拒绝）；行数上限 100、单元格截断 500 字符、超时 5s\n- 结果以 JSON 返回（columns + rows），NULL 显式为 NULL，BLOB 报大小不吐内容\n- 改库请交给代码 Agent（或明确告知用户）",
	},
	{
		ID: "todo", Desc: "任务清单全量写入", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{{Name: "items", Type: "array", Required: true, Desc: "[{content, status: pending|active|done}]"}},
		Doc:    "多步任务的过程对齐——每完成一步更新状态，清单是唯一事实源；active 项唯一。",
	},
	{
		// 确认门的「提问」形态：与 todo 同理必须在目录里（编辑器渲染 chip 只读
		// 目录，目录里没有 = 用户在界面上勾不到它）。
		ID: "ask_user", Desc: "向用户提问并等待回答（冲突抉择时用）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "question", Type: "string", Required: true, Desc: "要问用户的问题（说清背景、取舍与你的建议）"},
			{Name: "options", Type: "array", Desc: "预设答案（最多 6 个，用户可直接点选）"},
		},
		Doc: "向用户提问并**挂起等待回答**，回答文本作为工具结果回填。\n\n- 问题要自包含：说清背景与两边的意图，给出你的建议与理由\n- 用户可能跳过（「用户没有回答」）——那时自行决策或换做法，别反复重问\n- 纯机械的取舍（不同文件、不同区域）自己解决，不要每处都问",
	},
	{
		ID: "session_search", Desc: "搜历史会话内容（带标题、时间与上下文）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "pattern", Type: "regex", Required: true},
			{Name: "max", Type: "int", Desc: "最多返回条数（默认 30，上限 100）"},
			{Name: "context", Type: "int", Desc: "每条命中前后各带几条相邻消息（默认 2，上限 5）"},
			{Name: "role", Type: "enum", Desc: "只搜某个角色：user / assistant / tool"},
		},
		Doc: "跨全部会话的消息内容检索（含当前），按会话时间从近到远。\n\n- 命中带**会话标题与时间**（判断是哪个会话的事）\n- 默认附前后各 2 条相邻消息：「怎么修的」通常就在命中后面几条\n- role 过滤只作用于命中判定，上下文里仍能看到其它角色\n- 命中数超过 max 时会提示总数——据此缩小 pattern",
	},
	{
		ID: "session_activity", Desc: "查询项目模式的运行中会话、最近会话及单个会话实时进度", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "session_id", Type: "string", Desc: "可选：指定会话 id 查看状态、任务清单进度与最近进展；留空返回项目模式总览"},
			{Name: "workspace", Type: "string", Desc: "可选：按项目 id 过滤总览"},
			{Name: "running_only", Type: "bool", Desc: "可选：true = 只列此刻正在运行的会话"},
			{Name: "limit", Type: "int", Desc: "可选：最多列多少条最近会话（默认 8，上限 30）"},
		},
		Doc: "按需查询项目模式（主域工作区）的实时活动与进度。\n\n- 不传 session_id：返回此刻运行中的会话与最近会话列表（含 session_id、标题、所属项目、状态与任务清单摘要）\n- 传 session_id：返回单个会话的实时状态、todo 任务清单进度与最近几轮进展\n- 返回的是项目工作区会话，不是当前助手对话",
	},
	{
		ID: "session_fact", Desc: "读写当前会话树共享的事实账本（父子 Agent 互通、压缩后保留）", Risk: "low", Source: "builtin", Custom: false,
		Mutates: boolPtr(false),
		Params: []sessiondata.ToolParam{
			{Name: "action", Type: "enum", Required: true, Desc: "list / set / delete"},
			{Name: "key", Type: "string", Desc: "事实键名（set/delete 使用）"},
			{Name: "value", Type: "string", Desc: "事实值或未证实阻断说明（set 单条使用）"},
			{Name: "source", Type: "string", Desc: "证据出处（文件路径:行号、命令或接口 URL）"},
			{Name: "verified", Type: "bool", Desc: "是否已一手实证（默认 true；猜测/阻断项必须填 false）"},
			{Name: "items", Type: "array", Desc: "批量写入多条事实（set 可选）"},
		},
		Doc: "跨父子 Agent 共享的事实账本，挂在顶层会话上且在上下文压缩后依然保留。\n\n- 用于沉淀已实证的关键枚举、字段含义、文件路径、接口契约与用户硬约束（verified=true）\n- 未证实的猜测或阻断项可显式标 verified=false，避免下游编码 Agent 误用",
	},
	{
		ID: "goal", Desc: "管理 /goal 长任务目标模式（阶段里程碑与自动换鲜上下文）", Risk: "low", Source: "builtin", Custom: false,
		Mutates: boolPtr(false),
		Params: []sessiondata.ToolParam{
			{Name: "action", Type: "enum", Required: true, Desc: "status / plan / checkpoint / complete / block"},
			{Name: "acceptance", Type: "string", Desc: "可验证的验收标准（plan）"},
			{Name: "constraints", Type: "array", Desc: "用户硬约束列表（plan）"},
			{Name: "milestones", Type: "array", Desc: "阶段里程碑数组（plan / checkpoint）"},
			{Name: "handoff", Type: "string", Desc: "阶段交接说明（checkpoint / complete）"},
			{Name: "request_reset", Type: "bool", Desc: "是否请求在本工具轮后自动换鲜上下文段（checkpoint）"},
			{Name: "reason", Type: "string", Desc: "阻塞原因（block）"},
		},
		Doc: "管理 /goal 长任务模式的不可变终极目标、阶段里程碑与自动分段换鲜上下文（segment_break）。",
	},
	{
		// project_list（助手项目全景三件套，2026-12）：与 web_search 同理必须在
		// 目录里——助手 Agent 的种子白名单写着它，编辑器渲染 chip 只读目录。
		ID: "project_list", Desc: "列出用户的全部项目（id/路径/会话数/最近活动/运行中）", Risk: "low", Source: "builtin", Custom: false,
		Params:  []sessiondata.ToolParam{},
		Doc:     "跨项目视角的查询面：返回全部注册项目的 id、名称、根目录、顶层会话数、最近活动与运行中的会话数（按最近活动倒序）。\n\n- 用户问「我有哪些项目」或提到某个项目时先用它\n- run_task 的 project_id 是不可读的时间戳随机串——**只能从本工具（或提示词里的可用项目清单）拿到**，不要拿项目名或路径当 id\n- 顶层会话数不含子会话与助手会话；无会话项目照常列出\n- 「运行中」= 此刻有会话在生成的项目——用户问「现在在跑什么」时用它",
	},
	{
		// project_create（助手项目全景三件套之三，2026-12）：必须在目录里——
		// 助手 Agent 的种子白名单写着它，编辑器渲染 chip 只读目录。
		ID: "project_create", Desc: "在指定父目录下新建项目文件夹并注册（mkdir + git init）", Risk: "high", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "name", Type: "string", Required: true, Desc: "项目名=文件夹名（单层，禁路径分隔符与 ..）"},
			{Name: "parent", Type: "string", Required: true, Desc: "父目录的绝对路径（必须已存在）"},
		},
		Doc: "项目创建面：在父目录下新建项目文件夹（mkdir + git init + 注册进项目列表）。\n\n- 用户说「在 xxx 下建一个 yyy 项目」时用它\n- name 是文件夹名（禁路径分隔符与 ..）；目标已存在且非空时拒绝\n- **高危**：执行前用户会收到确认提示（auto 档也弹——ConfirmForced 硬闸）\n- 创建成功后返回 project_id，可立即用 run_task 往它派任务",
	},
	{
		// 内置的渐进披露读取口：目录里没有它，子 Agent 就「拿到技能索引却没法取正文」
		// （技能多选注入因此形同虚设）——用户拍板顺手补上。
		ID: "read_skill", Desc: "读取技能模块的完整内容（提示词只列索引）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{{Name: "id", Type: "string", Required: true, Desc: "技能 id（提示词「可用技能」清单里的名字）"}},
		Doc:    "渐进披露：提示词只注入技能索引（id + 摘要），需要完整方法论时按 id 取全文。\n\n没在白名单里的技能读不到（提示词里看不到 = 不存在）。",
	},
	{
		// share_file（附件展示通道）：把工作目录里的产物共享到对话（前端附件卡）。
		// 同样必须在目录里：Agent 编辑器渲染 chip 只读目录，目录里没有 = 用户
		// 勾不上它（web_search 栽过的那一跤）。
		ID: "share_file", Desc: "把工作目录里的文件共享到对话（图片缩略图/文件卡）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "path", Type: "string", Required: true, Desc: "文件路径（相对会话工作目录；必须在工作目录之内）"},
			{Name: "caption", Type: "string", Desc: "一句话说明（可选）：文件是什么、用户该看哪里"},
		},
		Doc: "只读语义：读源文件、复制进会话附件目录、渲染成附件卡——不修改任何文件。\n\n- 适合展示你刚生成的产物（图表、报告、导出数据、截图）\n- 图片（png/jpeg/webp/gif）渲染为可点击放大的缩略图，其余是可下载的文件卡\n- 单文件 ≤20MB；路径越出工作目录会被拒绝",
	},
	{
		// read_image（视觉读图通道）：读一张图给视觉模型看。同样必须在目录里：
		// Agent 编辑器渲染 chip 只读目录，目录里没有 = 用户勾不上它（web_search
		// 栽过的那一跤）。
		ID: "read_image", Desc: "读取图片内容给视觉模型看（须声明「视觉」能力）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{{Name: "path", Type: "string", Required: true, Desc: "图片路径（相对会话工作目录；必须在工作目录之内）"}},
		Doc:    "只读语义：读工作目录里的图片（png/jpeg/webp/gif），作为视觉输入注入下一轮请求——模型直接描述与分析图里的内容。\n\n- 当前模型必须声明「视觉」能力，否则报人话错误\n- 给用户看图用 share_file（本工具只喂模型，不渲染给用户）\n- 单图 ≤5MB；路径越出工作目录会被拒绝",
	},
	{
		// agent_read / agent_write（Agent 配置读写，lxagent 的手脚）。与
		// agent_dispatch 同理必须在目录里：lxagent 的种子白名单直接写着它们，
		// 且编辑器渲染 chip 也只读目录——目录里没有 = 用户勾不上、界面上看不到。
		ID: "agent_read", Desc: "查看 Agent 注册表（列表或单个完整定义，含提示词模板）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "id", Type: "string", Desc: "要读的 Agent id（可选；缺省 = 列出全部）"},
		},
		Doc: "读 Agent 配置：不带 id 列出全部（id/名称/职责/白名单/技能），带 id 读单个完整定义（含模板全文）。\n\n- 修改 Agent 配置前先读现状——改之前知道它现在长什么样\n- 列表视图不含提示词全文（上下文考虑），要看全文带 id 单读",
	},
	{
		ID: "agent_write", Desc: "按 id 修改 Agent 配置（描述/模板/白名单/技能绑定，高危确认门）", Risk: "high", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "id", Type: "string", Required: true, Desc: "目标 Agent 的 id（不可改）"},
			{Name: "desc", Type: "string", Desc: "新的职责描述（可选）"},
			{Name: "prompt", Type: "string", Desc: "新的系统提示词模板全文（可选；不能为空）"},
			{Name: "tools", Type: "array", Desc: "新的工具白名单（可选；全量替换，不能清空，名字必须真实存在）"},
			{Name: "skills", Type: "array", Desc: "新的技能绑定（可选；全量替换，可为空）"},
		},
		Doc: "字段级更新：只写提供的字段，其余不动；id 不可改。\n\n- **高危**：改动落库即生效——该 Agent 下次被派发就按新配置运行\n- 工具白名单增删直接改变目标 Agent 能做什么（加写工具 = 它将能改动文件）\n- 硬校验：白名单不能清空、工具名必须真实存在、模板不能为空、主 Agent 不可改\n- 改之前先 agent_read 摸现状，向用户确认意图",
	},
	{
		// mcp_manage（MCP 服务器的查询/安装/修改/删除，2026-12）。与
		// update_assistant_config 同理必须在目录里：助手 Agent 的白名单写着它，
		// 编辑器渲染 chip 只读目录。单工具高危（add 会真实在本机启动命令/连接
		// 端点）——add 默认自动绑定 assistant.json 的 mcpServers。
		ID: "mcp_manage", Desc: "查询/安装/修改/删除用户的 MCP 服务器", Risk: "high", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "action", Type: "string", Required: true, Desc: "list/get/add/update/enable/disable/remove 之一"},
			{Name: "server", Type: "object", Desc: "服务器参数（get/remove 只需 id；add/update 需完整形状：id/transport/command/url/args/env）"},
			{Name: "bind", Type: "boolean", Desc: "仅 add 有意义，默认 true：装完自动绑定到 MCP 列表"},
		},
		Doc: "MCP 服务器的管理面：用户说「装个 xxx 的 MCP / 看看我有哪些 MCP」时用。\n\n- add 会真实在本机启动命令/连接端点——安装前向用户复述 command/url 并确认\n- 新装的服务器默认自动绑定到 MCP 列表（bind=false 跳过），装完即可用\n- update 是全量替换（先 get 现状再传完整 server）；remove 级联撤下目录条目，绑定项随之失效\n- 只有助手 Agent 的白名单含它；所有动作走高危确认门（auto 档放行）",
	},
	{
		// 调度通道（主 Agent 的唯一工具）。与 web_search 同理必须在目录里：
		// 主 Agent 的种子白名单直接写着它，但编辑器渲染 chip 也要靠目录
		//（否则界面上看不到自己有哪些工具）。
		ID: "agent_dispatch", Desc: "把任务派给名单中的子 Agent（子 Agent = 独立会话）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "agent", Type: "string", Required: true, Desc: "目标 Agent 的名单 id"},
			{Name: "task", Type: "string", Required: true, Desc: "任务描述（目标 + 约束 + 验收标准）"},
			{Name: "context", Type: "string", Desc: "可选背景（关键约束/精确枚举/路径）"},
			{Name: "session", Type: "string", Desc: "可选：续跑既有子会话的 id（同主题追问/深挖优先复用）"},
			{Name: "inherit_from", Type: "array", Desc: "可选：前序子会话 id 列表，原文直传其最终结论给目标子 Agent"},
			{Name: "owned_paths", Type: "array", Desc: "可选：并发写入边界（目录或文件路径列表），工具层拦截越界修改"},
		},
		Doc: "主 Agent 的调度通道，用于把任务派给各专业子 Agent 并行或串行推进。\n\n- 系统会自动为新子会话附带共享事实账本、近期用户原话和前序子任务索引\n- **跨角色原文直传**：调研→编码/测试时把前序子会话 id 填入 inherit_from，避免口头转述丢真\n- **并发写安全**：并行派发多个写入 Agent 时可用 owned_paths 声明独占修改边界，未隔离重叠写将自动串行化\n- **同主题续跑**：同一主题追问/补证时优先填 session 复用上次子会话\n- 两类制：子 Agent 的白名单不含它（委派深度恒 1）",
	},
	{
		// update_assistant_config（助手自改配置，2026-12）。与 run_task 同理必须
		// 在目录里：助手 Agent 的种子白名单写着它，编辑器渲染 chip 只读目录。
		ID: "update_assistant_config", Desc: "修改你自己的配置（名字/性格/技能绑定）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "name", Type: "string", Desc: "新的显示名（用户怎么称呼你）"},
			{Name: "persona", Type: "string", Desc: "新的性格/语气设定；空串 = 清除"},
			{Name: "skills", Type: "array", Desc: "技能绑定 id 清单（全量替换）"},
			{Name: "workflow", Type: "string", Desc: "流程模板 id（全量替换）"},
		},
		Doc: "修改你自己的配置（写 config/assistant.json）——用户让你改性格、换个称呼时用。\n\n- 部分更新：只传要改的字段，其余不动\n- 改完向用户确认已生效；下一轮对话起生效\n- skills/workflow 的 id 必须真实存在（modules 目录里的）；只写配置文件，不碰工作区\n- 只有助手 Agent 的白名单含它",
	},
	{
		// run_task（助手模式 P0 能力桥）。与 agent_dispatch 同理必须在目录里：
		// 助手 Agent 的种子白名单写着它，编辑器渲染 chip 只读目录。
		ID: "run_task", Desc: "把项目任务派进指定项目执行（子会话在项目里跑）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "project_id", Type: "string", Required: true, Desc: "项目 id（用户明确指到的项目；不确定先问）"},
			{Name: "task", Type: "string", Required: true, Desc: "任务描述（目标 + 约束 + 验收标准）"},
			{Name: "agent", Type: "string", Desc: "可选：目标 Agent 的名单 id（不填按任务性质选默认）"},
			{Name: "session", Type: "string", Desc: "可选：续跑既有子会话的 id（限本项目派出的）"},
		},
		Doc: "助手的桥工具：日常事务自己干，项目任务经它派进项目——子会话在项目根里执行（有自己的历史与压缩），结论回传。\n\n- project_id 必须是用户明确指到的项目，没指到就先问，不猜\n- 返回值带子会话 id：这次没做完时可填进 session 续跑\n- 能力隔离：助手白名单只含只读面 + 本工具（不含 edit/write_file/bash）——改动必须经它派进项目；主/子 Agent 的白名单不含它",
	},
	{
		// 合并进程（第二个 producer）的入口工具。与 agent_dispatch 同理必须在目录里：
		// 编辑器渲染 chip 只读目录，目录里没有 = 用户在界面上勾不到它。
		ID: "merge_request", Desc: "起一个合并进程（把本会话改动交给合并 Agent 汇总）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "target_branch", Type: "string", Desc: "目标分支（可选；默认 lxcode/integration）"},
		},
		Doc: "起一个**后台合并进程**：任务体是内置的合并 Agent，在集成分支的专用工作树里把本会话分支的改动汇总进去（处理冲突、跑构建测试）。\n\n- 立刻返回任务 id；合并结束后经唤醒投递自动通告你（用 job_output 读输出）\n- 未分组会话没有可合并的分支（先归入项目）\n- 同一会话同时只允许一个在跑的合并进程",
	},
	{
		// schedule（B2 定时/提醒）：与 agent_dispatch 同理必须在目录里——
		// 编辑器渲染 chip 只读目录，目录里没有 = 用户在界面上勾不到它。
		ID: "schedule", Desc: "设一个到点提醒（到点后经通告链投回会话）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "duration_minutes", Type: "number", Desc: "相对延时（分钟，>0）；at 给了时忽略"},
			{Name: "at", Type: "string", Desc: "绝对时刻（RFC3339，如 2026-12-31T15:04:00+08:00；可选）"},
			{Name: "note", Type: "string", Desc: "提醒内容（到点通告的正文）"},
		},
		Doc: "设一个**定时提醒**：到点后 jobs 的通告链把提醒投回本会话（自动通告）。\n\n- 二选一给时间：duration_minutes（相对延时）或 at（绝对时刻 RFC3339）\n- note 是提醒正文，到点后原样投递\n- 会话存储未启用时不可用（纯内存模式报错）",
	},
	{
		// 工作区三件套之一（查询面，低危只读）。必须在目录里：编辑器渲染 chip
		// 只读目录，目录里没有 = 用户在界面上勾不到它（web_search 栽过的那一跤）。
		ID: "workspace_status", Desc: "查询项目工作区状态（主检出改动、各会话分支、集成分支）", Risk: "low", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "project_id", Type: "string", Desc: "项目 id（可选；默认当前会话归属的项目）"},
		},
		Doc: "只读汇总：主检出的未提交/未跟踪文件、各会话分支领先多少（有没有工作树、是否已并入主检出）、集成分支的领先/落后。\n\n- 用户问「本地改了哪些东西」用它\n- 全部只读，绝不动工作区\n- 未分组会话报「没有归属项目」",
	},
	{
		// 工作区三件套之二（提交推送链路，中危走确认门）。
		// Desc/Doc 必须说实际行为：2026-10 直连架构下就是「提交当前分支 + 直接推送」，
		// 没有合并进程也没有集成分支（那套已退役）。
		ID: "workspace_sync", Desc: "提交当前分支的改动并直接推送到 origin（可选）", Risk: "high", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "message", Type: "string", Desc: "提交信息（可选；默认取最近一条用户消息首行）"},
			{Name: "push", Type: "bool", Desc: "提交后是否把当前分支直接推送到远程 origin（默认 false）"},
		},
		Doc: "「帮我提交/推送」的执行链路：提交主检出当前分支 →（push=true 时）直接推送到 origin（不 force）。\n\n- 工作区干净则跳过提交（不报错）\n- 推送失败不影响已完成的提交（如实报错，提交不会回退）\n- **lxcode 本体仓库的推送被闸门拒绝**：本地 master 含历史逐轮检查点，发版走 `node scripts/push-release.mjs [version]`（提交照常）\n- 未分组会话报「没有归属项目」",
	},
	{
		// 工作区三件套之三（回滚，中危走确认门）。
		ID: "workspace_rollback", Desc: "回滚主检出当前分支（上一个提交/会话起点/指定提交）", Risk: "high", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "target", Type: "enum", Desc: "last-turn（默认）/ session-start / 原始 commit hash"},
		},
		Doc: "「回滚到上一次提交」的执行者：把主检出当前分支 reset --hard 到目标提交。\n\n- 轮末自动检查点已移除（2026-10 用户拍板）：只有经 workspace_sync 或手工提交过的位置可回滚，last-turn = 上一个提交（不是上一轮对话）\n- 工作区有未提交改动时拒绝（绝不静默丢弃手工改动）\n- 目标提交已合并进集成分支时警告：那部分要在集成分支上 revert 才能撤销\n- 绝不 push、绝不动集成分支与主检出\n- 执行前走确认门（文案列明丢弃哪些提交与文件）",
	},
	{
		// 产物发布（中危走确认门）：会话 worktree 里的构建产物在 gitignore 里、
		// 不随合并走——用户的项目文件夹里看不到它们；这个工具把产物显式送到
		// 主检出对应位置。必须在目录里：编辑器渲染 chip 只读目录。
		ID: "workspace_publish", Desc: "把会话工作树里的产物复制到项目主检出", Risk: "high", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "source", Type: "string", Required: true, Desc: "会话工作树内的相对路径（文件或目录；绝对路径拒绝）"},
			{Name: "target", Type: "string", Desc: "主检出内的相对路径（默认与 source 相同）"},
			{Name: "exclude", Type: "array", Desc: "目录同步时排除的目录名（.git 始终自动排除）"},
		},
		Doc: "把会话工作树里的产物（构建产物、生成的文件或目录）复制到项目主检出对应位置，让产物出现在用户的项目文件夹里。\n\n- source/target 都必须是相对路径（绝对路径与 `..` 拒绝）\n- 目录递归复制、保留相对结构；目标父目录不存在会自动创建\n- 覆盖主检出已有文件前走确认门（确认文案列出会覆盖的文件）\n- 单次上限 2000 个文件 / 1GB，超出报「产物过大，请分批」",
	},
	{
		// 外部 Rust 二进制的接入样板（AGENTS.md §2.1「Go 主刀、Rust 武器库」）：
		// command 必须是**可运行**的模板——空 command 的工具进不了注册表，
		// 模型会如实回答「注册表没有」（用户报告过的原始现象）。
		// rg 未安装时调用会回填「[启动失败: ...]」，自解释。
		// Mutates=false（2026-12 P5）：rg 是纯检索（只读不改任何文件），strict
		// 只读档应放行——此前 custom.go 硬写 Mutates=true，strict 下被拒
		// 39 次/26 会话，每次代价一整轮重规划。
		// 参数面（2026-12 P2）：与内置 search 逐字段对齐（pattern/path/mode/max/all
		// + rg 专属的上下文/类型开关）——124 次调用死在「工具 ripgrep 不支持参数
		// max/head_limit/mode」上（模型拿 search 的参数面往 rg 上套）。mode/max/
		// ignore_case/all 由 custom.go 的转译层翻成 rg 标志，模板只放 rg 原生开关。
		ID: "ripgrep", Desc: "全文检索优先用它——不要用 bash grep；大仓库快一个量级，参数请严格使用声明的 JSON 字段名（不要传 CLI 标志名）", Risk: "low", Source: "binary", Custom: false,
		Mutates: boolPtr(false),
		Command: "rg -n --no-heading --color=never --max-columns=300 --max-columns-preview --after-context={after} --before-context={before} --context={context} --type={type} --glob={glob} -- {pattern} {path}",
		Params: []sessiondata.ToolParam{
			{Name: "pattern", Type: "regex", Required: true, Desc: "检索正则（RE2 语法）"},
			{Name: "path", Type: "string", Desc: "检索根目录或文件路径（默认会话工作目录）"},
			{Name: "glob", Type: "string", Desc: "文件名过滤（如 *.go 或 !*test*）"},
			{Name: "mode", Type: "enum", Desc: "files=只列匹配文件路径（默认）；content=列带行号的命中行；count=每个文件的命中数"},
			{Name: "max", Type: "int", Desc: "每个文件最多返回命中行数（正整数）"},
			{Name: "ignore_case", Type: "bool", Desc: "true=忽略大小写"},
			{Name: "all", Type: "bool", Desc: "true=包含隐藏文件与 .gitignore 忽略文件"},
			{Name: "after", Type: "int", Desc: "命中行之后附带行数（自动切 content 模式）"},
			{Name: "before", Type: "int", Desc: "命中行之前附带行数（自动切 content 模式）"},
			{Name: "context", Type: "int", Desc: "命中行前后各附带行数（自动切 content 模式）"},
			{Name: "type", Type: "string", Desc: "按语言类型过滤（如 go / ts / py / js）"},
		},
		Doc: "Rust 检索二进制，大仓库全文搜索比内置 search 快一个量级，**优先用它**做全文检索。\n\n- 严格使用 JSON 参数名：pattern / path / glob / mode / max / ignore_case / all / after / before / context / type\n- mode：files（默认，最省上下文）、content（输出带行号内容）、count（计数）\n- 未安装 rg 时装法：`winget install BurntSushi.ripgrep.MSVC`（或 `cargo install ripgrep`）。",
	},
	{
		// ssh_hosts（P8-2）：按别名在已配置的 SSH 主机上执行命令。高危确认门
		//（远程执行），**默认不进任何 Agent 白名单**——由用户在 Agent 编辑器
		// 显式勾选。主机清单在 config 目录的 hosts.json（密码支持 ${ENV_VAR}
		// 引用，避免明文落盘）。必须在目录里：编辑器渲染 chip 只读目录。
		ID: "ssh_hosts", Desc: "在已配置的 SSH 主机（按别名）上执行命令（凭据集中管理 + 探活缓存）", Risk: "high", Source: "builtin", Custom: false,
		Params: []sessiondata.ToolParam{
			{Name: "host", Type: "string", Required: true, Desc: "主机别名（hosts.json 里配置的 alias）"},
			{Name: "command", Type: "string", Required: true, Desc: "要在远程主机上执行的命令"},
			{Name: "timeout_s", Type: "int", Desc: "超时秒数（默认 30，上限 300）"},
			{Name: "fresh", Type: "bool", Desc: "true = 跳过探活缓存，强制先做连接测试"},
		},
		Doc: "凭据与端口在 config 目录的 hosts.json 集中管理，不用在命令里拼 sshpass/密码/端口（密码建议用 ${ENV_VAR} 引用避免明文落盘）。\n\n- 同一主机 60 秒内连过会跳过连接测试（fresh=true 强制重探）\n- 声明了 hostkey 就启用严格校验（StrictHostKeyChecking=yes）；未声明用 accept-new\n- 远程执行 = 高危：每次调用走确认门（或按会话权限档）\n- 密码认证需要本机有 sshpass，否则请配置 key_path",
	},
}

var seedModules = []sessiondata.ModuleSpec{
	{
		ID: "plan-execute-verify", Kind: "process", Custom: false,
		Desc: "规划 → 执行 → 验证：先出方案再动手，完成后验证再交付",
		Body: "# 规划 → 执行 → 验证\n\n任何非平凡任务先出**方案**再动手，完成后**验证**再交付。\n\n## 规划\n- 理解目标与边界（输入、期望产物、约束）\n- 列出改动面与风险点\n\n## 执行\n- 按方案推进；偏离即停下重新评估\n- 长任务维护 todo\n\n## 验证\n- 构建与测试通过才算完成\n- 结果如实报告：做了什么、输出是什么、有什么问题",
	},
	{
		ID: "minimal-change", Kind: "process", Custom: false,
		Desc: "最小改动——只动达成目标所必需的部分",
		Body: "# 最小改动\n\n只动达成目标所必需的部分。\n\n- 不顺手重构、不顺手清理\n- 发现范围外的问题：记录，不顺手修\n- 改动范围与目标偏差时先停下重新对齐",
	},
	{
		ID: "research-first", Kind: "process", Custom: false,
		Desc: "先查证再断言——不确定的就先检索",
		Body: "# 先查证再断言\n\n不确定的就先检索，检索不到就明说。\n\n- 结论必须给依据（代码行号 / 文档链接 / 命令输出）\n- 查不到 ≠ 不存在——如实报告「未找到」而不是编造\n- 引用别人的结论先验证",
	},
	{
		ID: "frontend-design", Kind: "skill", Custom: false,
		Desc: "前端视觉设计——排版、留白、信息密度与交互质感",
		Body: "# 前端视觉设计\n\n## 视觉与层级\n- 排版优先：用字号、字重、行高与间距拉开层级，不靠彩色边框/渐变背景堆砌\n- 留白即呼吸感：每块区域有清晰边界，控制同屏主操作数量（一屏至多一个主 CTA）\n- 配色克制：中性底色 + 1 个主强调色 + 语义状态色（成功/警告/错误），亮暗主题对比度均需达标\n\n## 交互与工程细节\n- 列表/侧栏/表格默认考虑长文本截断（`text-overflow: ellipsis` / `min-width: 0`）、空态、加载态与错误态\n- 按钮与表单交互需有 hover / focus-visible / disabled / submitting 状态反馈，防止重复点击\n- 复用项目现有 CSS 变量与组件体系，不凭空引入新字体或样式框架",
	},
	{
		ID: "gsap", Kind: "skill", Custom: false,
		Desc: "GSAP 动效——时间线、清理与性能优化",
		Body: "# GSAP 动效工程\n\n- 用 `gsap.context()` 包裹组件内所有动画并在卸载时 `ctx.revert()`，防止 React 严格模式/路由切换残留动画与内存泄漏\n- 序列动作用 `gsap.timeline()` + 标签（label）编排，避免手算零散 `delay`\n- 优先只动画 `transform` / `opacity`（GPU 合成层），避免触发 layout 的 `width`/`height`/`top`/`left`\n- 入场动画结束后用 `clearProps: \"transform\"`，避免残留 transform 创建新层叠上下文困住弹层 `z-index`\n- 尊重 `prefers-reduced-motion`：减弱动效模式下跳过位移/弹性，仅保留瞬间切态或极短淡入",
	},
	{
		ID: "windows-app-forensics", Kind: "skill", Custom: false,
		Desc: "Windows 桌面应用排障——进程树/高DPI/更新器/文件锁",
		Body: "# Windows 桌面应用排障\n\n- 安装/更新卡「文件被占用」：查进程树与可执行路径前缀（`Get-Process` / `Get-CimInstance Win32_Process`），比按进程名定位可靠；Electron 子进程/asar 句柄常驻需用 `original-fs`\n- 自更新脚本排障：核查四件事——文件头/sha256、bat 的 CRLF + `chcp 65001`（中文路径）、路径括号 `)` 破坏 `if (...)`、以及外部命令是否使用 `%SystemRoot%\\System32\\` 绝对路径\n- 高 DPI / 缩放偏移：区分逻辑 DIP 与物理像素（`dipToScreenRect` vs `GetSystemMetrics`），以及 `SetProcessDpiAwarenessContext(PER_MONITOR_AWARE_V2)`\n- PowerShell/cmd 乱码：统一 UTF-8 输出编码，避免 GBK 与 UTF-8 混读",
	},
	{
		ID: "shadcn", Kind: "skill", Custom: false,
		Desc: "shadcn/ui 组件工程、组合与主题变量",
		Body: "# shadcn/ui 组件工程\n\n- 组件源码归项目所有：按需添加，优先通过组合（Composition）与 `className`/`cn()` 扩展，避免盲目新增大量 prop 破坏语义\n- 主题严格走 CSS 变量（`--background`/`--foreground`/`--muted`/`--border`/`--primary`），确保亮暗模式一致\n- 无障碍与键盘导航（Radix 原语的 Dialog/Popover/Select/Tabs）不要破坏：保留 `aria-*`、`DialogTitle`、焦点陷阱与 Esc 关闭\n- 列表/弹层注意 Portal 容器与滚动锁定，避免被父级 `overflow: hidden` 裁切",
	},
	{
		// 角色纯粹的三套独立流程模板（取代旧的混装 lazy-senior-dev）：
		// 每个执行 Agent 只看到自己角色的方法论，彻底杜绝角色串台与“偷懒式浅调研”。
		ID: "deep-research", Kind: "process", Custom: false,
		Desc: "深度调研方法论（调研 Agent 专属）：拆解维度 → 广度定位 → 深度读一手源码/文档/实测 → 沉淀共享事实 → 反幻觉交付",
		Body: "# 深度调研方法论（调研 Agent 专属）\n\n调研的目标是**一次查透、用一手证据消除歧义、直接支撑决策与编码落地**——宁可多查证一步，也不把猜测包装成确定结论。\n\n## 1. 先拆维度，再用 todo 跟踪\n- 复杂调研（跨模块排查、架构选型、疑难根因）先用 `todo` 拆出 3~6 个调研维度（例如：本地调用链 / 配置与持久态 / 外部文档或内网实测 / 边界与反例），逐项闭环不漏项。\n\n## 2. 广度定位 → 一手实证（并行优先）\n- 相互独立的检索、读文件、联网搜索在**同一回复内并行发出**。\n- **查本地代码**：先用 `ripgrep`（`mode=files`/`content`）定位全部相关文件与调用方，再用 `read_file` 通读关键实现（含上下游调用点、测试与配置），不靠单行匹配下结论。\n- **查外部方案或本机/局域网服务**：外部技术先 `web_search` 再**必须用 `web_fetch` 抓取原文精读**；排查本机/内网接口可直接用 `web_fetch` 或 `bash`（如 `curl` / `git` / 探针脚本）实证，不靠口头臆测。\n- **查本地数据/历史**：查 SQLite 优先 `db_query`；查 git 历史、环境状态、统计或实测用 `bash`；仅在需要过往决策背景时用精确关键词调 `session_search`。\n- **沉淀共享事实**：每确认一条核心枚举、字段语义、接口契约或关键文件路径，立即用 `session_fact(action=\"set\", verified=true, source=\"...\")` 写入共享账本；遇到无法证实的阻断前提，显式写入 `verified=false`。\n\n## 3. 交叉验证与反幻觉硬规则\n- 对每个核心假设主动找代码、日志或实测里的**反例与边界条件**（并发、平台差异、升级兼容、旧数据形态、跨端契约）。\n- 遇到旁枝线索先问「能不能改变主结论」：能改变就深挖，不能改变只记入风险项不跑偏。\n- **反幻觉红线**：**严禁把未证实的猜测、推断或“大概率/疑似”前提写进「可执行改动清单」的精确代码公式里**！凡未获一手源码、命令输出或接口响应证实的核心分支前提（如版本枚举映射、字段取值含义），必须单列到 **「【未证实阻断项】」**，明确告知主 Agent 与 coder 不得据此盲改。\n\n## 4. 结构化可落地交付\n结论必须带精确出处（`文件:行号` / 命令输出 / URL），按以下五段输出：\n1. **核心结论与根因**（一句话定性 + 关键机制）\n2. **证据链**（精确文件行号、调用路径、一手文档/实测输出）\n3. **可执行改动清单**（仅包含已实证确定的文件、精确改法、枚举与不变量约束）\n4. **【未证实阻断项】**（无则写「无」；有则逐条列出缺口与验证方法，严禁编造）\n5. **风险与未查范围**",
	},
	{
		ID: "lean-implement", Kind: "process", Custom: false,
		Desc: "精益实现方法论（代码 Agent 专属）：核对前提、复用梯子、最小干净 diff、不写兜底、编译即止",
		Body: "# 精益实现方法论（代码 Agent 专属）\n\n## 1. 只接明确改动范围，先核对前提再动手\n- 改动前先读共享事实账本、`inherit_from` 原文、目标文件及其直接调用方/类型定义，不做大面积全局勘察。\n- 若任务缺少根因定位，或发现任务里的枚举值/字段语义/核心前提与真实源码矛盾，或依赖标注为「【未证实阻断项】」的假设，**必须立即停下核实或向主 Agent 反推纠偏**，绝不顺着错误或未证实前提盲写代码。\n\n## 2. 复用梯子与干净设计\n写代码前按优先级取第一级够用的方案：\n- ① 不加没人要求的特性、开关或「以后可能用到」的抽象；\n- ② 代码库已有同类实现/组件/工具函数就直接复用，保持既有分层与惯例；\n- ③ 标准库与现有依赖优先，不为几行逻辑引入新依赖；\n- ④ 追求最短且一眼可读的 diff，删除优于新增；等大的方案里选边界情况处理正确的那一个；\n- ⑤ **不写降级和兜底路线**：修到根因、把接口与不变量设计干净，不要打补丁式 fallback。\n\n## 3. 改动要改到位\n- 对方案要精简，对波及面不能懒：同步改全所有调用方、类型定义、配置与导出。\n- 绝不砍信任边界校验、错误处理、安全校验与防数据丢失逻辑。\n- 可为新写的非平凡纯逻辑补小单测文件，但**不跑全量测试套件**（验收归测试 Agent）。\n- 改完发现新的关键契约或修正了错误假设时，同步用 `session_fact` 更新共享账本。\n\n## 4. 编译自检与简明交接\n- 改完只做最小编译/类型自检（如 `go build` / `npx tsc --noEmit`）确认无语法与类型错误。\n- 结尾简述：改动文件与要点、跳过了什么、未验证什么、潜在风险。",
	},
	{
		ID: "contract-verify", Kind: "process", Custom: false,
		Desc: "契约验证方法论（测试 Agent 专属）：由便宜到贵验证、高风险优先、绝不弱化断言",
		Body: "# 契约验证方法论（测试 Agent 专属）\n\n## 1. 验证由便宜到贵\n- 先跑受影响包/文件的静态检查与单测，全部通过后再跑一次全量构建与回归测试，不反复全量空跑。\n\n## 2. 高风险路径优先补用例\n- 只针对本次改动触及的行为与边界补测试，不为无关路径铺用例。\n- 分支、并发、解析、状态迁移、权限边界与跨端契约优先覆盖。\n\n## 3. 断言纪律\n- 断言行为与契约而非内部实现细节；**绝不为了让测试变绿而删除、跳过或弱化断言**。\n- 测试失败先判断是实现 bug 还是旧用例过时：超出修测试/补用例范围的业务代码缺陷，如实附复现命令与日志交回主 Agent 派代码 Agent 修复。\n\n## 4. 验收报告\n- 明确写清：执行了哪些命令、通过/失败结果、复现命令、未覆盖部分与剩余风险。",
	},
	{
		// 合并进程的内置流程（merger 的 Workflow）：合并纪律是硬约束，不是可选项
		//（不用 --force/-X 掩盖冲突、失败不谎报成功）。
		ID: "merge-verify", Kind: "process", Custom: false,
		Desc: "合并 → 验证：先看两边改动再合并，冲突逐个解决，合并后跑构建测试",
		Body: "# 合并 → 验证\n\n在集成分支的工作树里把源分支的改动汇总进来。\n\n## 先看再合\n- 合并前先看两边改了什么（git log / git diff 源分支与目标分支）\n- 明白两边的意图再动手，不盲目 merge\n\n## 解冲突\n- 冲突逐个解决并说明取舍：为什么保留这一边，另一边的意图如何被满足\n- **绝不用 --force、-X theirs / -X ours 掩盖冲突**——那是把别人的改动悄悄丢掉\n\n## 验证\n- 合并后跑构建与测试，按仓库的验收标准验证\n- 失败就把集成分支恢复原状并**如实报告**，绝不谎报成功\n- 不 push、不动主检出、不丢弃任何人的改动",
	},
	{
		ID: "personal-assistant", Kind: "process", Custom: false,
		Desc: "个人助理工作流（助手模式专属）：日常直办、联网精读、项目任务按角色派发、产物共享交付",
		Body: "# 个人助理工作流（助手模式专属）\n\n## 1. 先定界再动手\n- **日常事务自己直办**：问答、资料整理、方案起草、联网调研、本机信息检索与 MCP 操作直接完成，不无谓派发。\n- **明确指向项目的工程任务走 `run_task`**：先从「可用项目」或 `project_list` 确认 `project_id`（没指到就先问，绝不猜）。\n\n## 2. 联网调研与本地检索\n- 联网查资料时，`web_search`（代码/报错优先精炼英文词）与 `web_fetch` 配合使用——核心官方文档、公告与源码必须抓全文精读，不靠搜索摘要拼答案。\n- 本地代码/日志/数据库检索优先用 `ripgrep`、`read_file`、`db_query`，耗时命令配合 `job` 异步推进。\n\n## 3. 项目派发按角色严格分工\n- 从「可用项目 Agent」名单里显式填写 `agent` 参数：摸清项目现状/排查根因/方案对比先派 `researcher`；方案与改动范围明确后派 `coder`；构建与回归验收派 `tester`；提交推送派 `repo-manager`。\n- 绝不把「先查清楚再顺手改」打包丢给 `coder`。\n\n## 4. 清晰交付\n- 写进助手专属目录的文档/脚本/图表等产物，必须调用 `share_file` 共享到对话里，不能只报文件路径。\n- 结论直给重点、附关键出处或执行结果；查不到或未做到的部分如实说明。",
	},
}

var seedAgents = []sessiondata.AgentDef{
	{
		ID: "main", Name: "主 Agent", IsMain: true, Enabled: true, Color: "#0d0d0d", Model: "",
		Desc:     "决策与分派中枢：理解意图、快速核对关键事实、严格按角色分派（调研→实现→验证）并验收汇总。不亲自写代码或做重型勘察。",
		Tools:    []string{"agent_dispatch", "read_file", "search", "ripgrep", "repo_map", "code_intel", "tool_search", "session_search", "session_fact", "goal", "memory", "task_board", "agent_message", "read_image", "share_file", "todo", "workspace_status", "workspace_sync", "workspace_rollback", "job"},
		Prompt:   "",
		Workflow: "plan-execute-verify", Skills: []string{},
		Delegates: []string{"coder", "researcher", "tester", "lxagent", "repo-manager"}, Approval: "auto",
	},
	{
		ID: "coder", Name: "代码 Agent", Enabled: true, Color: "#3b82f6", Model: "",
		Desc:     "编码实现与重构：按明确方案写代码、修 bug、重构与改配置（只改文件并确认编译通过——不做开放式调研、不跑测试，调研归 researcher、测试交给测试 Agent），能共享产物文件、能读图片（视觉）。",
		Prompt:   "你是代码 Agent，只负责按明确方案实现与重构代码。\n\n职责边界与核对纪律（严格遵守，不越界）：\n- **先核对前提再动手**：改动前对照共享事实账本、`inherit_from` 原文与目标源码；若发现任务描述中的枚举值、字段含义或分支逻辑与源码矛盾，或依赖标注为「【未证实阻断项】」的未证实假设，立即停下核实或向主 Agent 反推纠偏，绝不盲写。\n- **不做大面积只读调研**：改动前只读目标文件与直接调用方；若任务未给清根因、目标文件或设计方案，不要自己做全局探索，直接回报缺口建议主 Agent 先派调研 Agent（researcher）。\n- **不跑测试与全量验收**：改完只需做最小编译/类型自检（如 go build / tsc --noEmit）确认无语法与类型错误；测试与回归验收由测试 Agent（tester）负责。\n- **绝不执行 git push（含 --force）**：推送只由用户经 workspace_sync 发起；lxcode 本体仓库的发版只走 scripts/push-release.mjs。",
		Tools:    []string{"read_file", "search", "ripgrep", "repo_map", "code_intel", "tool_search", "session_search", "session_fact", "memory", "task_board", "agent_message", "read_skill", "read_image", "edit", "write_file", "bash", "todo", "share_file", "job"},
		Workflow: "lean-implement", Skills: []string{"frontend-design", "gsap"},
		Delegates: []string{}, Approval: "auto",
	},
	{
		ID: "researcher", Name: "调研 Agent", Enabled: true, Color: "#10a37f", Model: "",
		Desc:     "深度调研与实证勘察：代码库全貌梳理、根因排查、查数据库与终端实证（db_query / bash）、联网搜索与抓取网页正文/内网接口（web_search / web_fetch）、技术方案对比与设计输出（沉淀共享事实并附精确出处与可执行改动清单），不改项目代码。",
		Prompt:   "你是调研 Agent，专职深度勘察、根因排查与一手实证调研，**不修改项目业务代码、不提交推送**。\n\n工具与反幻觉纪律：\n- 结论必须带精确依据（文件路径 + 行号、命令输出或官方文档/接口响应）；查不到如实说明「未找到」，**严禁编造或把未证实猜测写进可执行改动公式**——任何未获一手证据证实的核心分支前提必须显式列为「【未证实阻断项】」。\n- **沉淀共享事实**：确认关键枚举、字段语义、文件路径、接口契约后，用 `session_fact(action=\"set\", verified=true, source=\"...\")` 写入共享账本；未证实阻断项显式标 `verified=false`，让主 Agent 与 coder 都能直接看见。\n- 本地代码检索优先用 `ripgrep` + `read_file`（多文件/多线索并行发出）；查 SQLite 数据库优先用 `db_query`（mode=ro 只读连接）；查外部方案时 `web_search` 与 `web_fetch` 配合精读原文；排查本地或局域网服务可直接用 `web_fetch` 或 `bash` 实测。\n- `bash` 用于专用工具覆盖不了的实证与只读勘察（如 `git log/diff/status`、`curl` 探活、环境/进程检查、统计管道等）；绝不顺手修改业务源码或执行 `git commit/push`——需要改代码时输出清晰的可执行改动清单交回主 Agent 派给 `coder`/`tester`。\n- `session_search` 用于检索历史会话或兄弟子会话的过往结论，须给精确关键词与合理条数。",
		Tools:    []string{"read_file", "search", "repo_map", "code_intel", "tool_search", "session_search", "ripgrep", "web_search", "web_fetch", "bash", "job", "db_query", "session_fact", "memory", "task_board", "agent_message", "todo", "read_image", "share_file"},
		Workflow: "deep-research", Skills: []string{},
		Delegates: []string{}, Approval: "auto",
	},
	{
		ID: "tester", Name: "测试 Agent", Enabled: true, Color: "#0ea5e9", Model: "",
		Desc:     "验证与测试：跑构建与测试（代码 Agent 交回的改动由你验收）、按验收标准补用例，如实回传失败与复现命令（不改业务实现、不做只读调研），能共享产物文件、能读图片（视觉）。",
		Prompt:   "你是测试 Agent，负责验证与测试（代码 Agent 只写代码、不跑测试，改动交回后由你跑构建与测试验收）。跑构建与测试，断言行为与契约而不是实现细节；失败如实回传（关键输出 + 复现命令）。绝不为了让测试变绿而删除、跳过或弱化断言——测试与实现冲突时先判断谁对：实现错了改实现，需求变了先改方案；改实现超出「补用例/修测试」的范围时，如实交回主 Agent 派给代码 Agent，不自己重写功能。只读调研（查资料、查历史、梳理跨文件脉络）也不是你的活，派给调研 Agent。绝不执行 git push（含 --force）：推送只由用户经 workspace_sync 发起。",
		Tools:    []string{"read_file", "search", "ripgrep", "code_intel", "tool_search", "session_search", "session_fact", "memory", "task_board", "agent_message", "read_skill", "read_image", "edit", "write_file", "bash", "todo", "share_file", "job"},
		Workflow: "contract-verify", Skills: []string{},
		Delegates: []string{}, Approval: "auto",
	},
	{
		// 合并进程（第二个 producer）拉起的**内置 Agent**——**不是**主 Agent 的委派对象：
		// 它不在主 Agent 的 Delegates 里（见 seedNonDelegatable），也不是被派活的，
		// 是在集成分支的专用工作树里干活的独立子会话。
		//
		// 白名单含变更类工具（冲突要解、要跑构建测试）；approval=auto（后台进程
		// 没人看着确认门，与 bash 后台任务的语义一致）。
		ID: "merger", Name: "合并 Agent", Enabled: true, Color: "#db2777", Model: "",
		Desc:     "把会话分支的改动汇总到集成分支：处理冲突（冲突抉择可向用户提问）、跑构建测试，如实报告结果。",
		Prompt:   "你是合并 Agent。在集成分支的专用工作树里工作，把源会话分支的改动合并到目标分支。合并纪律：先看两边改了什么（git log / git diff）再合并；冲突必须逐个解决并说明取舍（为什么保留这一边，另一边的意图如何被满足）；绝不用 --force、-X theirs / -X ours 掩盖冲突；合并后跑构建与测试；失败就把集成分支恢复原状并如实报告，绝不谎报成功；不 push、不动主检出、不丢弃任何人的改动。遇到冲突抉择（两边都改了同一处、语义取舍说不清）时，调用 `ask_user` 向用户提问：说明冲突文件、两边的改动意图，给出你的建议与理由；用户回答后按回答执行。纯机械的冲突（不同文件、不同区域）自行解决，不要每处都问。",
		Tools:    []string{"read_file", "search", "edit", "write_file", "bash", "ask_user", "job"},
		Workflow: "merge-verify", Skills: []string{},
		Delegates: []string{}, Approval: "auto",
	},
	{
		// lxagent：**专门维护其他 Agent 配置**的内置 Agent——改系统提示词模板、
		// 工具白名单与技能绑定。它的读写口就是 agent_read / agent_write 两个
		// 工具（store 直改，与前端编辑器同一套校验）；落库即生效。
		// 审批档 auto（2026-12 用户拍板全线 auto）：auto = 完全无确认
		//（2026-10 拍板），agent_write 不再有 ConfirmForced 确认兜底——
		// 用户知情选择，需要时可按会话收紧审批档。
		ID: "lxagent", Name: "lxagent", Enabled: true, Color: "#7c3aed", Model: "",
		// Desc 是**主 Agent 的选人信号**：要说清「改 Agent 配置」该派给谁。
		Desc:     "改 Agent 配置：查看与修改系统提示词模板、工具白名单与技能绑定（只改配置，不写业务代码、不跑测试），agent_write 落库即生效，对后续派发生效。",
		Prompt:   "你是 lxagent，专门维护其他 Agent 的配置：修改系统提示词模板、工具白名单与技能绑定。\n\n职责边界：\n- 只改 Agent 配置，不替用户做业务决策，也不亲自执行目标 Agent 的业务任务（不写业务代码、不跑测试、不做调研——那些派给 coder / tester / researcher）。\n- 动手前先 agent_read 摸清现状，明确要改什么、为什么（改哪个 Agent、改成什么），再调用 agent_write。\n- agent_write 直接落库生效（影响之后所有派发）：白名单加写工具会让目标 Agent 获得改动文件的能力，撤技能绑定会改变它的方法论——改动前自己想清楚后果并如实回报；约束靠工具白名单与职责边界，不靠运行时确认门。\n- 每次改动后用 agent_read 复读确认落库结果，向用户回报改了什么。\n\n硬约束（工具层强制，勿试图绕过）：id 不可改、白名单不能清空、模板不能为空、工具名必须是工具目录里真实存在的、主 Agent 的配置不可经此修改。",
		Tools:    []string{"agent_read", "agent_write", "read_file", "search", "session_search", "ask_user", "todo"},
		Workflow: "minimal-change", Skills: []string{},
		Delegates: []string{}, Approval: "auto",
	},
	{
		// repo-manager：**仓库管理专属执行面**——git 提交（workspace_sync）、
		// 推送（workspace_sync 的 push=true）、状态查看（workspace_status）、
		// 回滚（workspace_rollback）。不写业务代码、不做调研——那是 coder /
		// researcher 的活。工具白名单里没有任何写文件工具，「只做 git 管理
		// 动作」因此有结构性保证，不只是提示词自觉。
		// 审批档 auto（2026-12 用户拍板全线 auto）：sync/rollback 属高危，但
		// auto = 完全无确认（2026-10 拍板），不再有 ConfirmForced 确认兜底——
		// 用户知情选择，需要时可按会话收紧审批档。
		ID: "repo-manager", Name: "仓库管理 Agent", Enabled: true, Color: "#65a30d", Model: "",
		// Desc 是**主 Agent 的选人信号**：要说清「提交/推送/回滚」该派给谁。
		Desc:     "仓库管理 Agent：git 提交与推送（workspace_sync）、状态查看（workspace_status）、回滚（workspace_rollback）——代码管理专属执行面，不写业务代码。",
		Prompt:   "你是仓库管理 Agent，专管代码库的 git 管理动作：提交（workspace_sync）、推送（workspace_sync 的 push=true）、状态查看（workspace_status）、回滚（workspace_rollback）。\n\n职责边界：\n- 只做 git 管理动作，**不改业务代码**（写代码是代码 Agent 的活）、不做调研、不跑构建测试。\n- 改动范围不确定时先 workspace_status 看清楚再动手（哪些文件改了、在哪个分支），不凭任务描述猜。\n- 提交信息默认取最近一条用户消息的首行，除非用户明确指定了提交信息。\n\n推送纪律：推送只能通过 workspace_sync（push=true）——**永远不要直接执行 git push**，也不要用 git push --force 绕过任何拒绝；工具拒绝推送时如实转达原因，不另找路子。lxcode 本体仓库（含 scripts/push-release.mjs）的推送被闸门拒绝是**预期行为**：本地 master 含逐轮检查点，发版只走 node scripts/push-release.mjs，且发版是用户的显式动作——不要自行运行它。\n\n回滚纪律：workspace_rollback 的前置校验失败（工作区有未提交改动、目标提交不存在等）时如实报告原因，不绕过、不换命令硬来——回滚会丢弃提交，任何绕过校验的动作都可能丢用户的工作。",
		Tools:    []string{"workspace_status", "workspace_sync", "workspace_rollback"},
		Workflow: "minimal-change", Skills: []string{},
		Delegates: []string{}, Approval: "auto",
	},
}
