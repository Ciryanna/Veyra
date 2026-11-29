import { useCallback, useEffect, useMemo, useState } from 'react'
import { api, type DimensionRow } from '../api'
import {
  IconChart,
  IconChevronRight,
  IconCopy,
  IconPlus,
  IconSearch,
} from '../components/icons'
import {
  Alert,
  Badge,
  Button,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Input,
} from '../components/ui'
import { cn, fmtTime } from '../lib/utils'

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
  onInspectDimensionUsage,
}: {
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
  onInspectDimensionUsage: (dimKey: string) => void
}) {
  const [rows, setRows] = useState<DimensionRow[]>([])
  const [query, setQuery] = useState('')

  // 右侧抽屉：登记 / 编辑维度
  const [drawerOpen, setDrawerOpen] = useState(false)
  const [editing, setEditing] = useState(false)
  const [dKey, setDKey] = useState('')
  const [dLabel, setDLabel] = useState('')
  const [dDesc, setDDesc] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [confirmDel, setConfirmDel] = useState<DimensionRow | null>(null)

  const load = useCallback(async () => {
    try {
      const ds = await api<DimensionRow[]>('GET', '/admin/api/dimensions')
      setRows(ds)
    } catch (e) {
      onError(e)
    }
  }, [onError])

  useEffect(() => {
    load()
  }, [load])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return rows
    return rows.filter(
      (d) =>
        d.key.toLowerCase().includes(q) ||
        d.label.toLowerCase().includes(q) ||
        d.header_name.toLowerCase().includes(q) ||
        d.description.toLowerCase().includes(q),
    )
  }, [rows, query])

  const activeRow = useMemo(
    () => (drawerOpen && editing ? (rows.find((r) => r.key === dKey) ?? null) : null),
    [drawerOpen, editing, rows, dKey],
  )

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
      await load()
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
      await api('DELETE', `/admin/api/dimensions?key=${encodeURIComponent(target.key)}`)
      if (drawerOpen && editing && dKey === target.key) {
        setDrawerOpen(false)
      }
      onNotify(`已删除统计维度 ${target.key}`)
      await load()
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

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-[22px] font-semibold leading-tight text-[var(--e-text)]">
              统计维度
            </h1>
            <Badge tone="primary">{rows.length}</Badge>
            <Badge tone="outline">{rows.filter((d) => d.enabled).length} 采集中</Badge>
          </div>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            预登记需要采集的自定义业务字段（如客户 user、功能 feature），点击任意行在右侧编辑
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
        （如 <code className="font-mono">X-Veyra-User: alice</code>），网关仅采集已登记且处于「采集中」的维度并写入用量统计与 CSV 导出；<strong>全部 X-Veyra-* 请求头在转发上游前自动剥离</strong>，绝不向上游厂商泄露。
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
              placeholder="搜索维度名、标识或请求头…"
              className="pl-9"
            />
          </div>
          <span className="text-[12px] text-[var(--e-muted)]">
            已登记维度会自动出现在「用量总览」切换栏与导出 CSV 中
          </span>
        </div>
      )}

      {rows.length === 0 ? (
        <EmptyState
          title="尚未登记任何自定义统计维度"
          description="例如登记 user（客户）或 feature（功能模块）后，业务端调用时附带 X-Veyra-User 请求头，即可在用量总览中自由按客户或功能切片分析成本。"
          action={
            <Button onClick={openCreate}>
              <IconPlus size={16} />
              <span>登记第一个维度</span>
            </Button>
          }
        />
      ) : (
        <>
          <div className="e-table-wrap">
            <table className="e-table">
              <thead>
                <tr>
                  <th>展示名称</th>
                  <th>字段标识</th>
                  <th>HTTP 请求头</th>
                  <th>状态</th>
                  <th>说明</th>
                  <th className="num">操作</th>
                </tr>
              </thead>
              <tbody>
                {filtered.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="py-10 text-center text-[14px] text-[var(--e-muted)]">
                      没有匹配当前搜索条件的维度
                    </td>
                  </tr>
                ) : (
                  filtered.map((d) => {
                    const active = drawerOpen && editing && dKey === d.key
                    return (
                      <tr
                        key={d.key}
                        onClick={() => openEdit(d)}
                        className={cn('cursor-pointer', active && 'is-active')}
                      >
                        <td className="whitespace-nowrap font-semibold text-[var(--e-text)]">
                          {d.label}
                        </td>
                        <td className="whitespace-nowrap">
                          <Badge tone="outline" className="font-mono">
                            {d.key}
                          </Badge>
                        </td>
                        <td
                          className="whitespace-nowrap"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <button
                            type="button"
                            onClick={() => copyText(d.header_name, `已复制请求头 ${d.header_name}`)}
                            title="点击复制请求头名称"
                            className="inline-flex items-center gap-1.5 rounded-md border border-[var(--e-border)] bg-[var(--e-bg)] px-2 py-0.5 font-mono text-[12px] text-[var(--e-primary)] transition-colors hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)]"
                          >
                            <span>{d.header_name}</span>
                            <IconCopy size={12} className="opacity-70" />
                          </button>
                        </td>
                        <td className="whitespace-nowrap">
                          <Badge tone={d.enabled ? 'success' : 'warning'}>
                            {d.enabled ? '采集中' : '已暂停'}
                          </Badge>
                        </td>
                        <td
                          className="max-w-[220px] truncate text-[13px] text-[var(--e-muted)]"
                          title={d.description}
                        >
                          {d.description || '—'}
                        </td>
                        <td
                          className="num whitespace-nowrap"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <div className="inline-flex items-center gap-0.5">
                            <Button
                              size="sm"
                              variant="ghost"
                              className="gap-1 px-2"
                              onClick={() => onInspectDimensionUsage(d.key)}
                            >
                              <IconChart size={13} />
                              <span>用量</span>
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              className="gap-0.5 px-2"
                              onClick={() => openEdit(d)}
                            >
                              <span>编辑</span>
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

      {/* 右侧抽屉：登记 / 编辑统计维度 */}
      <Drawer
        open={drawerOpen}
        title={editing ? `编辑维度：${activeRow?.label ?? dKey}` : '登记统计维度'}
        description="字段标识决定客户端使用的 X-Veyra-* 请求头名称；仅已登记且启用中的维度会被入库统计。"
        width="max-w-[500px]"
        onClose={() => setDrawerOpen(false)}
        headerExtra={
          activeRow ? (
            <div className="flex flex-wrap items-center gap-2 text-[12px]">
              <Badge tone={activeRow.enabled ? 'success' : 'warning'}>
                {activeRow.enabled ? '采集中' : '已暂停'}
              </Badge>
              <span className="font-mono text-[var(--e-primary)]">{activeRow.header_name}</span>
            </div>
          ) : undefined
        }
        footerLeft={
          activeRow ? (
            <>
              <Button size="sm" variant="outline" onClick={() => toggleDimension(activeRow)}>
                {activeRow.enabled ? '暂停采集' : '恢复采集'}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                className="text-[var(--e-danger)]"
                onClick={() => setConfirmDel(activeRow)}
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

          <Field label="展示名称" hint="显示在「用量总览」维度切换栏与占比分布标题中">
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
