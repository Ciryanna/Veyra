// 模型目录共享展示组件：超管控制台与团队门户共用同一个「以模型为中心」视图。
// 门户侧只显示其获准调用范围内的条目，并由后端剔除所有内部信息。
import { useMemo, useState } from 'react'
import type { CatalogEntry, CatalogModel, CatalogResp } from '../api'
import { IconCheck, IconChevronRight, IconCopy, IconRoute, IconSearch } from './icons'
import { Badge, Button, EmptyState, Input } from './ui'
import { cn, fmtPrice } from '../lib/utils'

function statusMeta(status: CatalogEntry['status']) {
  switch (status) {
    case 'disabled':
      return { tone: 'warning' as const, label: '已禁用' }
    case 'missing':
      return { tone: 'destructive' as const, label: '已失效' }
    default:
      return { tone: 'success' as const, label: '可用' }
  }
}

function entryMeta(e: CatalogEntry, admin: boolean): string {
  if (e.kind === 'route') {
    const strategy = e.strategy === 'weighted' ? '加权分流' : '优先级降级'
    const targets = admin ? ` · ${e.targets?.length ?? 0} 个候选` : ''
    return `虚拟路由 · ${strategy}${targets}`
  }
  const upstream = admin && e.upstream_model ? ` → ${e.upstream_model}` : ''
  const node = admin && e.node_name ? ` · ${e.node_name}` : ''
  return `供应商直连 · ${e.provider}${node}${upstream}`
}

function EntryRow({
  entry,
  admin,
  onCopy,
  copied,
}: {
  entry: CatalogEntry
  admin: boolean
  onCopy: (id: string) => void
  copied: boolean
}) {
  const [open, setOpen] = useState(false)
  const st = statusMeta(entry.status)
  const isRoute = entry.kind === 'route'
  const targets = entry.targets ?? []
  return (
    <div className="rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)]">
      <div className="flex items-start gap-3 px-3.5 py-3">
        <span
          className={cn(
            'mt-1 flex h-5 w-5 shrink-0 items-center justify-center rounded text-[var(--e-muted)]',
            isRoute ? 'bg-[var(--e-primary-soft)] text-[var(--e-primary)]' : 'bg-[var(--e-subtle)]',
          )}
        >
          <IconRoute size={13} />
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <code className="break-all font-mono text-[13px] font-semibold text-[var(--e-primary)]">
              {entry.id}
            </code>
            <Badge tone={isRoute ? 'primary' : 'outline'}>{isRoute ? '路由' : '直连'}</Badge>
            {entry.protocol && <Badge tone="outline">{entry.protocol}</Badge>}
            {admin && entry.status !== 'ok' && <Badge tone={st.tone}>{st.label}</Badge>}
          </div>
          <div className="mt-1 break-all text-[12px] leading-relaxed text-[var(--e-muted)]">
            {entryMeta(entry, admin)}
          </div>
          {(entry.price_in_usd_per_mtok || entry.price_out_usd_per_mtok) ? (
            <div className="mt-1 font-mono text-[11px] text-[var(--e-muted)]">
              输入 {fmtPrice(entry.price_in_usd_per_mtok)}/Mtok · 输出 {fmtPrice(entry.price_out_usd_per_mtok)}/Mtok
            </div>
          ) : null}
          {isRoute && entry.description && (
            <div className="mt-1 text-[12px] text-[var(--e-muted)]">{entry.description}</div>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {admin && isRoute && targets.length > 0 && (
            <Button size="sm" variant="ghost" className="px-2" onClick={() => setOpen(!open)}>
              <span>{open ? '收起候选' : '候选链'}</span>
              <IconChevronRight size={13} className={cn('transition-transform', open && 'rotate-90')} />
            </Button>
          )}
          <Button
            size="sm"
            variant="outline"
            className="px-2.5"
            onClick={() => onCopy(entry.id)}
            aria-label={`复制模型标识 ${entry.id}`}
          >
            {copied ? <IconCheck size={13} /> : <IconCopy size={13} />}
            <span>{copied ? '已复制' : '复制'}</span>
          </Button>
        </div>
      </div>
      {admin && isRoute && open && targets.length > 0 && (
        <div className="border-t border-[var(--e-border)] px-3.5 py-2.5">
          <div className="flex flex-col gap-1.5">
            {targets.map((t) => (
              <div
                key={`${t.provider}/${t.model}`}
                className="flex flex-wrap items-center gap-2 rounded-md bg-[var(--e-surface)] px-2.5 py-1.5 text-[12px]"
              >
                <span className="font-mono font-semibold text-[var(--e-primary)]">P{t.priority}</span>
                <code className="break-all font-mono text-[var(--e-text)]">
                  {t.provider}/{t.model}
                </code>
                <span className="text-[var(--e-muted)]">权重 {t.weight}</span>
                <Badge tone={t.available ? 'success' : 'warning'}>
                  {t.available ? '可用' : '不可用'}
                </Badge>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}

export default function ModelCatalogView({
  data,
  admin = false,
  onNotify,
  onEdit,
  onDelete,
}: {
  data: CatalogResp | null
  admin?: boolean
  onNotify?: (msg: string) => void
  onEdit?: (model: CatalogModel) => void
  onDelete?: (model: CatalogModel) => void
}) {
  const [query, setQuery] = useState('')
  const [vendor, setVendor] = useState('all')
  const [copiedId, setCopiedId] = useState('')

  const vendors = useMemo(
    () => [...new Set((data?.models ?? []).map((m) => m.vendor).filter(Boolean))].sort(),
    [data],
  )
  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    return (data?.models ?? []).filter((m) => {
      if (vendor !== 'all' && m.vendor !== vendor) return false
      if (!q) return true
      return (
        `${m.name} ${m.slug} ${m.vendor} ${m.description}`.toLowerCase().includes(q) ||
        m.entries.some((e) => e.id.toLowerCase().includes(q))
      )
    })
  }, [data, query, vendor])
  const filteredUnassigned = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return data?.unassigned ?? []
    return (data?.unassigned ?? []).filter((e) =>
      `${e.id} ${e.provider ?? ''} ${e.description ?? ''}`.toLowerCase().includes(q),
    )
  }, [data, query])

  function copy(id: string) {
    navigator.clipboard?.writeText(id)
    setCopiedId(id)
    onNotify?.(`已复制模型标识：${id}`)
    setTimeout(() => setCopiedId(''), 1500)
  }

  if (!data) {
    return <div className="py-10 text-center text-[13px] text-[var(--e-muted)]">正在加载模型目录…</div>
  }

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-3">
        <div className="relative min-w-0 flex-1 basis-64">
          <IconSearch
            size={15}
            className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-[var(--e-muted)]"
          />
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="按模型、厂商或调用标识搜索…"
            className="pl-9"
          />
        </div>
        {vendors.length > 1 && (
          <select
            value={vendor}
            onChange={(e) => setVendor(e.target.value)}
            className="h-9 rounded-md border border-[var(--e-border)] bg-[var(--e-surface)] px-3 text-[13px] text-[var(--e-text)]"
            aria-label="按厂商筛选"
          >
            <option value="all">全部厂商</option>
            {vendors.map((v) => (
              <option key={v} value={v}>{v}</option>
            ))}
          </select>
        )}
      </div>

      {filtered.length === 0 ? (
        <EmptyState
          title="没有匹配的目录模型"
          description={query || vendor !== 'all' ? '请调整搜索或筛选条件。' : '还没有目录模型。'}
        />
      ) : (
        <div className="flex flex-col gap-3">
          {filtered.map((m) => (
            <section key={m.slug} className="rounded-lg border border-[var(--e-border)] bg-[var(--e-surface)]">
              <div className="flex flex-wrap items-start justify-between gap-2 border-b border-[var(--e-border)] px-4 py-3.5">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <h3 className="text-[16px] font-semibold text-[var(--e-text)]">{m.name}</h3>
                    {m.vendor && <Badge tone="accent">{m.vendor}</Badge>}
                    {admin && !m.enabled && <Badge tone="warning">已禁用</Badge>}
                    <Badge tone="outline">{m.entries.length} 个可调用入口</Badge>
                  </div>
                  <div className="mt-1 text-[12px] text-[var(--e-muted)]">
                    <code className="font-mono">{m.slug}</code>
                    {m.description ? ` · ${m.description}` : ''}
                  </div>
                  {(m.price_in_usd_per_mtok || m.price_out_usd_per_mtok) && (
                    <div className="mt-1 font-mono text-[12px] font-medium text-[var(--e-text)]">
                      输入 {fmtPrice(m.price_in_usd_per_mtok)}/Mtok · 输出 {fmtPrice(m.price_out_usd_per_mtok)}/Mtok
                    </div>
                  )}
                </div>
                {admin && (onEdit || onDelete) && (
                  <div className="flex shrink-0 gap-1.5">
                    {onEdit && <Button size="sm" variant="outline" onClick={() => onEdit(m)}>编辑</Button>}
                    {onDelete && (
                      <Button size="sm" variant="ghost" className="text-[var(--e-danger)]" onClick={() => onDelete(m)}>
                        删除
                      </Button>
                    )}
                  </div>
                )}
              </div>
              <div className="flex flex-col gap-2 p-3">
                {m.entries.map((e) => (
                  <EntryRow
                    key={`${e.kind}:${e.id}`}
                    entry={e}
                    admin={admin}
                    onCopy={copy}
                    copied={copiedId === e.id}
                  />
                ))}
              </div>
            </section>
          ))}
        </div>
      )}

      {filteredUnassigned.length > 0 && (
        <section className="rounded-lg border border-dashed border-[var(--e-border)] bg-[var(--e-surface)]">
          <div className="border-b border-[var(--e-border)] px-4 py-3">
            <h3 className="text-[15px] font-semibold text-[var(--e-text)]">未归类入口</h3>
            <p className="mt-0.5 text-[12px] text-[var(--e-muted)]">
              这些路由 / 直连暂未挂到任何目录模型下，但仍可正常调用。
            </p>
          </div>
          <div className="flex flex-col gap-2 p-3">
            {filteredUnassigned.map((e) => (
              <EntryRow
                key={`${e.kind}:${e.id}`}
                entry={e}
                admin={admin}
                onCopy={copy}
                copied={copiedId === e.id}
              />
            ))}
          </div>
        </section>
      )}
    </div>
  )
}
