import { useCallback, useEffect, useMemo, useState } from 'react'
import { api, type ModelRow, type ProviderInput, type ProviderRow } from '../api'
import { IconPlus, IconSearch, IconShield } from '../components/icons'
import {
  Alert,
  Badge,
  Button,
  Dialog,
  EmptyState,
  Field,
  Input,
  Segmented,
  Select,
} from '../components/ui'
import { fmtPrice, fmtTime } from '../lib/utils'

const EMPTY_PROVIDER: ProviderInput = {
  name: '',
  kind: 'openai-compat',
  base_url: '',
  api_key: '',
  region: 'domestic',
}

function parsePrice(s: string): number | null {
  if (!s.trim()) return 0
  const n = Number(s)
  if (!Number.isFinite(n) || n < 0) return null
  return n
}

export default function Providers({
  onError,
  onNotify,
}: {
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [rows, setRows] = useState<ProviderRow[]>([])
  const [models, setModels] = useState<ModelRow[]>([])
  const [query, setQuery] = useState('')
  const [regionFilter, setRegionFilter] = useState<'all' | 'domestic' | 'overseas'>('all')

  // Provider 登记/编辑弹窗
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState(false)
  const [form, setForm] = useState<ProviderInput>(EMPTY_PROVIDER)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [confirmDel, setConfirmDel] = useState<ProviderRow | null>(null)

  // Provider 白名单模型管理弹窗
  const [wlProvider, setWlProvider] = useState<ProviderRow | null>(null)
  const [mName, setMName] = useState('')
  const [mUpstream, setMUpstream] = useState('')
  const [mPriceIn, setMPriceIn] = useState('')
  const [mPriceOut, setMPriceOut] = useState('')
  const [mEditing, setMEditing] = useState(false)
  const [mErr, setMErr] = useState('')
  const [mBusy, setMBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      const [ps, ms] = await Promise.all([
        api<ProviderRow[]>('GET', '/admin/api/providers'),
        api<ModelRow[]>('GET', '/admin/api/models'),
      ])
      setRows(ps)
      setModels(ms)
    } catch (e) {
      onError(e)
    }
  }, [onError])

  useEffect(() => {
    load()
  }, [load])

  const modelsByProvider = useMemo(() => {
    const map = new Map<string, ModelRow[]>()
    for (const m of models) {
      const arr = map.get(m.provider) ?? []
      arr.push(m)
      map.set(m.provider, arr)
    }
    return map
  }, [models])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    return rows.filter((p) => {
      if (regionFilter !== 'all' && p.region !== regionFilter) return false
      if (q && !p.name.toLowerCase().includes(q) && !p.base_url.toLowerCase().includes(q)) {
        return false
      }
      return true
    })
  }, [rows, query, regionFilter])

  const wlModels = useMemo(
    () => (wlProvider ? (modelsByProvider.get(wlProvider.name) ?? []) : []),
    [wlProvider, modelsByProvider],
  )

  function openCreate() {
    setEditing(false)
    setForm(EMPTY_PROVIDER)
    setErr('')
    setModalOpen(true)
  }

  function openEdit(p: ProviderRow) {
    setEditing(true)
    setForm({
      name: p.name,
      kind: p.kind,
      base_url: p.base_url,
      api_key: '',
      region: p.region,
    })
    setErr('')
    setModalOpen(true)
  }

  async function saveProvider() {
    setErr('')
    if (!form.name.trim() || !form.base_url.trim()) {
      setErr('名称与 Base URL 必填')
      return
    }
    setBusy(true)
    try {
      await api('PUT', '/admin/api/providers', form)
      setModalOpen(false)
      onNotify(editing ? `已更新上游 ${form.name}` : `已登记上游 ${form.name}，请继续添加白名单模型`)
      await load()
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  async function toggleProvider(p: ProviderRow) {
    try {
      await api('PATCH', '/admin/api/providers/enabled', { name: p.name, enabled: !p.enabled })
      onNotify(`${p.name} 已${p.enabled ? '禁用' : '启用'}`)
      await load()
    } catch (e) {
      onError(e)
    }
  }

  async function confirmRemoveProvider() {
    if (!confirmDel) return
    const target = confirmDel
    setConfirmDel(null)
    try {
      await api('DELETE', `/admin/api/providers?name=${encodeURIComponent(target.name)}`)
      onNotify(`已删除上游 ${target.name}`)
      await load()
    } catch (e) {
      onError(e)
    }
  }

  // ---- 白名单模型管理 ----

  function openWhitelist(p: ProviderRow) {
    setWlProvider(p)
    resetModelForm()
  }

  function resetModelForm() {
    setMEditing(false)
    setMName('')
    setMUpstream('')
    setMPriceIn('')
    setMPriceOut('')
    setMErr('')
  }

  function startEditModel(m: ModelRow) {
    setMEditing(true)
    setMName(m.name)
    setMUpstream(m.upstream_model)
    setMPriceIn(m.price_in_per_mtok ? String(m.price_in_per_mtok) : '')
    setMPriceOut(m.price_out_per_mtok ? String(m.price_out_per_mtok) : '')
    setMErr('')
  }

  async function saveModel() {
    if (!wlProvider) return
    setMErr('')
    if (!mName.trim()) {
      setMErr('对外模型名必填')
      return
    }
    const inP = parsePrice(mPriceIn)
    const outP = parsePrice(mPriceOut)
    if (inP === null || outP === null) {
      setMErr('单价需为非负数字（USD / 百万 token）')
      return
    }
    setMBusy(true)
    try {
      await api('PUT', '/admin/api/models', {
        provider: wlProvider.name,
        name: mName.trim(),
        upstream_model: mUpstream.trim(),
        price_in_per_mtok: inP,
        price_out_per_mtok: outP,
      })
      onNotify(
        mEditing
          ? `已更新白名单模型 ${wlProvider.name}/${mName.trim()}`
          : `已加入白名单 ${wlProvider.name}/${mName.trim()}`,
      )
      resetModelForm()
      await load()
    } catch (e) {
      setMErr(e instanceof Error ? e.message : String(e))
    } finally {
      setMBusy(false)
    }
  }

  async function toggleModel(m: ModelRow) {
    try {
      await api('PATCH', '/admin/api/models/enabled', {
        provider: m.provider,
        name: m.name,
        enabled: !m.enabled,
      })
      onNotify(`${m.provider}/${m.name} 已${m.enabled ? '禁用' : '放行'}`)
      await load()
    } catch (e) {
      onError(e)
    }
  }

  async function removeModel(m: ModelRow) {
    try {
      await api(
        'DELETE',
        `/admin/api/models?provider=${encodeURIComponent(m.provider)}&name=${encodeURIComponent(m.name)}`,
      )
      onNotify(`已从白名单移除 ${m.provider}/${m.name}`)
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
              Providers
            </h1>
            <Badge tone="primary">{rows.length}</Badge>
            <Badge tone="outline">{models.filter((m) => m.enabled).length} 白名单模型</Badge>
          </div>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            管理 BYOK 上游凭证、区域与每个 Provider 严格允许调用的模型白名单及单价
          </p>
        </div>

        <Button onClick={openCreate}>
          <IconPlus size={16} />
          <span>登记上游</span>
        </Button>
      </div>

      <Alert tone="info">
        严格白名单已开启：直连 <code className="font-mono">provider/model</code> 或路由转发均<strong>仅放行白名单中启用中的模型</strong>，未登记模型一律返回{' '}
        <code className="font-mono">403 model_not_allowed</code>。点击各行「白名单」即可增删模型与配置单价。
      </Alert>

      {rows.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="relative w-full max-w-xs">
            <IconSearch
              size={15}
              className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-[var(--e-muted)]"
            />
            <Input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="按名称或 Base URL 搜索…"
              className="pl-9"
            />
          </div>
          <Segmented<'all' | 'domestic' | 'overseas'>
            value={regionFilter}
            onChange={setRegionFilter}
            options={[
              { value: 'all', label: '全部区域' },
              { value: 'domestic', label: '国内直连' },
              { value: 'overseas', label: '国外出口' },
            ]}
          />
        </div>
      )}

      {rows.length === 0 ? (
        <EmptyState
          title="尚未登记任何上游 Provider"
          description="先登记上游服务并配置允许调用的白名单模型，即可直接调用或组合成虚拟路由。"
          action={
            <Button onClick={openCreate}>
              <IconPlus size={16} />
              <span>登记第一个上游</span>
            </Button>
          }
        />
      ) : (
        <>
          <div className="e-table-wrap">
            <table className="e-table">
              <thead>
                <tr>
                  <th>名称</th>
                  <th>协议类型</th>
                  <th>区域</th>
                  <th>白名单模型</th>
                  <th>Base URL</th>
                  <th>Key</th>
                  <th>状态</th>
                  <th className="num">操作</th>
                </tr>
              </thead>
              <tbody>
                {filtered.length === 0 ? (
                  <tr>
                    <td colSpan={8} className="py-10 text-center text-[14px] text-[var(--e-muted)]">
                      没有匹配当前筛选条件的上游
                    </td>
                  </tr>
                ) : (
                  filtered.map((p) => {
                    const pModels = modelsByProvider.get(p.name) ?? []
                    const enabledCount = pModels.filter((m) => m.enabled).length
                    return (
                      <tr key={p.name}>
                        <td className="whitespace-nowrap font-mono font-semibold text-[var(--e-text)]">
                          {p.name}
                        </td>
                        <td>
                          <Badge tone="outline">{p.kind}</Badge>
                        </td>
                        <td>
                          <Badge tone={p.region === 'overseas' ? 'accent' : 'outline'}>
                            {p.region === 'overseas' ? '国外' : '国内'}
                          </Badge>
                        </td>
                        <td className="whitespace-nowrap">
                          <button
                            type="button"
                            onClick={() => openWhitelist(p)}
                            className="inline-flex items-center gap-1.5 rounded-full transition-colors hover:opacity-80"
                          >
                            <Badge tone={enabledCount > 0 ? 'primary' : 'warning'}>
                              {enabledCount}/{pModels.length} 模型
                            </Badge>
                          </button>
                        </td>
                        <td
                          className="max-w-[160px] truncate font-mono text-[13px] text-[var(--e-muted)]"
                          title={p.base_url}
                        >
                          {p.base_url}
                        </td>
                        <td className="whitespace-nowrap font-mono text-[12px] text-[var(--e-muted)]">
                          {p.api_key_masked}
                        </td>
                        <td>
                          <Badge tone={p.enabled ? 'success' : 'warning'}>
                            {p.enabled ? '启用' : '禁用'}
                          </Badge>
                        </td>
                        <td className="num whitespace-nowrap">
                          <div className="inline-flex items-center gap-0.5">
                            <Button
                              size="sm"
                              variant="ghost"
                              className="gap-1 px-2"
                              onClick={() => openWhitelist(p)}
                            >
                              <IconShield size={14} />
                              <span>白名单</span>
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              className="px-2"
                              onClick={() => openEdit(p)}
                            >
                              编辑
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              className="px-2"
                              onClick={() => toggleProvider(p)}
                            >
                              {p.enabled ? '禁用' : '启用'}
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              className="px-2 text-[var(--e-danger)]"
                              onClick={() => setConfirmDel(p)}
                            >
                              删除
                            </Button>
                          </div>
                        </td>
                      </tr>
                    )
                  })
                )}
              </tbody>
            </table>
          </div>
          <p className="text-[12px] text-[var(--e-muted)]">
            最近更新：{fmtTime(Math.max(...rows.map((r) => r.updated_at)))}
          </p>
        </>
      )}

      {/* 白名单模型管理弹窗 */}
      <Dialog
        open={wlProvider !== null}
        title={`白名单模型：${wlProvider?.name ?? ''}`}
        description="只有在此列表且处于「放行」状态的模型才允许调用或加入路由。价格单位为 USD / 百万 token（留空 = 不改价）。"
        maxWidth="max-w-3xl"
        onClose={() => setWlProvider(null)}
        footer={
          <Button variant="outline" onClick={() => setWlProvider(null)}>
            完成
          </Button>
        }
      >
        <div className="flex flex-col gap-4">
          <div className="rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-3.5">
            <div className="grid gap-3 sm:grid-cols-4">
              <Field label="对外模型名" hint="不含前缀">
                <Input
                  value={mName}
                  disabled={mEditing}
                  placeholder="deepseek-chat"
                  onChange={(e) => setMName(e.target.value)}
                />
              </Field>
              <Field label="上游模型名" hint="留空 = 同名">
                <Input
                  value={mUpstream}
                  placeholder="默认同名"
                  onChange={(e) => setMUpstream(e.target.value)}
                />
              </Field>
              <Field label="输入 $/Mtok" hint="如 0.27">
                <Input
                  value={mPriceIn}
                  placeholder="0.27"
                  inputMode="decimal"
                  onChange={(e) => setMPriceIn(e.target.value)}
                />
              </Field>
              <Field label="输出 $/Mtok" hint="如 1.10">
                <Input
                  value={mPriceOut}
                  placeholder="1.10"
                  inputMode="decimal"
                  onChange={(e) => setMPriceOut(e.target.value)}
                />
              </Field>
            </div>
            <div className="mt-3 flex items-center justify-between gap-2">
              <div className="text-[12px] text-[var(--e-danger)]">{mErr}</div>
              <div className="flex items-center gap-2">
                {mEditing && (
                  <Button size="sm" variant="ghost" onClick={resetModelForm}>
                    取消编辑
                  </Button>
                )}
                <Button size="sm" onClick={saveModel} disabled={mBusy}>
                  <IconPlus size={14} />
                  <span>{mEditing ? '保存模型' : '加入白名单'}</span>
                </Button>
              </div>
            </div>
          </div>

          {wlModels.length === 0 ? (
            <div className="rounded-lg border border-dashed border-[var(--e-border)] py-8 text-center text-[13px] text-[var(--e-muted)]">
              该 Provider 尚未添加任何白名单模型，当前无法被调用。请在上方添加至少一个模型。
            </div>
          ) : (
            <div className="e-table-wrap max-h-[320px] overflow-y-auto">
              <table className="e-table">
                <thead>
                  <tr>
                    <th>模型名</th>
                    <th>上游名</th>
                    <th className="num">输入 $/M</th>
                    <th className="num">输出 $/M</th>
                    <th>状态</th>
                    <th className="num">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {wlModels.map((m) => (
                    <tr key={m.name}>
                      <td className="whitespace-nowrap font-mono text-[13px] font-medium text-[var(--e-primary)]">
                        {m.name}
                      </td>
                      <td className="whitespace-nowrap font-mono text-[12px] text-[var(--e-muted)]">
                        {m.upstream_model}
                      </td>
                      <td className="num font-mono text-[13px]">{fmtPrice(m.price_in_per_mtok)}</td>
                      <td className="num font-mono text-[13px]">{fmtPrice(m.price_out_per_mtok)}</td>
                      <td>
                        <Badge tone={m.enabled ? 'success' : 'warning'}>
                          {m.enabled ? '放行' : '禁用'}
                        </Badge>
                      </td>
                      <td className="num whitespace-nowrap">
                        <div className="inline-flex items-center gap-1">
                          <Button size="sm" variant="ghost" onClick={() => startEditModel(m)}>
                            编辑
                          </Button>
                          <Button size="sm" variant="ghost" onClick={() => toggleModel(m)}>
                            {m.enabled ? '禁用' : '放行'}
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            className="text-[var(--e-danger)]"
                            onClick={() => removeModel(m)}
                          >
                            移除
                          </Button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </Dialog>

      {/* 登记 / 编辑 Provider 弹窗 */}
      <Dialog
        open={modalOpen}
        title={editing ? `编辑上游：${form.name}` : '登记新上游'}
        description={
          editing
            ? '修改连接地址、协议或区域；API Key 留空则保持原有密钥不变。'
            : '名称同时作为直连路由前缀（如 deepseek/deepseek-chat）。登记后请在白名单中添加允许调用的模型。'
        }
        onClose={() => setModalOpen(false)}
        footer={
          <>
            <Button variant="outline" onClick={() => setModalOpen(false)}>
              取消
            </Button>
            <Button onClick={saveProvider} disabled={busy}>
              {busy ? '保存中…' : editing ? '保存修改' : '登记上游'}
            </Button>
          </>
        }
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="名称（路由前缀）" hint="直连 model 写作 name/model">
            <Input
              value={form.name}
              disabled={editing}
              placeholder="deepseek"
              onChange={(e) => setForm({ ...form, name: e.target.value })}
            />
          </Field>
          <Field label="协议类型">
            <Select
              value={form.kind}
              onChange={(e) => setForm({ ...form, kind: e.target.value })}
            >
              <option value="openai-compat">openai-compat</option>
              <option value="anthropic">anthropic (/v1/messages)</option>
              <option value="gemini">gemini (原生 / Decisions)</option>
              <option value="systemone">systemone (TypeSafe Jev)</option>
            </Select>
          </Field>
          <Field label="区域" hint="primary 模式下国外上游经 egress 转发">
            <Select
              value={form.region}
              onChange={(e) => setForm({ ...form, region: e.target.value })}
            >
              <option value="domestic">国内（直连）</option>
              <option value="overseas">国外（可级联出口）</option>
            </Select>
          </Field>
          <Field
            label="API Key"
            hint={editing ? '留空 = 保留原密钥' : '保存后仅展示前后脱敏位'}
          >
            <Input
              type="password"
              value={form.api_key}
              placeholder={editing ? '（不修改请留空）' : 'sk-...'}
              onChange={(e) => setForm({ ...form, api_key: e.target.value })}
            />
          </Field>
          <div className="sm:col-span-2">
            <Field
              label="Base URL"
              hint="与对应 SDK 的 base_url 一致：OpenAI/Anthropic 含 /v1，Gemini 含 /v1beta"
            >
              <Input
                value={form.base_url}
                placeholder="https://api.deepseek.com/v1"
                onChange={(e) => setForm({ ...form, base_url: e.target.value })}
              />
            </Field>
          </div>
        </div>
        {err && <p className="mt-3 text-[13px] text-[var(--e-danger)]">{err}</p>}
      </Dialog>

      {/* 删除 Provider 确认弹窗 */}
      <Dialog
        open={confirmDel !== null}
        title="确认删除上游"
        description={`删除 "${confirmDel?.name ?? ''}" 将一并移除其白名单模型与关联路由目标。`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmDel(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDel(null)}>
              取消
            </Button>
            <Button variant="destructive" onClick={confirmRemoveProvider}>
              删除上游
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">
          历史用量记账仍会保留在数据库中，不会受删除影响。
        </p>
      </Dialog>
    </div>
  )
}
