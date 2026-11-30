import { useCallback, useEffect, useState } from 'react'
import { ApiError, clearToken, fetchSurface, getToken, setToken, type SurfaceInfo } from './api'
import {
  IconChart,
  IconLayers,
  IconLock,
  IconLogOut,
  IconMoon,
  IconNetwork,
  IconRoute,
  IconServer,
  IconSun,
  IconTag,
  IconUsers,
} from './components/icons'
import { Alert, Button, Card, Field, Input, Toast } from './components/ui'
import { VeyraLogo } from './components/VeyraLogo'
import Catalog from './pages/Catalog'
import Dashboard from './pages/Dashboard'
import Dimensions from './pages/Dimensions'
import Nodes from './pages/Nodes'
import PortalApp from './pages/PortalApp'
import Providers from './pages/Providers'
import Routes from './pages/Routes'
import VKeys from './pages/VKeys'
import { cn } from './lib/utils'

type Tab = 'dashboard' | 'catalog' | 'nodes' | 'vkeys' | 'providers' | 'routes' | 'dimensions'

const TABS: Array<{ id: Tab; label: string; mobileLabel: string; icon: typeof IconChart }> = [
  { id: 'dashboard', label: '用量总览', mobileLabel: '总览', icon: IconChart },
  { id: 'catalog', label: '模型目录', mobileLabel: '目录', icon: IconLayers },
  { id: 'nodes', label: '集群节点', mobileLabel: '节点', icon: IconNetwork },
  { id: 'vkeys', label: '团队与 Key', mobileLabel: '团队', icon: IconUsers },
  { id: 'providers', label: 'Providers', mobileLabel: '上游', icon: IconServer },
  { id: 'routes', label: '路由', mobileLabel: '路由', icon: IconRoute },
  { id: 'dimensions', label: '统计维度', mobileLabel: '维度', icon: IconTag },
]

function readStoredTheme(): boolean {
  try {
    return localStorage.getItem('veyra_theme') === 'dark'
  } catch {
    return false
  }
}

export default function App() {
  const [dark, setDark] = useState(readStoredTheme)
  const [surface, setSurface] = useState<SurfaceInfo | null>(null)
  const [portalPath, setPortalPath] = useState(() => window.location.pathname.startsWith('/portal'))
  const [token, setTok] = useState(() => getToken())
  const [authed, setAuthed] = useState(false)
  const [checking, setChecking] = useState(false)
  const [authErr, setAuthErr] = useState('')
  const [tab, setTab] = useState<Tab>('dashboard')
  const [dashboardTeam, setDashboardTeam] = useState('')
  const [fatal, setFatal] = useState('')
  const [toast, setToast] = useState('')

  useEffect(() => {
    fetchSurface().then(setSurface)
  }, [])

  useEffect(() => {
    const onPop = () => setPortalPath(window.location.pathname.startsWith('/portal'))
    window.addEventListener('popstate', onPop)
    return () => window.removeEventListener('popstate', onPop)
  }, [])

  const switchSurface = useCallback((toPortal: boolean) => {
    const next = toPortal ? '/portal' : '/'
    if (window.location.pathname !== next) {
      window.history.pushState({}, '', next)
    }
    setPortalPath(toPortal)
  }, [])

  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark)
    try {
      localStorage.setItem('veyra_theme', dark ? 'dark' : 'light')
    } catch {
      /* 忽略存储受限 */
    }
  }, [dark])

  const isPortalView =
    surface?.mode === 'portal' || (surface?.mode === 'combined' && portalPath)

  // 已存令牌启动校验——仅超管面挂载时执行一次，公网门户面绝不触碰 /admin/api/*。
  useEffect(() => {
    if (!surface || isPortalView) return
    const saved = getToken()
    if (!saved) return
    fetch('/admin/api/stats', { headers: { Authorization: `Bearer ${saved}` } })
      .then((r) => {
        if (r.ok) {
          setAuthed(true)
        } else {
          clearToken()
          setTok('')
          setAuthErr('已保存的管理令牌已失效，请重新输入')
        }
      })
      .catch(() => {
        /* 网关暂不可达：保留输入页 */
      })
  }, [surface, isPortalView])

  async function submitToken() {
    const trimmed = token.trim()
    if (!trimmed) {
      setAuthErr('请输入 VEYRA_ADMIN_TOKEN')
      return
    }
    setAuthErr('')
    setChecking(true)
    try {
      const res = await fetch('/admin/api/stats', {
        headers: { Authorization: `Bearer ${trimmed}` },
      })
      if (res.ok) {
        setToken(trimmed)
        setAuthed(true)
      } else {
        setAuthErr('管理令牌无效，请核对服务端 VEYRA_ADMIN_TOKEN 环境变量')
      }
    } catch {
      setAuthErr('无法连接网关，请确认 veyra serve 正在运行')
    } finally {
      setChecking(false)
    }
  }

  const onApiError = useCallback((e: unknown) => {
    if (e instanceof ApiError && e.status === 401) {
      clearToken()
      setTok('')
      setAuthed(false)
      setAuthErr('管理令牌已失效，请重新输入')
    } else {
      setFatal(e instanceof Error ? e.message : String(e))
    }
  }, [])

  const onNotify = useCallback((msg: string) => {
    setToast(msg)
  }, [])

  const onInspectTeamUsage = useCallback((teamName: string) => {
    setDashboardTeam(teamName)
    setTab('dashboard')
  }, [])

  function logout() {
    clearToken()
    setTok('')
    setAuthed(false)
    setFatal('')
  }

  if (!surface) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-[var(--e-bg)] text-[14px] text-[var(--e-muted)]">
        加载中…
      </div>
    )
  }

  if (isPortalView) {
    return (
      <PortalApp
        surfaceMode={surface.mode === 'portal' ? 'portal' : 'combined'}
        dark={dark}
        setDark={setDark}
        onSwitchToAdmin={surface.mode === 'combined' ? () => switchSurface(false) : undefined}
      />
    )
  }

  if (!authed) {
    return (
      <div className="flex min-h-screen flex-col bg-[var(--e-bg)]">
        <div className="flex items-center justify-between px-6 py-4">
          <div>
            {surface.mode === 'combined' && (
              <Button variant="ghost" size="sm" onClick={() => switchSurface(true)}>
                前往团队门户（/portal）
              </Button>
            )}
          </div>
          <Button variant="outline" size="sm" onClick={() => setDark(!dark)}>
            {dark ? <IconSun size={15} /> : <IconMoon size={15} />}
            <span>{dark ? '浅色主题' : '紫夜主题'}</span>
          </Button>
        </div>

        <div className="flex flex-1 items-center justify-center px-4 pb-16">
          <Card className="w-full max-w-sm overflow-hidden">
            <div className="h-1 bg-[var(--e-brand-deep)]" />
            <div className="flex flex-col gap-5 p-6">
              <div className="flex items-center gap-3">
                <VeyraLogo size={40} />
                <div>
                  <h1 className="text-[18px] font-semibold leading-tight text-[var(--e-brand-deep)]">
                    Veyra 控制台
                  </h1>
                  <p className="text-[12px] text-[var(--e-cyan-text)]">
                    自用 BYOK LLM 网关
                  </p>
                </div>
              </div>

              <Field
                label="管理令牌（VEYRA_ADMIN_TOKEN）"
                hint="令牌仅经 Authorization 请求头传输，不落 URL。"
                error={authErr}
              >
                <Input
                  type="password"
                  value={token}
                  autoFocus
                  onChange={(e) => setTok(e.target.value)}
                  onKeyDown={(e) => e.key === 'Enter' && submitToken()}
                  placeholder="输入服务端配置的管理令牌"
                />
              </Field>

              <Button onClick={submitToken} disabled={checking} className="w-full">
                <IconLock size={15} />
                <span>{checking ? '校验中…' : '进入控制台'}</span>
              </Button>
            </div>
          </Card>
        </div>
      </div>
    )
  }

  return (
    <div className="min-h-screen bg-[var(--e-bg)] text-[var(--e-text)] md:flex">
      {/* 桌面端固定左侧边栏 */}
      <aside className="hidden w-[204px] shrink-0 border-r border-[var(--e-border)] bg-[var(--e-surface)] md:sticky md:top-0 md:flex md:h-screen md:flex-col">
        <div className="flex h-[56px] items-center border-b border-[var(--e-border)] px-4">
          <button
            type="button"
            onClick={() => setTab('dashboard')}
            className="flex items-center gap-2.5 rounded-md py-1 text-left"
          >
            <VeyraLogo size={32} />
            <div className="min-w-0">
              <div className="text-[15px] font-bold leading-tight tracking-tight text-[var(--e-brand-deep)]">
                Veyra
              </div>
              <div className="text-[11px] leading-tight text-[var(--e-muted)]">
                BYOK 网关控制台
              </div>
            </div>
          </button>
        </div>

        <nav aria-label="主导航" className="flex flex-1 flex-col gap-1 overflow-y-auto px-3 py-4">
          <div className="px-2.5 pb-1.5 text-[11px] font-semibold tracking-wider text-[var(--e-muted)]">
            控制台
          </div>
          {TABS.map((t) => {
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
            onClick={() => setDark(!dark)}
            className="flex h-9 w-full items-center gap-2.5 rounded-md border border-[var(--e-border)] bg-[var(--e-surface)] px-3 text-[13px] font-medium text-[var(--e-text)] transition-colors duration-150 hover:border-[var(--e-primary-ring)] hover:bg-[var(--e-primary-soft)] hover:text-[var(--e-primary)]"
          >
            {dark ? <IconSun size={15} /> : <IconMoon size={15} />}
            <span>{dark ? '切换浅色主题' : '切换紫夜主题'}</span>
          </button>
          <button
            type="button"
            onClick={logout}
            className="flex h-9 w-full items-center gap-2.5 rounded-md px-3 text-[13px] font-medium text-[var(--e-muted)] transition-colors duration-150 hover:bg-[var(--e-subtle)] hover:text-[var(--e-text)]"
          >
            <IconLogOut size={15} />
            <span>退出登录</span>
          </button>
        </div>
      </aside>

      {/* 移动端顶部导航 */}
      <header className="sticky top-0 z-30 border-b border-[var(--e-border)] bg-[var(--e-surface)] md:hidden">
        <div className="flex h-[50px] items-center justify-between px-4">
          <button
            type="button"
            onClick={() => setTab('dashboard')}
            className="flex items-center gap-2 text-left"
          >
            <VeyraLogo size={28} />
            <span className="text-[16px] font-bold tracking-tight text-[var(--e-brand-deep)]">
              Veyra
            </span>
          </button>

          <div className="flex items-center gap-1.5">
            <Button variant="outline" size="sm" onClick={() => setDark(!dark)}>
              {dark ? <IconSun size={15} /> : <IconMoon size={15} />}
              <span>{dark ? '浅色' : '紫夜'}</span>
            </Button>
            <Button variant="ghost" size="sm" onClick={logout}>
              <IconLogOut size={15} />
            </Button>
          </div>
        </div>

        <nav
          aria-label="移动端导航"
          className="grid grid-cols-7 gap-0.5 border-t border-[var(--e-border)] px-1.5 py-1.5"
        >
          {TABS.map((t) => {
            const Icon = t.icon
            const active = tab === t.id
            return (
              <button
                key={t.id}
                type="button"
                aria-current={active ? 'page' : undefined}
                onClick={() => setTab(t.id)}
                className={cn(
                  'inline-flex h-8 items-center justify-center gap-1 rounded-md px-1 text-[11.5px] font-medium transition-colors duration-150',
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

          {tab === 'dashboard' && (
            <Dashboard
              teamFilter={dashboardTeam}
              onTeamFilterChange={setDashboardTeam}
              onError={onApiError}
              onNotify={onNotify}
            />
          )}
          {tab === 'nodes' && <Nodes onError={onApiError} onNotify={onNotify} />}
          {tab === 'catalog' && <Catalog onError={onApiError} onNotify={onNotify} />}
          {tab === 'vkeys' && (
            <VKeys
              onError={onApiError}
              onNotify={onNotify}
              onInspectTeamUsage={onInspectTeamUsage}
            />
          )}
          {tab === 'providers' && <Providers onError={onApiError} onNotify={onNotify} />}
          {tab === 'routes' && <Routes onError={onApiError} onNotify={onNotify} />}
          {tab === 'dimensions' && <Dimensions onError={onApiError} onNotify={onNotify} />}
        </main>
      </div>

      <Toast message={toast} onClose={() => setToast('')} />
    </div>
  )
}
