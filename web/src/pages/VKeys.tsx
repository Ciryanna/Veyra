import { useCallback, useEffect, useMemo, useState } from 'react'
import QRCode from 'qrcode'
import {
  api,
  type AdminTeamPortalActionResp,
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
  IconRefresh,
  IconSearch,
  IconShield,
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

const PURPOSE_PRESETS = ['生产', '测试', '开发', '预发']

interface TeamBudgetItem {
  key: 'daily' | 'weekly' | 'monthly' | 'total'
  label: string
  spent: number
  cap: number
}

function getTeamBudgetItems(t: TeamRow): TeamBudgetItem[] {
  const all: TeamBudgetItem[] = [
    { key: 'daily', label: '每日', spent: t.spent_daily_usd, cap: t.budget_daily_usd },
    { key: 'weekly', label: '每周', spent: t.spent_weekly_usd, cap: t.budget_weekly_usd },
    { key: 'monthly', label: '每月', spent: t.spent_monthly_usd, cap: t.budget_monthly_usd },
    { key: 'total', label: '累计', spent: t.spent_total_usd, cap: t.budget_total_usd },
  ]
  return all.filter((it) => it.cap > 0)
}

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

function formatKeyBudgets(v: VKeyRow): Array<{ label: string; amount: string }> {
  const out: Array<{ label: string; amount: string }> = []
  if (v.budget_daily_usd > 0) out.push({ label: '日', amount: fmtUSD(v.budget_daily_usd) })
  if (v.budget_weekly_usd > 0) out.push({ label: '周', amount: fmtUSD(v.budget_weekly_usd) })
  if (v.budget_monthly_usd > 0) out.push({ label: '月', amount: fmtUSD(v.budget_monthly_usd) })
  if (v.budget_total_usd > 0) out.push({ label: '总', amount: fmtUSD(v.budget_total_usd) })
  return out
}

function formatSecretGroups(secret: string): string {
  return secret
    .replace(/\s+/g, '')
    .toUpperCase()
    .replace(/(.{4})/g, '$1 ')
    .trim()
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
  const [selectedTeam, setSelectedTeam] = useState('') // "" = 全部团队, or team name
  const [query, setQuery] = useState('')
  const [created, setCreated] = useState<(VKeyCreated & { rotated?: boolean }) | null>(null)
  const [copied, setCopied] = useState(false)
  const [busy, setBusy] = useState(false)

  // 右侧抽屉：新建 / 编辑团队
  const [teamDrawerOpen, setTeamDrawerOpen] = useState(false)
  const [editingTeam, setEditingTeam] = useState<TeamRow | null>(null)
  const [teamName, setTeamName] = useState('')
  const [teamDesc, setTeamDesc] = useState('')
  const [tDaily, setTDaily] = useState('')
  const [tWeekly, setTWeekly] = useState('')
  const [tMonthly, setTMonthly] = useState('')
  const [tTotal, setTTotal] = useState('')
  const [teamAllowed, setTeamAllowed] = useState<string[]>([])
  const [teamErr, setTeamErr] = useState('')
  const [confirmDelTeam, setConfirmDelTeam] = useState<TeamRow | null>(null)
  const [portalBusy, setPortalBusy] = useState(false)
  const [portalIssued, setPortalIssued] = useState<{
    teamName: string
    kind: 'enable' | 'reset_password' | 'reset_totp'
    password?: string
    totpSecret?: string
    otpauthURI?: string
  } | null>(null)
  const [portalQRDataUrl, setPortalQRDataUrl] = useState('')
  const [portalPwdCopied, setPortalPwdCopied] = useState(false)
  const [portalSecretCopied, setPortalSecretCopied] = useState(false)

  // 右侧抽屉：签发虚拟 Key（必须归属团队，四维预算可单项或组合填）
  const [createOpen, setCreateOpen] = useState(false)
  const [vkTeam, setVkTeam] = useState('')
  const [vkLabel, setVkLabel] = useState('')
  const [vkPurpose, setVkPurpose] = useState('生产')
  const [cDaily, setCDaily] = useState('')
  const [cWeekly, setCWeekly] = useState('')
  const [cMonthly, setCMonthly] = useState('')
  const [cTotal, setCTotal] = useState('')
  const [createErr, setCreateErr] = useState('')

  // 右侧抽屉：统一编辑虚拟 Key（归属用途 + 四维预算 + 轮换/删除）
  const [editKeyApp, setEditKeyApp] = useState<string | null>(null)
  const [metaTeam, setMetaTeam] = useState('')
  const [metaLabel, setMetaLabel] = useState('')
  const [metaPurpose, setMetaPurpose] = useState('')
  const [eDaily, setEDaily] = useState('')
  const [eWeekly, setEWeekly] = useState('')
  const [eMonthly, setEMonthly] = useState('')
  const [eTotal, setETotal] = useState('')
  const [editKeyErr, setEditKeyErr] = useState('')

  // 轮换 / 删除 Key 确认弹窗
  const [confirmRotateKey, setConfirmRotateKey] = useState<VKeyRow | null>(null)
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

  const filteredKeys = useMemo(() => {
    const q = query.trim().toLowerCase()
    return rows.filter((v) => {
      if (selectedTeam && v.team_name !== selectedTeam) return false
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

  const liveEditingTeam = useMemo(
    () => (editingTeam ? (teams.find((t) => t.id === editingTeam.id) ?? editingTeam) : null),
    [teams, editingTeam],
  )

  useEffect(() => {
    const uri = portalIssued?.otpauthURI
    if (!uri) {
      setPortalQRDataUrl('')
      return
    }
    let cancelled = false
    QRCode.toDataURL(uri, {
      width: 204,
      margin: 2,
      color: { dark: '#1C1C21', light: '#FFFFFF' },
    })
      .then((url) => {
        if (!cancelled) setPortalQRDataUrl(url)
      })
      .catch(() => {
        if (!cancelled) setPortalQRDataUrl('')
      })
    return () => {
      cancelled = true
    }
  }, [portalIssued?.otpauthURI])

  async function portalEnable(teamNameTarget: string) {
    setPortalBusy(true)
    try {
      const res = await api<AdminTeamPortalActionResp>('POST', '/admin/api/teams/portal/enable', {
        team_name: teamNameTarget,
      })
      setPortalIssued({
        teamName: teamNameTarget,
        kind: 'enable',
        password: res.password ?? '',
        totpSecret: res.totp_secret ?? '',
        otpauthURI: res.otpauth_uri ?? '',
      })
      setPortalPwdCopied(false)
      setPortalSecretCopied(false)
      await load()
    } catch (e) {
      onError(e)
    } finally {
      setPortalBusy(false)
    }
  }

  async function portalResetPassword(teamNameTarget: string) {
    setPortalBusy(true)
    try {
      const res = await api<AdminTeamPortalActionResp>(
        'POST',
        '/admin/api/teams/portal/reset-password',
        { team_name: teamNameTarget },
      )
      setPortalIssued({
        teamName: teamNameTarget,
        kind: 'reset_password',
        password: res.password ?? '',
      })
      setPortalPwdCopied(false)
      await load()
    } catch (e) {
      onError(e)
    } finally {
      setPortalBusy(false)
    }
  }

  async function portalResetTOTP(teamNameTarget: string) {
    setPortalBusy(true)
    try {
      const res = await api<AdminTeamPortalActionResp>('POST', '/admin/api/teams/portal/reset-totp', {
        team_name: teamNameTarget,
      })
      setPortalIssued({
        teamName: teamNameTarget,
        kind: 'reset_totp',
        totpSecret: res.totp_secret ?? '',
        otpauthURI: res.otpauth_uri ?? '',
      })
      setPortalSecretCopied(false)
      await load()
    } catch (e) {
      onError(e)
    } finally {
      setPortalBusy(false)
    }
  }

  async function portalToggleEnabled(teamNameTarget: string, enabled: boolean) {
    setPortalBusy(true)
    try {
      await api<AdminTeamPortalActionResp>('PATCH', '/admin/api/teams/portal/enabled', {
        team_name: teamNameTarget,
        enabled,
      })
      onNotify(
        enabled
          ? `已启用 ${teamNameTarget} 的公网门户登录`
          : `已停用 ${teamNameTarget} 的公网门户并踢下线全部会话`,
      )
      await load()
    } catch (e) {
      onError(e)
    } finally {
      setPortalBusy(false)
    }
  }

  async function portalRevokeSessions(teamNameTarget: string) {
    setPortalBusy(true)
    try {
      const res = await api<AdminTeamPortalActionResp>(
        'POST',
        '/admin/api/teams/portal/revoke-sessions',
        { team_name: teamNameTarget },
      )
      onNotify(`已吊销 ${teamNameTarget} 的 ${res.revoked ?? 0} 个活跃会话`)
      await load()
    } catch (e) {
      onError(e)
    } finally {
      setPortalBusy(false)
    }
  }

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
    setTDaily('')
    setTWeekly('')
    setTMonthly('')
    setTTotal('')
    setTeamAllowed([])
    setTeamErr('')
    setTeamDrawerOpen(true)
  }

  function openEditTeam(t: TeamRow) {
    closeAllDrawers()
    setEditingTeam(t)
    setTeamName(t.name)
    setTeamDesc(t.description)
    setTDaily(t.budget_daily_usd > 0 ? String(t.budget_daily_usd) : '')
    setTWeekly(t.budget_weekly_usd > 0 ? String(t.budget_weekly_usd) : '')
    setTMonthly(t.budget_monthly_usd > 0 ? String(t.budget_monthly_usd) : '')
    setTTotal(t.budget_total_usd > 0 ? String(t.budget_total_usd) : '')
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
    const d = parseNonNegNumber(tDaily)
    const w = parseNonNegNumber(tWeekly)
    const m = parseNonNegNumber(tMonthly)
    const tot = parseNonNegNumber(tTotal)
    if (d === null || w === null || m === null || tot === null) {
      setTeamErr('团队共享预算各项均需为非负数字（美元）')
      return
    }
    setBusy(true)
    try {
      await api('PUT', '/admin/api/teams', {
        name: editingTeam ? editingTeam.name : trimmed,
        new_name: editingTeam && editingTeam.name !== trimmed ? trimmed : '',
        description: teamDesc.trim(),
        budget_daily_usd: d,
        budget_weekly_usd: w,
        budget_monthly_usd: m,
        budget_total_usd: tot,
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
      onNotify(`已删除团队 ${target.name}`)
      await load()
    } catch (e) {
      onError(e)
    }
  }

  // ---- 虚拟 Key 操作 ----

  function openCreateKey(presetTeam?: string) {
    if (teams.length === 0) {
      onNotify('请先创建一个团队，虚拟 Key 必须归属团队')
      openCreateTeam()
      return
    }
    closeAllDrawers()
    const initialTeam = presetTeam || selectedTeam || teams[0].name
    setVkTeam(initialTeam)
    setVkLabel('')
    setVkPurpose('生产')
    setCDaily('')
    setCWeekly('')
    setCMonthly('')
    setCTotal('')
    setCreateErr('')
    setCreateOpen(true)
  }

  async function submitCreateKey() {
    setCreateErr('')
    if (!vkTeam) {
      setCreateErr('必须选择一个所属团队')
      return
    }
    if (!vkLabel.trim()) {
      setCreateErr('Key 名称必填（如 prod、test）')
      return
    }
    const d = parseNonNegNumber(cDaily)
    const w = parseNonNegNumber(cWeekly)
    const m = parseNonNegNumber(cMonthly)
    const tot = parseNonNegNumber(cTotal)
    if (d === null || w === null || m === null || tot === null) {
      setCreateErr('各项预算均需为非负数字（美元，留空 = 不限）')
      return
    }
    setBusy(true)
    try {
      const c = await api<VKeyCreated>('POST', '/admin/api/vkeys', {
        team_name: vkTeam,
        label: vkLabel.trim(),
        purpose: vkPurpose.trim(),
        budget_daily_usd: d,
        budget_weekly_usd: w,
        budget_monthly_usd: m,
        budget_total_usd: tot,
      })
      setCreated({ ...c, rotated: false })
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
    setMetaTeam(v.team_name)
    setMetaLabel(v.label || v.app_name)
    setMetaPurpose(v.purpose || '')
    setEDaily(v.budget_daily_usd > 0 ? String(v.budget_daily_usd) : '')
    setEWeekly(v.budget_weekly_usd > 0 ? String(v.budget_weekly_usd) : '')
    setEMonthly(v.budget_monthly_usd > 0 ? String(v.budget_monthly_usd) : '')
    setETotal(v.budget_total_usd > 0 ? String(v.budget_total_usd) : '')
    setEditKeyErr('')
  }

  async function submitEditKey() {
    if (!editKeyTarget) return
    setEditKeyErr('')
    if (!metaTeam) {
      setEditKeyErr('必须指定所属团队')
      return
    }
    const trimmedLabel = metaLabel.trim()
    if (!trimmedLabel) {
      setEditKeyErr('Key 名称不能为空')
      return
    }
    const d = parseNonNegNumber(eDaily)
    const w = parseNonNegNumber(eWeekly)
    const m = parseNonNegNumber(eMonthly)
    const tot = parseNonNegNumber(eTotal)
    if (d === null || w === null || m === null || tot === null) {
      setEditKeyErr('各项预算均需为非负数字（美元，0 或留空 = 不限）')
      return
    }

    const budgetsChanged =
      d !== editKeyTarget.budget_daily_usd ||
      w !== editKeyTarget.budget_weekly_usd ||
      m !== editKeyTarget.budget_monthly_usd ||
      tot !== editKeyTarget.budget_total_usd
    const metaChanged =
      metaTeam !== editKeyTarget.team_name ||
      trimmedLabel !== (editKeyTarget.label || editKeyTarget.app_name) ||
      metaPurpose.trim() !== (editKeyTarget.purpose || '')

    if (!budgetsChanged && !metaChanged) {
      setEditKeyApp(null)
      return
    }

    setBusy(true)
    try {
      // 先更新预算（仍用当前 app_name），再更新归属/名称（可能变更 app_name）
      if (budgetsChanged) {
        await api('PATCH', '/admin/api/vkeys/budgets', {
          app_name: editKeyTarget.app_name,
          budget_daily_usd: d,
          budget_weekly_usd: w,
          budget_monthly_usd: m,
          budget_total_usd: tot,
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

  async function confirmRotate() {
    if (!confirmRotateKey) return
    const target = confirmRotateKey
    setConfirmRotateKey(null)
    setBusy(true)
    try {
      const c = await api<VKeyCreated>('POST', '/admin/api/vkeys/rotate', {
        app_name: target.app_name,
      })
      setCreated({ ...c, rotated: true })
      setCopied(false)
      if (editKeyApp === target.app_name) setEditKeyApp(null)
      onNotify(`已轮换 ${target.app_name}，旧密钥立即失效`)
      await load()
    } catch (e) {
      onError(e)
    } finally {
      setBusy(false)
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
      {/* 页头：每区仅一个实心紫按钮（签发虚拟 Key），新建团队用描边按钮 */}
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
            所有虚拟 Key 均归属于指定团队，支持团队共享预算、模型访问范围与单 Key 多周期预算；点击卡片或行在右侧编辑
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

      {/* 一次性明文 Key 展示条（新建或轮换后） */}
      {created && (
        <Alert
          tone="success"
          title={`${created.rotated ? '已轮换' : '已签发'} "${created.app_name}"${created.purpose ? `（${created.purpose}）` : ''} —— 明文仅显示这一次${created.rotated ? '，旧密钥已失效' : ''}`}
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
          </div>
        </div>

        {teams.length === 0 ? (
          <Card className="flex flex-wrap items-center justify-between gap-3 border-dashed px-5 py-4">
            <div>
              <p className="text-[14px] font-medium text-[var(--e-text)]">尚未创建团队</p>
              <p className="text-[13px] text-[var(--e-muted)]">
                所有虚拟 Key 必须归属一个团队。请先创建团队，再在其下按用途签发多把虚拟 Key。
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
              const budgetItems = getTeamBudgetItems(t)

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
                      <div className="flex shrink-0 items-center gap-1">
                        {t.portal?.configured && (
                          <Badge tone={t.portal.enabled ? 'success' : 'destructive'}>
                            {t.portal.enabled ? '门户已启用' : '门户停用'}
                          </Badge>
                        )}
                        <Badge tone={isEditingThis ? 'primary' : 'outline'}>
                          {t.key_count} Key
                        </Badge>
                      </div>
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

                    <div className="mt-3 flex flex-col gap-2">
                      {budgetItems.length === 0 ? (
                        <div className="flex items-center justify-between text-[12px]">
                          <span className="text-[var(--e-muted)]">团队共享预算</span>
                          <span className="font-mono text-[var(--e-text)]">
                            {t.spent_total_usd > 0
                              ? `累计已用 ${fmtUSD(t.spent_total_usd)} · 不限`
                              : '不限'}
                          </span>
                        </div>
                      ) : (
                        budgetItems.map((it) => {
                          const pct = Math.min((it.spent / it.cap) * 100, 100)
                          const barColor =
                            pct >= 100
                              ? 'var(--e-danger)'
                              : pct >= 80
                                ? 'var(--e-warning)'
                                : 'var(--e-primary)'
                          return (
                            <div key={it.key}>
                              <div className="flex items-center justify-between text-[12px]">
                                <span className="text-[var(--e-muted)]">{it.label}预算</span>
                                <span className="font-mono text-[var(--e-text)]">
                                  {it.spent > 0 ? fmtUSD(it.spent) : '$0'} / {fmtUSD(it.cap)}
                                </span>
                              </div>
                              <div className="mt-1 h-1.5 w-full overflow-hidden rounded-full bg-[var(--e-subtle)]">
                                <div
                                  className="h-full rounded-full"
                                  style={{ width: `${pct}%`, backgroundColor: barColor }}
                                />
                              </div>
                            </div>
                          )
                        })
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
              {selectedTeam === '' ? '全部虚拟 Key' : `团队「${selectedTeam}」的虚拟 Key`}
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
            description={
              teams.length === 0
                ? '请先创建一个团队，再在其下按细分用途签发虚拟 Key。'
                : '在已有团队下按细分用途（生产 / 测试 / 开发）签发虚拟 Key，支持独立多周期预算与随时轮换。'
            }
            action={
              teams.length === 0 ? (
                <Button onClick={openCreateTeam}>
                  <IconPlus size={15} />
                  <span>创建第一个团队</span>
                </Button>
              ) : (
                <Button onClick={() => openCreateKey()}>
                  <IconKey size={15} />
                  <span>签发第一个虚拟 Key</span>
                </Button>
              )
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
                  <th>单 Key 预算</th>
                  <th>最后使用</th>
                  <th className="num">操作</th>
                </tr>
              </thead>
              <tbody>
                {filteredKeys.length === 0 ? (
                  <tr>
                    <td colSpan={7} className="py-10 text-center text-[14px] text-[var(--e-muted)]">
                      当前分组下暂无匹配的虚拟 Key
                    </td>
                  </tr>
                ) : (
                  filteredKeys.map((v) => {
                    const active = editKeyTarget?.app_name === v.app_name
                    const budgetItems = formatKeyBudgets(v)
                    return (
                      <tr
                        key={v.app_name}
                        onClick={() => openEditKey(v)}
                        className={cn('cursor-pointer', active && 'is-active')}
                      >
                        <td className="whitespace-nowrap">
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
                          className="max-w-[116px] truncate whitespace-nowrap font-mono text-[12px] text-[var(--e-muted)]"
                          title={v.key_prefix}
                        >
                          {v.key_prefix}…
                        </td>
                        <td>
                          {budgetItems.length === 0 ? (
                            <span className="text-[13px] text-[var(--e-muted)]">不限</span>
                          ) : (
                            <div className="flex flex-wrap items-center gap-1">
                              {budgetItems.map((it) => (
                                <Badge key={it.label} tone="outline" className="font-mono">
                                  {it.label} {it.amount}
                                </Badge>
                              ))}
                            </div>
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
                              className="gap-1 px-2"
                              onClick={() => setConfirmRotateKey(v)}
                            >
                              <IconRefresh size={13} />
                              <span>轮换</span>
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
          <div className="sm:col-span-2">
            <div className="mb-2 flex items-center justify-between">
              <span className="text-[13px] font-semibold text-[var(--e-text)]">
                团队共享预算上限（USD）
              </span>
              <span className="text-[11.5px] text-[var(--e-muted)]">
                留空或 0 = 不限；四项可任意组合同时生效
              </span>
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="每日上限" hint="UTC 零点重置">
                <Input
                  value={tDaily}
                  placeholder="不限"
                  inputMode="decimal"
                  onChange={(e) => setTDaily(e.target.value)}
                />
              </Field>
              <Field label="每周上限" hint="UTC 周一零点重置">
                <Input
                  value={tWeekly}
                  placeholder="不限"
                  inputMode="decimal"
                  onChange={(e) => setTWeekly(e.target.value)}
                />
              </Field>
              <Field label="每月上限" hint="UTC 每月 1 日重置">
                <Input
                  value={tMonthly}
                  placeholder="50.00"
                  inputMode="decimal"
                  onChange={(e) => setTMonthly(e.target.value)}
                />
              </Field>
              <Field label="累计上限" hint="历史总消费硬上限">
                <Input
                  value={tTotal}
                  placeholder="不限"
                  inputMode="decimal"
                  onChange={(e) => setTTotal(e.target.value)}
                />
              </Field>
            </div>
          </div>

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

          {liveEditingTeam && (
            <div className="sm:col-span-2">
              <div className="flex items-center justify-between">
                <span className="inline-flex items-center gap-1.5 text-[13px] font-semibold text-[var(--e-text)]">
                  <IconShield size={14} className="text-[var(--e-primary)]" />
                  <span>公网门户登录（团队名 + 密码 + OTP）</span>
                </span>
                {liveEditingTeam.portal?.configured && (
                  <Badge tone={liveEditingTeam.portal.enabled ? 'success' : 'destructive'}>
                    {liveEditingTeam.portal.enabled ? '已启用（强制 OTP）' : '已停用'}
                  </Badge>
                )}
              </div>

              <div className="mt-2 flex flex-col gap-3 rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-3.5">
                {!liveEditingTeam.portal?.configured ? (
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <p className="text-[12.5px] text-[var(--e-muted)]">
                      开通后立即生成初始密码与 OTP 二维码，由你交付给团队负责人导入验证器；团队不可自行改密或解绑 OTP。
                    </p>
                    <Button
                      size="sm"
                      disabled={portalBusy}
                      onClick={() => portalEnable(liveEditingTeam.name)}
                    >
                      <IconShield size={14} />
                      <span>{portalBusy ? '开通中…' : '开通门户并生成密码与 OTP'}</span>
                    </Button>
                  </div>
                ) : (
                  <>
                    <div className="grid grid-cols-2 gap-2 text-[12px]">
                      <div>
                        <span className="text-[var(--e-muted)]">登录团队名：</span>
                        <span className="font-mono font-semibold text-[var(--e-text)]">
                          {liveEditingTeam.name}
                        </span>
                      </div>
                      <div>
                        <span className="text-[var(--e-muted)]">活跃会话：</span>
                        <span className="font-mono font-medium text-[var(--e-text)]">
                          {liveEditingTeam.portal.active_sessions}
                        </span>
                      </div>
                      <div className="col-span-2">
                        <span className="text-[var(--e-muted)]">最近登录：</span>
                        <span className="text-[var(--e-text)]">
                          {liveEditingTeam.portal.last_login_at
                            ? fmtTime(liveEditingTeam.portal.last_login_at)
                            : '尚未登录'}
                        </span>
                      </div>
                    </div>

                    <div className="flex flex-wrap items-center gap-1.5 border-t border-[var(--e-border)] pt-2.5">
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={portalBusy}
                        onClick={() => portalResetPassword(liveEditingTeam.name)}
                      >
                        重置密码
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={portalBusy}
                        onClick={() => portalResetTOTP(liveEditingTeam.name)}
                      >
                        重置 OTP
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={portalBusy}
                        onClick={() =>
                          portalToggleEnabled(
                            liveEditingTeam.name,
                            !liveEditingTeam.portal?.enabled,
                          )
                        }
                      >
                        {liveEditingTeam.portal.enabled ? '停用登录' : '恢复启用'}
                      </Button>
                      {liveEditingTeam.portal.active_sessions > 0 && (
                        <Button
                          size="sm"
                          variant="ghost"
                          disabled={portalBusy}
                          onClick={() => portalRevokeSessions(liveEditingTeam.name)}
                        >
                          踢下线
                        </Button>
                      )}
                    </div>
                  </>
                )}
              </div>
            </div>
          )}
        </div>
        {teamErr && <p className="mt-3 text-[13px] text-[var(--e-danger)]">{teamErr}</p>}
      </Drawer>

      {/* 右侧抽屉：签发虚拟 Key */}
      <Drawer
        open={createOpen}
        title="签发虚拟 Key"
        description="虚拟 Key 必须归属一个团队，同团队内 Key 名唯一。预算四项可只填一项或任意组合生效。"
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
        <div className="flex flex-col gap-5">
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="所属团队">
              <Select value={vkTeam} onChange={(e) => setVkTeam(e.target.value)}>
                {teams.map((t) => (
                  <option key={t.name} value={t.name}>
                    {t.name}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label="Key 名称" hint={`完整标识：${vkTeam}/${vkLabel || 'prod'}`}>
              <Input
                value={vkLabel}
                autoFocus
                placeholder="prod"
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
          </div>

          <div className="border-t border-[var(--e-border)] pt-5">
            <h4 className="text-[13px] font-semibold text-[var(--e-brand-deep)]">
              单 Key 预算上限（USD，可选）
            </h4>
            <p className="mt-0.5 mb-3.5 text-[12px] text-[var(--e-muted)]">
              四项相互独立，可只填一项或同时启用多项；留空或填 0 表示该维度不限。
            </p>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="每日预算" hint="UTC 每日 00:00 重置">
                <Input
                  value={cDaily}
                  placeholder="不限"
                  inputMode="decimal"
                  onChange={(e) => setCDaily(e.target.value)}
                />
              </Field>
              <Field label="每周预算" hint="UTC 每周一 00:00 重置">
                <Input
                  value={cWeekly}
                  placeholder="不限"
                  inputMode="decimal"
                  onChange={(e) => setCWeekly(e.target.value)}
                />
              </Field>
              <Field label="每月预算" hint="UTC 每月 1 日重置">
                <Input
                  value={cMonthly}
                  placeholder="不限"
                  inputMode="decimal"
                  onChange={(e) => setCMonthly(e.target.value)}
                />
              </Field>
              <Field label="累计预算" hint="历史总累计上限">
                <Input
                  value={cTotal}
                  placeholder="不限"
                  inputMode="decimal"
                  onChange={(e) => setCTotal(e.target.value)}
                />
              </Field>
            </div>
          </div>

          {createErr && <p className="text-[13px] text-[var(--e-danger)]">{createErr}</p>}
        </div>
      </Drawer>

      {/* 右侧抽屉：统一编辑虚拟 Key（归属用途 + 四维预算 + 轮换/删除） */}
      <Drawer
        open={editKeyTarget !== null}
        title={`配置虚拟 Key：${editKeyTarget?.app_name ?? ''}`}
        description="实时调整团队归属、用途标签与四维预算上限，不会改变原有密钥值；如需更换密钥请点击左下角「轮换 Key」。"
        width="max-w-[500px]"
        onClose={() => setEditKeyApp(null)}
        headerExtra={
          editKeyTarget ? (
            <div className="flex flex-wrap items-center gap-2 text-[12px]">
              <Badge tone="primary">{editKeyTarget.team_name}</Badge>
              <span className="font-mono text-[var(--e-muted)]">
                前缀：{editKeyTarget.key_prefix}…
              </span>
            </div>
          ) : undefined
        }
        footerLeft={
          editKeyTarget ? (
            <>
              <Button
                size="sm"
                variant="outline"
                onClick={() => setConfirmRotateKey(editKeyTarget)}
              >
                <IconRefresh size={14} />
                <span>轮换 Key</span>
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
            <h4 className="text-[13px] font-semibold text-[var(--e-brand-deep)]">
              单 Key 预算上限（USD）
            </h4>
            <p className="mt-0.5 mb-3.5 text-[12px] text-[var(--e-muted)]">
              可只填一项或四项同时组合生效（同时叠加团队共享预算）；留空或 0 表示该维度不限。
            </p>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="每日预算" hint="UTC 每日 00:00 重置">
                <Input
                  value={eDaily}
                  placeholder="不限"
                  inputMode="decimal"
                  onChange={(e) => setEDaily(e.target.value)}
                />
              </Field>
              <Field label="每周预算" hint="UTC 每周一 00:00 重置">
                <Input
                  value={eWeekly}
                  placeholder="不限"
                  inputMode="decimal"
                  onChange={(e) => setEWeekly(e.target.value)}
                />
              </Field>
              <Field label="每月预算" hint="UTC 每月 1 日重置">
                <Input
                  value={eMonthly}
                  placeholder="不限"
                  inputMode="decimal"
                  onChange={(e) => setEMonthly(e.target.value)}
                />
              </Field>
              <Field label="累计预算" hint="历史总累计上限">
                <Input
                  value={eTotal}
                  placeholder="不限"
                  inputMode="decimal"
                  onChange={(e) => setETotal(e.target.value)}
                />
              </Field>
            </div>
          </div>

          {editKeyErr && <p className="text-[13px] text-[var(--e-danger)]">{editKeyErr}</p>}
        </div>
      </Drawer>

      {/* 轮换 Key 确认弹窗 */}
      <Dialog
        open={confirmRotateKey !== null}
        title="确认轮换虚拟 Key"
        description={`为 "${confirmRotateKey?.app_name ?? ''}" 生成全新密钥，旧密钥将立即失效。`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmRotateKey(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmRotateKey(null)}>
              取消
            </Button>
            <Button onClick={confirmRotate} disabled={busy}>
              <IconRefresh size={14} />
              <span>立即轮换</span>
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">
          原有团队归属、用途标签、预算上限与历史用量账单全部保留；新明文密钥生成后仅展示一次。
        </p>
      </Dialog>

      {/* 一次性门户凭据（密码与 OTP 二维码）交付弹窗 */}
      <Dialog
        open={Boolean(portalIssued)}
        title={
          portalIssued?.kind === 'reset_password'
            ? '团队门户密码已重置'
            : portalIssued?.kind === 'reset_totp'
              ? '团队 OTP 密钥已重置'
              : '团队公网门户已开通'
        }
        description="敏感凭据仅展示这一次，请通过安全渠道交付给该团队负责人（历史会话已全部吊销）。"
        maxWidth="max-w-md"
        onClose={() => setPortalIssued(null)}
        footer={<Button onClick={() => setPortalIssued(null)}>我已交付保存</Button>}
      >
        {portalIssued && (
          <div className="flex flex-col gap-3.5">
            <div className="rounded-md border border-[var(--e-border)] bg-[var(--e-bg)] p-3 text-[13px]">
              <div className="flex items-center justify-between">
                <span className="text-[var(--e-muted)]">登录团队名</span>
                <span className="font-mono font-semibold text-[var(--e-text)]">
                  {portalIssued.teamName}
                </span>
              </div>
              {portalIssued.password && (
                <div className="mt-2 border-t border-[var(--e-border)] pt-2">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[11.5px] text-[var(--e-muted)]">
                      登录密码（仅显示一次）
                    </span>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 px-2 text-[11.5px]"
                      onClick={() => {
                        navigator.clipboard?.writeText(
                          `团队名: ${portalIssued.teamName}\n密码: ${portalIssued.password}`,
                        )
                        setPortalPwdCopied(true)
                        setTimeout(() => setPortalPwdCopied(false), 1800)
                      }}
                    >
                      {portalPwdCopied ? <IconCheck size={12} /> : <IconCopy size={12} />}
                      <span>{portalPwdCopied ? '已复制' : '复制账号密码'}</span>
                    </Button>
                  </div>
                  <div className="mt-1 font-mono text-[15px] font-bold tracking-wide text-[var(--e-primary)] select-all">
                    {portalIssued.password}
                  </div>
                </div>
              )}
            </div>

            {portalIssued.totpSecret && (
              <div className="flex flex-col items-center gap-3 rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-3.5">
                <div className="text-center text-[12px] text-[var(--e-muted)]">
                  请团队负责人用 Google Authenticator / Apple 密码 / 1Password 扫描下方二维码
                </div>
                <div className="rounded-lg border border-[var(--e-border)] bg-white p-2">
                  {portalQRDataUrl ? (
                    <img
                      src={portalQRDataUrl}
                      alt="团队 OTP 二维码"
                      width={188}
                      height={188}
                      className="block h-[188px] w-[188px]"
                    />
                  ) : (
                    <div className="flex h-[188px] w-[188px] items-center justify-center text-[12px] text-neutral-500">
                      二维码生成中…
                    </div>
                  )}
                </div>
                <div className="flex w-full items-center justify-between gap-2 rounded-md border border-[var(--e-border)] bg-[var(--e-surface)] px-3 py-2">
                  <div className="min-w-0">
                    <div className="text-[11px] text-[var(--e-muted)]">手动输入密钥（Base32）</div>
                    <div className="break-all font-mono text-[12px] font-semibold leading-snug text-[var(--e-text)] select-all">
                      {formatSecretGroups(portalIssued.totpSecret)}
                    </div>
                  </div>
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => {
                      navigator.clipboard?.writeText(portalIssued.totpSecret ?? '')
                      setPortalSecretCopied(true)
                      setTimeout(() => setPortalSecretCopied(false), 1800)
                    }}
                  >
                    {portalSecretCopied ? <IconCheck size={13} /> : <IconCopy size={13} />}
                    <span>{portalSecretCopied ? '已复制' : '复制'}</span>
                  </Button>
                </div>
              </div>
            )}

            <p className="text-[12px] text-[var(--e-muted)]">
              公网门户登录强制校验「团队名 + 密码 + 6 位 OTP」，团队无法自行修改密码或重置 OTP。
            </p>
          </div>
        )}
      </Dialog>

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
            <Button
              variant="destructive"
              disabled={(confirmDelTeam?.key_count ?? 0) > 0}
              onClick={confirmRemoveTeam}
            >
              删除团队
            </Button>
          </>
        }
      >
        {(confirmDelTeam?.key_count ?? 0) > 0 ? (
          <p className="text-[13px] text-[var(--e-danger)]">
            该团队下仍有 {confirmDelTeam?.key_count} 把虚拟 Key。为避免孤立 Key，请先将这些 Key 迁移到其他团队或删除后再删除团队。
          </p>
        ) : (
          <p className="text-[13px] text-[var(--e-muted)]">
            删除后团队配置不可恢复，历史用量账单会保留在数据库中。
          </p>
        )}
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
          该操作不可撤销；如只是怀疑泄漏需要更换凭证，建议使用「轮换 Key」原地替换。
        </p>
      </Dialog>
    </div>
  )
}
