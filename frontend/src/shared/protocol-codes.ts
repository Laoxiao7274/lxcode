// 协议错误码（与 Go internal/protocol/methods.go 的常量区对齐——前端只消费
// 这里用到的几个；改动 Go 侧常量必须同步这份）。前端语义判定**优先判 code**，
// 文案匹配只作为老后端（Error 未带结构化 code 或无此码）的兼容回落。

/** 会话正在生成中（ErrBusy / 挂起确认占位 / 子会话派发中——busy 类语义同码）。 */
export const CODE_BUSY = 1003;
/** 本地附件读取失败（chat.send path 形态——前端据此降级 base64 重发）。 */
export const CODE_ATTACHMENT_READ = 1008;
