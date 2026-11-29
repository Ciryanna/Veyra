import { useCallback, useEffect, useMemo, useState } from 'react'
import { api, downloadUsageCSV, type Stats, type UsageRow } from '../api'
import { IconDownload, IconRefresh } from '../components/icons'
import {
  Badge,
  Button,
  Card,
  CardContent,
  CardDesc,
  CardHeader,
  CardTitle,
  EmptyState,
  Segmented,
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

export default function Dashboard({
  onError,
  onNotify,
}: {
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [win, setWin] = useState('24h')
  const [by, setBy] = useState<'vkey' | 'provider'>('vkey')
  const [metric, setMetric] = useState<Metric>('requests')
  const [stats, setStats] = useState<Stats | null>(null)
  const [rows, setRows] = useState<UsageRow[]>([])
  const [loading, setLoading] = useState(false)
  const [exporting, setExporting] = useState(false)
  const [updatedAt, setUpdatedAt] = useState<Date | null>(null)

  const load = useCallback(async () => {
    setLoading(true)
    const q = win ? `?since=${win}` : ''
    try {
      const [s, u] = await Promise.all([
        api<Stats>('GET', `/admin/api/stats${q}`),
        api<UsageRow[]>('GET', `/admin/api/usage?by=${by}${win ? `&since=${win}` : ''}`),
      ])
      setStats(s)
      setRows(u)
      setUpdatedAt(new Date())
    } catch (e) {
      onError(e)
    } finally {
      setLoading(false)
    }
  }, [win, by, onError])

  useEffect(() => {
    load()
    const t = setInterval(load, 15_000)
    return () => clearInterval(t)
  }, [load])

  async function handleExport() {
    setExporting(true)
    try {
      await downloadUsageCSV(win)
      onNotify('用量审计明细 CSV 已开始下载')
    } catch (e) {
      onError(e)
    } finally {
      setExporting(false)
    }
  }

  const errorRate =
    stats && stats.requests > 0 ? ((stats.errors / stats.requests) * 100).toFixed(1) + '%' : '—'

  const distribution = useMemo(() => {
    const sorted = [...rows]
      .map((r) => ({ label: r.label, val: r[metric] }))
      .filter((x) => x.val > 0)
      .sort((a, b) => b.val - a.val)

    const total = sorted.reduce((acc, x) => acc + x.val, 0)
    if (total <= 0) return { total: 0, items: [] as Array<{ label: string; val: number; pct: number; color: string }> }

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

  return (
    <div className="flex flex-col gap-6">
      {/* 页头：每区仅一个实心紫按钮（导出 CSV） */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-[22px] font-semibold leading-tight text-[var(--e-text)]">
            用量总览
          </h1>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            成本在记账时按当期单价锁定，每 15 秒自动刷新
            {updatedAt ? ` · 上次刷新 ${updatedAt.toLocaleTimeString('zh-CN', { hour12: false })}` : ''}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Segmented value={win} options={WINDOWS} onChange={setWin} />
          <Button variant="outline" size="sm" onClick={load} disabled={loading}>
            <IconRefresh size={15} />
            <span>刷新</span>
          </Button>
          <Button size="sm" onClick={handleExport} disabled={exporting}>
            <IconDownload size={15} />
            <span>{exporting ? '导出中…' : '导出 CSV'}</span>
          </Button>
        </div>
      </div>

      {/* 核心指标卡片：1px 边线平面卡，等高对齐 */}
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
          title="活跃应用"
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
              <CardTitle>{by === 'vkey' ? '应用占比分布' : '上游占比分布'}</CardTitle>
              <CardDesc>
                合计 {fmtMetric(distribution.total)}（按当前时间窗口汇总）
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
          <h2 className="text-[18px] font-semibold text-[var(--e-text)]">用量汇总</h2>
          <Segmented<'vkey' | 'provider'>
            value={by}
            onChange={setBy}
            options={[
              { value: 'vkey', label: '按应用' },
              { value: 'provider', label: '按上游' },
            ]}
          />
        </div>

        {rows.length === 0 ? (
          <EmptyState
            title="当前时间窗口内暂无调用记录"
            description="切换更长的时间范围，或在客户端通过虚拟 Key 发起一次推理请求后即可在此查看汇总与成本。"
          />
        ) : (
          <div className="e-table-wrap">
            <table className="e-table">
              <thead>
                <tr>
                  <th>{by === 'vkey' ? '应用' : '上游'}</th>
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
                    <td className="font-medium text-[var(--e-text)]">{r.label}</td>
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
