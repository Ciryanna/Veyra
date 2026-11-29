import { useCallback, useEffect, useMemo, useState } from 'react'
import { api, listNodes, type ModelRow, type NodeRow, type ProviderInput, type ProviderRow } from '../api'
import { IconChevronRight, IconPlus, IconSearch, IconShield } from '../components/icons'
import {
  Alert,
  Badge,
  Button,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Input,
  Segmented,
  Select,
} from '../components/ui'
import { cn, fmtPrice, fmtTime } from '../lib/utils'

const EMPTY_PROVIDER: ProviderInput = {
  name: '',
  kind: 'openai-compat',
  base_url: '',
  api_key: '',
  region: 'domestic',
  node_id: 'node-1',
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
  const [nodes, setNodes] = useState<NodeRow[]>([])
  const [query, setQuery] = useState('')
  const [nodeFilter, setNodeFilter] = useState<string>('all')

  // 右侧抽屉状态：新建上游 或 查看/编辑已有上游（含白名单模型 + 基础配置双页签）
  const [drawerMode, setDrawerMode] = useState<'closed' | 'create' | 'detail'>('closed')
  const [selectedName, setSelectedName] = useState<string | null>(null)
  const [detailTab, setDetailTab] = useState<'whitelist' | 'config'>('whitelist')

  // Provider 表单
  const [form, setForm] = useState<ProviderInput>(EMPTY_PROVIDER)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [confirmDel, setConfirmDel] = useState<ProviderRow | null>(null)

  // 白名单模型表单
  const [mName, setMName] = useState('')
  const [mUpstream, setMUpstream] = useState('')
  const [mPriceIn, setMPriceIn] = useState('')
  const [mPriceOut, setMPriceOut] = useState('')
  const [mEditing, setMEditing] = useState(false)
  const [mErr, setMErr] = useState('')
  const [mBusy, setMBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      const [ps, ms, ns] = await Promise.all([
        api<ProviderRow[]>('GET', '/admin/api/providers'),
        api<ModelRow[]>('GET', '/admin/api/models'),
        listNodes(),
      ])
      setRows(ps)
      setModels(ms)
      setNodes(ns)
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
      const nid = p.node_id || 'node-1'
      if (nodeFilter !== 'all' && nid !== nodeFilter) return false
      if (q && !p.name.toLowerCase().includes(q) && !p.base_url.toLowerCase().includes(q)) {
        return false
      }
      return true
    })
  }, [rows, query, nodeFilter])

  const selectedProvider = useMemo(
    () => (selectedName ? (rows.find((r) => r.name === selectedName) ?? null) : null),
    [rows, selectedName],
  )

  const wlModels = useMemo(
    () => (selectedProvider ? (modelsByProvider.get(selectedProvider.name) ?? []) : []),
    [selectedProvider, modelsByProvider],
  )

  function closeDrawer() {
    setDrawerMode('closed')
    setSelectedName(null)
    setErr('')
    resetModelForm()
  }

  function openCreate() {
    setSelectedName(null)
    setForm(EMPTY_PROVIDER)
    setErr('')
    resetModelForm()
    setDrawerMode('create')
  }

  function openDetail(p: ProviderRow, tab: 'whitelist' | 'config' = 'whitelist') {
    setSelectedName(p.name)
    setDetailTab(tab)
    const nid = p.node_id || 'node-1'
    setForm({
      name: p.name,
      kind: p.kind,
      base_url: p.base_url,
      api_key: '',
      region: p.region,
      node_id: nid,
    })
    setErr('')
    resetModelForm()
    setDrawerMode('detail')
  }

  async function saveProvider() {
    setErr('')
    const trimmedName = form.name.trim()
    if (!trimmedName || !form.base_url.trim()) {
      setErr('名称与 Base URL 必填')
      return
    }
    const isCreate = drawerMode === 'create'
    setBusy(true)
    try {
      await api('PUT', '/admin/api/providers', {
        ...form,
        name: trimmedName,
        base_url: form.base_url.trim(),
      })
      await load()
      if (isCreate) {
        onNotify(`已登记上游 ${trimmedName}，请继续添加白名单模型`)
        setSelectedName(trimmedName)
        setDetailTab('whitelist')
        setForm({ ...form, name: trimmedName, api_key: '' })
        setDrawerMode('detail')
      } else {
        onNotify(`已保存上游 ${trimmedName} 的基础配置`)
        setForm((prev) => ({ ...prev, api_key: '' }))
      }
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
      if (selectedName === target.name) {
        closeDrawer()
      }
      await load()
    } catch (e) {
      onError(e)
    }
  }

  // ---- 白名单模型管理 ----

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
    if (!selectedProvider) return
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
        provider: selectedProvider.name,
        name: mName.trim(),
        upstream_model: mUpstream.trim(),
        price_in_per_mtok: inP,
        price_out_per_mtok: outP,
      })
      onNotify(
        mEditing
          ? `已更新白名单模型 ${selectedProvider.name}/${mName.trim()}`
          : `已加入白名单 ${selectedProvider.name}/${mName.trim()}`,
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
      if (mEditing && mName === m.name) {
        resetModelForm()
      }
      await load()
    } catch (e) {
      onError(e)
    }
  }

  const isDetailOpen = drawerMode === 'detail' && selectedProvider !== null
  const isCreateOpen = drawerMode === 'create'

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
            管理 BYOK 上游凭证、出站节点分配与每个 Provider 严格允许调用的模型白名单；点击任意行在右侧展开编辑
          </p>
        </div>

        <Button onClick={openCreate}>
          <IconPlus size={16} />
          <span>登记上游</span>
        </Button>
      </div>

      <Alert tone="info">
        严格白名单已开启：直连 <code className="font-mono">provider/model</code> 或路由转发均<strong>仅放行白名单中启用中的模型</strong>，未登记模型一律返回{' '}
        <code className="font-mono">403 model_not_allowed</code>。点击任意上游行即可从右侧拉出白名单与配置抽屉。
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
          <Segmented<string>
            value={nodeFilter}
            onChange={setNodeFilter}
            options={[
              { value: 'all', label: '全部节点' },
              ...nodes.map((n) => ({ value: n.id, label: n.name })),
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
                  <th>协议</th>
                  <th>出站节点</th>
                  <th>白名单模型</th>
                  <th>Base URL</th>
                  <th>状态</th>
                  <th className="num">操作</th>
                </tr>
              </thead>
              <tbody>
                {filtered.length === 0 ? (
                  <tr>
                    <td colSpan={7} className="py-10 text-center text-[14px] text-[var(--e-muted)]">
                      没有匹配当前筛选条件的上游
                    </td>
                  </tr>
                ) : (
                  filtered.map((p) => {
                    const pModels = modelsByProvider.get(p.name) ?? []
                    const enabledCount = pModels.filter((m) => m.enabled).length
                    const active = isDetailOpen && selectedProvider?.name === p.name
                    return (
                      <tr
                        key={p.name}
                        onClick={() => openDetail(p, 'whitelist')}
                        className={cn('cursor-pointer', active && 'is-active')}
                      >
                        <td className="whitespace-nowrap font-mono font-semibold text-[var(--e-text)]">
                          {p.name}
                        </td>
                        <td className="whitespace-nowrap">
                          <Badge tone="outline">{p.kind}</Badge>
                        </td>
                        <td className="whitespace-nowrap">
                          <Badge tone={(p.node_id || 'node-1') === 'node-1' ? 'primary' : 'accent'}>
                            {p.node_name || p.node_id || 'node-1'}
                          </Badge>
                        </td>
                        <td className="whitespace-nowrap">
                          <Badge tone={enabledCount > 0 ? 'primary' : 'warning'}>
                            {enabledCount}/{pModels.length} 模型
                          </Badge>
                        </td>
                        <td
                          className="max-w-[150px] truncate font-mono text-[13px] text-[var(--e-muted)]"
                          title={p.base_url}
                        >
                          {p.base_url}
                        </td>
                        <td className="whitespace-nowrap">
                          <Badge tone={p.enabled ? 'success' : 'warning'}>
                            {p.enabled ? '启用' : '禁用'}
                          </Badge>
                        </td>
                        <td
                          className="num whitespace-nowrap"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <div className="inline-flex items-center gap-1">
                            <Button
                              size="sm"
                              variant="ghost"
                              className="gap-1 px-2"
                              onClick={() => openDetail(p, 'whitelist')}
                            >
                              <IconShield size={14} />
                              <span>白名单</span>
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              className="gap-0.5 px-2"
                              onClick={() => openDetail(p, 'config')}
                            >
                              <span>配置</span>
                              <IconChevronRight size={14} className="text-[var(--e-muted)]" />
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

      {/* 右侧抽屉：登记新上游 / 编辑已有上游（含白名单模型 & 基础配置双页签） */}
      <Drawer
        open={isCreateOpen || isDetailOpen}
        title={isCreateOpen ? '登记新上游' : `上游配置：${selectedProvider?.name ?? ''}`}
        description={
          isCreateOpen
            ? '名称同时作为直连路由前缀（如 deepseek/deepseek-chat），登记后可立即添加白名单模型。'
            : detailTab === 'whitelist'
              ? '只有处于「放行」状态的白名单模型才允许直连调用或加入虚拟路由。'
              : '修改上游连接地址、协议或出站节点；API Key 留空则保持原有密钥不变。'
        }
        width="max-w-[600px]"
        onClose={closeDrawer}
        headerExtra={
          isDetailOpen && selectedProvider ? (
            <div className="flex flex-wrap items-center justify-between gap-2">
              <Segmented<'whitelist' | 'config'>
                value={detailTab}
                onChange={setDetailTab}
                options={[
                  { value: 'whitelist', label: `白名单模型 (${wlModels.length})` },
                  { value: 'config', label: '基础配置' },
                ]}
              />
              <div className="flex items-center gap-1.5">
                <Badge tone="outline">{selectedProvider.kind}</Badge>
                <Badge tone={selectedProvider.enabled ? 'success' : 'warning'}>
                  {selectedProvider.enabled ? '启用中' : '已禁用'}
                </Badge>
              </div>
            </div>
          ) : undefined
        }
        footerLeft={
          isDetailOpen && selectedProvider ? (
            <>
              <Button
                size="sm"
                variant="outline"
                onClick={() => toggleProvider(selectedProvider)}
              >
                {selectedProvider.enabled ? '禁用上游' : '启用上游'}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                className="text-[var(--e-danger)]"
                onClick={() => setConfirmDel(selectedProvider)}
              >
                删除上游
              </Button>
            </>
          ) : undefined
        }
        footer={
          isCreateOpen || detailTab === 'config' ? (
            <>
              <Button variant="outline" onClick={closeDrawer}>
                取消
              </Button>
              <Button onClick={saveProvider} disabled={busy}>
                {busy ? '保存中…' : isCreateOpen ? '登记上游' : '保存修改'}
              </Button>
            </>
          ) : (
            <Button variant="outline" onClick={closeDrawer}>
              完成
            </Button>
          )
        }
      >
        {isDetailOpen && detailTab === 'whitelist' ? (
          <div className="flex flex-col gap-5">
            <div className="rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-4">
              <div className="mb-3 flex items-center justify-between">
                <span className="text-[13px] font-semibold text-[var(--e-text)]">
                  {mEditing ? `编辑模型：${mName}` : '新增白名单模型'}
                </span>
                {mEditing && (
                  <button
                    type="button"
                    onClick={resetModelForm}
                    className="text-[12px] text-[var(--e-primary)] hover:underline"
                  >
                    取消编辑
                  </button>
                )}
              </div>
              <div className="grid gap-3 sm:grid-cols-2">
                <Field label="对外模型名" hint="不含前缀，如 deepseek-chat">
                  <Input
                    value={mName}
                    disabled={mEditing}
                    placeholder="deepseek-chat"
                    onChange={(e) => setMName(e.target.value)}
                  />
                </Field>
                <Field label="上游模型名" hint="留空 = 与对外模型名一致">
                  <Input
                    value={mUpstream}
                    placeholder="默认同名"
                    onChange={(e) => setMUpstream(e.target.value)}
                  />
                </Field>
                <Field label="输入单价（$/Mtok）" hint="USD / 百万 token，如 0.27">
                  <Input
                    value={mPriceIn}
                    placeholder="0.27"
                    inputMode="decimal"
                    onChange={(e) => setMPriceIn(e.target.value)}
                  />
                </Field>
                <Field label="输出单价（$/Mtok）" hint="USD / 百万 token，如 1.10">
                  <Input
                    value={mPriceOut}
                    placeholder="1.10"
                    inputMode="decimal"
                    onChange={(e) => setMPriceOut(e.target.value)}
                  />
                </Field>
              </div>
              <div className="mt-3.5 flex items-center justify-between gap-2">
                <div className="text-[12px] text-[var(--e-danger)]">{mErr}</div>
                <Button size="sm" onClick={saveModel} disabled={mBusy}>
                  <IconPlus size={14} />
                  <span>{mEditing ? '保存模型' : '加入白名单'}</span>
                </Button>
              </div>
            </div>

            <div className="flex flex-col gap-2">
              <div className="flex items-center justify-between">
                <span className="text-[13px] font-semibold text-[var(--e-text)]">
                  已登记模型（{wlModels.length}）
                </span>
                <span className="text-[12px] text-[var(--e-muted)]">
                  单价单位：USD / 百万 token
                </span>
              </div>

              {wlModels.length === 0 ? (
                <div className="rounded-lg border border-dashed border-[var(--e-border)] py-8 text-center text-[13px] text-[var(--e-muted)]">
                  该 Provider 尚未添加任何白名单模型，当前无法被调用。请在上方添加至少一个模型。
                </div>
              ) : (
                <div className="flex flex-col gap-2">
                  {wlModels.map((m) => (
                    <div
                      key={m.name}
                      className={cn(
                        'flex flex-col gap-2 rounded-lg border border-[var(--e-border)] bg-[var(--e-surface)] p-3 transition-colors duration-150',
                        mEditing && mName === m.name && 'border-[var(--e-primary)] bg-[var(--e-primary-soft)]',
                      )}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="font-mono text-[14px] font-semibold text-[var(--e-primary)]">
                              {m.name}
                            </span>
                            <Badge tone={m.enabled ? 'success' : 'warning'}>
                              {m.enabled ? '放行' : '禁用'}
                            </Badge>
                          </div>
                          <div className="mt-0.5 truncate font-mono text-[12px] text-[var(--e-muted)]">
                            上游：{m.upstream_model}
                          </div>
                        </div>
                        <div className="flex shrink-0 items-center gap-0.5">
                          <Button
                            size="sm"
                            variant="ghost"
                            className="px-2"
                            onClick={() => startEditModel(m)}
                          >
                            编辑
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            className="px-2"
                            onClick={() => toggleModel(m)}
                          >
                            {m.enabled ? '禁用' : '放行'}
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            className="px-2 text-[var(--e-danger)]"
                            onClick={() => removeModel(m)}
                          >
                            移除
                          </Button>
                        </div>
                      </div>
                      <div className="flex items-center gap-4 border-t border-[var(--e-border)] pt-2 font-mono text-[12px] text-[var(--e-muted)]">
                        <span>输入：{fmtPrice(m.price_in_per_mtok)}</span>
                        <span>输出：{fmtPrice(m.price_out_per_mtok)}</span>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        ) : (
          <div className="flex flex-col gap-4">
            {isDetailOpen && selectedProvider && (
              <div className="flex items-center justify-between rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] px-3.5 py-2.5 text-[12px]">
                <span className="text-[var(--e-muted)]">当前保存的 Key</span>
                <span className="font-mono text-[var(--e-text)]">
                  {selectedProvider.api_key_masked}
                </span>
              </div>
            )}
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="名称（路由前缀）" hint="直连 model 写作 name/model">
                <Input
                  value={form.name}
                  disabled={!isCreateOpen}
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
              <Field label="出站节点" hint="该上游真实出站并发起 HTTP 请求的节点（直连本机或跨机 Mesh 中继）">
                <Select
                  value={form.node_id ?? 'node-1'}
                  onChange={(e) => {
                    const nid = e.target.value
                    setForm({
                      ...form,
                      node_id: nid,
                      region: nid === 'node-1' ? 'domestic' : 'overseas',
                    })
                  }}
                >
                  {nodes.length === 0 ? (
                    <option value="node-1">一号机（主机） (node-1)</option>
                  ) : (
                    nodes.map((n) => (
                      <option key={n.id} value={n.id}>
                        {n.name} ({n.id}){n.enabled ? '' : ' [已停用]'}
                      </option>
                    ))
                  )}
                </Select>
              </Field>
              <Field
                label="API Key"
                hint={!isCreateOpen ? '留空 = 保留原密钥' : '保存后仅展示前后脱敏位'}
              >
                <Input
                  type="password"
                  value={form.api_key}
                  placeholder={!isCreateOpen ? '（不修改请留空）' : 'sk-...'}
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
            {err && <p className="text-[13px] text-[var(--e-danger)]">{err}</p>}
          </div>
        )}
      </Drawer>

      {/* 删除 Provider 确认弹窗（高风险操作保持居中确认） */}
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
