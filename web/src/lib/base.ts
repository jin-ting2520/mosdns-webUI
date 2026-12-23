// 应用基础路径。controller 在非根路径部署时会在 index.html 中注入
// <base href="/mosdns/">，这里统一从 <base> 推导路由与 API 前缀。
function resolveBase(): string {
  if (typeof document === 'undefined') return '/'
  const element = document.querySelector<HTMLBaseElement>('base')
  let raw = element?.getAttribute('href') || '/'
  if (!raw.startsWith('/')) {
    try { raw = new URL(raw, window.location.origin).pathname } catch { raw = '/' }
  }
  if (!raw.startsWith('/')) raw = `/${raw}`
  if (!raw.endsWith('/')) raw += '/'
  return raw.replace(/\/{2,}/g, '/')
}

export const appBase = resolveBase()

const resolvedBase = typeof window === 'undefined' ? null : new URL(appBase, window.location.origin)

// 将相对路径解析到应用前缀下，例如 appUrl('api/v1/rules')：
// 根路径部署 -> https://host/api/v1/rules；/mosdns/ 部署 -> https://host/mosdns/api/v1/rules。
export function appUrl(relative: string): string {
  if (!resolvedBase) return relative
  return new URL(relative.replace(/^\/+/, ''), resolvedBase).toString()
}
