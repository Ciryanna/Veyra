// 管理端 API 封装。令牌存 localStorage（做好读取兜底；
// 令牌本身只经 Header 传输，绝不进 URL）。
const TOKEN_KEY = 'veyra_admin_token'

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

export function getToken(): string {
  try {
    return localStorage.getItem(TOKEN_KEY) ?? ''
  } catch {
    return ''
  }
}

export function setToken(t: string) {
  try {
    localStorage.setItem(TOKEN_KEY, t)
  } catch {
    /* 隐私模式或存储受限时忽略 */
  }
}

export function clearToken() {
  try {
    localStorage.removeItem(TOKEN_KEY)
  } catch {
    /* 忽略 */
  }
}

function parseErrorMessage(text: string, fallback: string): string {
  try {
    const parsed = JSON.parse(text)
    if (typeof parsed.error === 'string') return parsed.error
    if (parsed.error && typeof parsed.error.message === 'string') return parsed.error.message
  } catch {
    /* 非 JSON 响应 */
  }
  return fallback
}

export async function api<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: {
      Authorization: `Bearer ${getToken()}`,
      ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}),
    },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  const text = await res.text()
  if (!res.ok) {
    throw new ApiError(res.status, parseErrorMessage(text, `HTTP ${res.status}`))
  }
  return JSON.parse(text) as T
}

// 导出 CSV：经 Authorization Header 拉取并触发本地下载，令牌绝不暴露在 URL。
export async function downloadUsageCSV(
  since: string,
  team?: string,
  dim?: { key: string; value: string } | null,
): Promise<void> {
  const qs = new URLSearchParams({ format: 'csv' })
  if (since) qs.set('since', since)
  if (team) qs.set('team', team)
  if (dim && dim.key && dim.value) {
    qs.set('dim_key', dim.key)
    qs.set('dim_value', dim.value)
  }
  const res = await fetch(`/admin/api/usage/export?${qs.toString()}`, {
    headers: { Authorization: `Bearer ${getToken()}` },
  })
  if (!res.ok) {
    const text = await res.text()
    throw new ApiError(res.status, parseErrorMessage(text, `导出失败（HTTP ${res.status}）`))
  }
  const blob = await res.blob()
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  const teamPart = team ? `-${team}` : ''
  const dimPart = dim && dim.key && dim.value ? `-${dim.key}` : ''
  a.download = `veyra-usage${teamPart}${dimPart}${since ? `-${since}` : ''}.csv`
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
}

// ---- 类型（与 internal/httpapi/admin.go 一一对应）----

export interface ProviderRow {
  name: string
  kind: string
  base_url: string
  api_key_masked: string
  region: string
  node_id?: string
  node_name?: string
  enabled: boolean
  created_at: number
  updated_at: number
}

export interface ProviderInput {
  name: string
  kind: string
  base_url: string
  api_key?: string
  region: string
  node_id?: string
}

export interface NodeRow {
  id: string
  name: string
  description: string
  is_hub: boolean
  internal_url: string
  public_url: string
  ingress_enabled: boolean
  enabled: boolean
  status: 'hub' | 'online' | 'offline' | string
  last_rtt_ms: number
  last_seen_at: number
  version: string
  provider_count: number
  circuit_state: 'closed' | 'open' | 'half-open' | string
  created_at: number
  updated_at: number
}

export interface CreateNodeInput {
  id: string
  name: string
  description?: string
  internal_url?: string
  public_url?: string
  ingress_enabled: boolean
}

export interface CreateNodeResult {
  token: string
  node: NodeRow
}

export interface UpdateNodeInput {
  id: string
  name?: string
  description?: string
  internal_url?: string
  public_url?: string
  ingress_enabled?: boolean
  enabled?: boolean
}

export const listNodes = () => api<NodeRow[]>('GET', '/admin/api/nodes')
export const createNode = (body: CreateNodeInput) =>
  api<CreateNodeResult>('POST', '/admin/api/nodes', body)
export const updateNode = (body: UpdateNodeInput) =>
  api<NodeRow>('PUT', '/admin/api/nodes', body)
export const rotateNodeToken = (id: string) =>
  api<CreateNodeResult>('POST', '/admin/api/nodes/rotate-token', { id })
export const probeNodes = (id?: string) =>
  api<{ nodes: NodeRow[] }>('POST', '/admin/api/nodes/probe', id ? { id } : {})
export const deleteNode = (id: string) =>
  api<{ deleted: string }>('DELETE', `/admin/api/nodes?id=${encodeURIComponent(id)}`)

export interface ModelRow {
  provider: string
  name: string
  upstream_model: string
  enabled: boolean
  price_in_per_mtok: number // USD/Mtok；0 = 未定价
  price_out_per_mtok: number
}

export interface ModelInput {
  provider: string
  name: string
  upstream_model?: string
  price_in_per_mtok?: number
  price_out_per_mtok?: number
}

export type CatalogStatus = 'ok' | 'disabled' | 'missing'

export interface CatalogTarget {
  provider: string
  model: string
  priority: number
  weight: number
  enabled: boolean
  available: boolean
}

export interface CatalogEntry {
  kind: 'route' | 'direct'
  id: string
  protocol?: string
  strategy?: RouteStrategy
  description?: string
  provider?: string
  model?: string
  price_in_usd_per_mtok?: number
  price_out_usd_per_mtok?: number
  enabled: boolean
  status: CatalogStatus
  upstream_model?: string
  node_id?: string
  node_name?: string
  targets?: CatalogTarget[]
}

export interface CatalogModel {
  id: number
  slug: string
  name: string
  vendor: string
  description: string
  enabled: boolean
  sort_order: number
  price_in_usd_per_mtok: number
  price_out_usd_per_mtok: number
  entries: CatalogEntry[]
}

export interface CatalogResp {
  restricted: boolean
  models: CatalogModel[]
  unassigned: CatalogEntry[]
}

export interface CatalogModelInput {
  slug: string
  name: string
  vendor?: string
  description?: string
  enabled?: boolean
  sort_order?: number
  price_in_per_mtok?: number
  price_out_per_mtok?: number
  entries: Array<{ kind: 'route' | 'direct'; ref: string }>
}

export const listCatalog = () => api<CatalogResp>('GET', '/admin/api/catalog')
export const putCatalogModel = (body: CatalogModelInput) =>
  api<{ ok: boolean; slug: string; entries: number }>('PUT', '/admin/api/catalog', body)
export const deleteCatalogModel = (slug: string) =>
  api<{ ok: boolean }>('DELETE', `/admin/api/catalog?slug=${encodeURIComponent(slug)}`)

export type BudgetPeriod = 'daily' | 'weekly' | 'monthly' | 'total'

export type RouteStrategy = 'priority' | 'weighted'

export interface RouteTargetRow {
  provider: string
  model_name: string
  priority: number
  weight: number
  enabled: boolean
}

export interface RouteRow {
  id: number
  name: string
  kind: string
  strategy: RouteStrategy
  description: string
  enabled: boolean
  targets: RouteTargetRow[]
  created_at: number
  updated_at: number
}

export interface RouteInput {
  name: string
  kind: string
  strategy: RouteStrategy
  description: string
  targets: RouteTargetRow[]
}

export interface TeamPortalStatus {
  configured: boolean
  enabled: boolean
  totp_enabled: boolean
  active_sessions: number
  last_login_at: number | null
}

export interface TeamRow {
  id: number
  name: string
  description: string
  budget_daily_usd: number
  budget_weekly_usd: number
  budget_monthly_usd: number
  budget_total_usd: number
  spent_daily_usd: number
  spent_weekly_usd: number
  spent_monthly_usd: number
  spent_total_usd: number
  allowed_models: string[]
  key_count: number
  active_key_count: number
  portal?: TeamPortalStatus
  created_at: number
  updated_at: number
}

export interface TeamInput {
  name: string
  new_name?: string
  description: string
  budget_daily_usd: number
  budget_weekly_usd: number
  budget_monthly_usd: number
  budget_total_usd: number
  allowed_models: string[]
}

export interface VKeyRow {
  app_name: string
  team_name: string
  label: string
  purpose: string
  key_prefix: string
  budget_daily_usd: number
  budget_weekly_usd: number
  budget_monthly_usd: number
  budget_total_usd: number
  created_at: number
  last_used_at: number
}

export interface VKeyCreateInput {
  team_name: string
  label: string
  purpose?: string
  budget_daily_usd?: number
  budget_weekly_usd?: number
  budget_monthly_usd?: number
  budget_total_usd?: number
}

export interface VKeyBudgetsInput {
  app_name: string
  budget_daily_usd: number
  budget_weekly_usd: number
  budget_monthly_usd: number
  budget_total_usd: number
}

export interface VKeyMetaInput {
  app_name: string
  team_name: string
  label: string
  purpose: string
}

export interface VKeyCreated {
  app_name: string
  team_name: string
  label: string
  purpose: string
  key: string
  key_prefix: string
  budget_daily_usd: number
  budget_weekly_usd: number
  budget_monthly_usd: number
  budget_total_usd: number
}

export interface Stats {
  requests: number
  input_tokens: number
  output_tokens: number
  errors: number
  active_apps: number
  cost_usd: number
}

export interface UsageRow {
  label: string
  requests: number
  input_tokens: number
  output_tokens: number
  total_tokens: number
  errors: number
  avg_duration_ms: number
  cost_usd: number
}

export interface DimensionRow {
  id: number
  key: string
  label: string
  description: string
  header_name: string
  enabled: boolean
  created_at: number
  updated_at: number
}

// ---- 监听面探测与公网团队门户 API（Cookie 会话 + X-Veyra-Portal CSRF 防护）----

export interface SurfaceInfo {
  mode: 'combined' | 'portal' | 'admin'
  admin_enabled: boolean
}

export async function fetchSurface(): Promise<SurfaceInfo> {
  try {
    const res = await fetch('/api/surface', { credentials: 'same-origin' })
    if (!res.ok) return { mode: 'combined', admin_enabled: true }
    return (await res.json()) as SurfaceInfo
  } catch {
    return { mode: 'combined', admin_enabled: true }
  }
}

export async function portalApi<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {}
  if (method !== 'GET' && method !== 'HEAD') {
    headers['X-Veyra-Portal'] = '1'
  }
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
  }
  const res = await fetch(path, {
    method,
    credentials: 'same-origin',
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  const text = await res.text()
  if (!res.ok) {
    throw new ApiError(res.status, parseErrorMessage(text, `HTTP ${res.status}`))
  }
  return JSON.parse(text) as T
}

export async function downloadPortalUsageCSV(
  since: string,
  dim?: { key: string; value: string } | null,
): Promise<void> {
  const qs = new URLSearchParams()
  if (since) qs.set('since', since)
  if (dim && dim.key && dim.value) {
    qs.set('dim_key', dim.key)
    qs.set('dim_value', dim.value)
  }
  const res = await fetch(`/portal/api/usage/export?${qs.toString()}`, {
    credentials: 'same-origin',
  })
  if (!res.ok) {
    const text = await res.text()
    throw new ApiError(res.status, parseErrorMessage(text, `导出失败（HTTP ${res.status}）`))
  }
  const blob = await res.blob()
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  const dimPart = dim && dim.key && dim.value ? `-${dim.key}` : ''
  a.download = `veyra-team-usage${dimPart}${since ? `-${since}` : ''}.csv`
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
}

export interface PortalTeam {
  name: string
  description: string
  budget_daily_usd: number
  budget_weekly_usd: number
  budget_monthly_usd: number
  budget_total_usd: number
  spent_daily_usd: number
  spent_weekly_usd: number
  spent_monthly_usd: number
  spent_total_usd: number
  allowed_models: string[]
  key_count: number
}

export interface PortalLoginResp {
  status: 'ok'
  team: PortalTeam
}

export interface PortalMeResp {
  team: PortalTeam
  totp_enabled: boolean
}

export interface PortalAllowedRoute {
  name: string
  kind: string
  strategy: RouteStrategy
  description: string
}

export interface PortalAllowedModel {
  id: string
  provider: string
  name: string
  kind: string
  price_in_usd_per_mtok: number
  price_out_usd_per_mtok: number
}

export interface PortalAllowedModelsResp {
  restricted: boolean
  routes: PortalAllowedRoute[]
  models: PortalAllowedModel[]
}

export interface PortalDimensionRow {
  key: string
  label: string
  header_name: string
  description: string
  enabled: boolean
}

export interface AdminTeamPortalActionResp {
  team_name?: string
  password?: string
  totp_secret?: string
  otpauth_uri?: string
  revoked?: number
  portal: TeamPortalStatus
}
