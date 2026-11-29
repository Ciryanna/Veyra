import { useCallback, useEffect, useState } from 'react'
import { ApiError, clearToken, getToken, setToken } from './api'
import {
  IconChart,
  IconLayers,
  IconLock,
  IconLogOut,
  IconMoon,
  IconServer,
  IconSun,
  IconUsers,
} from './components/icons'
import { Alert, Button, Card, CardContent, Field, Input, Toast } from './components/ui'
import Dashboard from './pages/Dashboard'
import Models from './pages/Models'
import Providers from './pages/Providers'
import VKeys from './pages/VKeys'
import { cn } from './lib/utils'

type Tab = 'dashboard' | 'vkeys' | 'providers' | 'models'

const TABS: Array<{ id: Tab; label: string; icon: typeof IconChart }> = [
  { id: 'dashboard', label: '用量总览', icon: IconChart },
  { id: 'vkeys', label: '团队与 Key', icon: IconUsers },
  { id: 'providers', label: 'Providers', icon: IconServer },
  { id: 'models', label: '模型登记', icon: IconLayers },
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
  const [token, setTok] = useState(() => getToken())
  const [authed, setAuthed] = useState(false)
  const [checking, setChecking] = useState(false)
  const [authErr, setAuthErr] = useState('')
  const [tab, setTab] = useState<Tab>('dashboard')
  const [dashboardTeam, setDashboardTeam] = useState('')
  const [fatal, setFatal] = useState('')
  const [toast, setToast] = useState('')

  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark)
    try {
      localStorage.setItem('veyra_theme', dark ? 'dark' : 'light')
    } catch {
      /* 忽略存储受限 */
    }
  }, [dark])

  // 已存令牌启动校验——仅挂载时执行一次，不依赖 token state。
  useEffect(() => {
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
  }, [])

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

  if (!authed) {
    return (
      <div className="flex min-h-screen flex-col bg-[var(--e-bg)]">
        <div className="flex justify-end px-6 py-4">
          <Button variant="outline" size="sm" onClick={() => setDark(!dark)}>
            {dark ? <IconSun size={15} /> : <IconMoon size={15} />}
            <span>{dark ? '浅色主题' : '紫夜主题'}</span>
          </Button>
        </div>

        <div className="flex flex-1 items-center justify-center px-4 pb-16">
          <Card className="w-full max-w-sm overflow-hidden">
            <div className="h-1 bg-[var(--e-brand-deep)]" />
            <CardContent className="flex flex-col gap-5 p-6">
              <div className="flex items-center gap-3">
                <div className="flex h-9 w-9 items-center justify-center rounded-md bg-[var(--e-primary)] font-mono text-[15px] font-bold text-[var(--e-on-primary)]">
                  V
                </div>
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
            </CardContent>
          </Card>
        </div>
      </div>
    )
  }

  return (
    <div className="min-h-screen bg-[var(--e-bg)] text-[var(--e-text)]">
      <header className="sticky top-0 z-30 border-b border-[var(--e-border)] bg-[var(--e-surface)]">
        <div className="mx-auto flex h-[52px] max-w-[1180px] items-center gap-4 px-4 sm:px-6">
          <button
            type="button"
            onClick={() => setTab('dashboard')}
            className="flex shrink-0 items-center gap-2.5 rounded-md py-1 pr-1 text-left"
          >
            <span className="flex h-7 w-7 items-center justify-center rounded-md bg-[var(--e-primary)] font-mono text-[13px] font-bold text-[var(--e-on-primary)]">
              V
            </span>
            <span className="text-[16px] font-bold tracking-tight text-[var(--e-brand-deep)]">
              Veyra
            </span>
          </button>

          <nav aria-label="主导航" className="hidden items-center gap-1 md:flex">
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
                    'inline-flex h-8 items-center gap-1.5 rounded-md px-3 text-[14px] font-medium transition-colors duration-150',
                    active
                      ? 'bg-[var(--e-primary-soft)] text-[var(--e-primary)]'
                      : 'text-[var(--e-muted)] hover:bg-[var(--e-subtle)] hover:text-[var(--e-text)]',
                  )}
                >
                  <Icon size={16} />
                  <span>{t.label}</span>
                </button>
              )
            })}
          </nav>

          <div className="ml-auto flex items-center gap-2">
            <Button variant="outline" size="sm" onClick={() => setDark(!dark)}>
              {dark ? <IconSun size={15} /> : <IconMoon size={15} />}
              <span className="hidden sm:inline">{dark ? '浅色' : '紫夜'}</span>
            </Button>
            <Button variant="ghost" size="sm" onClick={logout}>
              <IconLogOut size={15} />
              <span className="hidden sm:inline">退出</span>
            </Button>
          </div>
        </div>

        {/* 窄屏导航条：4 等分贴合 390px 宽度，避免出现滚动条 */}
        <nav
          aria-label="移动端导航"
          className="grid grid-cols-4 gap-1 border-t border-[var(--e-border)] px-2 py-1.5 md:hidden"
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
                  'inline-flex h-8 items-center justify-center gap-1 rounded-md px-1.5 text-[12px] font-medium transition-colors duration-150',
                  active
                    ? 'bg-[var(--e-primary-soft)] text-[var(--e-primary)]'
                    : 'text-[var(--e-muted)] hover:bg-[var(--e-subtle)] hover:text-[var(--e-text)]',
                )}
              >
                <Icon size={14} />
                <span className="truncate">{t.label}</span>
              </button>
            )
          })}
        </nav>
      </header>

      <main className="mx-auto max-w-[1180px] px-4 py-6 sm:px-6">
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
        {tab === 'vkeys' && (
          <VKeys
            onError={onApiError}
            onNotify={onNotify}
            onInspectTeamUsage={onInspectTeamUsage}
          />
        )}
        {tab === 'providers' && <Providers onError={onApiError} onNotify={onNotify} />}
        {tab === 'models' && <Models onError={onApiError} onNotify={onNotify} />}
      </main>

      <Toast message={toast} onClose={() => setToast('')} />
    </div>
  )
}
