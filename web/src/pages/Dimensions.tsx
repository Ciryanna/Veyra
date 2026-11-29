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
  IconChevronRight,
  IconCopy,
  IconDownload,
  IconPlus,
  IconRefresh,
  IconX,
} from '../components/icons'
import {
  Alert,
  Badge,
  Button,
  Card,
  CardContent,
  CardDesc,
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
  const formatted = cleaned
    .split('-')
    .filter(Boolean)
    .map((p) => p.charAt(0).toUpperCase() + p.slice(1))
  return `X-Veyra-${formatted.join('-')}`
}

export default function Dimensions({
  onError,
  onNotify,
}: {
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [dims, setDims] = useState<DimensionRow[]>([])
  const [teams, setTeams] = useState<TeamRow[]>([])

  // 维度用量分析状态（全部在本页内完成）
  const [selectedDimKey, setSelectedDimKey] = useState('')
  const [win, setWin] = useState('24h')
  const [teamFilter, setTeamFilter] = useState('')
  const [drillFilter, setDrillFilter] = useState<{ key: string; value: string } | null>(null)
  const [metric, setMetric] = useState<Metric>('requests')
  const [stats, setStats] = useState<Stats | null>(null)
  const [usageRows, setUsageRows] = useState<UsageRow[]>([])
  const [loadingUsage, setLoadingUsage] = useState(false)
  const [exporting, setExporting] = useState(false)

  // 右侧抽屉：登记 / 编辑维度
  const [drawerOpen, setDrawerOpen] = useState(false)
  const [editing, setEditing] = useState(false)
  const [dKey, setDKey] = useState('')
  const [dLabel, setDLabel] = useState('')
  const [dDesc, setDDesc] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [confirmDel, setConfirmDel] = useState<DimensionRow | null>(null)

  const loadMeta = useCallback(async () => {
    try {
      const [ds, ts] = await Promise.all([
        api<DimensionRow[]>('GET', '/admin/api/dimensions'),
        api<TeamRow[]>('GET', '/admin/api/teams'),
      ])
      setDims(ds)
      setTeams(ts)
      setSelectedDimKey((prev) => {
        if (prev && ds.some((d) => d.key === prev)) return prev
        return ds[0]?.key ?? ''
      })
    } catch (e) {
      onError(e)
    }
  }, [onError])

  useEffect(() => {
    loadMeta()
  }, [loadMeta])

  const loadUsage = useCallback(async () => {
    if (!selectedDimKey) {
      setStats(null)
      setUsageRows([])
      return
    }
    setLoadingUsage(true)
    const statsQs = new URLSearchParams()
    if (win) statsQs.set('since', win)
    if (teamFilter) statsQs.set('team', teamFilter)
    if (drillFilter) {
      statsQs.set('dim_key', drillFilter.key)
      statsQs.set('dim_value', drillFilter.value)
    }

    // 若正在按当前维度值下钻且没有其他维度，则看该值的上游分布；否则按 selectedDimKey 分组
    const effectiveBy =
      drillFilter && drillFilter.key === selectedDimKey ? 'provider' : `dim:${selectedDimKey}`
    const usageQs = new URLSearchParams({ by: effectiveBy })
    if (win) usageQs.set('since', win)
    if (teamFilter) usageQs.set('team', teamFilter)
    if (drillFilter) {
      usageQs.set('dim_key', drillFilter.key)
      usageQs.set('dim_value', drillFilter.value)
    }

    try {
      const [s, u] = await Promise.all([
        api<Stats>('GET', `/admin/api/stats${statsQs.toString() ? `?${statsQs}` : ''}`),
        api<UsageRow[]>('GET', `/admin/api/usage?${usageQs}`),
      ])
      setStats(s)
      setUsageRows(u)
    } catch (e) {
      onError(e)
    } finally {
      setLoadingUsage(false)
    }
  }, [selectedDimKey, win, teamFilter, drillFilter, onError])

  useEffect(() => {
    loadUsage()
  }, [loadUsage])

  const dimByKey = useMemo(() => {
    const m = new Map<string, DimensionRow>()
    for (const d of dims) m.set(d.key, d)
    return m
  }, [dims])

  const selectedDim = dimByKey.get(selectedDimKey) ?? null
  const activeEditRow = useMemo(
    () => (drawerOpen && editing ? (dims.find((r) => r.key === dKey) ?? null) : null),
    [drawerOpen, editing, dims, dKey],
  )

  const distribution = useMemo(() => {
    const sorted = [...usageRows]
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
            { label: '其他', val: sorted.slice(7).reduce((acc, x) => acc + x.val, 0) },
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
  }, [usageRows, metric])

  function fmtMetric(v: number): string {
    if (metric === 'cost_usd') return fmtUSD(v)
    if (metric === 'total_tokens') return fmtTokens(v)
    return fmtNum(v)
  }

  function openCreate() {
    setEditing(false)
    setDKey('')
    setDLabel('')
    setDDesc('')
    setErr('')
    setDrawerOpen(true)
  }

  function openEdit(d: DimensionRow) {
    setEditing(true)
    setDKey(d.key)
    setDLabel(d.label)
    setDDesc(d.description)
    setErr('')
    setDrawerOpen(true)
  }

  async function saveDimension() {
    setErr('')
    const trimmedKey = dKey.trim()
    if (!trimmedKey) {
      setErr('字段标识（key）必填，如 user、feature、course')
      return
    }
    setBusy(true)
    try {
      const res = await api<{ key: string; header_name: string }>('PUT', '/admin/api/dimensions', {
        key: trimmedKey,
        label: dLabel.trim(),
        description: dDesc.trim(),
      })
      setDrawerOpen(false)
      onNotify(
        editing
          ? `已更新统计维度 ${res.key}`
          : `已登记统计维度 ${res.key}（请求头：${res.header_name}）`,
      )
      await loadMeta()
      if (!editing) {
        setSelectedDimKey(res.key)
      }
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  async function toggleDimension(d: DimensionRow) {
    try {
      await api('PATCH', '/admin/api/dimensions/enabled', { key: d.key, enabled: !d.enabled })
      onNotify(`维度「${d.label}」已${d.enabled ? '暂停采集' : '恢复采集'}`)
      await loadMeta()
    } catch (e) {
      onError(e)
    }
  }

  async function confirmRemove() {
    if (!confirmDel) return
    const target = confirmDel
    setConfirmDel(null)
    try {
      await api('DELETE', `/admin/api/dimensions?key=${encodeURIComponent(target.key)}`)
      if (drawerOpen && editing && dKey === target.key) {
        setDrawerOpen(false)
      }
      if (drillFilter?.key === target.key) setDrillFilter(null)
      onNotify(`已删除统计维度 ${target.key}`)
      await loadMeta()
    } catch (e) {
      onError(e)
    }
  }

  async function copyText(text: string, msg: string) {
    try {
      await navigator.clipboard.writeText(text)
      onNotify(msg)
    } catch {
      onError(new Error('剪贴板写入失败，请手动复制'))
    }
  }

  async function handleExport() {
    setExporting(true)
    try {
      await downloadUsageCSV(win, teamFilter || undefined, drillFilter)
      onNotify('维度用量明细 CSV 已开始下载')
    } catch (e) {
      onError(e)
    } finally {
      setExporting(false)
    }
  }

  function handleRowDrilldown(value: string) {
    if (!selectedDimKey) return
    if (drillFilter && drillFilter.key === selectedDimKey) return
    setDrillFilter({ key: selectedDimKey, value })
    const other = dims.find((d) => d.key !== selectedDimKey && d.enabled)
    if (other) {
      setSelectedDimKey(other.key)
    }
  }

  const isShowingProviderDrill = drillFilter !== null && drillFilter.key === selectedDimKey
  const activeColTitle = isShowingProviderDrill ? '上游' : (selectedDim?.label ?? selectedDimKey)
  const canDrillRow = !isShowingProviderDrill

  const scopeParts: string[] = []
  if (teamFilter) scopeParts.push(`团队：${teamFilter}`)
  if (drillFilter) {
    const dl = dimByKey.get(drillFilter.key)?.label ?? drillFilter.key
    scopeParts.push(`${dl}：${drillFilter.value}`)
  }
  const scopeLabel = scopeParts.length > 0 ? scopeParts.join(' · ') : '全部团队'

  return (
    <div className="flex flex-col gap-6">
      {/* 页头：仅一个实心紫按钮（登记维度） */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-[22px] font-semibold leading-tight text-[var(--e-text)]">
              统计维度
            </h1>
            <Badge tone="primary">{dims.length}</Badge>
            <Badge tone="outline">{dims.filter((d) => d.enabled).length} 采集中</Badge>
          </div>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            登记自定义业务字段（如客户 user、功能 feature），并在本页直接按维度查看用量占比与下钻明细
          </p>
        </div>

        <Button onClick={openCreate}>
          <IconPlus size={16} />
          <span>登记维度</span>
        </Button>
      </div>

      <Alert tone="info">
        客户端在任意协议请求中携带 HTTP 头{' '}
        <code className="font-mono">X-Veyra-&lt;key&gt;: 值</code>
        （如 <code className="font-mono">X-Veyra-User: alice</code>），网关仅采集已登记且启用中的维度并归集统计；<strong>全部 X-Veyra-* 请求头在转发上游前自动剥离</strong>，绝不向上游厂商泄露。
      </Alert>

      {/* 上半区：已登记维度卡片（点击展开右侧抽屉编辑） */}
      <section className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-[16px] font-semibold text-[var(--e-text)]">已登记字段</h2>
          {dims.length > 0 && (
            <span className="text-[12px] text-[var(--e-muted)]">
              点击卡片右侧编辑，或点选下方维度标签切换用量统计
            </span>
          )}
        </div>

        {dims.length === 0 ? (
          <EmptyState
            title="尚未登记任何自定义统计维度"
            description="例如登记 user（客户）或 feature（功能模块）后，业务端调用时附带 X-Veyra-User 请求头，即可在此按客户或功能切片分析成本。"
            action={
              <Button onClick={openCreate}>
                <IconPlus size={16} />
                <span>登记第一个维度</span>
              </Button>
            }
          />
        ) : (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {dims.map((d) => {
              const isEditingThis = drawerOpen && editing && dKey === d.key
              const isSelectedForAnalytics = selectedDimKey === d.key
              return (
                <Card
                  key={d.key}
                  className={cn(
                    'flex flex-col justify-between gap-3 p-4 transition-colors duration-150',
                    isEditingThis
                      ? 'border-[var(--e-primary)] bg-[var(--e-primary-soft)]'
                      : isSelectedForAnalytics
                        ? 'border-[var(--e-primary-ring)]'
                        : 'hover:border-[var(--e-primary-ring)]',
                  )}
                >
                  <div
                    role="button"
                    tabIndex={0}
                    onClick={() => openEdit(d)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault()
                        openEdit(d)
                      }
                    }}
                    className="cursor-pointer text-left"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <h3 className="truncate text-[16px] font-semibold text-[var(--e-text)]">
                            {d.label}
                          </h3>
                          <Badge tone="outline" className="font-mono">
                            {d.key}
                          </Badge>
                        </div>
                        <p className="mt-1 truncate text-[12px] text-[var(--e-muted)]">
                          {d.description || '点击在右侧抽屉修改说明或启停采集'}
                        </p>
                      </div>
                      <Badge tone={d.enabled ? 'success' : 'warning'}>
                        {d.enabled ? '采集中' : '已暂停'}
                      </Badge>
                    </div>
                  </div>

                  <div className="flex items-center justify-between gap-2 border-t border-[var(--e-border)] pt-2.5">
                    <button
                      type="button"
                      onClick={() => copyText(d.header_name, `已复制请求头 ${d.header_name}`)}
                      title="点击复制请求头名称"
                      className="inline-flex min-w-0 items-center gap-1.5 rounded-md border border-[var(--e-border)] bg-[var(--e-bg)] px-2 py-0.5 font-mono text-[12px] text-[var(--e-primary)] transition-colors hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)]"
                    >
                      <span className="truncate">{d.header_name}</span>
                      <IconCopy size={12} className="shrink-0 opacity-70" />
                    </button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="shrink-0 gap-0.5 px-2"
                      onClick={() => openEdit(d)}
                    >
                      <span>配置</span>
                      <IconChevronRight size={14} className="text-[var(--e-muted)]" />
                    </Button>
                  </div>
                </Card>
              )
            })}
          </div>
        )}
      </section>

      {/* 下半区：按自定义维度的用量统计（占比条 + 明细表 + 团队叠加 + 点击下钻） */}
      {dims.length > 0 && selectedDim && (
        <section className="flex flex-col gap-4 border-t border-[var(--e-border)] pt-6">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-2">
              <h2 className="text-[18px] font-semibold text-[var(--e-text)]">维度用量统计</h2>
              <div className="flex flex-wrap items-center gap-1 rounded-md bg-[var(--e-subtle)] p-[3px]">
                {dims.map((d) => {
                  const active = selectedDimKey === d.key
                  return (
                    <button
                      key={d.key}
                      type="button"
                      aria-pressed={active}
                      onClick={() => setSelectedDimKey(d.key)}
                      className={cn(
                        'h-7 rounded-[4px] px-3 text-[13px] font-medium transition-colors duration-150',
                        active
                          ? 'bg-[var(--e-surface)] text-[var(--e-primary)] shadow-[var(--e-shadow-sm)]'
                          : 'text-[var(--e-muted)] hover:text-[var(--e-text)]',
                      )}
                    >
                      按{d.label}
                    </button>
                  )
                })}
              </div>
              {drillFilter && (
                <span className="inline-flex h-[24px] items-center gap-1 rounded-full bg-[var(--e-primary-soft)] pl-2.5 pr-1.5 text-[12px] font-semibold text-[var(--e-primary)]">
                  <span>
                    {dimByKey.get(drillFilter.key)?.label ?? drillFilter.key}：{drillFilter.value}
                  </span>
                  <button
                    type="button"
                    aria-label="清除维度下钻"
                    onClick={() => setDrillFilter(null)}
                    className="rounded-full p-0.5 hover:bg-black/10"
                  >
                    <IconX size={12} />
                  </button>
                </span>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <div className="w-36 shrink-0">
                <Select
                  aria-label="按团队筛选"
                  value={teamFilter}
                  onChange={(e) => setTeamFilter(e.target.value)}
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
              <Button variant="outline" size="sm" onClick={loadUsage} disabled={loadingUsage}>
                <IconRefresh size={14} />
                <span>刷新</span>
              </Button>
              <Button variant="outline" size="sm" onClick={handleExport} disabled={exporting}>
                <IconDownload size={14} />
                <span>{exporting ? '导出中…' : '导出 CSV'}</span>
              </Button>
            </div>
          </div>

          {/* 精简指标摘要条 */}
          {stats && (
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              <Card className="p-3.5">
                <p className="text-[12px] text-[var(--e-muted)]">请求数</p>
                <p className="mt-1 font-mono text-[20px] font-semibold text-[var(--e-text)]">
                  {fmtNum(stats.requests)}
                </p>
              </Card>
              <Card className="p-3.5">
                <p className="text-[12px] text-[var(--e-muted)]">估算成本</p>
                <p className="mt-1 font-mono text-[20px] font-semibold text-[var(--e-primary)]">
                  {fmtUSD(stats.cost_usd)}
                </p>
              </Card>
              <Card className="p-3.5">
                <p className="text-[12px] text-[var(--e-muted)]">总 Tokens</p>
                <p className="mt-1 font-mono text-[20px] font-semibold text-[var(--e-text)]">
                  {fmtTokens(stats.input_tokens + stats.output_tokens)}
                </p>
              </Card>
              <Card className="p-3.5">
                <p className="text-[12px] text-[var(--e-muted)]">失败次数</p>
                <p
                  className={cn(
                    'mt-1 font-mono text-[20px] font-semibold',
                    stats.errors > 0 ? 'text-[var(--e-warning)]' : 'text-[var(--e-text)]',
                  )}
                >
                  {fmtNum(stats.errors)}
                </p>
              </Card>
            </div>
          )}

          {/* 占比分布条 */}
          {distribution.items.length > 0 && (
            <Card>
              <div className="flex flex-wrap items-center justify-between gap-3 px-5 pt-4 pb-3">
                <div>
                  <CardTitle>{activeColTitle}占比分布</CardTitle>
                  <CardDesc>
                    {scopeLabel} · 合计 {fmtMetric(distribution.total)}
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
              </div>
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

          {/* 明细表格 */}
          {usageRows.length === 0 ? (
            <EmptyState
              title="当前筛选范围内暂无调用记录"
              description={`在客户端请求头中附带 ${selectedDim.header_name}: <值> 后，即可在此查看按「${selectedDim.label}」聚合的消耗统计。`}
              action={
                teamFilter || drillFilter ? (
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      setTeamFilter('')
                      setDrillFilter(null)
                    }}
                  >
                    清除筛选条件
                  </Button>
                ) : undefined
              }
            />
          ) : (
            <div className="flex flex-col gap-2">
              {canDrillRow && (
                <p className="text-[12px] text-[var(--e-muted)]">
                  点击任意「{activeColTitle}」值可下钻查看其细分消耗
                </p>
              )}
              <div className="e-table-wrap">
                <table className="e-table">
                  <thead>
                    <tr>
                      <th>{activeColTitle}</th>
                      <th className="num">请求数</th>
                      <th className="num">输入 tok</th>
                      <th className="num">输出 tok</th>
                      <th className="num">错误</th>
                      <th className="num">成本</th>
                      <th className="num">平均耗时</th>
                    </tr>
                  </thead>
                  <tbody>
                    {usageRows.map((r) => (
                      <tr key={r.label}>
                        <td className="font-medium text-[var(--e-text)]">
                          {canDrillRow ? (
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
            </div>
          )}
        </section>
      )}

      {/* 右侧抽屉：登记 / 编辑统计维度 */}
      <Drawer
        open={drawerOpen}
        title={editing ? `编辑维度：${activeEditRow?.label ?? dKey}` : '登记统计维度'}
        description="字段标识决定客户端使用的 X-Veyra-* 请求头名称；仅已登记且启用中的维度会被入库统计。"
        width="max-w-[500px]"
        onClose={() => setDrawerOpen(false)}
        headerExtra={
          activeEditRow ? (
            <div className="flex flex-wrap items-center gap-2 text-[12px]">
              <Badge tone={activeEditRow.enabled ? 'success' : 'warning'}>
                {activeEditRow.enabled ? '采集中' : '已暂停'}
              </Badge>
              <span className="font-mono text-[var(--e-primary)]">{activeEditRow.header_name}</span>
            </div>
          ) : undefined
        }
        footerLeft={
          activeEditRow ? (
            <>
              <Button size="sm" variant="outline" onClick={() => toggleDimension(activeEditRow)}>
                {activeEditRow.enabled ? '暂停采集' : '恢复采集'}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                className="text-[var(--e-danger)]"
                onClick={() => setConfirmDel(activeEditRow)}
              >
                删除维度
              </Button>
            </>
          ) : undefined
        }
        footer={
          <>
            <Button variant="outline" onClick={() => setDrawerOpen(false)}>
              取消
            </Button>
            <Button onClick={saveDimension} disabled={busy}>
              {busy ? '保存中…' : editing ? '保存修改' : '登记维度'}
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-4">
          <Field
            label="字段标识（key）"
            hint="小写字母、数字与短横线，如 user、feature、course（不能与 team/vkey/provider 重名）"
          >
            <Input
              value={dKey}
              disabled={editing}
              autoFocus={!editing}
              placeholder="user"
              onChange={(e) => setDKey(e.target.value)}
            />
          </Field>

          <Field label="展示名称" hint="显示在本页维度切换栏与占比分布标题中">
            <Input
              value={dLabel}
              autoFocus={editing}
              placeholder="客户"
              onChange={(e) => setDLabel(e.target.value)}
            />
          </Field>

          <Field label="说明（可选）" hint="说明该维度用于区分哪类调用来源或业务场景">
            <Input
              value={dDesc}
              placeholder="区分不同终端客户消耗的 AI 额度"
              onChange={(e) => setDDesc(e.target.value)}
            />
          </Field>

          <div className="rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-3.5">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[12px] font-semibold text-[var(--e-text)]">客户端接入示例</span>
              <button
                type="button"
                onClick={() =>
                  copyText(
                    `${previewHeaderName(dKey)}: alice`,
                    `已复制请求头示例 ${previewHeaderName(dKey)}: alice`,
                  )
                }
                className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[12px] text-[var(--e-primary)] hover:bg-[var(--e-primary-soft)]"
              >
                <IconCopy size={12} />
                <span>复制示例</span>
              </button>
            </div>
            <code className="mt-2 block overflow-x-auto rounded border border-[var(--e-border)] bg-[var(--e-surface)] px-3 py-2 font-mono text-[12px] text-[var(--e-text)]">
              -H &quot;{previewHeaderName(dKey)}: alice&quot;
            </code>
            <p className="mt-1.5 text-[12px] text-[var(--e-muted)]">
              OpenAI / Anthropic / Gemini SDK 均可经 <code className="font-mono">extra_headers</code> 传入；CSV 导出将自动附带{' '}
              <code className="font-mono">
                dim_{(dKey.trim().toLowerCase().replace(/^x-veyra-/, '') || '<key>')}
              </code>{' '}
              列。
            </p>
          </div>

          {err && <p className="text-[13px] text-[var(--e-danger)]">{err}</p>}
        </div>
      </Drawer>

      {/* 删除确认弹窗 */}
      <Dialog
        open={confirmDel !== null}
        title="确认删除统计维度"
        description={`删除维度 "${confirmDel?.label ?? ''}（${confirmDel?.key ?? ''}）" 后，新请求将不再采集该字段。`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmDel(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDel(null)}>
              取消
            </Button>
            <Button variant="destructive" onClick={confirmRemove}>
              删除维度
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">
          历史已落库的标签与用量审计数据会保留在数据库中；如只是临时停采，建议使用「暂停采集」。
        </p>
      </Dialog>
    </div>
  )
}
