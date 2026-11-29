import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  api,
  UNGROUPED_TEAM,
  type BudgetPeriod,
  type ModelRow,
  type ProviderRow,
  type RouteRow,
  type TeamRow,
  type VKeyCreated,
  type VKeyRow,
} from '../api'
import {
  IconChart,
  IconCheck,
  IconChevronRight,
  IconCopy,
  IconKey,
  IconPlus,
  IconSearch,
} from '../components/icons'
import {
  Alert,
  Badge,
  Button,
  Card,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Input,
  Select,
  type BadgeTone,
} from '../components/ui'
import { cn, fmtTime, fmtUSD } from '../lib/utils'

const PERIOD_LABELS: Record<BudgetPeriod, string> = {
  monthly: '每月',
  daily: '每日',
  total: '累计',
}

const PURPOSE_PRESETS = ['生产', '测试', '开发', '预发']

function purposeTone(purpose: string): BadgeTone {
  const p = purpose.toLowerCase()
  if (p.includes('生产') || p === 'prod' || p === 'production') return 'primary'
  if (p.includes('测试') || p.includes('预发') || p === 'test' || p === 'staging') return 'accent'
  return 'outline'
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
  onInspectTeamUsage,
}: {
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
  onInspectTeamUsage: (teamName: string) => void
}) {
  const [teams, setTeams] = useState<TeamRow[]>([])
  const [rows, setRows] = useState<VKeyRow[]>([])
  const [routes, setRoutes] = useState<RouteRow[]>([])
  const [providers, setProviders] = useState<ProviderRow[]>([])
  const [models, setModels] = useState<ModelRow[]>([])
  const [selectedTeam, setSelectedTeam] = useState('') // "" = 全部, UNGROUPED_TEAM = 未分组, or team name
  const [query, setQuery] = useState('')
  const [created, setCreated] = useState<VKeyCreated | null>(null)
  const [copied, setCopied] = useState(false)
  const [busy, setBusy] = useState(false)

  // 右侧抽屉：新建 / 编辑团队
  const [teamDrawerOpen, setTeamDrawerOpen] = useState(false)
  const [editingTeam, setEditingTeam] = useState<TeamRow | null>(null)
  const [teamName, setTeamName] = useState('')
  const [teamDesc, setTeamDesc] = useState('')
  const [teamBudget, setTeamBudget] = useState('')
  const [teamPeriod, setTeamPeriod] = useState<BudgetPeriod>('monthly')
  const [teamAllowed, setTeamAllowed] = useState<string[]>([])
  const [teamErr, setTeamErr] = useState('')
  const [confirmDelTeam, setConfirmDelTeam] = useState<TeamRow | null>(null)

  // 右侧抽屉：签发虚拟 Key
  const [createOpen, setCreateOpen] = useState(false)
  const [vkTeam, setVkTeam] = useState('')
  const [vkLabel, setVkLabel] = useState('')
  const [vkPurpose, setVkPurpose] = useState('生产')
  const [budgetStr, setBudgetStr] = useState('')
  const [period, setPeriod] = useState<BudgetPeriod>('monthly')
  const [rpmStr, setRpmStr] = useState('')
  const [createErr, setCreateErr] = useState('')

  // 右侧抽屉：统一编辑虚拟 Key（归属用途 + 预算限额 + 启停/删除）
  const [editKeyApp, setEditKeyApp] = useState<string | null>(null)
  const [metaTeam, setMetaTeam] = useState('')
  const [metaLabel, setMetaLabel] = useState('')
  const [metaPurpose, setMetaPurpose] = useState('')
  const [editBudget, setEditBudget] = useState('')
  const [editPeriod, setEditPeriod] = useState<BudgetPeriod>('monthly')
  const [editRpm, setEditRpm] = useState('')
  const [editKeyErr, setEditKeyErr] = useState('')

  // 删除 Key 确认
  const [confirmDelKey, setConfirmDelKey] = useState<VKeyRow | null>(null)

  const load = useCallback(async () => {
    try {
      const [ts, vs, rts, ps, ms] = await Promise.all([
        api<TeamRow[]>('GET', '/admin/api/teams'),
        api<VKeyRow[]>('GET', '/admin/api/vkeys'),
        api<RouteRow[]>('GET', '/admin/api/routes'),
        api<ProviderRow[]>('GET', '/admin/api/providers'),
        api<ModelRow[]>('GET', '/admin/api/models'),
      ])
      setTeams(ts)
      setRows(vs)
      setRoutes(rts)
      setProviders(ps)
      setModels(ms)
    } catch (e) {
      onError(e)
    }
  }, [onError])

  useEffect(() => {
    load()
  }, [load])

  const ungroupedCount = useMemo(() => rows.filter((v) => !v.team_name).length, [rows])

  const filteredKeys = useMemo(() => {
    const q = query.trim().toLowerCase()
    return rows.filter((v) => {
      if (selectedTeam === UNGROUPED_TEAM && v.team_name) return false
      if (selectedTeam && selectedTeam !== UNGROUPED_TEAM && v.team_name !== selectedTeam) {
        return false
      }
      if (
        q &&
        !v.app_name.toLowerCase().includes(q) &&
        !v.label.toLowerCase().includes(q) &&
        !v.purpose.toLowerCase().includes(q) &&
        !v.team_name.toLowerCase().includes(q) &&
        !v.key_prefix.toLowerCase().includes(q)
      ) {
        return false
      }
      return true
    })
  }, [rows, selectedTeam, query])

  const editKeyTarget = useMemo(
    () => (editKeyApp ? (rows.find((r) => r.app_name === editKeyApp) ?? null) : null),
    [rows, editKeyApp],
  )

  function closeAllDrawers() {
    setTeamDrawerOpen(false)
    setCreateOpen(false)
    setEditKeyApp(null)
  }

  // ---- 团队操作 ----

  function openCreateTeam() {
    closeAllDrawers()
    setEditingTeam(null)
    setTeamName('')
    setTeamDesc('')
    setTeamBudget('')
    setTeamPeriod('monthly')
    setTeamAllowed([])
    setTeamErr('')
    setTeamDrawerOpen(true)
  }

  function openEditTeam(t: TeamRow) {
    closeAllDrawers()
    setEditingTeam(t)
    setTeamName(t.name)
    setTeamDesc(t.description)
    setTeamBudget(t.budget_usd > 0 ? String(t.budget_usd) : '')
    setTeamPeriod(t.budget_period || 'monthly')
    setTeamAllowed(t.allowed_models ?? [])
    setTeamErr('')
    setTeamDrawerOpen(true)
  }

  function toggleAllowedRule(rule: string) {
    setTeamAllowed((prev) =>
      prev.includes(rule) ? prev.filter((x) => x !== rule) : [...prev, rule],
    )
  }

  async function submitTeam() {
    setTeamErr('')
    const trimmed = teamName.trim()
    if (!trimmed) {
      setTeamErr('团队名称必填')
      return
    }
    const b = parseNonNegNumber(teamBudget)
    if (b === null) {
      setTeamErr('共享预算需为非负数字（美元）')
      return
    }
    setBusy(true)
    try {
      await api('PUT', '/admin/api/teams', {
        name: editingTeam ? editingTeam.name : trimmed,
        new_name: editingTeam && editingTeam.name !== trimmed ? trimmed : '',
        description: teamDesc.trim(),
        budget_usd: b,
        budget_period: teamPeriod,
        allowed_models: teamAllowed,
      })
      if (editingTeam && selectedTeam === editingTeam.name) {
        setSelectedTeam(trimmed)
      }
      setTeamDrawerOpen(false)
      onNotify(editingTeam ? `已更新团队 ${trimmed}` : `已创建团队 ${trimmed}`)
      await load()
    } catch (e) {
      setTeamErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  async function confirmRemoveTeam() {
    if (!confirmDelTeam) return
    const target = confirmDelTeam
    setConfirmDelTeam(null)
    try {
      await api('DELETE', `/admin/api/teams?name=${encodeURIComponent(target.name)}`)
      if (selectedTeam === target.name) setSelectedTeam('')
      if (editingTeam?.name === target.name) setTeamDrawerOpen(false)
      onNotify(`已删除团队 ${target.name}（原有 Key 已转入未分组）`)
      await load()
    } catch (e) {
      onError(e)
    }
  }

  // ---- 虚拟 Key 操作 ----

  function openCreateKey(presetTeam?: string) {
    closeAllDrawers()
    const initialTeam =
      presetTeam !== undefined
        ? presetTeam
        : selectedTeam && selectedTeam !== UNGROUPED_TEAM
          ? selectedTeam
          : ''
    setVkTeam(initialTeam)
    setVkLabel('')
    setVkPurpose('生产')
    setBudgetStr('')
    setPeriod('monthly')
    setRpmStr('')
    setCreateErr('')
    setCreateOpen(true)
  }

  async function submitCreateKey() {
    setCreateErr('')
    if (!vkLabel.trim()) {
      setCreateErr('Key 名称必填（如 prod、test 或应用名）')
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
        team_name: vkTeam,
        label: vkLabel.trim(),
        purpose: vkPurpose.trim(),
        budget_usd: b,
        budget_period: period,
        rpm_limit: r,
      })
      setCreated(c)
      setCopied(false)
      setCreateOpen(false)
      onNotify(`已签发虚拟 Key：${c.app_name}`)
      await load()
    } catch (e) {
      setCreateErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  function openEditKey(v: VKeyRow) {
    closeAllDrawers()
    setEditKeyApp(v.app_name)
    setMetaTeam(v.team_name || '')
    setMetaLabel(v.label || v.app_name)
    setMetaPurpose(v.purpose || '')
    setEditBudget(v.budget_usd > 0 ? String(v.budget_usd) : '')
    setEditPeriod(v.budget_period || 'monthly')
    setEditRpm(v.rpm_limit > 0 ? String(v.rpm_limit) : '')
    setEditKeyErr('')
  }

  async function submitEditKey() {
    if (!editKeyTarget) return
    setEditKeyErr('')
    const trimmedLabel = metaLabel.trim()
    if (!trimmedLabel) {
      setEditKeyErr('Key 名称不能为空')
      return
    }
    const b = parseNonNegNumber(editBudget)
    const r = parseNonNegInt(editRpm)
    if (b === null || r === null) {
      setEditKeyErr('预算与 RPM 均需为非负数（0 或留空表示不限）')
      return
    }

    const limitsChanged =
      b !== editKeyTarget.budget_usd ||
      editPeriod !== (editKeyTarget.budget_period || 'monthly') ||
      r !== editKeyTarget.rpm_limit
    const metaChanged =
      metaTeam !== (editKeyTarget.team_name || '') ||
      trimmedLabel !== (editKeyTarget.label || editKeyTarget.app_name) ||
      metaPurpose.trim() !== (editKeyTarget.purpose || '')

    if (!limitsChanged && !metaChanged) {
      setEditKeyApp(null)
      return
    }

    setBusy(true)
    try {
      // 先更新限额（仍用当前 app_name），再更新归属/名称（可能变更 app_name）
      if (limitsChanged) {
        await api('PATCH', '/admin/api/vkeys/limits', {
          app_name: editKeyTarget.app_name,
          budget_usd: b,
          budget_period: editPeriod,
          rpm_limit: r,
        })
      }
      if (metaChanged) {
        await api('PATCH', '/admin/api/vkeys/meta', {
          app_name: editKeyTarget.app_name,
          team_name: metaTeam,
          label: trimmedLabel,
          purpose: metaPurpose.trim(),
        })
      }
      onNotify(`已保存虚拟 Key「${editKeyTarget.app_name}」的配置`)
      setEditKeyApp(null)
      await load()
    } catch (e) {
      setEditKeyErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  async function toggleKey(v: VKeyRow) {
    try {
      await api('PATCH', '/admin/api/vkeys/enabled', { app_name: v.app_name, enabled: !v.enabled })
      onNotify(`${v.app_name} 已${v.enabled ? '禁用' : '启用'}`)
      await load()
    } catch (e) {
      onError(e)
    }
  }

  async function confirmRemoveKey() {
    if (!confirmDelKey) return
    const target = confirmDelKey
    setConfirmDelKey(null)
    try {
      await api('DELETE', `/admin/api/vkeys?app=${encodeURIComponent(target.app_name)}`)
      if (editKeyApp === target.app_name) setEditKeyApp(null)
      onNotify(`已删除虚拟 Key ${target.app_name}`)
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
    <div className="flex flex-col gap-6">
      {/* 页头：仅一个实心紫按钮（签发虚拟 Key），新建团队用描边按钮 */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-[22px] font-semibold leading-tight text-[var(--e-text)]">
              团队与 Key
            </h1>
            <Badge tone="primary">{teams.length} 团队</Badge>
            <Badge tone="outline">{rows.length} Key</Badge>
          </div>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            按应用/团队分组管理虚拟 Key、团队共享预算与模型访问范围；点击任意团队卡片或 Key 行在右侧编辑
          </p>
        </div>

        <div className="flex items-center gap-2">
          <Button variant="outline" onClick={openCreateTeam}>
            <IconPlus size={15} />
            <span>新建团队</span>
          </Button>
          <Button onClick={() => openCreateKey()}>
            <IconKey size={15} />
            <span>签发虚拟 Key</span>
          </Button>
        </div>
      </div>

      {/* 一次性明文 Key 展示条 */}
      {created && (
        <Alert
          tone="success"
          title={`已签发 "${created.app_name}"${created.purpose ? `（${created.purpose}）` : ''} —— 明文仅显示这一次`}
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

      {/* 团队卡片区 */}
      <section className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-[16px] font-semibold text-[var(--e-text)]">团队分组</h2>
          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              onClick={() => setSelectedTeam('')}
              className={cn(
                'inline-flex h-7 items-center gap-1.5 rounded-md border px-2.5 text-[13px] font-medium transition-colors duration-150',
                selectedTeam === ''
                  ? 'border-[var(--e-primary)] bg-[var(--e-primary)] text-[var(--e-on-primary)]'
                  : 'border-[var(--e-border)] bg-[var(--e-surface)] text-[var(--e-text)] hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)]',
              )}
            >
              <span>全部 Key</span>
              <span className="font-mono text-[11px] opacity-80">{rows.length}</span>
            </button>
            {teams.map((t) => (
              <button
                key={t.name}
                type="button"
                onClick={() => setSelectedTeam(selectedTeam === t.name ? '' : t.name)}
                className={cn(
                  'inline-flex h-7 items-center gap-1.5 rounded-md border px-2.5 text-[13px] font-medium transition-colors duration-150',
                  selectedTeam === t.name
                    ? 'border-[var(--e-primary)] bg-[var(--e-primary)] text-[var(--e-on-primary)]'
                    : 'border-[var(--e-border)] bg-[var(--e-surface)] text-[var(--e-text)] hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)]',
                )}
              >
                <span>{t.name}</span>
                <span className="font-mono text-[11px] opacity-80">{t.key_count}</span>
              </button>
            ))}
            <button
              type="button"
              onClick={() => setSelectedTeam(UNGROUPED_TEAM)}
              className={cn(
                'inline-flex h-7 items-center gap-1.5 rounded-md border px-2.5 text-[13px] font-medium transition-colors duration-150',
                selectedTeam === UNGROUPED_TEAM
                  ? 'border-[var(--e-primary)] bg-[var(--e-primary)] text-[var(--e-on-primary)]'
                  : 'border-[var(--e-border)] bg-[var(--e-surface)] text-[var(--e-text)] hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)]',
              )}
            >
              <span>未分组</span>
              <span className="font-mono text-[11px] opacity-80">{ungroupedCount}</span>
            </button>
          </div>
        </div>

        {teams.length === 0 ? (
          <Card className="flex flex-wrap items-center justify-between gap-3 border-dashed px-5 py-4">
            <div>
              <p className="text-[14px] font-medium text-[var(--e-text)]">暂无团队分组</p>
              <p className="text-[13px] text-[var(--e-muted)]">
                创建团队后可在同一团队下按用途（生产 / 测试 / 开发）签发多把 Key，并共享周期总预算与按团队统计用量。
              </p>
            </div>
            <Button variant="outline" size="sm" onClick={openCreateTeam}>
              <IconPlus size={14} />
              <span>创建第一个团队</span>
            </Button>
          </Card>
        ) : (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {teams.map((t) => {
              const isEditingThis = teamDrawerOpen && editingTeam?.name === t.name
              const isFilteringThis = selectedTeam === t.name
              const hasBudget = t.budget_usd > 0
              const pct = hasBudget ? Math.min((t.spent_usd / t.budget_usd) * 100, 100) : 0
              const barColor =
                pct >= 100
                  ? 'var(--e-danger)'
                  : pct >= 80
                    ? 'var(--e-warning)'
                    : 'var(--e-primary)'

              return (
                <Card
                  key={t.name}
                  className={cn(
                    'flex flex-col justify-between gap-3 p-4 transition-colors duration-150',
                    isEditingThis
                      ? 'border-[var(--e-primary)] bg-[var(--e-primary-soft)]'
                      : isFilteringThis
                        ? 'border-[var(--e-primary-ring)]'
                        : 'hover:border-[var(--e-primary-ring)]',
                  )}
                >
                  <div
                    role="button"
                    tabIndex={0}
                    onClick={() => openEditTeam(t)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault()
                        openEditTeam(t)
                      }
                    }}
                    className="cursor-pointer text-left"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <h3 className="truncate text-[16px] font-semibold text-[var(--e-text)]">
                          {t.name}
                        </h3>
                        <p className="mt-0.5 truncate text-[12px] text-[var(--e-muted)]">
                          {t.description || '点击展开右侧抽屉编辑预算与模型范围'}
                        </p>
                      </div>
                      <Badge tone={isEditingThis ? 'primary' : 'outline'}>
                        {t.active_key_count}/{t.key_count} Key
                      </Badge>
                    </div>

                    <div className="mt-2.5 flex flex-wrap items-center gap-1">
                      {!t.allowed_models || t.allowed_models.length === 0 ? (
                        <Badge tone="outline">全部模型与路由</Badge>
                      ) : (
                        <>
                          {t.allowed_models.slice(0, 3).map((rule) => (
                            <Badge key={rule} tone="accent" className="font-mono">
                              {rule}
                            </Badge>
                          ))}
                          {t.allowed_models.length > 3 && (
                            <Badge tone="outline">+{t.allowed_models.length - 3}</Badge>
                          )}
                        </>
                      )}
                    </div>

                    <div className="mt-3">
                      <div className="flex items-center justify-between text-[12px]">
                        <span className="text-[var(--e-muted)]">
                          {PERIOD_LABELS[t.budget_period] ?? t.budget_period}共享预算
                        </span>
                        <span className="font-mono text-[var(--e-text)]">
                          {hasBudget
                            ? `${t.spent_usd > 0 ? fmtUSD(t.spent_usd) : '$0'} / ${fmtUSD(t.budget_usd)}`
                            : t.spent_usd > 0
                              ? `已用 ${fmtUSD(t.spent_usd)} · 不限`
                              : '不限'}
                        </span>
                      </div>
                      {hasBudget && (
                        <div className="mt-1.5 h-1.5 w-full overflow-hidden rounded-full bg-[var(--e-subtle)]">
                          <div
                            className="h-full rounded-full"
                            style={{ width: `${pct}%`, backgroundColor: barColor }}
                          />
                        </div>
                      )}
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-1 border-t border-[var(--e-border)] pt-2.5">
                    <div className="inline-flex items-center gap-0.5">
                      <Button
                        size="sm"
                        variant="ghost"
                        className="gap-1 px-2"
                        onClick={() => openCreateKey(t.name)}
                      >
                        <IconPlus size={13} />
                        <span>发 Key</span>
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        className="gap-1 px-2"
                        onClick={() => onInspectTeamUsage(t.name)}
                      >
                        <IconChart size={13} />
                        <span>用量</span>
                      </Button>
                    </div>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="gap-0.5 px-2"
                      onClick={() => openEditTeam(t)}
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

      {/* 虚拟 Key 列表区 */}
      <section className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <h2 className="text-[16px] font-semibold text-[var(--e-text)]">
              {selectedTeam === ''
                ? '全部虚拟 Key'
                : selectedTeam === UNGROUPED_TEAM
                  ? '未分组虚拟 Key'
                  : `团队「${selectedTeam}」的虚拟 Key`}
            </h2>
            <Badge tone="outline">{filteredKeys.length}</Badge>
          </div>
          {rows.length > 0 && (
            <div className="relative w-full max-w-xs">
              <IconSearch
                size={15}
                className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-[var(--e-muted)]"
              />
              <Input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="搜索团队、Key 名或用途…"
                className="pl-9"
              />
            </div>
          )}
        </div>

        {rows.length === 0 ? (
          <EmptyState
            title="尚未签发任何虚拟 Key"
            description="先创建一个团队，或直接签发一把虚拟 Key，方便按团队和细分用途统计成本与限流。"
            action={
              <Button onClick={() => openCreateKey()}>
                <IconKey size={15} />
                <span>签发第一个虚拟 Key</span>
              </Button>
            }
          />
        ) : (
          <div className="e-table-wrap">
            <table className="e-table">
              <thead>
                <tr>
                  <th>团队</th>
                  <th>Key 名称</th>
                  <th>用途</th>
                  <th>Key 前缀</th>
                  <th>状态</th>
                  <th>单 Key 预算</th>
                  <th>速率上限</th>
                  <th>最后使用</th>
                  <th className="num">操作</th>
                </tr>
              </thead>
              <tbody>
                {filteredKeys.length === 0 ? (
                  <tr>
                    <td colSpan={9} className="py-10 text-center text-[14px] text-[var(--e-muted)]">
                      当前分组下暂无匹配的虚拟 Key
                    </td>
                  </tr>
                ) : (
                  filteredKeys.map((v) => {
                    const active = editKeyTarget?.app_name === v.app_name
                    return (
                      <tr
                        key={v.app_name}
                        onClick={() => openEditKey(v)}
                        className={cn('cursor-pointer', active && 'is-active')}
                      >
                        <td className="whitespace-nowrap">
                          {v.team_name ? (
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation()
                                setSelectedTeam(v.team_name)
                              }}
                              className="font-medium text-[var(--e-brand-deep)] hover:underline"
                            >
                              {v.team_name}
                            </button>
                          ) : (
                            <span className="text-[13px] text-[var(--e-muted)]">未分组</span>
                          )}
                        </td>
                        <td className="whitespace-nowrap font-mono text-[13px] font-medium text-[var(--e-text)]">
                          {v.label || v.app_name}
                        </td>
                        <td className="whitespace-nowrap">
                          {v.purpose ? (
                            <Badge tone={purposeTone(v.purpose)}>{v.purpose}</Badge>
                          ) : (
                            <span className="text-[12px] text-[var(--e-muted)]">—</span>
                          )}
                        </td>
                        <td
                          className="max-w-[112px] truncate whitespace-nowrap font-mono text-[12px] text-[var(--e-muted)]"
                          title={v.key_prefix}
                        >
                          {v.key_prefix}…
                        </td>
                        <td className="whitespace-nowrap">
                          <Badge tone={v.enabled ? 'success' : 'warning'}>
                            {v.enabled ? '启用' : '禁用'}
                          </Badge>
                        </td>
                        <td className="whitespace-nowrap font-mono text-[13px]">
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
                        <td className="whitespace-nowrap font-mono text-[13px]">
                          {v.rpm_limit > 0 ? (
                            <Badge tone="accent">{v.rpm_limit} RPM</Badge>
                          ) : (
                            <span className="text-[var(--e-muted)]">不限</span>
                          )}
                        </td>
                        <td className="whitespace-nowrap text-[13px] text-[var(--e-muted)]">
                          {fmtTime(v.last_used_at)}
                        </td>
                        <td
                          className="num whitespace-nowrap"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <div className="inline-flex items-center gap-0.5">
                            <Button
                              size="sm"
                              variant="ghost"
                              className="px-2"
                              onClick={() => toggleKey(v)}
                            >
                              {v.enabled ? '禁用' : '启用'}
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              className="gap-0.5 px-2"
                              onClick={() => openEditKey(v)}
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
        )}
      </section>

      {/* 右侧抽屉：新建 / 编辑团队 */}
      <Drawer
        open={teamDrawerOpen}
        title={editingTeam ? `编辑团队：${editingTeam.name}` : '新建团队'}
        description="团队用于归集多把不同用途的虚拟 Key，可设置团队共享周期预算与允许访问的路由/模型范围。"
        width="max-w-[540px]"
        onClose={() => setTeamDrawerOpen(false)}
        footerLeft={
          editingTeam ? (
            <Button
              size="sm"
              variant="ghost"
              className="text-[var(--e-danger)]"
              onClick={() => setConfirmDelTeam(editingTeam)}
            >
              删除团队
            </Button>
          ) : undefined
        }
        footer={
          <>
            <Button variant="outline" onClick={() => setTeamDrawerOpen(false)}>
              取消
            </Button>
            <Button onClick={submitTeam} disabled={busy}>
              {busy ? '保存中…' : editingTeam ? '保存团队' : '创建团队'}
            </Button>
          </>
        }
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="sm:col-span-2">
            <Field label="团队 / 应用组名" hint="不能包含斜杠 '/'，如 ciryanna、research、qa-bot">
              <Input
                value={teamName}
                autoFocus
                placeholder="ciryanna"
                onChange={(e) => setTeamName(e.target.value)}
              />
            </Field>
          </div>
          <div className="sm:col-span-2">
            <Field label="说明（可选）" hint="简述该团队的业务场景或负责人">
              <Input
                value={teamDesc}
                placeholder="物理教研与智能体生产环境"
                onChange={(e) => setTeamDesc(e.target.value)}
              />
            </Field>
          </div>
          <Field label="团队共享预算（USD）" hint="0 或留空 = 不限；超额返回 402">
            <Input
              value={teamBudget}
              placeholder="50.00"
              inputMode="decimal"
              onChange={(e) => setTeamBudget(e.target.value)}
            />
          </Field>
          <Field label="预算周期">
            <Select
              value={teamPeriod}
              onChange={(e) => setTeamPeriod(e.target.value as BudgetPeriod)}
            >
              <option value="monthly">每月（UTC 月初重置）</option>
              <option value="daily">每日（UTC 零点重置）</option>
              <option value="total">累计总额</option>
            </Select>
          </Field>

          <div className="sm:col-span-2">
            <div className="flex items-center justify-between">
              <span className="text-[13px] font-semibold text-[var(--e-text)]">
                允许访问的路由与模型（不选 = 全部放行）
              </span>
              {teamAllowed.length > 0 && (
                <button
                  type="button"
                  onClick={() => setTeamAllowed([])}
                  className="text-[12px] text-[var(--e-primary)] hover:underline"
                >
                  清空（全部放行）
                </button>
              )}
            </div>
            <div className="mt-2 flex flex-col gap-3 rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-3.5">
              {routes.length > 0 && (
                <div>
                  <p className="mb-1.5 text-[11px] font-semibold text-[var(--e-muted)]">虚拟路由</p>
                  <div className="flex flex-wrap gap-1.5">
                    {routes.map((rt) => {
                      const on = teamAllowed.includes(rt.name)
                      return (
                        <button
                          key={rt.name}
                          type="button"
                          onClick={() => toggleAllowedRule(rt.name)}
                          className={cn(
                            'h-7 rounded-md border px-2.5 font-mono text-[12px] font-medium transition-colors duration-150',
                            on
                              ? 'border-[var(--e-primary)] bg-[var(--e-primary)] text-[var(--e-on-primary)]'
                              : 'border-[var(--e-border)] bg-[var(--e-surface)] text-[var(--e-text)] hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)]',
                          )}
                        >
                          {rt.name}
                        </button>
                      )
                    })}
                  </div>
                </div>
              )}

              {providers.length > 0 && (
                <div>
                  <p className="mb-1.5 text-[11px] font-semibold text-[var(--e-muted)]">
                    按 Provider 全部白名单（通配）
                  </p>
                  <div className="flex flex-wrap gap-1.5">
                    {providers.map((p) => {
                      const rule = `${p.name}/*`
                      const on = teamAllowed.includes(rule)
                      return (
                        <button
                          key={rule}
                          type="button"
                          onClick={() => toggleAllowedRule(rule)}
                          className={cn(
                            'h-7 rounded-md border px-2.5 font-mono text-[12px] font-medium transition-colors duration-150',
                            on
                              ? 'border-[var(--e-primary)] bg-[var(--e-primary)] text-[var(--e-on-primary)]'
                              : 'border-[var(--e-border)] bg-[var(--e-surface)] text-[var(--e-text)] hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)]',
                          )}
                        >
                          {rule}
                        </button>
                      )
                    })}
                  </div>
                </div>
              )}

              {models.length > 0 && (
                <div>
                  <p className="mb-1.5 text-[11px] font-semibold text-[var(--e-muted)]">
                    具体白名单模型
                  </p>
                  <div className="flex flex-wrap gap-1.5">
                    {models.map((m) => {
                      const rule = `${m.provider}/${m.name}`
                      const on = teamAllowed.includes(rule)
                      return (
                        <button
                          key={rule}
                          type="button"
                          onClick={() => toggleAllowedRule(rule)}
                          className={cn(
                            'h-7 rounded-md border px-2.5 font-mono text-[12px] font-medium transition-colors duration-150',
                            on
                              ? 'border-[var(--e-primary)] bg-[var(--e-primary)] text-[var(--e-on-primary)]'
                              : 'border-[var(--e-border)] bg-[var(--e-surface)] text-[var(--e-text)] hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)]',
                          )}
                        >
                          {rule}
                        </button>
                      )
                    })}
                  </div>
                </div>
              )}

              {routes.length === 0 && providers.length === 0 && (
                <p className="text-[12px] text-[var(--e-muted)]">
                  暂未登记任何 Provider 或路由，默认放行所有已配置白名单模型。
                </p>
              )}
            </div>
          </div>
        </div>
        {teamErr && <p className="mt-3 text-[13px] text-[var(--e-danger)]">{teamErr}</p>}
      </Drawer>

      {/* 右侧抽屉：签发虚拟 Key */}
      <Drawer
        open={createOpen}
        title="签发虚拟 Key"
        description="同团队内 Key 名称不重名即可（不同团队可各自拥有 prod / test）。重名签发会立即重置旧凭证。"
        width="max-w-[500px]"
        onClose={() => setCreateOpen(false)}
        footer={
          <>
            <Button variant="outline" onClick={() => setCreateOpen(false)}>
              取消
            </Button>
            <Button onClick={submitCreateKey} disabled={busy}>
              {busy ? '签发中…' : '签发 Key'}
            </Button>
          </>
        }
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="所属团队">
            <Select value={vkTeam} onChange={(e) => setVkTeam(e.target.value)}>
              <option value="">未分组（独立 Key）</option>
              {teams.map((t) => (
                <option key={t.name} value={t.name}>
                  {t.name}
                </option>
              ))}
            </Select>
          </Field>
          <Field
            label="Key 名称"
            hint={vkTeam ? `完整标识将记为 ${vkTeam}/${vkLabel || 'prod'}` : '如 qa-bot'}
          >
            <Input
              value={vkLabel}
              autoFocus
              placeholder={vkTeam ? 'prod' : 'qa-bot'}
              onChange={(e) => setVkLabel(e.target.value)}
            />
          </Field>
          <div className="sm:col-span-2">
            <Field label="细分用途标签（可选）">
              <div className="flex flex-col gap-2">
                <div className="flex flex-wrap gap-1.5">
                  {PURPOSE_PRESETS.map((preset) => (
                    <button
                      key={preset}
                      type="button"
                      onClick={() => setVkPurpose(preset)}
                      className={cn(
                        'h-7 rounded-md border px-2.5 text-[12px] font-medium transition-colors duration-150',
                        vkPurpose === preset
                          ? 'border-[var(--e-primary)] bg-[var(--e-primary)] text-[var(--e-on-primary)]'
                          : 'border-[var(--e-border)] bg-[var(--e-surface)] text-[var(--e-text)] hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)]',
                      )}
                    >
                      {preset}
                    </button>
                  ))}
                </div>
                <Input
                  value={vkPurpose}
                  placeholder="可直接填写自定义用途，如 批处理、压测"
                  onChange={(e) => setVkPurpose(e.target.value)}
                />
              </div>
            </Field>
          </div>
          <Field label="单 Key 预算（USD，可选）" hint="0 或留空 = 不限">
            <Input
              value={budgetStr}
              placeholder="10.00"
              inputMode="decimal"
              onChange={(e) => setBudgetStr(e.target.value)}
            />
          </Field>
          <Field label="预算周期">
            <Select value={period} onChange={(e) => setPeriod(e.target.value as BudgetPeriod)}>
              <option value="monthly">每月</option>
              <option value="daily">每日</option>
              <option value="total">累计</option>
            </Select>
          </Field>
          <div className="sm:col-span-2">
            <Field label="速率上限（RPM，可选）" hint="每分钟最大请求数；0 或留空 = 不限">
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
      </Drawer>

      {/* 右侧抽屉：统一编辑虚拟 Key（归属用途 + 预算与速率限额） */}
      <Drawer
        open={editKeyTarget !== null}
        title={`配置虚拟 Key：${editKeyTarget?.app_name ?? ''}`}
        description="实时调整团队归属、用途标签、单 Key 周期预算与 RPM 上限，不会改变原有密钥值。"
        width="max-w-[500px]"
        onClose={() => setEditKeyApp(null)}
        headerExtra={
          editKeyTarget ? (
            <div className="flex flex-wrap items-center gap-2 text-[12px]">
              <Badge tone={editKeyTarget.enabled ? 'success' : 'warning'}>
                {editKeyTarget.enabled ? '启用中' : '已禁用'}
              </Badge>
              <span className="font-mono text-[var(--e-muted)]">
                前缀：{editKeyTarget.key_prefix}…
              </span>
            </div>
          ) : undefined
        }
        footerLeft={
          editKeyTarget ? (
            <>
              <Button size="sm" variant="outline" onClick={() => toggleKey(editKeyTarget)}>
                {editKeyTarget.enabled ? '禁用 Key' : '启用 Key'}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                className="text-[var(--e-danger)]"
                onClick={() => setConfirmDelKey(editKeyTarget)}
              >
                删除 Key
              </Button>
            </>
          ) : undefined
        }
        footer={
          <>
            <Button variant="outline" onClick={() => setEditKeyApp(null)}>
              取消
            </Button>
            <Button onClick={submitEditKey} disabled={busy}>
              {busy ? '保存中…' : '保存修改'}
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-5">
          <div className="flex flex-col gap-3.5">
            <h4 className="text-[13px] font-semibold text-[var(--e-brand-deep)]">归属与用途</h4>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="所属团队">
                <Select value={metaTeam} onChange={(e) => setMetaTeam(e.target.value)}>
                  <option value="">未分组</option>
                  {teams.map((t) => (
                    <option key={t.name} value={t.name}>
                      {t.name}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label="Key 名称">
                <Input value={metaLabel} onChange={(e) => setMetaLabel(e.target.value)} />
              </Field>
              <div className="sm:col-span-2">
                <Field label="细分用途标签">
                  <div className="flex flex-col gap-2">
                    <div className="flex flex-wrap gap-1.5">
                      {PURPOSE_PRESETS.map((preset) => (
                        <button
                          key={preset}
                          type="button"
                          onClick={() => setMetaPurpose(preset)}
                          className={cn(
                            'h-7 rounded-md border px-2.5 text-[12px] font-medium transition-colors duration-150',
                            metaPurpose === preset
                              ? 'border-[var(--e-primary)] bg-[var(--e-primary)] text-[var(--e-on-primary)]'
                              : 'border-[var(--e-border)] bg-[var(--e-surface)] text-[var(--e-text)] hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)]',
                          )}
                        >
                          {preset}
                        </button>
                      ))}
                    </div>
                    <Input
                      value={metaPurpose}
                      placeholder="留空表示不标用途"
                      onChange={(e) => setMetaPurpose(e.target.value)}
                    />
                  </div>
                </Field>
              </div>
            </div>
          </div>

          <div className="border-t border-[var(--e-border)] pt-5">
            <h4 className="mb-3.5 text-[13px] font-semibold text-[var(--e-brand-deep)]">
              单 Key 预算与速率限额
            </h4>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="单 Key 预算（USD）" hint="0 或留空 = 不限">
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
          </div>

          {editKeyErr && <p className="text-[13px] text-[var(--e-danger)]">{editKeyErr}</p>}
        </div>
      </Drawer>

      {/* 删除团队确认弹窗 */}
      <Dialog
        open={confirmDelTeam !== null}
        title="确认删除团队"
        description={`确定删除团队 "${confirmDelTeam?.name ?? ''}"？`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmDelTeam(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDelTeam(null)}>
              取消
            </Button>
            <Button variant="destructive" onClick={confirmRemoveTeam}>
              删除团队
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">
          删除团队不会吊销其下已签发的虚拟 Key，原有 Key 将安全转入「未分组」且历史账单保留。
        </p>
      </Dialog>

      {/* 删除 Key 确认弹窗 */}
      <Dialog
        open={confirmDelKey !== null}
        title="确认删除虚拟 Key"
        description={`删除 "${confirmDelKey?.app_name ?? ''}" 后，使用该 Key 的客户端将立即收到 401。`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmDelKey(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDelKey(null)}>
              取消
            </Button>
            <Button variant="destructive" onClick={confirmRemoveKey}>
              删除 Key
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">
          该操作不可撤销；如需临时停用，建议改为「禁用」以便日后恢复。
        </p>
      </Dialog>
    </div>
  )
}
