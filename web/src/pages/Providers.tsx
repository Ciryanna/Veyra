import { useCallback, useEffect, useMemo, useState } from 'react'
import { api, type ProviderInput, type ProviderRow } from '../api'
import { IconPlus, IconSearch } from '../components/icons'
import {
  Badge,
  Button,
  Dialog,
  EmptyState,
  Field,
  Input,
  Segmented,
  Select,
} from '../components/ui'
import { fmtTime } from '../lib/utils'

const EMPTY: ProviderInput = {
  name: '',
  kind: 'openai-compat',
  base_url: '',
  api_key: '',
  region: 'domestic',
}

export default function Providers({
  onError,
  onNotify,
}: {
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [rows, setRows] = useState<ProviderRow[]>([])
  const [query, setQuery] = useState('')
  const [regionFilter, setRegionFilter] = useState<'all' | 'domestic' | 'overseas'>('all')

  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState(false)
  const [form, setForm] = useState<ProviderInput>(EMPTY)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)

  const [confirmDel, setConfirmDel] = useState<ProviderRow | null>(null)

  const load = useCallback(async () => {
    try {
      setRows(await api<ProviderRow[]>('GET', '/admin/api/providers'))
    } catch (e) {
      onError(e)
    }
  }, [onError])

  useEffect(() => {
    load()
  }, [load])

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

  function openCreate() {
    setEditing(false)
    setForm(EMPTY)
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

  async function save() {
    setErr('')
    if (!form.name.trim() || !form.base_url.trim()) {
      setErr('名称与 Base URL 必填')
      return
    }
    setBusy(true)
    try {
      await api('PUT', '/admin/api/providers', form)
      setModalOpen(false)
      onNotify(editing ? `已更新上游 ${form.name}` : `已登记上游 ${form.name}`)
      await load()
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  async function toggle(p: ProviderRow) {
    try {
      await api('PATCH', '/admin/api/providers/enabled', { name: p.name, enabled: !p.enabled })
      onNotify(`${p.name} 已${p.enabled ? '禁用' : '启用'}`)
      await load()
    } catch (e) {
      onError(e)
    }
  }

  async function confirmRemove() {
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

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-[22px] font-semibold leading-tight text-[var(--e-text)]">
              Providers
            </h1>
            <Badge tone="primary">{rows.length}</Badge>
          </div>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            管理 BYOK 上游地址、协议类型与国内外级联区域；真实密钥仅存于对应节点数据库
          </p>
        </div>

        <Button onClick={openCreate}>
          <IconPlus size={16} />
          <span>登记上游</span>
        </Button>
      </div>

      {/* 筛选栏 */}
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
          description="先登记至少一个上游服务（如 deepseek、openai、anthropic 或 gemini），客户端即可通过 name/model 路由发起调用。"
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
                  <th>Base URL</th>
                  <th>API Key</th>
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
                  filtered.map((p) => (
                    <tr key={p.name}>
                      <td className="font-mono font-semibold text-[var(--e-text)]">{p.name}</td>
                      <td>
                        <Badge tone="outline">{p.kind}</Badge>
                      </td>
                      <td>
                        <Badge tone={p.region === 'overseas' ? 'accent' : 'outline'}>
                          {p.region === 'overseas' ? '国外' : '国内'}
                        </Badge>
                      </td>
                      <td
                        className="max-w-[260px] truncate font-mono text-[13px] text-[var(--e-muted)]"
                        title={p.base_url}
                      >
                        {p.base_url}
                      </td>
                      <td className="font-mono text-[12px] text-[var(--e-muted)]">
                        {p.api_key_masked}
                      </td>
                      <td>
                        <Badge tone={p.enabled ? 'success' : 'warning'}>
                          {p.enabled ? '启用' : '禁用'}
                        </Badge>
                      </td>
                      <td className="num">
                        <div className="inline-flex items-center gap-1">
                          <Button size="sm" variant="ghost" onClick={() => openEdit(p)}>
                            编辑
                          </Button>
                          <Button size="sm" variant="ghost" onClick={() => toggle(p)}>
                            {p.enabled ? '禁用' : '启用'}
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            className="text-[var(--e-danger)]"
                            onClick={() => setConfirmDel(p)}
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
          <p className="text-[12px] text-[var(--e-muted)]">
            最近更新：{fmtTime(Math.max(...rows.map((r) => r.updated_at)))}
          </p>
        </>
      )}

      {/* 登记 / 编辑弹窗 */}
      <Dialog
        open={modalOpen}
        title={editing ? `编辑上游：${form.name}` : '登记新上游'}
        description={
          editing
            ? '修改连接地址、协议或区域；API Key 留空则保持原有密钥不变。'
            : '名称同时作为路由前缀（如 deepseek/deepseek-chat）。'
        }
        onClose={() => setModalOpen(false)}
        footer={
          <>
            <Button variant="outline" onClick={() => setModalOpen(false)}>
              取消
            </Button>
            <Button onClick={save} disabled={busy}>
              {busy ? '保存中…' : editing ? '保存修改' : '登记上游'}
            </Button>
          </>
        }
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="名称（路由前缀）" hint="请求 model 写作 name/model">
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

      {/* 删除确认弹窗 */}
      <Dialog
        open={confirmDel !== null}
        title="确认删除上游"
        description={`删除 "${confirmDel?.name ?? ''}" 将一并移除其下全部模型登记，已关联路由会立即返回 404。`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmDel(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDel(null)}>
              取消
            </Button>
            <Button variant="destructive" onClick={confirmRemove}>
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
