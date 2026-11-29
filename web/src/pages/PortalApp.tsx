import { useCallback, useEffect, useMemo, useState } from 'react'
import QRCode from 'qrcode'
import {
  ApiError,
  downloadPortalUsageCSV,
  portalApi,
  type BudgetPeriod,
  type PortalAllowedModelsResp,
  type PortalDimensionRow,
  type PortalLoginResp,
  type PortalMeResp,
  type PortalTeam,
  type PortalTOTPSetupRequired,
  type Stats,
  type UsageRow,
  type VKeyCreated,
  type VKeyRow,
} from '../api'
import {
  IconChart,
  IconCheck,
  IconChevronRight,
  IconCopy,
  IconDownload,
  IconKey,
  IconLayers,
  IconLock,
  IconLogOut,
  IconMoon,
  IconPlus,
  IconRefresh,
  IconShield,
  IconSun,
  IconTag,
  IconX,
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
  Segmented,
  Toast,
  type BadgeTone,
} from '../components/ui'
import { VeyraLogo } from '../components/VeyraLogo'
import { cn, fmtMs, fmtNum, fmtTime, fmtTokens, fmtUSD } from '../lib/utils'

type PortalTab = 'overview' | 'keys' | 'models' | 'dimensions'

const PORTAL_TABS: Array<{
  id: PortalTab
  label: string
  mobileLabel: string
  icon: typeof IconChart
}> = [
  { id: 'overview', label: '用量总览', mobileLabel: '总览', icon: IconChart },
  { id: 'keys', label: '应用 Key', mobileLabel: 'Key', icon: IconKey },
  { id: 'models', label: '可用模型', mobileLabel: '模型', icon: IconLayers },
  { id: 'dimensions', label: '统计维度', mobileLabel: '维度', icon: IconTag },
]

const WINDOWS = [
  { value: '1h', label: '1 小时' },
  { value: '24h', label: '24 小时' },
  { value: '7d', label: '7 天' },
  { value: '30d', label: '30 天' },
  { value: '', label: '全部' },
]

const PERIOD_LABELS: Record<BudgetPeriod, string> = {
  daily: '每日',
  weekly: '每周',
  monthly: '每月',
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

export default function PortalApp({
  surfaceMode,
  dark,
  setDark,
  onSwitchToAdmin,
}: {
  surfaceMode: 'portal' | 'combined'
  dark: boolean
  setDark: (v: boolean) => void
  onSwitchToAdmin?: () => void
}) {
  const [booting, setBooting] = useState(true)
  const [team, setTeam] = useState<PortalTeam | null>(null)
  const [tab, setTab] = useState<PortalTab>('overview')
  const [fatal, setFatal] = useState('')
  const [toast, setToast] = useState('')

  // 登录表单状态
  const [loginTeam, setLoginTeam] = useState('')
  const [loginPassword, setLoginPassword] = useState('')
  const [loginOTP, setLoginOTP] = useState('')
  const [loginErr, setLoginErr] = useState('')
  const [loginBusy, setLoginBusy] = useState(false)

  // 首次登录绑定 TOTP 状态
  const [setupInfo, setSetupInfo] = useState<PortalTOTPSetupRequired | null>(null)
  const [qrDataUrl, setQrDataUrl] = useState('')
  const [setupOTP, setSetupOTP] = useState('')
  const [setupErr, setSetupErr] = useState('')
  const [secretCopied, setSecretCopied] = useState(false)

  // 修改密码抽屉
  const [pwdOpen, setPwdOpen] = useState(false)
  const [curPwd, setCurPwd] = useState('')
  const [newPwd, setNewPwd] = useState('')
  const [newPwd2, setNewPwd2] = useState('')
  const [pwdOTP, setPwdOTP] = useState('')
  const [pwdErr, setPwdErr] = useState('')
  const [pwdBusy, setPwdBusy] = useState(false)

  const notify = useCallback((msg: string) => setToast(msg), [])

  const onApiError = useCallback((e: unknown) => {
    if (e instanceof ApiError && e.status === 401) {
      setTeam(null)
      setLoginErr('登录会话已失效，请重新登录')
    } else {
      setFatal(e instanceof Error ? e.message : String(e))
    }
  }, [])

  const refreshMe = useCallback(async () => {
    const me = await portalApi<PortalMeResp>('GET', '/portal/api/me')
    setTeam(me.team)
  }, [])

  // 启动时校验是否已有有效 HttpOnly Cookie 会话
  useEffect(() => {
    portalApi<PortalMeResp>('GET', '/portal/api/me')
      .then((me) => setTeam(me.team))
      .catch(() => {
        /* 未登录则展示登录页 */
      })
      .finally(() => setBooting(false))
  }, [])

  // 本地生成 TOTP 二维码（零外网请求，密钥不离开浏览器）
  useEffect(() => {
    if (!setupInfo) {
      setQrDataUrl('')
      return
    }
    let cancelled = false
    QRCode.toDataURL(setupInfo.otpauth_uri, {
      width: 210,
      margin: 2,
      color: { dark: '#1C1C21', light: '#FFFFFF' },
    })
      .then((url) => {
        if (!cancelled) setQrDataUrl(url)
      })
      .catch(() => {
        if (!cancelled) setQrDataUrl('')
      })
    return () => {
      cancelled = true
    }
  }, [setupInfo])

  async function submitLogin() {
    const name = loginTeam.trim()
    if (!name || !loginPassword) {
      setLoginErr('请输入团队名与密码')
      return
    }
    setLoginErr('')
    setLoginBusy(true)
    try {
      const resp = await portalApi<PortalLoginResp>('POST', '/portal/api/login', {
        team_name: name,
        password: loginPassword,
        otp_code: loginOTP.trim(),
      })
      if (resp.status === 'totp_setup_required') {
        setSetupInfo(resp)
        setSetupOTP('')
        setSetupErr('')
        setSecretCopied(false)
      } else {
        setTeam(resp.team)
        setLoginPassword('')
        setLoginOTP('')
        setSetupInfo(null)
      }
    } catch (e) {
      setLoginErr(e instanceof Error ? e.message : '登录失败')
    } finally {
      setLoginBusy(false)
    }
  }

  async function submitConfirmTOTP() {
    if (!setupInfo) return
    const code = setupOTP.trim()
    if (code.length !== 6) {
      setSetupErr('请输入验证器显示的 6 位数字验证码')
      return
    }
    setSetupErr('')
    setLoginBusy(true)
    try {
      const resp = await portalApi<{ status: 'ok'; team: PortalTeam }>(
        'POST',
        '/portal/api/totp/confirm',
        { setup_token: setupInfo.setup_token, otp_code: code },
      )
      setTeam(resp.team)
      setSetupInfo(null)
      setLoginPassword('')
      setLoginOTP('')
      notify('动态口令（OTP）已绑定成功')
    } catch (e) {
      setSetupErr(e instanceof Error ? e.message : '绑定校验失败')
    } finally {
      setLoginBusy(false)
    }
  }

  async function handleLogout() {
    try {
      await portalApi('POST', '/portal/api/logout')
    } catch {
      /* 忽略 */
    }
    setTeam(null)
    setSetupInfo(null)
    setFatal('')
  }

  async function submitChangePassword() {
    if (!curPwd || !newPwd || !pwdOTP.trim()) {
      setPwdErr('请填写当前密码、新密码与 6 位动态验证码')
      return
    }
    if (newPwd.length < 8) {
      setPwdErr('新密码长度至少需要 8 位')
      return
    }
    if (newPwd !== newPwd2) {
      setPwdErr('两次输入的新密码不一致')
      return
    }
    setPwdErr('')
    setPwdBusy(true)
    try {
      await portalApi('POST', '/portal/api/password', {
        current_password: curPwd,
        new_password: newPwd,
        otp_code: pwdOTP.trim(),
      })
      setPwdOpen(false)
      setCurPwd('')
      setNewPwd('')
      setNewPwd2('')
      setPwdOTP('')
      notify('密码已更新，其余设备的历史会话已自动失效')
    } catch (e) {
      setPwdErr(e instanceof Error ? e.message : '修改密码失败')
    } finally {
      setPwdBusy(false)
    }
  }

  if (booting) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-[var(--e-bg)] text-[14px] text-[var(--e-muted)]">
        正在校验会话…
      </div>
    )
  }

  if (!team) {
    return (
      <div className="flex min-h-screen flex-col bg-[var(--e-bg)]">
        <div className="flex items-center justify-between px-6 py-4">
          <div>
            {surfaceMode === 'combined' && onSwitchToAdmin && (
              <Button variant="ghost" size="sm" onClick={onSwitchToAdmin}>
                切换到超管控制台
              </Button>
            )}
          </div>
          <Button variant="outline" size="sm" onClick={() => setDark(!dark)}>
            {dark ? <IconSun size={15} /> : <IconMoon size={15} />}
            <span>{dark ? '浅色主题' : '紫夜主题'}</span>
          </Button>
        </div>

        <div className="flex flex-1 items-center justify-center px-4 pb-16">
          {setupInfo ? (
            <Card className="w-full max-w-md overflow-hidden">
              <div className="h-1 bg-[var(--e-brand-deep)]" />
              <div className="flex flex-col gap-5 p-6">
                <div className="flex items-center gap-3">
                  <VeyraLogo size={40} />
                  <div>
                    <h1 className="text-[18px] font-semibold leading-tight text-[var(--e-brand-deep)]">
                      绑定动态口令（OTP）
                    </h1>
                    <p className="text-[12px] text-[var(--e-cyan-text)]">
                      团队 <span className="font-mono font-semibold">{setupInfo.team_name}</span>{' '}
                      首次登录安全激活
                    </p>
                  </div>
                </div>

                <p className="text-[13px] leading-relaxed text-[var(--e-muted)]">
                  请使用 Google Authenticator、Apple 密码、1Password 或任意 TOTP
                  验证器扫描下方二维码，并在下方输入生成的 6 位数字验证码完成绑定。
                </p>

                <div className="flex flex-col items-center gap-3 rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-4">
                  <div className="rounded-lg border border-[var(--e-border)] bg-white p-2.5">
                    {qrDataUrl ? (
                      <img
                        src={qrDataUrl}
                        alt="TOTP 二维码"
                        width={196}
                        height={196}
                        className="block h-[196px] w-[196px]"
                      />
                    ) : (
                      <div className="flex h-[196px] w-[196px] items-center justify-center text-[12px] text-neutral-500">
                        二维码生成中…
                      </div>
                    )}
                  </div>

                  <div className="flex w-full items-center justify-between gap-2 rounded-md border border-[var(--e-border)] bg-[var(--e-surface)] px-3 py-2">
                    <div className="min-w-0">
                      <div className="text-[11px] text-[var(--e-muted)]">手动输入密钥（Base32）</div>
                      <div className="break-all font-mono text-[12px] font-semibold leading-snug text-[var(--e-text)] select-all">
                        {formatSecretGroups(setupInfo.secret)}
                      </div>
                    </div>
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        navigator.clipboard?.writeText(setupInfo.secret)
                        setSecretCopied(true)
                        setTimeout(() => setSecretCopied(false), 1800)
                      }}
                    >
                      {secretCopied ? <IconCheck size={14} /> : <IconCopy size={14} />}
                      <span>{secretCopied ? '已复制' : '复制'}</span>
                    </Button>
                  </div>
                </div>

                <Field
                  label="6 位动态验证码（OTP）"
                  hint="扫码添加后，输入验证器当前显示的 6 位数字"
                  error={setupErr}
                >
                  <Input
                    value={setupOTP}
                    autoFocus
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    maxLength={6}
                    placeholder="000000"
                    className="font-mono tracking-[0.2em]"
                    onChange={(e) => setSetupOTP(e.target.value.replace(/\D/g, '').slice(0, 6))}
                    onKeyDown={(e) => e.key === 'Enter' && submitConfirmTOTP()}
                  />
                </Field>

                <div className="flex flex-col gap-2">
                  <Button onClick={submitConfirmTOTP} disabled={loginBusy} className="w-full">
                    <IconShield size={15} />
                    <span>{loginBusy ? '校验中…' : '确认绑定并进入门户'}</span>
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => {
                      setSetupInfo(null)
                      setSetupErr('')
                    }}
                  >
                    返回登录页
                  </Button>
                </div>
              </div>
            </Card>
          ) : (
            <Card className="w-full max-w-sm overflow-hidden">
              <div className="h-1 bg-[var(--e-brand-deep)]" />
              <div className="flex flex-col gap-5 p-6">
                <div className="flex items-center gap-3">
                  <VeyraLogo size={40} />
                  <div>
                    <h1 className="text-[18px] font-semibold leading-tight text-[var(--e-brand-deep)]">
                      Veyra 团队门户
                    </h1>
                    <p className="text-[12px] text-[var(--e-cyan-text)]">
                      团队自助用量与虚拟 Key 工作台
                    </p>
                  </div>
                </div>

                <div className="flex flex-col gap-3.5">
                  <Field label="团队名">
                    <Input
                      value={loginTeam}
                      autoFocus
                      autoComplete="username"
                      placeholder="输入分配给你的团队名"
                      onChange={(e) => setLoginTeam(e.target.value)}
                      onKeyDown={(e) => e.key === 'Enter' && submitLogin()}
                    />
                  </Field>

                  <Field label="密码">
                    <Input
                      type="password"
                      value={loginPassword}
                      autoComplete="current-password"
                      placeholder="输入门户登录密码"
                      onChange={(e) => setLoginPassword(e.target.value)}
                      onKeyDown={(e) => e.key === 'Enter' && submitLogin()}
                    />
                  </Field>

                  <Field
                    label="动态验证码（OTP）"
                    hint="6 位数字；首次登录或重置 OTP 后可留空，验证密码后引导扫码绑定。"
                    error={loginErr}
                  >
                    <Input
                      value={loginOTP}
                      inputMode="numeric"
                      autoComplete="one-time-code"
                      maxLength={6}
                      placeholder="首次登录可留空"
                      className="font-mono tracking-[0.18em]"
                      onChange={(e) => setLoginOTP(e.target.value.replace(/\D/g, '').slice(0, 6))}
                      onKeyDown={(e) => e.key === 'Enter' && submitLogin()}
                    />
                  </Field>
                </div>

                <Button onClick={submitLogin} disabled={loginBusy} className="w-full">
                  <IconLock size={15} />
                  <span>{loginBusy ? '验证中…' : '登录团队门户'}</span>
                </Button>
              </div>
            </Card>
          )}
        </div>
      </div>
    )
  }

  return (
    <div className="min-h-screen bg-[var(--e-bg)] text-[var(--e-text)] md:flex">
      {/* 桌面端左侧固定侧边栏 */}
      <aside className="hidden w-[204px] shrink-0 border-r border-[var(--e-border)] bg-[var(--e-surface)] md:sticky md:top-0 md:flex md:h-screen md:flex-col">
        <div className="flex h-[56px] items-center border-b border-[var(--e-border)] px-4">
          <button
            type="button"
            onClick={() => setTab('overview')}
            className="flex min-w-0 items-center gap-2.5 rounded-md py-1 text-left"
          >
            <VeyraLogo size={32} />
            <div className="min-w-0">
              <div className="truncate text-[15px] font-bold leading-tight tracking-tight text-[var(--e-brand-deep)]">
                {team.name}
              </div>
              <div className="text-[11px] leading-tight text-[var(--e-muted)]">Veyra 团队门户</div>
            </div>
          </button>
        </div>

        <nav aria-label="团队门户导航" className="flex flex-1 flex-col gap-1 overflow-y-auto px-3 py-4">
          <div className="px-2.5 pb-1.5 text-[11px] font-semibold tracking-wider text-[var(--e-muted)]">
            团队工作台
          </div>
          {PORTAL_TABS.map((t) => {
            const Icon = t.icon
            const active = tab === t.id
            return (
              <button
                key={t.id}
                type="button"
                aria-current={active ? 'page' : undefined}
                onClick={() => setTab(t.id)}
                className={cn(
                  'relative flex h-9 w-full items-center gap-2.5 rounded-md px-3 text-left text-[14px] transition-colors duration-150',
                  active
                    ? 'bg-[var(--e-primary-soft)] font-semibold text-[var(--e-primary)]'
                    : 'font-medium text-[var(--e-muted)] hover:bg-[var(--e-subtle)] hover:text-[var(--e-text)]',
                )}
              >
                {active && (
                  <span className="absolute left-0 top-1.5 bottom-1.5 w-[3px] rounded-r-full bg-[var(--e-primary)]" />
                )}
                <Icon size={16} className="shrink-0" />
                <span className="truncate">{t.label}</span>
              </button>
            )
          })}
        </nav>

        <div className="flex flex-col gap-1 border-t border-[var(--e-border)] p-3">
          <button
            type="button"
            onClick={() => {
              setPwdErr('')
              setPwdOpen(true)
            }}
            className="flex h-9 w-full items-center gap-2.5 rounded-md px-3 text-[13px] font-medium text-[var(--e-muted)] transition-colors duration-150 hover:bg-[var(--e-subtle)] hover:text-[var(--e-text)]"
          >
            <IconShield size={15} />
            <span>修改密码</span>
          </button>
          <button
            type="button"
            onClick={() => setDark(!dark)}
            className="flex h-9 w-full items-center gap-2.5 rounded-md border border-[var(--e-border)] bg-[var(--e-surface)] px-3 text-[13px] font-medium text-[var(--e-text)] transition-colors duration-150 hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)] hover:text-[var(--e-primary)]"
          >
            {dark ? <IconSun size={15} /> : <IconMoon size={15} />}
            <span>{dark ? '切换浅色主题' : '切换紫夜主题'}</span>
          </button>
          <button
            type="button"
            onClick={handleLogout}
            className="flex h-9 w-full items-center gap-2.5 rounded-md px-3 text-[13px] font-medium text-[var(--e-muted)] transition-colors duration-150 hover:bg-[var(--e-subtle)] hover:text-[var(--e-text)]"
          >
            <IconLogOut size={15} />
            <span>退出登录</span>
          </button>
        </div>
      </aside>

      {/* 移动端顶栏 */}
      <header className="sticky top-0 z-30 border-b border-[var(--e-border)] bg-[var(--e-surface)] md:hidden">
        <div className="flex h-[50px] items-center justify-between px-4">
          <button
            type="button"
            onClick={() => setTab('overview')}
            className="flex min-w-0 items-center gap-2 text-left"
          >
            <VeyraLogo size={28} />
            <span className="truncate text-[15px] font-bold tracking-tight text-[var(--e-brand-deep)]">
              {team.name}
            </span>
          </button>
          <div className="flex items-center gap-1.5">
            <Button variant="outline" size="sm" onClick={() => setDark(!dark)}>
              {dark ? <IconSun size={15} /> : <IconMoon size={15} />}
              <span>{dark ? '浅色' : '紫夜'}</span>
            </Button>
            <Button variant="ghost" size="sm" onClick={handleLogout}>
              <IconLogOut size={15} />
            </Button>
          </div>
        </div>
        <nav
          aria-label="移动端导航"
          className="grid grid-cols-4 gap-0.5 border-t border-[var(--e-border)] px-1.5 py-1.5"
        >
          {PORTAL_TABS.map((t) => {
            const Icon = t.icon
            const active = tab === t.id
            return (
              <button
                key={t.id}
                type="button"
                aria-current={active ? 'page' : undefined}
                onClick={() => setTab(t.id)}
                className={cn(
                  'inline-flex h-8 items-center justify-center gap-1 rounded-md px-1 text-[12px] font-medium transition-colors duration-150',
                  active
                    ? 'bg-[var(--e-primary-soft)] text-[var(--e-primary)]'
                    : 'text-[var(--e-muted)] hover:bg-[var(--e-subtle)] hover:text-[var(--e-text)]',
                )}
              >
                <Icon size={13} className="shrink-0" />
                <span className="whitespace-nowrap">{t.mobileLabel}</span>
              </button>
            )
          })}
        </nav>
      </header>

      <div className="min-w-0 flex-1">
        <main className="mx-auto w-full max-w-[1200px] px-4 py-6 sm:px-6">
          {fatal && (
            <div className="mb-5">
              <Alert
                tone="danger"
                title="请求失败"
                action={
                  <Button size="sm" variant="ghost" onClick={() => setFatal('')}>
                    关闭
                  </Button>
                }
              >
                {fatal}
              </Alert>
            </div>
          )}

          {tab === 'overview' && (
            <PortalOverviewTab
              team={team}
              onRefreshTeam={refreshMe}
              onError={onApiError}
              onNotify={notify}
            />
          )}
          {tab === 'keys' && (
            <PortalKeysTab
              team={team}
              onRefreshTeam={refreshMe}
              onError={onApiError}
              onNotify={notify}
            />
          )}
          {tab === 'models' && (
            <PortalModelsTab team={team} onError={onApiError} onNotify={notify} />
          )}
          {tab === 'dimensions' && (
            <PortalDimensionsTab team={team} onError={onApiError} onNotify={notify} />
          )}
        </main>
      </div>

      {/* 修改密码抽屉 */}
      <Drawer
        open={pwdOpen}
        title="修改门户密码"
        description="修改密码需要校验当前密码与 6 位动态验证码，成功后其余设备的历史会话将自动失效。"
        width="max-w-[440px]"
        onClose={() => setPwdOpen(false)}
        footer={
          <>
            <Button variant="outline" onClick={() => setPwdOpen(false)}>
              取消
            </Button>
            <Button onClick={submitChangePassword} disabled={pwdBusy}>
              {pwdBusy ? '提交中…' : '确认修改'}
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-4">
          <Field label="当前密码">
            <Input
              type="password"
              value={curPwd}
              autoFocus
              onChange={(e) => setCurPwd(e.target.value)}
            />
          </Field>
          <Field label="新密码" hint="至少 8 位，建议包含大小写字母与数字">
            <Input type="password" value={newPwd} onChange={(e) => setNewPwd(e.target.value)} />
          </Field>
          <Field label="确认新密码">
            <Input type="password" value={newPwd2} onChange={(e) => setNewPwd2(e.target.value)} />
          </Field>
          <Field label="6 位动态验证码（OTP）" error={pwdErr}>
            <Input
              value={pwdOTP}
              inputMode="numeric"
              maxLength={6}
              placeholder="000000"
              className="font-mono tracking-[0.2em]"
              onChange={(e) => setPwdOTP(e.target.value.replace(/\D/g, '').slice(0, 6))}
            />
          </Field>
        </div>
      </Drawer>

      <Toast message={toast} onClose={() => setToast('')} />
    </div>
  )
}

// ---- Tab 1: 团队用量总览 ----

function PortalOverviewTab({
  team,
  onRefreshTeam,
  onError,
  onNotify,
}: {
  team: PortalTeam
  onRefreshTeam: () => Promise<void>
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [since, setSince] = useState('24h')
  const [by, setBy] = useState<'vkey' | 'provider'>('vkey')
  const [stats, setStats] = useState<Stats | null>(null)
  const [rows, setRows] = useState<UsageRow[]>([])
  const [loading, setLoading] = useState(false)
  const [exporting, setExporting] = useState(false)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const qs = new URLSearchParams()
      if (since) qs.set('since', since)
      const uqs = new URLSearchParams(qs)
      uqs.set('by', by)
      const [st, ur] = await Promise.all([
        portalApi<Stats>('GET', `/portal/api/stats?${qs.toString()}`),
        portalApi<UsageRow[]>('GET', `/portal/api/usage?${uqs.toString()}`),
      ])
      setStats(st)
      setRows(ur)
      await onRefreshTeam()
    } catch (e) {
      onError(e)
    } finally {
      setLoading(false)
    }
  }, [since, by, onRefreshTeam, onError])

  useEffect(() => {
    load()
  }, [load])

  const errRate =
    stats && stats.requests > 0 ? ((stats.errors / stats.requests) * 100).toFixed(1) : '0.0'
  const budgetPct =
    team.budget_usd > 0 ? Math.min(100, (team.spent_usd / team.budget_usd) * 100) : 0

  async function handleExport() {
    setExporting(true)
    try {
      await downloadPortalUsageCSV(since)
      onNotify('已导出本团队用量明细 CSV')
    } catch (e) {
      onError(e)
    } finally {
      setExporting(false)
    }
  }

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-[22px] font-bold tracking-tight text-[var(--e-text)]">
            {team.name} · 用量总览
          </h1>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            {team.description || '仅展示当前团队名下虚拟 Key 的调用用量与成本核算。'}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Segmented value={since} options={WINDOWS} onChange={setSince} />
          <Button variant="outline" size="sm" onClick={load} disabled={loading}>
            <IconRefresh size={14} className={loading ? 'animate-spin' : ''} />
            <span>刷新</span>
          </Button>
          <Button size="sm" onClick={handleExport} disabled={exporting}>
            <IconDownload size={14} />
            <span>{exporting ? '导出中…' : '导出 CSV'}</span>
          </Button>
        </div>
      </div>

      {team.budget_usd > 0 && (
        <Card className="p-4">
          <div className="flex flex-wrap items-center justify-between gap-2 text-[13px]">
            <div className="flex items-center gap-2">
              <span className="font-semibold text-[var(--e-text)]">团队共享周期预算</span>
              <Badge tone="outline">{PERIOD_LABELS[team.budget_period]}</Badge>
            </div>
            <div className="font-mono text-[13px]">
              <span className="font-semibold text-[var(--e-primary)]">
                {fmtUSD(team.spent_usd)}
              </span>{' '}
              <span className="text-[var(--e-muted)]">/ {fmtUSD(team.budget_usd)}</span>{' '}
              <span className="text-[12px] text-[var(--e-muted)]">({budgetPct.toFixed(1)}%)</span>
            </div>
          </div>
          <div className="mt-2.5 h-2 w-full overflow-hidden rounded-full bg-[var(--e-subtle)]">
            <div
              className="h-full rounded-full transition-all duration-300"
              style={{
                width: `${budgetPct}%`,
                backgroundColor:
                  budgetPct >= 90
                    ? 'var(--e-danger)'
                    : budgetPct >= 75
                      ? 'var(--e-warning)'
                      : 'var(--e-primary)',
              }}
            />
          </div>
        </Card>
      )}

      <div className="grid gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
        <Card className="p-4">
          <div className="text-[12px] font-medium text-[var(--e-muted)]">请求数</div>
          <div className="mt-1 font-mono text-[26px] font-bold tracking-tight">
            {fmtNum(stats?.requests ?? 0)}
          </div>
        </Card>
        <Card className="p-4">
          <div className="text-[12px] font-medium text-[var(--e-muted)]">估算成本</div>
          <div className="mt-1 font-mono text-[26px] font-bold tracking-tight text-[var(--e-primary)]">
            {fmtUSD(stats?.cost_usd ?? 0)}
          </div>
          <div className="mt-0.5 text-[11.5px] text-[var(--e-muted)]">已锁定记账当期单价</div>
        </Card>
        <Card className="p-4">
          <div className="text-[12px] font-medium text-[var(--e-muted)]">输入 tokens</div>
          <div className="mt-1 font-mono text-[26px] font-bold tracking-tight">
            {fmtTokens(stats?.input_tokens ?? 0)}
          </div>
        </Card>
        <Card className="p-4">
          <div className="text-[12px] font-medium text-[var(--e-muted)]">输出 tokens</div>
          <div className="mt-1 font-mono text-[26px] font-bold tracking-tight">
            {fmtTokens(stats?.output_tokens ?? 0)}
          </div>
        </Card>
        <Card className="p-4">
          <div className="text-[12px] font-medium text-[var(--e-muted)]">活跃 Key</div>
          <div className="mt-1 font-mono text-[26px] font-bold tracking-tight">
            {fmtNum(stats?.active_apps ?? 0)}
          </div>
          <div className="mt-0.5 text-[11.5px] text-[var(--e-muted)]">当前时间窗口有调用</div>
        </Card>
        <Card className="p-4">
          <div className="text-[12px] font-medium text-[var(--e-muted)]">错误率</div>
          <div className="mt-1 font-mono text-[26px] font-bold tracking-tight">{errRate}%</div>
          <div className="mt-0.5 text-[11.5px] text-[var(--e-muted)]">
            {fmtNum(stats?.errors ?? 0)} 次失败
          </div>
        </Card>
      </div>

      <Card className="p-4">
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 className="text-[15px] font-semibold text-[var(--e-text)]">用量汇总</h2>
            <p className="text-[12px] text-[var(--e-muted)]">仅统计当前团队的调用记录</p>
          </div>
          <Segmented
            value={by}
            options={[
              { value: 'vkey', label: '按应用 Key' },
              { value: 'provider', label: '按上游' },
            ]}
            onChange={(v) => setBy(v as 'vkey' | 'provider')}
          />
        </div>

        {rows.length === 0 ? (
          <EmptyState title="当前窗口暂无调用记录" description="发起请求后将自动汇总展示。" />
        ) : (
          <div className="e-table-wrap">
            <table className="e-table">
              <thead>
                <tr>
                  <th>{by === 'vkey' ? '应用 Key' : '上游'}</th>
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
                    <td className="font-mono text-[13px] font-medium">{r.label}</td>
                    <td className="num font-mono">{fmtNum(r.requests)}</td>
                    <td className="num font-mono">{fmtTokens(r.input_tokens)}</td>
                    <td className="num font-mono">{fmtTokens(r.output_tokens)}</td>
                    <td className="num font-mono">{fmtNum(r.errors)}</td>
                    <td className="num font-mono font-medium">{fmtUSD(r.cost_usd)}</td>
                    <td className="num font-mono text-[var(--e-muted)]">
                      {fmtMs(r.avg_duration_ms)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  )
}

// ---- Tab 2: 团队虚拟 Key 管理 ----

function PortalKeysTab({
  team,
  onRefreshTeam,
  onError,
  onNotify,
}: {
  team: PortalTeam
  onRefreshTeam: () => Promise<void>
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [rows, setRows] = useState<VKeyRow[]>([])
  const [busy, setBusy] = useState(false)
  const [created, setCreated] = useState<(VKeyCreated & { rotated?: boolean }) | null>(null)
  const [copied, setCopied] = useState(false)

  // 新建 Key 抽屉
  const [createOpen, setCreateOpen] = useState(false)
  const [label, setLabel] = useState('')
  const [purpose, setPurpose] = useState('生产')
  const [cDaily, setCDaily] = useState('')
  const [cWeekly, setCWeekly] = useState('')
  const [cMonthly, setCMonthly] = useState('')
  const [cTotal, setCTotal] = useState('')
  const [createErr, setCreateErr] = useState('')

  // 编辑 Key 抽屉
  const [editTarget, setEditTarget] = useState<VKeyRow | null>(null)
  const [eLabel, setELabel] = useState('')
  const [ePurpose, setEPurpose] = useState('')
  const [eDaily, setEDaily] = useState('')
  const [eWeekly, setEWeekly] = useState('')
  const [eMonthly, setEMonthly] = useState('')
  const [eTotal, setETotal] = useState('')
  const [editErr, setEditErr] = useState('')

  const [confirmRotate, setConfirmRotate] = useState<VKeyRow | null>(null)
  const [confirmDel, setConfirmDel] = useState<VKeyRow | null>(null)

  const load = useCallback(async () => {
    try {
      const vs = await portalApi<VKeyRow[]>('GET', '/portal/api/vkeys')
      setRows(vs)
      await onRefreshTeam()
    } catch (e) {
      onError(e)
    }
  }, [onRefreshTeam, onError])

  useEffect(() => {
    load()
  }, [load])

  function openCreate() {
    setEditTarget(null)
    setLabel('')
    setPurpose('生产')
    setCDaily('')
    setCWeekly('')
    setCMonthly('')
    setCTotal('')
    setCreateErr('')
    setCreateOpen(true)
  }

  function openEdit(v: VKeyRow) {
    setCreateOpen(false)
    setEditTarget(v)
    setELabel(v.label)
    setEPurpose(v.purpose)
    setEDaily(v.budget_daily_usd > 0 ? String(v.budget_daily_usd) : '')
    setEWeekly(v.budget_weekly_usd > 0 ? String(v.budget_weekly_usd) : '')
    setEMonthly(v.budget_monthly_usd > 0 ? String(v.budget_monthly_usd) : '')
    setETotal(v.budget_total_usd > 0 ? String(v.budget_total_usd) : '')
    setEditErr('')
  }

  async function submitCreate() {
    const lbl = label.trim()
    if (!lbl) {
      setCreateErr('请输入 Key 名称（如 prod、test）')
      return
    }
    const d = parseNonNegNumber(cDaily)
    const w = parseNonNegNumber(cWeekly)
    const m = parseNonNegNumber(cMonthly)
    const t = parseNonNegNumber(cTotal)
    if (d === null || w === null || m === null || t === null) {
      setCreateErr('预算金额必须为非负数字')
      return
    }
    setCreateErr('')
    setBusy(true)
    try {
      const res = await portalApi<VKeyCreated>('POST', '/portal/api/vkeys', {
        label: lbl,
        purpose: purpose.trim(),
        budget_daily_usd: d,
        budget_weekly_usd: w,
        budget_monthly_usd: m,
        budget_total_usd: t,
      })
      setCreateOpen(false)
      setCreated(res)
      setCopied(false)
      await load()
    } catch (e) {
      setCreateErr(e instanceof Error ? e.message : '签发失败')
    } finally {
      setBusy(false)
    }
  }

  async function submitEdit() {
    if (!editTarget) return
    const lbl = eLabel.trim()
    if (!lbl) {
      setEditErr('Key 名称不能为空')
      return
    }
    const d = parseNonNegNumber(eDaily)
    const w = parseNonNegNumber(eWeekly)
    const m = parseNonNegNumber(eMonthly)
    const t = parseNonNegNumber(eTotal)
    if (d === null || w === null || m === null || t === null) {
      setEditErr('预算金额必须为非负数字')
      return
    }
    setEditErr('')
    setBusy(true)
    try {
      let currentApp = editTarget.app_name
      if (lbl !== editTarget.label || ePurpose.trim() !== editTarget.purpose) {
        const metaRes = await portalApi<{ app_name: string }>('PATCH', '/portal/api/vkeys/meta', {
          app_name: currentApp,
          label: lbl,
          purpose: ePurpose.trim(),
        })
        currentApp = metaRes.app_name
      }
      await portalApi('PATCH', '/portal/api/vkeys/budgets', {
        app_name: currentApp,
        budget_daily_usd: d,
        budget_weekly_usd: w,
        budget_monthly_usd: m,
        budget_total_usd: t,
      })
      setEditTarget(null)
      onNotify(`已保存 ${currentApp}`)
      await load()
    } catch (e) {
      setEditErr(e instanceof Error ? e.message : '保存失败')
    } finally {
      setBusy(false)
    }
  }

  async function doRotate(v: VKeyRow) {
    setBusy(true)
    try {
      const res = await portalApi<{ app_name: string; key: string; key_prefix: string }>(
        'POST',
        '/portal/api/vkeys/rotate',
        { app_name: v.app_name },
      )
      setConfirmRotate(null)
      setEditTarget(null)
      setCreated({
        ...v,
        key: res.key,
        key_prefix: res.key_prefix,
        rotated: true,
      })
      setCopied(false)
      await load()
    } catch (e) {
      onError(e)
    } finally {
      setBusy(false)
    }
  }

  async function doDelete(v: VKeyRow) {
    setBusy(true)
    try {
      await portalApi('DELETE', `/portal/api/vkeys?app=${encodeURIComponent(v.app_name)}`)
      setConfirmDel(null)
      setEditTarget(null)
      onNotify(`已删除 ${v.app_name}`)
      await load()
    } catch (e) {
      onError(e)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-[22px] font-bold tracking-tight text-[var(--e-text)]">应用 Key</h1>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            管理 <span className="font-mono font-medium">{team.name}</span>{' '}
            团队下的虚拟 Key（可自助签发、轮换、删除及设定单 Key 子预算；总预算与模型权限由超管统一配置）。
          </p>
        </div>
        <Button onClick={openCreate}>
          <IconPlus size={15} />
          <span>签发虚拟 Key</span>
        </Button>
      </div>

      {rows.length === 0 ? (
        <EmptyState
          title="尚未签发虚拟 Key"
          description="点击右上角按钮为你的应用签发第一把虚拟 Key。"
          action={
            <Button onClick={openCreate}>
              <IconKey size={15} />
              <span>签发第一把 Key</span>
            </Button>
          }
        />
      ) : (
        <div className="e-table-wrap">
          <table className="e-table">
            <thead>
              <tr>
                <th>Key 名称</th>
                <th>用途</th>
                <th>Key 前缀</th>
                <th>单 Key 子预算</th>
                <th>最后使用</th>
                <th className="num">操作</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((v) => {
                const budgets = formatKeyBudgets(v)
                return (
                  <tr
                    key={v.app_name}
                    onClick={() => openEdit(v)}
                    className={cn(
                      'cursor-pointer',
                      editTarget?.app_name === v.app_name && 'is-active',
                    )}
                  >
                    <td className="font-mono text-[13px] font-medium">{v.label || v.app_name}</td>
                    <td>
                      {v.purpose ? (
                        <Badge tone={purposeTone(v.purpose)}>{v.purpose}</Badge>
                      ) : (
                        <span className="text-[12px] text-[var(--e-muted)]">—</span>
                      )}
                    </td>
                    <td className="font-mono text-[12px] text-[var(--e-muted)]">{v.key_prefix}…</td>
                    <td>
                      {budgets.length === 0 ? (
                        <span className="text-[13px] text-[var(--e-muted)]">不限</span>
                      ) : (
                        <div className="flex flex-wrap gap-1">
                          {budgets.map((b) => (
                            <Badge key={b.label} tone="outline" className="font-mono">
                              {b.label} {b.amount}
                            </Badge>
                          ))}
                        </div>
                      )}
                    </td>
                    <td className="text-[13px] text-[var(--e-muted)]">{fmtTime(v.last_used_at)}</td>
                    <td className="num" onClick={(e) => e.stopPropagation()}>
                      <div className="inline-flex items-center gap-0.5">
                        <Button
                          size="sm"
                          variant="ghost"
                          className="gap-1 px-2"
                          onClick={() => setConfirmRotate(v)}
                        >
                          <IconRefresh size={13} />
                          <span>轮换</span>
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          className="gap-0.5 px-2"
                          onClick={() => openEdit(v)}
                        >
                          <span>编辑</span>
                          <IconChevronRight size={14} className="text-[var(--e-muted)]" />
                        </Button>
                      </div>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}

      {/* 新建 Key 抽屉 */}
      <Drawer
        open={createOpen}
        title="签发虚拟 Key"
        description={`自动归属团队 ${team.name}，明文 Key 仅在签发成功后展示一次。`}
        width="max-w-[480px]"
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
        <div className="flex flex-col gap-4">
          <Field label="Key 名称" hint="团队内唯一，如 prod、staging、bot">
            <Input
              value={label}
              autoFocus
              placeholder="prod"
              onChange={(e) => setLabel(e.target.value)}
            />
          </Field>
          <Field label="用途标签（可选）">
            <Input value={purpose} onChange={(e) => setPurpose(e.target.value)} />
            <div className="mt-1.5 flex flex-wrap gap-1.5">
              {PURPOSE_PRESETS.map((p) => (
                <button
                  key={p}
                  type="button"
                  onClick={() => setPurpose(p)}
                  className={cn(
                    'h-6 rounded border px-2 text-[11.5px] transition-colors',
                    purpose === p
                      ? 'border-[var(--e-primary)] bg-[var(--e-primary-soft)] font-medium text-[var(--e-primary)]'
                      : 'border-[var(--e-border)] text-[var(--e-muted)] hover:text-[var(--e-text)]',
                  )}
                >
                  {p}
                </button>
              ))}
            </div>
          </Field>
          <div>
            <div className="mb-2 text-[13px] font-semibold">单 Key 子预算（USD，留空或 0 = 不限）</div>
            <div className="grid grid-cols-2 gap-3">
              <Field label="每日上限">
                <Input
                  value={cDaily}
                  inputMode="decimal"
                  placeholder="0"
                  onChange={(e) => setCDaily(e.target.value)}
                />
              </Field>
              <Field label="每周上限">
                <Input
                  value={cWeekly}
                  inputMode="decimal"
                  placeholder="0"
                  onChange={(e) => setCWeekly(e.target.value)}
                />
              </Field>
              <Field label="每月上限">
                <Input
                  value={cMonthly}
                  inputMode="decimal"
                  placeholder="0"
                  onChange={(e) => setCMonthly(e.target.value)}
                />
              </Field>
              <Field label="累计上限">
                <Input
                  value={cTotal}
                  inputMode="decimal"
                  placeholder="0"
                  onChange={(e) => setCTotal(e.target.value)}
                />
              </Field>
            </div>
          </div>
          {createErr && <p className="text-[13px] text-[var(--e-danger)]">{createErr}</p>}
        </div>
      </Drawer>

      {/* 编辑 Key 抽屉 */}
      <Drawer
        open={Boolean(editTarget)}
        title={editTarget ? `编辑 Key：${editTarget.label || editTarget.app_name}` : ''}
        description="可调整名称、用途与四维子预算，或轮换/删除此 Key。"
        width="max-w-[480px]"
        onClose={() => setEditTarget(null)}
        footerLeft={
          editTarget ? (
            <div className="flex items-center gap-1">
              <Button size="sm" variant="outline" onClick={() => setConfirmRotate(editTarget)}>
                <IconRefresh size={13} />
                <span>轮换</span>
              </Button>
              <Button
                size="sm"
                variant="ghost"
                className="text-[var(--e-danger)]"
                onClick={() => setConfirmDel(editTarget)}
              >
                删除
              </Button>
            </div>
          ) : undefined
        }
        footer={
          <>
            <Button variant="outline" onClick={() => setEditTarget(null)}>
              取消
            </Button>
            <Button onClick={submitEdit} disabled={busy}>
              {busy ? '保存中…' : '保存更改'}
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-4">
          <Field label="Key 名称">
            <Input value={eLabel} onChange={(e) => setELabel(e.target.value)} />
          </Field>
          <Field label="用途标签">
            <Input value={ePurpose} onChange={(e) => setEPurpose(e.target.value)} />
          </Field>
          <div>
            <div className="mb-2 text-[13px] font-semibold">单 Key 子预算（USD，0 = 不限）</div>
            <div className="grid grid-cols-2 gap-3">
              <Field label="每日上限">
                <Input
                  value={eDaily}
                  inputMode="decimal"
                  placeholder="0"
                  onChange={(e) => setEDaily(e.target.value)}
                />
              </Field>
              <Field label="每周上限">
                <Input
                  value={eWeekly}
                  inputMode="decimal"
                  placeholder="0"
                  onChange={(e) => setEWeekly(e.target.value)}
                />
              </Field>
              <Field label="每月上限">
                <Input
                  value={eMonthly}
                  inputMode="decimal"
                  placeholder="0"
                  onChange={(e) => setEMonthly(e.target.value)}
                />
              </Field>
              <Field label="累计上限">
                <Input
                  value={eTotal}
                  inputMode="decimal"
                  placeholder="0"
                  onChange={(e) => setETotal(e.target.value)}
                />
              </Field>
            </div>
          </div>
          {editErr && <p className="text-[13px] text-[var(--e-danger)]">{editErr}</p>}
        </div>
      </Drawer>

      {/* 一次性明文 Key 展示弹窗 */}
      <Dialog
        open={Boolean(created)}
        title={created?.rotated ? 'Key 已轮换（旧密钥立即失效）' : '虚拟 Key 签发成功'}
        description="明文密钥仅在此刻展示一次，关闭后无法再次查看，请妥善保存。"
        onClose={() => setCreated(null)}
        footer={<Button onClick={() => setCreated(null)}>我已保存</Button>}
      >
        {created && (
          <div className="flex flex-col gap-3">
            <div className="rounded-md border border-[var(--e-border)] bg-[var(--e-bg)] p-3 font-mono text-[13px] break-all select-all">
              {created.key}
            </div>
            <Button
              variant="outline"
              onClick={() => {
                navigator.clipboard?.writeText(created.key)
                setCopied(true)
                setTimeout(() => setCopied(false), 1800)
              }}
            >
              {copied ? <IconCheck size={14} /> : <IconCopy size={14} />}
              <span>{copied ? '已复制到剪贴板' : '复制虚拟 Key'}</span>
            </Button>
          </div>
        )}
      </Dialog>

      {/* 轮换确认 */}
      <Dialog
        open={Boolean(confirmRotate)}
        title="确认轮换虚拟 Key？"
        description={
          confirmRotate
            ? `轮换 ${confirmRotate.app_name} 将立即生成新密钥，旧密钥会立刻失效。历史用量与预算配置会保留。`
            : ''
        }
        onClose={() => setConfirmRotate(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmRotate(null)}>
              取消
            </Button>
            <Button onClick={() => confirmRotate && doRotate(confirmRotate)} disabled={busy}>
              确认轮换
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">请确保轮换后及时更新对应应用的环境变量。</p>
      </Dialog>

      {/* 删除确认 */}
      <Dialog
        open={Boolean(confirmDel)}
        title="确认删除虚拟 Key？"
        description={confirmDel ? `删除 ${confirmDel.app_name} 后无法恢复，正在使用它的请求将立即返回 401。` : ''}
        onClose={() => setConfirmDel(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDel(null)}>
              取消
            </Button>
            <Button
              variant="destructive"
              onClick={() => confirmDel && doDelete(confirmDel)}
              disabled={busy}
            >
              确认删除
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">历史调用审计记录仍会保留用于成本核算。</p>
      </Dialog>
    </div>
  )
}

// ---- Tab 3: 可用模型与路由（只读） ----

function PortalModelsTab({
  team,
  onError,
  onNotify,
}: {
  team: PortalTeam
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [data, setData] = useState<PortalAllowedModelsResp | null>(null)
  const [copiedId, setCopiedId] = useState('')

  useEffect(() => {
    portalApi<PortalAllowedModelsResp>('GET', '/portal/api/models')
      .then(setData)
      .catch(onError)
  }, [onError])

  function copyModel(id: string) {
    navigator.clipboard?.writeText(id)
    setCopiedId(id)
    onNotify(`已复制模型名：${id}`)
    setTimeout(() => setCopiedId(''), 1500)
  }

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-[22px] font-bold tracking-tight text-[var(--e-text)]">可用模型与路由</h1>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            展示超管为 <span className="font-mono font-medium">{team.name}</span> 放行的模型标识，可直接填入 SDK 的{' '}
            <code className="rounded bg-[var(--e-subtle)] px-1 py-0.5 font-mono text-[12px]">
              model
            </code>{' '}
            字段。
          </p>
        </div>
        {data && (
          <Badge tone={data.restricted ? 'primary' : 'accent'}>
            {data.restricted ? '按团队白名单放行' : '已放行全部白名单模型'}
          </Badge>
        )}
      </div>

      {data && data.routes.length > 0 && (
        <Card className="p-4">
          <h2 className="mb-3 text-[15px] font-semibold">虚拟路由</h2>
          <div className="e-table-wrap">
            <table className="e-table">
              <thead>
                <tr>
                  <th>路由名（model 参数）</th>
                  <th>协议</th>
                  <th>策略</th>
                  <th>说明</th>
                  <th className="num">复制</th>
                </tr>
              </thead>
              <tbody>
                {data.routes.map((rt) => (
                  <tr key={rt.name}>
                    <td className="font-mono text-[13px] font-semibold text-[var(--e-primary)]">
                      {rt.name}
                    </td>
                    <td>
                      <Badge tone="outline">{rt.kind}</Badge>
                    </td>
                    <td className="text-[13px] text-[var(--e-muted)]">
                      {rt.strategy === 'weighted' ? '加权分流' : '优先级降级'}
                    </td>
                    <td className="text-[13px] text-[var(--e-muted)]">{rt.description || '—'}</td>
                    <td className="num">
                      <Button size="sm" variant="ghost" onClick={() => copyModel(rt.name)}>
                        {copiedId === rt.name ? <IconCheck size={14} /> : <IconCopy size={14} />}
                        <span>{copiedId === rt.name ? '已复制' : '复制'}</span>
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Card>
      )}

      <Card className="p-4">
        <h2 className="mb-3 text-[15px] font-semibold">直连白名单模型</h2>
        {!data || data.models.length === 0 ? (
          <EmptyState title="暂无可用的直连模型" description="请联系管理员在超管控制台放行模型。" />
        ) : (
          <div className="e-table-wrap">
            <table className="e-table">
              <thead>
                <tr>
                  <th>模型标识（model 参数）</th>
                  <th>协议</th>
                  <th className="num">输入单价（$/Mtok）</th>
                  <th className="num">输出单价（$/Mtok）</th>
                  <th className="num">复制</th>
                </tr>
              </thead>
              <tbody>
                {data.models.map((m) => (
                  <tr key={m.id}>
                    <td className="font-mono text-[13px] font-medium">{m.id}</td>
                    <td>
                      <Badge tone="outline">{m.kind}</Badge>
                    </td>
                    <td className="num font-mono text-[13px]">
                      {m.price_in_usd_per_mtok > 0 ? `$${m.price_in_usd_per_mtok}` : '—'}
                    </td>
                    <td className="num font-mono text-[13px]">
                      {m.price_out_usd_per_mtok > 0 ? `$${m.price_out_usd_per_mtok}` : '—'}
                    </td>
                    <td className="num">
                      <Button size="sm" variant="ghost" onClick={() => copyModel(m.id)}>
                        {copiedId === m.id ? <IconCheck size={14} /> : <IconCopy size={14} />}
                        <span>{copiedId === m.id ? '已复制' : '复制'}</span>
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  )
}

// ---- Tab 4: 统计维度（只读分析与下钻） ----

function PortalDimensionsTab({
  team,
  onError,
  onNotify,
}: {
  team: PortalTeam
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [dims, setDims] = useState<PortalDimensionRow[]>([])
  const [activeKey, setActiveKey] = useState('')
  const [since, setSince] = useState('24h')
  const [rows, setRows] = useState<UsageRow[]>([])
  const [drillValue, setDrillValue] = useState('')
  const [drillRows, setDrillRows] = useState<UsageRow[]>([])
  const [loading, setLoading] = useState(false)

  useEffect(() => {
    portalApi<PortalDimensionRow[]>('GET', '/portal/api/dimensions')
      .then((list) => {
        setDims(list)
        if (list.length > 0) setActiveKey((prev) => prev || list[0].key)
      })
      .catch(onError)
  }, [onError])

  const activeDim = useMemo(() => dims.find((d) => d.key === activeKey) ?? null, [dims, activeKey])

  const loadUsage = useCallback(async () => {
    if (!activeKey) return
    setLoading(true)
    try {
      const qs = new URLSearchParams({ by: `dim:${activeKey}` })
      if (since) qs.set('since', since)
      const list = await portalApi<UsageRow[]>('GET', `/portal/api/usage?${qs.toString()}`)
      setRows(list)
      if (drillValue) {
        const dqs = new URLSearchParams({
          by: 'vkey',
          dim_key: activeKey,
          dim_value: drillValue,
        })
        if (since) dqs.set('since', since)
        const dlist = await portalApi<UsageRow[]>('GET', `/portal/api/usage?${dqs.toString()}`)
        setDrillRows(dlist)
      } else {
        setDrillRows([])
      }
    } catch (e) {
      onError(e)
    } finally {
      setLoading(false)
    }
  }, [activeKey, since, drillValue, onError])

  useEffect(() => {
    loadUsage()
  }, [loadUsage])

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-[22px] font-bold tracking-tight text-[var(--e-text)]">统计维度</h1>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            查看 <span className="font-mono font-medium">{team.name}</span>{' '}
            在全局已登记自定义维度下的用量分布（维度本身由超管统一登记管理）。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Segmented value={since} options={WINDOWS} onChange={setSince} />
          <Button
            size="sm"
            variant="outline"
            onClick={async () => {
              try {
                await downloadPortalUsageCSV(
                  since,
                  activeKey && drillValue ? { key: activeKey, value: drillValue } : null,
                )
                onNotify('已导出维度明细 CSV')
              } catch (e) {
                onError(e)
              }
            }}
          >
            <IconDownload size={14} />
            <span>导出 CSV</span>
          </Button>
        </div>
      </div>

      {dims.length === 0 ? (
        <EmptyState
          title="尚未登记任何统计维度"
          description="需要管理员在超管控制台登记 X-Veyra-* 统计维度后，此处将自动展示本团队维度分析。"
        />
      ) : (
        <>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {dims.map((d) => {
              const selected = d.key === activeKey
              return (
                <button
                  key={d.key}
                  type="button"
                  onClick={() => {
                    setActiveKey(d.key)
                    setDrillValue('')
                  }}
                  className={cn(
                    'flex flex-col gap-1.5 rounded-lg border p-4 text-left transition-colors duration-150',
                    selected
                      ? 'border-[var(--e-primary)] bg-[var(--e-primary-soft)]'
                      : 'border-[var(--e-border)] bg-[var(--e-surface)] hover:border-[var(--e-primary-ring)]',
                  )}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[15px] font-semibold text-[var(--e-text)]">{d.label}</span>
                    <Badge tone={selected ? 'primary' : 'outline'} className="font-mono">
                      {d.header_name}
                    </Badge>
                  </div>
                  <p className="text-[12.5px] text-[var(--e-muted)]">
                    {d.description || `请求携带 ${d.header_name} 头即可按此维度聚合统计。`}
                  </p>
                </button>
              )
            })}
          </div>

          {activeDim && (
            <Card className="p-4">
              <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h2 className="text-[15px] font-semibold">
                    按「{activeDim.label}」聚合（{activeDim.header_name}）
                  </h2>
                  <p className="text-[12px] text-[var(--e-muted)]">
                    点击任意维度值可下钻查看本团队各 Key 明细
                  </p>
                </div>
                {drillValue && (
                  <Button size="sm" variant="outline" onClick={() => setDrillValue('')}>
                    <IconX size={13} />
                    <span>清除下钻：{drillValue}</span>
                  </Button>
                )}
              </div>

              {loading ? (
                <div className="py-10 text-center text-[13px] text-[var(--e-muted)]">加载中…</div>
              ) : rows.length === 0 ? (
                <EmptyState
                  title="暂无维度调用数据"
                  description={`在请求头中附带 ${activeDim.header_name}: <值> 后将在此处聚合。`}
                />
              ) : (
                <div className="e-table-wrap">
                  <table className="e-table">
                    <thead>
                      <tr>
                        <th>{activeDim.label}</th>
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
                        <tr
                          key={r.label}
                          onClick={() => setDrillValue(r.label)}
                          className={cn('cursor-pointer', drillValue === r.label && 'is-active')}
                        >
                          <td className="font-mono text-[13px] font-medium text-[var(--e-brand-deep)]">
                            {r.label}
                          </td>
                          <td className="num font-mono">{fmtNum(r.requests)}</td>
                          <td className="num font-mono">{fmtTokens(r.input_tokens)}</td>
                          <td className="num font-mono">{fmtTokens(r.output_tokens)}</td>
                          <td className="num font-mono">{fmtNum(r.errors)}</td>
                          <td className="num font-mono font-medium">{fmtUSD(r.cost_usd)}</td>
                          <td className="num font-mono text-[var(--e-muted)]">
                            {fmtMs(r.avg_duration_ms)}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}

              {drillValue && drillRows.length > 0 && (
                <div className="mt-4 border-t border-[var(--e-border)] pt-4">
                  <h3 className="mb-2 text-[13.5px] font-semibold">
                    下钻明细：{activeDim.label} ={' '}
                    <span className="font-mono text-[var(--e-primary)]">{drillValue}</span>（按 Key）
                  </h3>
                  <div className="e-table-wrap">
                    <table className="e-table">
                      <thead>
                        <tr>
                          <th>应用 Key</th>
                          <th className="num">请求数</th>
                          <th className="num">输入 tok</th>
                          <th className="num">输出 tok</th>
                          <th className="num">成本</th>
                        </tr>
                      </thead>
                      <tbody>
                        {drillRows.map((dr) => (
                          <tr key={dr.label}>
                            <td className="font-mono text-[13px]">{dr.label}</td>
                            <td className="num font-mono">{fmtNum(dr.requests)}</td>
                            <td className="num font-mono">{fmtTokens(dr.input_tokens)}</td>
                            <td className="num font-mono">{fmtTokens(dr.output_tokens)}</td>
                            <td className="num font-mono font-medium">{fmtUSD(dr.cost_usd)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </div>
              )}
            </Card>
          )}
        </>
      )}
    </div>
  )
}
