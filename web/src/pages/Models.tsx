import { useCallback, useEffect, useMemo, useState } from 'react'
import { api, type ModelRow, type ProviderRow } from '../api'
import { IconPlus, IconSearch } from '../components/icons'
import {
  Alert,
  Badge,
  Button,
  Dialog,
  EmptyState,
  Field,
  Input,
  Select,
} from '../components/ui'
import { fmtPrice } from '../lib/utils'

function parsePrice(s: string): number | null {
  if (!s.trim()) return 0
  const n = Number(s)
  if (!Number.isFinite(n) || n < 0) return null
  return n
}

export default function Models({
  onError,
  onNotify,
}: {
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [rows, setRows] = useState<ModelRow[]>([])
  const [providers, setProviders] = useState<ProviderRow[]>([])
  const [query, setQuery] = useState('')
  const [provFilter, setProvFilter] = useState('')

  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState(false)
  const [provider, setProvider] = useState('')
  const [name, setName] = useState('')
  const [upstream, setUpstream] = useState('')
  const [priceIn, setPriceIn] = useState('')
  const [priceOut, setPriceOut] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)

  const [confirmDel, setConfirmDel] = useState<ModelRow | null>(null)

  const load = useCallback(async () => {
    try {
      const [ms, ps] = await Promise.all([
        api<ModelRow[]>('GET', '/admin/api/models'),
        api<ProviderRow[]>('GET', '/admin/api/providers'),
      ])
      setRows(ms)
      setProviders(ps)
    } catch (e) {
      onError(e)
    }
  }, [onError])

  useEffect(() => {
    load()
  }, [load])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    return rows.filter((m) => {
      if (provFilter && m.provider !== provFilter) return false
      if (
        q &&
        !`${m.provider}/${m.name}`.toLowerCase().includes(q) &&
        !m.upstream_model.toLowerCase().includes(q)
      ) {
        return false
      }
      return true
    })
  }, [rows, query, provFilter])

  function openCreate() {
    setEditing(false)
    setProvider(providers[0]?.name ?? '')
    setName('')
    setUpstream('')
    setPriceIn('')
    setPriceOut('')
    setErr('')
    setModalOpen(true)
  }

  function openEdit(m: ModelRow) {
    setEditing(true)
    setProvider(m.provider)
    setName(m.name)
    setUpstream(m.upstream_model)
    setPriceIn(m.price_in_per_mtok ? String(m.price_in_per_mtok) : '')
    setPriceOut(m.price_out_per_mtok ? String(m.price_out_per_mtok) : '')
    setErr('')
    setModalOpen(true)
  }

  async function save() {
    setErr('')
    if (!provider || !name.trim()) {
      setErr('Provider 与对外模型名必填')
      return
    }
    const inPrice = parsePrice(priceIn)
    const outPrice = parsePrice(priceOut)
    if (inPrice === null || outPrice === null) {
      setErr('单价需为非负数字（USD / 百万 token）')
      return
    }
    setBusy(true)
    try {
      await api('PUT', '/admin/api/models', {
        provider,
        name: name.trim(),
        upstream_model: upstream.trim(),
        price_in_per_mtok: inPrice,
        price_out_per_mtok: outPrice,
      })
      setModalOpen(false)
      onNotify(editing ? `已更新模型 ${provider}/${name.trim()}` : `已登记模型 ${provider}/${name.trim()}`)
      await load()
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  async function confirmRemove() {
    if (!confirmDel) return
    const target = confirmDel
    setConfirmDel(null)
    try {
      await api(
        'DELETE',
        `/admin/api/models?provider=${encodeURIComponent(target.provider)}&name=${encodeURIComponent(target.name)}`,
      )
      onNotify(`已删除模型 ${target.provider}/${target.name}`)
      await load()
    } catch (e) {
      onError(e)
    }
  }

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-[22px] font-semibold leading-tight text-[var(--e-text)]">
              模型登记
            </h1>
            <Badge tone="primary">{rows.length}</Badge>
          </div>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            维护模型别名映射与按百万 token 计费单价
          </p>
        </div>

        <Button onClick={openCreate} disabled={providers.length === 0}>
          <IconPlus size={16} />
          <span>登记模型</span>
        </Button>
      </div>

      <Alert tone="info">
        登记册不是白名单：未登记的 <code className="font-mono">provider/模型名</code> 仍可直接透传。登记仅用于{' '}
        <code className="font-mono">/v1/models</code> 列表、上游改名映射与成本核算（记账时锁定单价，改价不影响历史账单）。
      </Alert>

      {rows.length > 0 && (
        <div className="flex flex-wrap items-center gap-3">
          <div className="relative w-full max-w-xs">
            <IconSearch
              size={15}
              className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-[var(--e-muted)]"
            />
            <Input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="搜索模型名或上游名…"
              className="pl-9"
            />
          </div>
          <div className="w-44 shrink-0">
            <Select
              value={provFilter}
              onChange={(e) => setProvFilter(e.target.value)}
            >
              <option value="">全部 Provider</option>
              {providers.map((p) => (
                <option key={p.name} value={p.name}>
                  {p.name}
                </option>
              ))}
            </Select>
          </div>
        </div>
      )}

      {rows.length === 0 ? (
        <EmptyState
          title="尚未登记任何模型"
          description={
            providers.length === 0
              ? '请先前往 Providers 页面登记上游服务，再为模型配置映射与计费单价。'
              : '登记模型后可在 /v1/models 列出并自动锁定每次调用的精确美元成本。'
          }
          action={
            providers.length > 0 ? (
              <Button onClick={openCreate}>
                <IconPlus size={16} />
                <span>登记第一个模型</span>
              </Button>
            ) : undefined
          }
        />
      ) : (
        <div className="e-table-wrap">
          <table className="e-table">
            <thead>
              <tr>
                <th>对外模型名</th>
                <th>上游模型名</th>
                <th className="num">输入 $/Mtok</th>
                <th className="num">输出 $/Mtok</th>
                <th className="num">操作</th>
              </tr>
            </thead>
            <tbody>
              {filtered.length === 0 ? (
                <tr>
                  <td colSpan={5} className="py-10 text-center text-[14px] text-[var(--e-muted)]">
                    没有匹配的模型记录
                  </td>
                </tr>
              ) : (
                filtered.map((m) => (
                  <tr key={`${m.provider}/${m.name}`}>
                    <td className="font-mono text-[13px] font-medium">
                      <span className="text-[var(--e-muted)]">{m.provider}/</span>
                      <span className="text-[var(--e-primary)]">{m.name}</span>
                    </td>
                    <td className="font-mono text-[13px] text-[var(--e-muted)]">
                      {m.upstream_model}
                    </td>
                    <td className="num font-mono text-[13px]">
                      {fmtPrice(m.price_in_per_mtok)}
                    </td>
                    <td className="num font-mono text-[13px]">
                      {fmtPrice(m.price_out_per_mtok)}
                    </td>
                    <td className="num">
                      <div className="inline-flex items-center gap-1">
                        <Button size="sm" variant="ghost" onClick={() => openEdit(m)}>
                          编辑
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          className="text-[var(--e-danger)]"
                          onClick={() => setConfirmDel(m)}
                        >
                          删除
                        </Button>
                      </div>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      )}

      {/* 登记 / 编辑模型弹窗 */}
      <Dialog
        open={modalOpen}
        title={editing ? `编辑模型：${provider}/${name}` : '登记模型'}
        description="价格单位为 USD / 百万 token，内部以整数 nanoUSD 精确存储；填 0 或留空则保留原价。"
        onClose={() => setModalOpen(false)}
        footer={
          <>
            <Button variant="outline" onClick={() => setModalOpen(false)}>
              取消
            </Button>
            <Button onClick={save} disabled={busy}>
              {busy ? '保存中…' : editing ? '保存修改' : '登记模型'}
            </Button>
          </>
        }
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="所属 Provider">
            <Select
              value={provider}
              disabled={editing}
              onChange={(e) => setProvider(e.target.value)}
            >
              {providers.map((p) => (
                <option key={p.name} value={p.name}>
                  {p.name}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="对外模型名" hint="不含 provider 前缀">
            <Input
              value={name}
              disabled={editing}
              placeholder="deepseek-chat"
              onChange={(e) => setName(e.target.value)}
            />
          </Field>
          <div className="sm:col-span-2">
            <Field label="上游模型名" hint="留空则默认与对外模型名一致">
              <Input
                value={upstream}
                placeholder="（默认同名）"
                onChange={(e) => setUpstream(e.target.value)}
              />
            </Field>
          </div>
          <Field label="输入单价（$/Mtok）" hint="如 0.27；留空 = 不改价">
            <Input
              value={priceIn}
              placeholder="0.27"
              inputMode="decimal"
              onChange={(e) => setPriceIn(e.target.value)}
            />
          </Field>
          <Field label="输出单价（$/Mtok）" hint="如 1.10；Jev 等可留空">
            <Input
              value={priceOut}
              placeholder="1.10"
              inputMode="decimal"
              onChange={(e) => setPriceOut(e.target.value)}
            />
          </Field>
        </div>
        {err && <p className="mt-3 text-[13px] text-[var(--e-danger)]">{err}</p>}
      </Dialog>

      {/* 删除确认弹窗 */}
      <Dialog
        open={confirmDel !== null}
        title="确认删除模型登记"
        description={`移除 "${confirmDel ? `${confirmDel.provider}/${confirmDel.name}` : ''}" 后，该模型仍可透传但不再计价与映射。`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmDel(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDel(null)}>
              取消
            </Button>
            <Button variant="destructive" onClick={confirmRemove}>
              删除模型
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">此操作不影响历史用量记账记录。</p>
      </Dialog>
    </div>
  )
}
