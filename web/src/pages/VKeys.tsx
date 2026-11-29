import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  api,
  type BudgetPeriod,
  type VKeyCreated,
  type VKeyRow,
} from '../api'
import { IconCheck, IconCopy, IconPlus, IconSearch, IconSliders } from '../components/icons'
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
import { fmtTime, fmtUSD } from '../lib/utils'

const PERIOD_LABELS: Record<BudgetPeriod, string> = {
  monthly: '每月',
  daily: '每日',
  total: '累计',
}

function parseNonNegNumber(s: string): number | null {
  if (!s.trim()) return 0
  const n = Number(s)
  if (!Number.isFinite(n) || n < 0) return null
  return n
}

function parseNonNegInt(s: string): number | null {
  if (!s.trim()) return 0
  const n = Number(s)
  if (!Number.isInteger(n) || n < 0) return null
  return n
}

export default function VKeys({
  onError,
  onNotify,
}: {
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [rows, setRows] = useState<VKeyRow[]>([])
  const [query, setQuery] = useState('')
  const [created, setCreated] = useState<VKeyCreated | null>(null)
  const [copied, setCopied] = useState(false)

  // 签发弹窗状态
  const [createOpen, setCreateOpen] = useState(false)
  const [app, setApp] = useState('')
  const [budgetStr, setBudgetStr] = useState('')
  const [period, setPeriod] = useState<BudgetPeriod>('monthly')
  const [rpmStr, setRpmStr] = useState('')
  const [createErr, setCreateErr] = useState('')
  const [busy, setBusy] = useState(false)

  // 编辑限额弹窗状态
  const [limitTarget, setLimitTarget] = useState<VKeyRow | null>(null)
  const [editBudget, setEditBudget] = useState('')
  const [editPeriod, setEditPeriod] = useState<BudgetPeriod>('monthly')
  const [editRpm, setEditRpm] = useState('')
  const [limitErr, setLimitErr] = useState('')

  // 删除确认状态
  const [confirmDel, setConfirmDel] = useState<VKeyRow | null>(null)

  const load = useCallback(async () => {
    try {
      setRows(await api<VKeyRow[]>('GET', '/admin/api/vkeys'))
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
      (v) =>
        v.app_name.toLowerCase().includes(q) ||
        v.key_prefix.toLowerCase().includes(q),
    )
  }, [rows, query])

  function openCreate() {
    setApp('')
    setBudgetStr('')
    setPeriod('monthly')
    setRpmStr('')
    setCreateErr('')
    setCreateOpen(true)
  }

  async function submitCreate() {
    setCreateErr('')
    if (!app.trim()) {
      setCreateErr('应用名必填')
      return
    }
    const b = parseNonNegNumber(budgetStr)
    const r = parseNonNegInt(rpmStr)
    if (b === null) {
      setCreateErr('预算上限需为非负数字（美元）')
      return
    }
    if (r === null) {
      setCreateErr('RPM 限流需为非负整数')
      return
    }
    setBusy(true)
    try {
      const c = await api<VKeyCreated>('POST', '/admin/api/vkeys', {
        app_name: app.trim(),
        budget_usd: b,
        budget_period: period,
        rpm_limit: r,
      })
      setCreated(c)
      setCopied(false)
      setCreateOpen(false)
      onNotify(`已为 ${c.app_name} 签发虚拟 Key`)
      await load()
    } catch (e) {
      setCreateErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  function openLimitEdit(v: VKeyRow) {
    setLimitTarget(v)
    setEditBudget(v.budget_usd > 0 ? String(v.budget_usd) : '')
    setEditPeriod(v.budget_period || 'monthly')
    setEditRpm(v.rpm_limit > 0 ? String(v.rpm_limit) : '')
    setLimitErr('')
  }

  async function submitLimits() {
    if (!limitTarget) return
    setLimitErr('')
    const b = parseNonNegNumber(editBudget)
    const r = parseNonNegInt(editRpm)
    if (b === null) {
      setLimitErr('预算上限需为非负数字（0 或留空表示不限）')
      return
    }
    if (r === null) {
      setLimitErr('RPM 限流需为非负整数（0 或留空表示不限）')
      return
    }
    setBusy(true)
    try {
      await api('PATCH', '/admin/api/vkeys/limits', {
        app_name: limitTarget.app_name,
        budget_usd: b,
        budget_period: editPeriod,
        rpm_limit: r,
      })
      onNotify(`已更新 ${limitTarget.app_name} 的预算与速率策略`)
      setLimitTarget(null)
      await load()
    } catch (e) {
      setLimitErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  async function toggle(v: VKeyRow) {
    try {
      await api('PATCH', '/admin/api/vkeys/enabled', { app_name: v.app_name, enabled: !v.enabled })
      onNotify(`${v.app_name} 已${v.enabled ? '禁用' : '启用'}`)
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
      await api('DELETE', `/admin/api/vkeys?app=${encodeURIComponent(target.app_name)}`)
      onNotify(`已删除应用 ${target.app_name} 的虚拟 Key`)
      await load()
    } catch (e) {
      onError(e)
    }
  }

  async function copyCreatedKey() {
    if (!created) return
    try {
      await navigator.clipboard.writeText(created.key)
      setCopied(true)
      onNotify('明文 Key 已复制到剪贴板')
    } catch {
      onError(new Error('剪贴板写入失败，请手动选中复制'))
    }
  }

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-[22px] font-semibold leading-tight text-[var(--e-text)]">
              虚拟 Key
            </h1>
            <Badge tone="primary">{rows.length}</Badge>
          </div>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            按应用隔离凭证、设置周期预算与 RPM 限流；数据库仅存 SHA-256 哈希
          </p>
        </div>

        <Button onClick={openCreate}>
          <IconPlus size={16} />
          <span>签发虚拟 Key</span>
        </Button>
      </div>

      {/* 一次性明文 Key 展示条 */}
      {created && (
        <Alert
          tone="success"
          title={`已为 "${created.app_name}" 签发新 Key —— 明文仅显示这一次`}
        >
          <div className="mt-2 flex flex-col gap-3">
            <code className="block break-all rounded-md border border-[var(--e-border)] bg-[var(--e-surface)] px-3 py-2.5 font-mono text-[13px] text-[var(--e-text)]">
              {created.key}
            </code>
            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" variant="outline" onClick={copyCreatedKey}>
                {copied ? <IconCheck size={14} /> : <IconCopy size={14} />}
                <span>{copied ? '已复制' : '复制 Key'}</span>
              </Button>
              <Button size="sm" variant="ghost" onClick={() => setCreated(null)}>
                我已保存，关闭
              </Button>
            </div>
          </div>
        </Alert>
      )}

      {rows.length > 0 && (
        <div className="relative w-full max-w-xs">
          <IconSearch
            size={15}
            className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-[var(--e-muted)]"
          />
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索应用名或前缀…"
            className="pl-9"
          />
        </div>
      )}

      {rows.length === 0 ? (
        <EmptyState
          title="尚未签发任何虚拟 Key"
          description="为每个调用网关的应用签发独立虚拟 Key，方便按应用统计用量、控制周期预算与每分钟速率。"
          action={
            <Button onClick={openCreate}>
              <IconPlus size={16} />
              <span>签发第一个虚拟 Key</span>
            </Button>
          }
        />
      ) : (
        <div className="e-table-wrap">
          <table className="e-table">
            <thead>
              <tr>
                <th>应用名</th>
                <th>Key 前缀</th>
                <th>状态</th>
                <th>预算上限</th>
                <th>速率上限</th>
                <th>最后使用</th>
                <th className="num">操作</th>
              </tr>
            </thead>
            <tbody>
              {filtered.length === 0 ? (
                <tr>
                  <td colSpan={7} className="py-10 text-center text-[14px] text-[var(--e-muted)]">
                    没有匹配的虚拟 Key
                  </td>
                </tr>
              ) : (
                filtered.map((v) => (
                  <tr key={v.app_name}>
                    <td className="font-medium text-[var(--e-text)]">{v.app_name}</td>
                    <td className="font-mono text-[12px] text-[var(--e-muted)]">
                      {v.key_prefix}…
                    </td>
                    <td>
                      <Badge tone={v.enabled ? 'success' : 'warning'}>
                        {v.enabled ? '启用' : '禁用'}
                      </Badge>
                    </td>
                    <td className="font-mono text-[13px]">
                      {v.budget_usd > 0 ? (
                        <span className="text-[var(--e-text)]">
                          {fmtUSD(v.budget_usd)}{' '}
                          <span className="text-[12px] text-[var(--e-muted)]">
                            / {PERIOD_LABELS[v.budget_period] ?? v.budget_period}
                          </span>
                        </span>
                      ) : (
                        <span className="text-[var(--e-muted)]">不限</span>
                      )}
                    </td>
                    <td className="font-mono text-[13px]">
                      {v.rpm_limit > 0 ? (
                        <Badge tone="accent">{v.rpm_limit} RPM</Badge>
                      ) : (
                        <span className="text-[var(--e-muted)]">不限</span>
                      )}
                    </td>
                    <td className="text-[13px] text-[var(--e-muted)]">
                      {fmtTime(v.last_used_at)}
                    </td>
                    <td className="num">
                      <div className="inline-flex items-center gap-1">
                        <Button size="sm" variant="ghost" onClick={() => openLimitEdit(v)}>
                          <IconSliders size={14} />
                          <span>限额</span>
                        </Button>
                        <Button size="sm" variant="ghost" onClick={() => toggle(v)}>
                          {v.enabled ? '禁用' : '启用'}
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          className="text-[var(--e-danger)]"
                          onClick={() => setConfirmDel(v)}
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

      {/* 签发虚拟 Key 弹窗 */}
      <Dialog
        open={createOpen}
        title="签发虚拟 Key"
        description="同名应用重复签发会立即重置旧凭证（原有预算与限流策略自动保留）。"
        onClose={() => setCreateOpen(false)}
        footer={
          <>
            <Button variant="outline" onClick={() => setCreateOpen(false)}>
              取消
            </Button>
            <Button onClick={submitCreate} disabled={busy}>
              {busy ? '签发中…' : '签发 Key'}
            </Button>
          </>
        }
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="sm:col-span-2">
            <Field label="应用名" hint="如 qa-bot、claude-code、primary-node">
              <Input
                value={app}
                autoFocus
                placeholder="qa-bot"
                onChange={(e) => setApp(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && submitCreate()}
              />
            </Field>
          </div>
          <Field label="预算上限（USD，可选）" hint="0 或留空 = 不限；超额返回 402">
            <Input
              value={budgetStr}
              placeholder="10.00"
              inputMode="decimal"
              onChange={(e) => setBudgetStr(e.target.value)}
            />
          </Field>
          <Field label="预算周期">
            <Select
              value={period}
              onChange={(e) => setPeriod(e.target.value as BudgetPeriod)}
            >
              <option value="monthly">每月（UTC 月初重置）</option>
              <option value="daily">每日（UTC 零点重置）</option>
              <option value="total">累计总额</option>
            </Select>
          </Field>
          <div className="sm:col-span-2">
            <Field label="速率上限（RPM，可选）" hint="每分钟最大请求数；0 或留空 = 不限，超限返回 429">
              <Input
                value={rpmStr}
                placeholder="60"
                inputMode="numeric"
                onChange={(e) => setRpmStr(e.target.value)}
              />
            </Field>
          </div>
        </div>
        {createErr && <p className="mt-3 text-[13px] text-[var(--e-danger)]">{createErr}</p>}
      </Dialog>

      {/* 编辑限额弹窗 */}
      <Dialog
        open={limitTarget !== null}
        title={`配置限额：${limitTarget?.app_name ?? ''}`}
        description="实时调整该应用的周期预算与每分钟请求上限，填 0 或留空即取消限制。"
        maxWidth="max-w-md"
        onClose={() => setLimitTarget(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setLimitTarget(null)}>
              取消
            </Button>
            <Button onClick={submitLimits} disabled={busy}>
              {busy ? '保存中…' : '保存限额'}
            </Button>
          </>
        }
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="预算上限（USD）" hint="0 或留空 = 不限">
            <Input
              value={editBudget}
              placeholder="0"
              inputMode="decimal"
              onChange={(e) => setEditBudget(e.target.value)}
            />
          </Field>
          <Field label="预算周期">
            <Select
              value={editPeriod}
              onChange={(e) => setEditPeriod(e.target.value as BudgetPeriod)}
            >
              <option value="monthly">每月</option>
              <option value="daily">每日</option>
              <option value="total">累计</option>
            </Select>
          </Field>
          <div className="sm:col-span-2">
            <Field label="速率上限（RPM）" hint="每分钟最大请求数，0 或留空 = 不限">
              <Input
                value={editRpm}
                placeholder="0"
                inputMode="numeric"
                onChange={(e) => setEditRpm(e.target.value)}
              />
            </Field>
          </div>
        </div>
        {limitErr && <p className="mt-3 text-[13px] text-[var(--e-danger)]">{limitErr}</p>}
      </Dialog>

      {/* 删除确认弹窗 */}
      <Dialog
        open={confirmDel !== null}
        title="确认删除虚拟 Key"
        description={`删除应用 "${confirmDel?.app_name ?? ''}" 的虚拟 Key 后，所有使用该 Key 的客户端将立即收到 401。`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmDel(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDel(null)}>
              取消
            </Button>
            <Button variant="destructive" onClick={confirmRemove}>
              删除 Key
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">若只是暂时停用，可使用“禁用”保留凭证记录。</p>
      </Dialog>
    </div>
  )
}
