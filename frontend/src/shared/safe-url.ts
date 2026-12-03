// 外部内容的 URL 安全放行：外部数据（搜索渠道返回的 url 等）进 href 前校验 scheme。
// javascript:/data: 等可执行 scheme 不能作为链接放出去——用 URL 解析判定 protocol
// （不是字符串 includes，"https://x/?u=javascript:" 之类不误伤）。
export function isHttpUrl(url: string): boolean {
  if (!url) return false;
  try {
    const p = new URL(url).protocol;
    return p === "http:" || p === "https:";
  } catch {
    return false;
  }
}
