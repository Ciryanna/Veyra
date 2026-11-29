import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  api,
  type ModelRow,
  type ProviderRow,
  type RouteRow,
  type RouteStrategy,
  type RouteTargetRow,
} from '../api'
import { IconPlus, IconSearch, IconX } from '../components/icons'
import {
  Alert,
  Badge,
  Button,
  Card,
  Dialog,
  EmptyState,
  Field,
  Input,
  Segmented,
  Select,
} from '../components/ui'

const STRATEGY_LABELS: Record<RouteStrategy, string> = {
  priority: '优先级降级',
  weighted: '按权重分流',
}

interface DraftTarget {
  key: string // "provider/model"
  priority: number
  weight: number
  enabled: boolean
}

export default function Routes({
  onError,
  onNotify,
}: {
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}) {
  const [routes, setRoutes] = useState<RouteRow[]>([])
  const [providers, setProviders] = useState<ProviderRow[]>([])
  const [models, setModels] = useState<ModelRow[]>([])
  const [query, setQuery] = useState('')
  const [kindFilter, setKindFilter] = useState<string>('all')

  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState(false)
  const [name, setName] = useState('')
  const [kind, setKind] = useState('openai-compat')
  const [strategy, setStrategy] = useState<RouteStrategy>('priority')
  const [desc, setDesc] = useState('')
  const [targets, setTargets] = useState<DraftTarget[]>([])
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)

  const [confirmDel, setConfirmDel] = useState<RouteRow | null>(null)

  const load = useCallback(async () => {
    try {
      const [rs, ps, ms] = await Promise.all([
        api<RouteRow[]>('GET', '/admin/api/routes'),
        api<ProviderRow[]>('GET', '/admin/api/providers'),
        api<ModelRow[]>('GET', '/admin/api/models'),
      ])
      setRoutes(rs)
      setProviders(ps)
      setModels(ms)
    } catch (e) {
      onError(e)
    }
  }, [onError])

  useEffect(() => {
    load()
  }, [load])

  const providerKindMap = useMemo(() => {
    const m = new Map<string, string>()
    for (const p of providers) m.set(p.name, p.kind)
    return m
  }, [providers])

  // 当前所选协议下可供加入路由的 Provider 白名单模型列表
  const eligibleModels = useMemo(() => {
    return models.filter((m) => providerKindMap.get(m.provider) === kind)
  }, [models, providerKindMap, kind])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    return routes.filter((rt) => {
      if (kindFilter !== 'all' && rt.kind !== kindFilter) return false
      if (
        q &&
        !rt.name.toLowerCase().includes(q) &&
        !rt.description.toLowerCase().includes(q) &&
        !rt.targets.some((t) => `${t.provider}/${t.model_name}`.toLowerCase().includes(q))
      ) {
        return false
      }
      return true
    })
  }, [routes, query, kindFilter])

  function openCreate() {
    setEditing(false)
    setName('')
    const defaultKind = 'openai-compat'
    setKind(defaultKind)
    setStrategy('priority')
    setDesc('')
    const first = models.find((m) => providerKindMap.get(m.provider) === defaultKind)
    setTargets(
      first
        ? [{ key: `${first.provider}/${first.name}`, priority: 1, weight: 1, enabled: true }]
        : [],
    )
    setErr('')
    setModalOpen(true)
  }

  function openEdit(rt: RouteRow) {
    setEditing(true)
    setName(rt.name)
    setKind(rt.kind)
    setStrategy(rt.strategy)
    setDesc(rt.description)
    setTargets(
      rt.targets.map((t, i) => ({
        key: `${t.provider}/${t.model_name}`,
        priority: t.priority || i + 1,
        weight: t.weight || 1,
        enabled: t.enabled,
      })),
    )
    setErr('')
    setModalOpen(true)
  }

  function handleKindChange(nextKind: string) {
    setKind(nextKind)
    const nextEligible = models.filter((m) => providerKindMap.get(m.provider) === nextKind)
    setTargets(
      nextEligible.length > 0
        ? [{ key: `${nextEligible[0].provider}/${nextEligible[0].name}`, priority: 1, weight: 1, enabled: true }]
        : [],
    )
  }

  function addTargetRow() {
    const used = new Set(targets.map((t) => t.key))
    const next = eligibleModels.find((m) => !used.has(`${m.provider}/${m.name}`)) ?? eligibleModels[0]
    if (!next) return
    setTargets((prev) => [
      ...prev,
      {
        key: `${next.provider}/${next.name}`,
        priority: prev.length + 1,
        weight: 1,
        enabled: true,
      },
    ])
  }

  function moveTarget(idx: number, dir: -1 | 1) {
    const swap = idx + dir
    if (swap < 0 || swap >= targets.length) return
    setTargets((prev) => {
      const copy = [...prev]
      ;[copy[idx], copy[swap]] = [copy[swap], copy[idx]]
      return copy.map((t, i) => ({ ...t, priority: i + 1 }))
    })
  }

  async function saveRoute() {
    setErr('')
    if (!name.trim()) {
      setErr('路由名必填（如 cn-deepseek、in-deepseek、free）')
      return
    }
    if (targets.length === 0) {
      setErr('请至少添加一个候选目标（需先在 Providers 白名单中登记同协议模型）')
      return
    }
    const payloadTargets: RouteTargetRow[] = []
    const seen = new Set<string>()
    for (let i = 0; i < targets.length; i++) {
      const t = targets[i]
      const slash = t.key.indexOf('/')
      if (slash <= 0) {
        setErr(`第 ${i + 1} 条目标无效`)
        return
      }
      if (seen.has(t.key)) {
        setErr(`候选目标重复：${t.key}`)
        return
      }
      seen.add(t.key)
      payloadTargets.push({
        provider: t.key.slice(0, slash),
        model_name: t.key.slice(slash + 1),
        priority: Math.max(1, Number(t.priority) || i + 1),
        weight: Math.max(1, Number(t.weight) || 1),
        enabled: t.enabled,
      })
    }

    setBusy(true)
    try {
      await api('PUT', '/admin/api/routes', {
        name: name.trim(),
        kind,
        strategy,
        description: desc.trim(),
        targets: payloadTargets,
      })
      setModalOpen(false)
      onNotify(editing ? `已更新路由 ${name.trim()}` : `已创建路由 ${name.trim()}`)
      await load()
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  async function toggleRoute(rt: RouteRow) {
    try {
      await api('PATCH', '/admin/api/routes/enabled', { name: rt.name, enabled: !rt.enabled })
      onNotify(`路由 ${rt.name} 已${rt.enabled ? '禁用' : '启用'}`)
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
      await api('DELETE', `/admin/api/routes?name=${encodeURIComponent(target.name)}`)
      onNotify(`已删除路由 ${target.name}`)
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
              路由
            </h1>
            <Badge tone="primary">{routes.length}</Badge>
          </div>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            聚合多个同协议的 Provider 白名单模型为简洁虚拟名（如 cn-deepseek、in-deepseek、free），自动降级与分流
          </p>
        </div>

        <Button onClick={openCreate}>
          <IconPlus size={16} />
          <span>新建路由</span>
        </Button>
      </div>

      <Alert tone="info">
        客户端在请求的 <code className="font-mono">model</code> 中直接填写路由名即可命中，支持{' '}
        <strong>优先级降级</strong>（按序尝试，遇到熔断 / 网络错 / <code className="font-mono">429</code> /{' '}
        <code className="font-mono">502–504</code> 自动切下一候选）与 <strong>按权重分流</strong>（按比例分配并自动兜底降级）。
      </Alert>

      {routes.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="relative w-full max-w-xs">
            <IconSearch
              size={15}
              className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-[var(--e-muted)]"
            />
            <Input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="搜索路由名或候选模型…"
              className="pl-9"
            />
          </div>
          <Segmented
            value={kindFilter}
            onChange={setKindFilter}
            options={[
              { value: 'all', label: '全部协议' },
              { value: 'openai-compat', label: 'openai-compat' },
              { value: 'anthropic', label: 'anthropic' },
              { value: 'gemini', label: 'gemini' },
            ]}
          />
        </div>
      )}

      {routes.length === 0 ? (
        <EmptyState
          title="尚未配置任何虚拟路由"
          description="将多个上游的同类模型聚合成一条路由（例如 cn-deepseek 或 free），客户端无需关心底层上游切换与故障转移。"
          action={
            <Button onClick={openCreate}>
              <IconPlus size={16} />
              <span>创建第一条路由</span>
            </Button>
          }
        />
      ) : (
        <div className="flex flex-col gap-3">
          {filtered.length === 0 ? (
            <Card className="py-10 text-center text-[14px] text-[var(--e-muted)]">
              没有匹配当前筛选条件的路由
            </Card>
          ) : (
            filtered.map((rt) => (
              <Card key={rt.name} className="p-4">
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-mono text-[16px] font-semibold text-[var(--e-primary)]">
                        {rt.name}
                      </span>
                      <Badge tone="outline">{rt.kind}</Badge>
                      <Badge tone={rt.strategy === 'priority' ? 'accent' : 'primary'}>
                        {STRATEGY_LABELS[rt.strategy] ?? rt.strategy}
                      </Badge>
                      <Badge tone={rt.enabled ? 'success' : 'warning'}>
                        {rt.enabled ? '启用' : '禁用'}
                      </Badge>
                    </div>
                    {rt.description && (
                      <p className="mt-1 text-[13px] text-[var(--e-muted)]">{rt.description}</p>
                    )}
                  </div>
                  <div className="inline-flex items-center gap-1">
                    <Button size="sm" variant="ghost" onClick={() => openEdit(rt)}>
                      编辑
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => toggleRoute(rt)}>
                      {rt.enabled ? '禁用' : '启用'}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="text-[var(--e-danger)]"
                      onClick={() => setConfirmDel(rt)}
                    >
                      删除
                    </Button>
                  </div>
                </div>

                {/* 候选目标链条展示 */}
                <div className="mt-3 flex flex-wrap items-center gap-2 border-t border-[var(--e-border)] pt-3">
                  {rt.targets.map((t, idx) => (
                    <div key={`${t.provider}/${t.model_name}`} className="inline-flex items-center gap-2">
                      {idx > 0 && (
                        <span className="text-[12px] text-[var(--e-muted)]">
                          {rt.strategy === 'priority' ? '→' : '·'}
                        </span>
                      )}
                      <span className="inline-flex items-center gap-1.5 rounded-md border border-[var(--e-border)] bg-[var(--e-bg)] px-2.5 py-1 font-mono text-[12px]">
                        <span className="font-semibold text-[var(--e-brand-deep)]">
                          {rt.strategy === 'priority' ? `#${t.priority}` : `w${t.weight}`}
                        </span>
                        <span className="text-[var(--e-text)]">
                          {t.provider}/{t.model_name}
                        </span>
                      </span>
                    </div>
                  ))}
                </div>
              </Card>
            ))
          )}
        </div>
      )}

      {/* 新建 / 编辑路由弹窗 */}
      <Dialog
        open={modalOpen}
        title={editing ? `编辑路由：${name}` : '新建虚拟路由'}
        description="路由名自由命名（无需含斜杠），同路由下的候选目标需保持相同协议并已加入各自 Provider 白名单。"
        maxWidth="max-w-2xl"
        onClose={() => setModalOpen(false)}
        footer={
          <>
            <Button variant="outline" onClick={() => setModalOpen(false)}>
              取消
            </Button>
            <Button onClick={saveRoute} disabled={busy}>
              {busy ? '保存中…' : editing ? '保存路由' : '创建路由'}
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-4">
          <div className="grid gap-4 sm:grid-cols-3">
            <Field label="路由名" hint="如 cn-deepseek、in-deepseek、free">
              <Input
                value={name}
                disabled={editing}
                placeholder="cn-deepseek"
                onChange={(e) => setName(e.target.value)}
              />
            </Field>
            <Field label="协议类型">
              <Select value={kind} onChange={(e) => handleKindChange(e.target.value)}>
                <option value="openai-compat">openai-compat</option>
                <option value="anthropic">anthropic</option>
                <option value="gemini">gemini</option>
                <option value="systemone">systemone</option>
              </Select>
            </Field>
            <Field label="路由策略">
              <Select
                value={strategy}
                onChange={(e) => setStrategy(e.target.value as RouteStrategy)}
              >
                <option value="priority">优先级降级（按序兜底）</option>
                <option value="weighted">按权重分流（失败降级）</option>
              </Select>
            </Field>
          </div>

          <Field label="说明（可选）">
            <Input
              value={desc}
              placeholder="国内 DeepSeek 渠道优先官方，限流或异常切备用"
              onChange={(e) => setDesc(e.target.value)}
            />
          </Field>

          <div className="flex flex-col gap-2">
            <div className="flex items-center justify-between">
              <span className="text-[13px] font-semibold text-[var(--e-text)]">
                候选目标（{targets.length}）
              </span>
              <Button
                size="sm"
                variant="outline"
                onClick={addTargetRow}
                disabled={eligibleModels.length === 0}
              >
                <IconPlus size={14} />
                <span>添加候选</span>
              </Button>
            </div>

            {eligibleModels.length === 0 ? (
              <div className="rounded-lg border border-dashed border-[var(--e-border)] px-4 py-5 text-center text-[13px] text-[var(--e-muted)]">
                当前没有 <code className="font-mono">{kind}</code> 协议的白名单模型。请先到 Providers 页为对应上游添加白名单模型。
              </div>
            ) : (
              <div className="flex flex-col gap-2">
                {targets.map((t, idx) => (
                  <div
                    key={idx}
                    className="flex flex-wrap items-center gap-2 rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-2.5"
                  >
                    <span className="w-6 text-center font-mono text-[12px] font-semibold text-[var(--e-brand-deep)]">
                      #{idx + 1}
                    </span>
                    <div className="min-w-[200px] flex-1">
                      <Select
                        value={t.key}
                        onChange={(e) =>
                          setTargets((prev) =>
                            prev.map((row, i) => (i === idx ? { ...row, key: e.target.value } : row)),
                          )
                        }
                      >
                        {eligibleModels.map((m) => {
                          const val = `${m.provider}/${m.name}`
                          return (
                            <option key={val} value={val}>
                              {val}
                              {!m.enabled ? '（已禁用）' : ''}
                            </option>
                          )
                        })}
                      </Select>
                    </div>
                    {strategy === 'weighted' && (
                      <div className="flex shrink-0 items-center gap-1.5">
                        <span className="whitespace-nowrap text-[12px] text-[var(--e-muted)]">权重</span>
                        <Input
                          className="w-16"
                          type="number"
                          min={1}
                          value={t.weight}
                          onChange={(e) =>
                            setTargets((prev) =>
                              prev.map((row, i) =>
                                i === idx ? { ...row, weight: Math.max(1, Number(e.target.value) || 1) } : row,
                              ),
                            )
                          }
                        />
                      </div>
                    )}
                    {strategy === 'priority' && (
                      <div className="inline-flex items-center gap-1">
                        <Button
                          size="sm"
                          variant="ghost"
                          disabled={idx === 0}
                          onClick={() => moveTarget(idx, -1)}
                        >
                          ↑
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          disabled={idx === targets.length - 1}
                          onClick={() => moveTarget(idx, 1)}
                        >
                          ↓
                        </Button>
                      </div>
                    )}
                    <button
                      type="button"
                      aria-label="移除目标"
                      onClick={() =>
                        setTargets((prev) =>
                          prev.filter((_, i) => i !== idx).map((row, i) => ({ ...row, priority: i + 1 })),
                        )
                      }
                      className="flex h-8 w-8 items-center justify-center rounded-md text-[var(--e-muted)] hover:bg-[var(--e-subtle)] hover:text-[var(--e-danger)]"
                    >
                      <IconX size={15} />
                    </button>
                  </div>
                ))}
              </div>
            )}
          </div>

          {err && <p className="text-[13px] text-[var(--e-danger)]">{err}</p>}
        </div>
      </Dialog>

      {/* 删除确认弹窗 */}
      <Dialog
        open={confirmDel !== null}
        title="确认删除路由"
        description={`删除路由 "${confirmDel?.name ?? ''}" 后，使用该虚拟模型名的请求将不再匹配。`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmDel(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDel(null)}>
              取消
            </Button>
            <Button variant="destructive" onClick={confirmRemove}>
              删除路由
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">底层 Provider 与白名单模型不受影响。</p>
      </Dialog>
    </div>
  )
}
