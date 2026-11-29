import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  api,
  downloadUsageCSV,
  type DimensionRow,
  type Stats,
  type TeamRow,
  type UsageRow,
} from '../api'
import {
  IconCopy,
  IconDownload,
  IconPlus,
  IconRefresh,
  IconTag,
  IconX,
} from '../components/icons'
import {
  Alert,
  Badge,
  Button,
  Card,
  CardContent,
  CardDesc,
  CardHeader,
  CardTitle,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Input,
  Segmented,
  Select,
} from '../components/ui'
import { cn, fmtMs, fmtNum, fmtTokens, fmtUSD } from '../lib/utils'

const WINDOWS: Array<{ value: string; label: string }> = [
  { value: '1h', label: '1 小时' },
  { value: '24h', label: '24 小时' },
  { value: '7d', label: '7 天' },
  { value: '30d', label: '30 天' },
  { value: '', label: '全部' },
]

// 遵循 elwina-design 第 6 节：屏幕图表严格按明快八色顺序取用，超过八类合并为“其他”。
const CHART_COLORS = [
  'var(--e-chart-1)',
  'var(--e-chart-2)',
  'var(--e-chart-3)',
  'var(--e-chart-4)',
  'var(--e-chart-5)',
  'var(--e-chart-6)',
  'var(--e-chart-7)',
  'var(--e-chart-8)',
]

type Metric = 'requests' | 'cost_usd' | 'total_tokens'

function previewHeaderName(raw: string): string {
  const cleaned = raw.trim().toLowerCase().replace(/^x-veyra-/, '')
  if (!cleaned) return 'X-Veyra-<key>'
  const parts = cleaned
    .split('-')
    .filter(Boolean)
    .map((p) => p[0].toUpperCase() + p.slice(1))
  return `X-Veyra-${parts.join('-')}`
}

export default function Dashboard({
  teamFilter,
  onTeamFilterChange,
  onError,
  onNotify,
}: {
  teamFilter: string
  onTeamFilterChange: (team: string) => void
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [win, setWin] = useState('24h')
  const [by, setBy] = useState<string>(() => (teamFilter ? 'vkey' : 'team'))
  const [dimFilter, setDimFilter] = useState<{ key: string; value: string } | null>(null)
  const [metric, setMetric] = useState<Metric>('requests')
  const [teams, setTeams] = useState<TeamRow[]>([])
  const [dims, setDims] = useState<DimensionRow[]>([])
  const [stats, setStats] = useState<Stats | null>(null)
  const [rows, setRows] = useState<UsageRow[]>([])
  const [loading, setLoading] = useState(false)
  const [exporting, setExporting] = useState(false)
  const [updatedAt, setUpdatedAt] = useState<Date | null>(null)

  // 右侧抽屉：登记统计维度管理
  const [dimDrawerOpen, setDimDrawerOpen] = useState(false)
  const [dEditing, setDEditing] = useState(false)
  const [dKey, setDKey] = useState('')
  const [dLabel, setDLabel] = useState('')
  const [dDesc, setDDesc] = useState('')
  const [dErr, setDErr] = useState('')
  const [dBusy, setDBusy] = useState(false)
  const [confirmDelDim, setConfirmDelDim] = useState<DimensionRow | null>(null)

  // 切换到单团队视角时默认下钻到「按应用 Key」
  useEffect(() => {
    if (teamFilter && by === 'team') {
      setBy('vkey')
    }
  }, [teamFilter, by])

  const load = useCallback(async () => {
    setLoading(true)
    const statsQs = new URLSearchParams()
    if (win) statsQs.set('since', win)
    if (teamFilter) statsQs.set('team', teamFilter)
    if (dimFilter) {
      statsQs.set('dim_key', dimFilter.key)
      statsQs.set('dim_value', dimFilter.value)
    }

    const usageQs = new URLSearchParams({ by })
    if (win) usageQs.set('since', win)
    if (teamFilter) usageQs.set('team', teamFilter)
    if (dimFilter) {
      usageQs.set('dim_key', dimFilter.key)
      usageQs.set('dim_value', dimFilter.value)
    }

    try {
      const [s, u, ts, ds] = await Promise.all([
        api<Stats>('GET', `/admin/api/stats${statsQs.toString() ? `?${statsQs}` : ''}`),
        api<UsageRow[]>('GET', `/admin/api/usage?${usageQs}`),
        api<TeamRow[]>('GET', '/admin/api/teams'),
        api<DimensionRow[]>('GET', '/admin/api/dimensions'),
      ])
      setStats(s)
      setRows(u)
      setTeams(ts)
      setDims(ds)
      setUpdatedAt(new Date())
    } catch (e) {
      onError(e)
    } finally {
      setLoading(false)
    }
  }, [win, by, teamFilter, dimFilter, onError])

  useEffect(() => {
    load()
    const t = setInterval(load, 15_000)
    return () => clearInterval(t)
  }, [load])

  const dimByKey = useMemo(() => {
    const m = new Map<string, DimensionRow>()
    for (const d of dims) m.set(d.key, d)
    return m
  }, [dims])

  async function handleExport() {
    setExporting(true)
    try {
      await downloadUsageCSV(win, teamFilter || undefined, dimFilter)
      onNotify('用量审计明细 CSV 已开始下载')
    } catch (e) {
      onError(e)
    } finally {
      setExporting(false)
    }
  }

  function handleSelectTeam(next: string) {
    onTeamFilterChange(next)
    if (next && by === 'team') setBy('vkey')
    if (!next && by === 'vkey' && !dimFilter) setBy('team')
  }

  function handleRowDrilldown(label: string) {
    if (by === 'team') {
      handleSelectTeam(label)
      return
    }
    if (by.startsWith('dim:')) {
      const key = by.slice(4)
      setDimFilter({ key, value: label })
      const otherDim = dims.find((d) => d.key !== key && d.enabled)
      setBy(otherDim ? `dim:${otherDim.key}` : 'provider')
    }
  }

  // ---- 统计维度抽屉操作 ----

  function resetDimForm() {
    setDEditing(false)
    setDKey('')
    setDLabel('')
    setDDesc('')
    setDErr('')
  }

  function startEditDim(d: DimensionRow) {
    setDEditing(true)
    setDKey(d.key)
    setDLabel(d.label)
    setDDesc(d.description)
    setDErr('')
  }

  async function saveDimension() {
    setDErr('')
    const trimmedKey = dKey.trim()
    if (!trimmedKey) {
      setDErr('字段标识（key）必填，如 user、feature、course')
      return
    }
    setDBusy(true)
    try {
      const res = await api<{ key: string; header_name: string }>('PUT', '/admin/api/dimensions', {
        key: trimmedKey,
        label: dLabel.trim(),
        description: dDesc.trim(),
      })
      onNotify(
        dEditing
          ? `已更新维度 ${res.key}`
          : `已登记维度 ${res.key}（请求头：${res.header_name}）`,
      )
      resetDimForm()
      await load()
    } catch (e) {
      setDErr(e instanceof Error ? e.message : String(e))
    } finally {
      setDBusy(false)
    }
  }

  async function toggleDimension(d: DimensionRow) {
    try {
      await api('PATCH', '/admin/api/dimensions/enabled', { key: d.key, enabled: !d.enabled })
      onNotify(`维度 ${d.label} 已${d.enabled ? '暂停采集' : '恢复采集'}`)
      await load()
    } catch (e) {
      onError(e)
    }
  }

  async function confirmRemoveDim() {
    if (!confirmDelDim) return
    const target = confirmDelDim
    setConfirmDelDim(null)
    try {
      await api('DELETE', `/admin/api/dimensions?key=${encodeURIComponent(target.key)}`)
      if (by === `dim:${target.key}`) setBy('team')
      if (dimFilter?.key === target.key) setDimFilter(null)
      if (dEditing && dKey === target.key) resetDimForm()
      onNotify(`已移除维度定义 ${target.key}`)
      await load()
    } catch (e) {
      onError(e)
    }
  }

  async function copyHeader(headerName: string) {
    try {
      await navigator.clipboard.writeText(headerName)
      onNotify(`已复制请求头 ${headerName}`)
    } catch {
      onError(new Error('剪贴板写入失败，请手动复制'))
    }
  }

  const errorRate =
    stats && stats.requests > 0 ? ((stats.errors / stats.requests) * 100).toFixed(1) + '%' : '—'

  const activeScopeParts: string[] = []
  if (teamFilter) activeScopeParts.push(`团队：${teamFilter}`)
  if (dimFilter) {
    const dl = dimByKey.get(dimFilter.key)?.label ?? dimFilter.key
    activeScopeParts.push(`${dl}：${dimFilter.value}`)
  }
  const activeScopeLabel = activeScopeParts.length > 0 ? activeScopeParts.join(' · ') : '全部团队'

  const distribution = useMemo(() => {
    const sorted = [...rows]
      .map((r) => ({ label: r.label, val: r[metric] }))
      .filter((x) => x.val > 0)
      .sort((a, b) => b.val - a.val)

    const total = sorted.reduce((acc, x) => acc + x.val, 0)
    if (total <= 0) {
      return {
        total: 0,
        items: [] as Array<{ label: string; val: number; pct: number; color: string }>,
      }
    }

    const capped =
      sorted.length > 8
        ? [
            ...sorted.slice(0, 7),
            {
              label: '其他',
              val: sorted.slice(7).reduce((acc, x) => acc + x.val, 0),
            },
          ]
        : sorted

    return {
      total,
      items: capped.map((x, idx) => ({
        label: x.label,
        val: x.val,
        pct: (x.val / total) * 100,
        color: CHART_COLORS[idx % CHART_COLORS.length],
      })),
    }
  }, [rows, metric])

  function fmtMetric(v: number): string {
    if (metric === 'cost_usd') return fmtUSD(v)
    if (metric === 'total_tokens') return fmtTokens(v)
    return fmtNum(v)
  }

  const activeCustomDim = by.startsWith('dim:') ? dimByKey.get(by.slice(4)) : undefined
  const dimTitle =
    by === 'team'
      ? '团队'
      : by === 'vkey'
        ? '应用 Key'
        : by === 'provider'
          ? '上游'
          : activeCustomDim?.label || by.slice(4)

  const byOptions: Array<{ value: string; label: string }> = [
    { value: 'team', label: '按团队' },
    { value: 'vkey', label: '按应用 Key' },
    { value: 'provider', label: '按上游' },
    ...dims.map((d) => ({ value: `dim:${d.key}`, label: `按${d.label}` })),
  ]

  const isDrillable = by === 'team' || by.startsWith('dim:')

  return (
    <div className="flex flex-col gap-6">
      {/* 页头：每区仅一个实心紫按钮（导出 CSV） */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-[22px] font-semibold leading-tight text-[var(--e-text)]">
              用量总览
            </h1>
            {teamFilter && (
              <span className="inline-flex h-[24px] items-center gap-1 rounded-full bg-[var(--e-accent-soft)] pl-2.5 pr-1.5 text-[12px] font-semibold text-[var(--e-cyan-text)]">
                <span>团队：{teamFilter}</span>
                <button
                  type="button"
                  aria-label="清除团队筛选"
                  onClick={() => handleSelectTeam('')}
                  className="rounded-full p-0.5 hover:bg-black/10"
                >
                  <IconX size={12} />
                </button>
              </span>
            )}
            {dimFilter && (
              <span className="inline-flex h-[24px] items-center gap-1 rounded-full bg-[var(--e-primary-soft)] pl-2.5 pr-1.5 text-[12px] font-semibold text-[var(--e-primary)]">
                <span>
                  {dimByKey.get(dimFilter.key)?.label ?? dimFilter.key}：{dimFilter.value}
                </span>
                <button
                  type="button"
                  aria-label="清除维度筛选"
                  onClick={() => setDimFilter(null)}
                  className="rounded-full p-0.5 hover:bg-black/10"
                >
                  <IconX size={12} />
                </button>
              </span>
            )}
          </div>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            成本在记账时按当期单价锁定，每 15 秒自动刷新
            {updatedAt
              ? ` · 上次刷新 ${updatedAt.toLocaleTimeString('zh-CN', { hour12: false })}`
              : ''}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="w-36 shrink-0">
            <Select
              aria-label="按团队筛选"
              value={teamFilter}
              onChange={(e) => handleSelectTeam(e.target.value)}
            >
              <option value="">全部团队</option>
              {teams.map((t) => (
                <option key={t.name} value={t.name}>
                  团队：{t.name}
                </option>
              ))}
            </Select>
          </div>
          <Segmented value={win} options={WINDOWS} onChange={setWin} />
          <Button variant="outline" size="sm" onClick={() => setDimDrawerOpen(true)}>
            <IconTag size={14} />
            <span>登记维度</span>
            {dims.length > 0 && (
              <span className="rounded-full bg-[var(--e-primary-soft)] px-1.5 font-mono text-[11px] font-semibold text-[var(--e-primary)]">
                {dims.length}
              </span>
            )}
          </Button>
          <Button variant="outline" size="sm" onClick={load} disabled={loading}>
            <IconRefresh size={14} />
            <span>刷新</span>
          </Button>
          <Button size="sm" onClick={handleExport} disabled={exporting}>
            <IconDownload size={14} />
            <span>{exporting ? '导出中…' : '导出 CSV'}</span>
          </Button>
        </div>
      </div>

      {/* 核心指标卡片 */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
        <StatCard title="请求数" value={stats ? fmtNum(stats.requests) : '—'} />
        <StatCard
          title="估算成本"
          value={stats ? fmtUSD(stats.cost_usd) : '—'}
          hint="已锁定单价"
          tone="primary"
        />
        <StatCard title="输入 tokens" value={stats ? fmtTokens(stats.input_tokens) : '—'} />
        <StatCard title="输出 tokens" value={stats ? fmtTokens(stats.output_tokens) : '—'} />
        <StatCard
          title="活跃 Key"
          value={stats ? fmtNum(stats.active_apps) : '—'}
          hint="窗口内有调用"
        />
        <StatCard
          title="错误率"
          value={errorRate}
          hint={stats ? `${fmtNum(stats.errors)} 次失败` : undefined}
          tone={stats && stats.errors > 0 ? 'warning' : 'default'}
        />
      </div>

      {/* 占比分布条：零基条形 + 明快八色顺序 */}
      {distribution.items.length > 0 && (
        <Card>
          <CardHeader className="flex-row flex-wrap items-center justify-between gap-3">
            <div>
              <CardTitle>{dimTitle}占比分布</CardTitle>
              <CardDesc>
                {activeScopeLabel} · 合计 {fmtMetric(distribution.total)}
              </CardDesc>
            </div>
            <Segmented<Metric>
              value={metric}
              onChange={setMetric}
              options={[
                { value: 'requests', label: '按请求' },
                { value: 'cost_usd', label: '按成本' },
                { value: 'total_tokens', label: '按 Token' },
              ]}
            />
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            <div className="flex h-3 w-full overflow-hidden rounded-full bg-[var(--e-subtle)]">
              {distribution.items.map((item) => (
                <div
                  key={item.label}
                  style={{ width: `${Math.max(item.pct, 1)}%`, backgroundColor: item.color }}
                  title={`${item.label}: ${fmtMetric(item.val)} (${item.pct.toFixed(1)}%)`}
                  className="h-full border-r border-[var(--e-surface)] last:border-r-0"
                />
              ))}
            </div>
            <div className="flex flex-wrap items-center gap-x-5 gap-y-1.5 text-[13px]">
              {distribution.items.map((item) => (
                <div key={item.label} className="inline-flex items-center gap-1.5">
                  <span
                    className="h-2.5 w-2.5 rounded-full"
                    style={{ backgroundColor: item.color }}
                  />
                  <span className="font-medium text-[var(--e-text)]">{item.label}</span>
                  <span className="font-mono text-[12px] text-[var(--e-muted)]">
                    {fmtMetric(item.val)} ({item.pct.toFixed(1)}%)
                  </span>
                </div>
              ))}
            </div>
          </CardContent>
        </Card>
      )}

      {/* 汇总明细表 */}
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="text-[18px] font-semibold text-[var(--e-text)]">用量汇总</h2>
            {isDrillable && rows.length > 0 && (
              <span className="text-[12px] text-[var(--e-muted)]">
                {by === 'team'
                  ? '点击团队名称可下钻查看旗下 Key 明细'
                  : `点击任意${dimTitle}可下钻查看其细分消耗`}
              </span>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-1 rounded-md bg-[var(--e-subtle)] p-[3px]">
            {byOptions.map((opt) => {
              const active = by === opt.value
              return (
                <button
                  key={opt.value}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setBy(opt.value)}
                  className={cn(
                    'h-7 rounded-[4px] px-3 text-[13px] font-medium transition-colors duration-150',
                    active
                      ? 'bg-[var(--e-surface)] text-[var(--e-primary)] shadow-[var(--e-shadow-sm)]'
                      : 'text-[var(--e-muted)] hover:text-[var(--e-text)]',
                  )}
                >
                  {opt.label}
                </button>
              )
            })}
          </div>
        </div>

        {rows.length === 0 ? (
          <EmptyState
            title="当前筛选范围内暂无调用记录"
            description="切换更长的时间范围或清除筛选条件；客户端通过虚拟 Key 发起请求（可附带 X-Veyra-<维度> 请求头）后即可在此查看汇总。"
            action={
              teamFilter || dimFilter ? (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    handleSelectTeam('')
                    setDimFilter(null)
                  }}
                >
                  清除筛选条件
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className="e-table-wrap">
            <table className="e-table">
              <thead>
                <tr>
                  <th>{dimTitle}</th>
                  <th className="num">请求数</th>
                  <th className="num">输入 tok</th>
                  <th className="num">输出 tok</th>
                  <th className="num">错误</th>
                  <th className="num">成本</th>
                  <th className="num">平均耗时</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => (
                  <tr key={r.label}>
                    <td className="font-medium text-[var(--e-text)]">
                      {isDrillable ? (
                        <button
                          type="button"
                          onClick={() => handleRowDrilldown(r.label)}
                          className="font-semibold text-[var(--e-primary)] hover:underline"
                        >
                          {r.label}
                        </button>
                      ) : (
                        r.label
                      )}
                    </td>
                    <td className="num font-mono text-[13px]">{fmtNum(r.requests)}</td>
                    <td className="num font-mono text-[13px] text-[var(--e-muted)]">
                      {fmtTokens(r.input_tokens)}
                    </td>
                    <td className="num font-mono text-[13px] text-[var(--e-muted)]">
                      {fmtTokens(r.output_tokens)}
                    </td>
                    <td className="num">
                      {r.errors > 0 ? (
                        <Badge tone="destructive">{fmtNum(r.errors)}</Badge>
                      ) : (
                        <span className="font-mono text-[13px] text-[var(--e-muted)]">0</span>
                      )}
                    </td>
                    <td className="num font-mono text-[13px] font-medium text-[var(--e-text)]">
                      {fmtUSD(r.cost_usd)}
                    </td>
                    <td className="num font-mono text-[13px] text-[var(--e-muted)]">
                      {fmtMs(r.avg_duration_ms)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {/* 右侧抽屉：自定义统计维度（登记字段）管理 */}
      <Drawer
        open={dimDrawerOpen}
        title="登记统计维度"
        description="登记希望统计的自定义字段名（如客户 user、功能 feature），客户端在请求头中携带对应 X-Veyra-* 即可按维度切片统计。"
        width="max-w-[580px]"
        onClose={() => setDimDrawerOpen(false)}
        footer={
          <Button variant="outline" onClick={() => setDimDrawerOpen(false)}>
            完成
          </Button>
        }
      >
        <div className="flex flex-col gap-5">
          <Alert tone="info">
            客户端在任意协议请求中携带 HTTP 头{' '}
            <code className="font-mono">X-Veyra-&lt;key&gt;: 值</code>
            （如 <code className="font-mono">X-Veyra-User: u_1024</code>）。网关仅采集已登记且启用中的维度，并在<strong>转发上游前自动剥离全部 X-Veyra-* 头</strong>，不向上游泄露内部标识。
          </Alert>

          <div className="rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-4">
            <div className="mb-3 flex items-center justify-between">
              <span className="text-[13px] font-semibold text-[var(--e-text)]">
                {dEditing ? `编辑维度：${dKey}` : '登记新统计维度'}
              </span>
              {dEditing && (
                <button
                  type="button"
                  onClick={resetDimForm}
                  className="text-[12px] text-[var(--e-primary)] hover:underline"
                >
                  取消编辑
                </button>
              )}
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field
                label="字段标识（key）"
                hint={`对应请求头：${previewHeaderName(dKey)}`}
              >
                <Input
                  value={dKey}
                  disabled={dEditing}
                  placeholder="user / feature / course"
                  onChange={(e) => setDKey(e.target.value)}
                />
              </Field>
              <Field label="展示名称" hint="显示在总览维度切换栏">
                <Input
                  value={dLabel}
                  placeholder="客户 / 功能模块"
                  onChange={(e) => setDLabel(e.target.value)}
                />
              </Field>
              <div className="sm:col-span-2">
                <Field label="说明（可选）">
                  <Input
                    value={dDesc}
                    placeholder="如：区分不同终端客户或业务功能消耗"
                    onChange={(e) => setDDesc(e.target.value)}
                  />
                </Field>
              </div>
            </div>
            <div className="mt-3.5 flex items-center justify-between gap-2">
              <div className="text-[12px] text-[var(--e-danger)]">{dErr}</div>
              <Button size="sm" onClick={saveDimension} disabled={dBusy}>
                <IconPlus size={14} />
                <span>{dEditing ? '保存维度' : '登记维度'}</span>
              </Button>
            </div>
          </div>

          <div className="flex flex-col gap-2">
            <div className="flex items-center justify-between">
              <span className="text-[13px] font-semibold text-[var(--e-text)]">
                已登记维度（{dims.length}）
              </span>
              <span className="text-[12px] text-[var(--e-muted)]">
                CSV 导出将自动附带 dim_&lt;key&gt; 列
              </span>
            </div>

            {dims.length === 0 ? (
              <div className="rounded-lg border border-dashed border-[var(--e-border)] py-8 text-center text-[13px] text-[var(--e-muted)]">
                尚未登记自定义统计维度。在上方登记如 <code className="font-mono">user</code> 后，即可在总览中按客户统计用量。
              </div>
            ) : (
              <div className="flex flex-col gap-2">
                {dims.map((d) => (
                  <div
                    key={d.key}
                    className={cn(
                      'flex flex-col gap-2 rounded-lg border border-[var(--e-border)] bg-[var(--e-surface)] p-3 transition-colors duration-150',
                      dEditing && dKey === d.key && 'border-[var(--e-primary)] bg-[var(--e-primary-soft)]',
                    )}
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-[14px] font-semibold text-[var(--e-text)]">
                            {d.label}
                          </span>
                          <Badge tone="outline" className="font-mono">
                            {d.key}
                          </Badge>
                          <Badge tone={d.enabled ? 'success' : 'warning'}>
                            {d.enabled ? '采集中' : '已暂停'}
                          </Badge>
                        </div>
                        {d.description && (
                          <p className="mt-0.5 text-[12px] text-[var(--e-muted)]">
                            {d.description}
                          </p>
                        )}
                      </div>
                      <div className="flex shrink-0 items-center gap-0.5">
                        <Button
                          size="sm"
                          variant="ghost"
                          className="px-2"
                          onClick={() => {
                            setBy(`dim:${d.key}`)
                            setDimDrawerOpen(false)
                          }}
                        >
                          查看统计
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          className="px-2"
                          onClick={() => startEditDim(d)}
                        >
                          编辑
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          className="px-2"
                          onClick={() => toggleDimension(d)}
                        >
                          {d.enabled ? '暂停' : '启用'}
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          className="px-2 text-[var(--e-danger)]"
                          onClick={() => setConfirmDelDim(d)}
                        >
                          删除
                        </Button>
                      </div>
                    </div>

                    <div className="flex items-center justify-between gap-2 border-t border-[var(--e-border)] pt-2">
                      <span className="font-mono text-[12px] text-[var(--e-muted)]">
                        请求头：<span className="text-[var(--e-primary)]">{d.header_name}</span>
                      </span>
                      <button
                        type="button"
                        onClick={() => copyHeader(d.header_name)}
                        className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[12px] text-[var(--e-muted)] hover:bg-[var(--e-subtle)] hover:text-[var(--e-text)]"
                      >
                        <IconCopy size={12} />
                        <span>复制头名</span>
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      </Drawer>

      {/* 删除维度确认弹窗 */}
      <Dialog
        open={confirmDelDim !== null}
        title="确认删除统计维度"
        description={`删除维度 "${confirmDelDim?.label ?? ''}（${confirmDelDim?.key ?? ''}）" 后，新请求将不再采集该字段。`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmDelDim(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDelDim(null)}>
              取消
            </Button>
            <Button variant="destructive" onClick={confirmRemoveDim}>
              删除维度
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">
          历史已落库的标签与用量审计数据不会丢失；若只是临时停采，可改为「暂停」。
        </p>
      </Dialog>
    </div>
  )
}

function StatCard({
  title,
  value,
  hint,
  tone = 'default',
}: {
  title: string
  value: string
  hint?: string
  tone?: 'default' | 'primary' | 'warning'
}) {
  return (
    <Card className="flex flex-col justify-between p-4">
      <p className="text-[12px] font-medium text-[var(--e-muted)]">{title}</p>
      <p
        className={cn(
          'mt-1.5 font-mono text-[22px] font-semibold tabular-nums leading-tight tracking-tight',
          tone === 'primary' && 'text-[var(--e-primary)]',
          tone === 'warning' && 'text-[var(--e-warning)]',
          tone === 'default' && 'text-[var(--e-text)]',
        )}
      >
        {value}
      </p>
      <p className="mt-1 min-h-[16px] text-[12px] text-[var(--e-muted)]">{hint ?? ''}</p>
    </Card>
  )
}
