// 超管「模型目录」工作台：以模型为中心，手动把虚拟路由与供应商直连挂到对应模型下。
import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  api,
  deleteCatalogModel,
  listCatalog,
  putCatalogModel,
  type CatalogModel,
  type CatalogResp,
  type ModelRow,
  type RouteRow,
} from '../api'
import { IconPlus } from '../components/icons'
import ModelCatalogView from '../components/ModelCatalogView'
import {
  Alert,
  Badge,
  Button,
  Dialog,
  Drawer,
  Field,
  Input,
} from '../components/ui'

interface Props {
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}

interface FormState {
  slug: string
  name: string
  vendor: string
  description: string
  enabled: boolean
  sort_order: number
  price_in: string
  price_out: string
}

const EMPTY_FORM: FormState = {
  slug: '',
  name: '',
  vendor: '',
  description: '',
  enabled: true,
  sort_order: 0,
  price_in: '',
  price_out: '',
}

export default function Catalog({ onError, onNotify }: Props) {
  const [data, setData] = useState<CatalogResp | null>(null)
  const [routes, setRoutes] = useState<RouteRow[]>([])
  const [models, setModels] = useState<ModelRow[]>([])
  const [drawerOpen, setDrawerOpen] = useState(false)
  const [editing, setEditing] = useState<CatalogModel | null>(null)
  const [form, setForm] = useState<FormState>(EMPTY_FORM)
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [pickerQuery, setPickerQuery] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [confirmDel, setConfirmDel] = useState<CatalogModel | null>(null)

  const load = useCallback(async () => {
    try {
      const [c, rs, ms] = await Promise.all([
        listCatalog(),
        api<RouteRow[]>('GET', '/admin/api/routes'),
        api<ModelRow[]>('GET', '/admin/api/models'),
      ])
      setData(c)
      setRoutes(rs ?? [])
      setModels(ms ?? [])
    } catch (e) {
      onError(e)
    }
  }, [onError])

  useEffect(() => { void load() }, [load])

  const stats = useMemo(() => ({
    models: data?.models.length ?? 0,
    routes: data?.models.reduce((sum, m) => sum + m.entries.filter((e) => e.kind === 'route').length, 0) ?? 0,
    direct: data?.models.reduce((sum, m) => sum + m.entries.filter((e) => e.kind === 'direct').length, 0) ?? 0,
    unassigned: data?.unassigned.length ?? 0,
  }), [data])

  const pickerOptions = useMemo(() => {
    const q = pickerQuery.trim().toLowerCase()
    const routeOpts = routes.map((r) => ({
      key: `route:${r.name}`, kind: 'route' as const, ref: r.name,
      label: r.name,
      meta: `路由 · ${r.strategy === 'weighted' ? '加权' : '优先级'} · ${r.targets?.length ?? 0} 个候选`,
    }))
    const directOpts = models.map((m) => ({
      key: `direct:${m.provider}/${m.name}`, kind: 'direct' as const,
      ref: `${m.provider}/${m.name}`,
      label: `${m.provider}/${m.name}`,
      meta: `直连 · 上游 ${m.upstream_model}${m.enabled ? '' : ' · 已禁用'}`,
    }))
    return [...routeOpts, ...directOpts].filter(
      (o) => !q || `${o.label} ${o.meta}`.toLowerCase().includes(q),
    )
  }, [routes, models, pickerQuery])

  function openCreate() {
    setEditing(null)
    setForm(EMPTY_FORM)
    setSelected(new Set())
    setPickerQuery('')
    setErr('')
    setDrawerOpen(true)
  }

  function openEdit(m: CatalogModel) {
    setEditing(m)
    setForm({
      slug: m.slug, name: m.name, vendor: m.vendor, description: m.description,
      enabled: m.enabled, sort_order: m.sort_order,
      price_in: m.price_in_usd_per_mtok ? String(m.price_in_usd_per_mtok) : '',
      price_out: m.price_out_usd_per_mtok ? String(m.price_out_usd_per_mtok) : '',
    })
    setSelected(new Set(m.entries.map((e) => `${e.kind}:${e.id}`)))
    setPickerQuery('')
    setErr('')
    setDrawerOpen(true)
  }

  function closeDrawer() {
    setDrawerOpen(false)
    setEditing(null)
    setErr('')
  }

  async function save() {
    setErr('')
    const slug = form.slug.trim().toLowerCase()
    if (!slug || !form.name.trim()) {
      setErr('目录标识与展示名称必填')
      return
    }
    setBusy(true)
    try {
      // 编辑时先带上原条目；保存后统一替换为勾选项。
      const entries: Array<{ kind: 'route' | 'direct'; ref: string }> = []
      const seen = new Set<string>()
      const all = new Map<string, { kind: 'route' | 'direct'; ref: string }>()
      routes.forEach((r) => all.set(`route:${r.name}`, { kind: 'route', ref: r.name }))
      models.forEach((m) => all.set(`direct:${m.provider}/${m.name}`, { kind: 'direct', ref: `${m.provider}/${m.name}` }))
      for (const key of selected) {
        const item = all.get(key)
        if (item && !seen.has(key)) {
          entries.push(item)
          seen.add(key)
        }
      }
      const priceIn = form.price_in.trim() ? Number(form.price_in) : 0
      const priceOut = form.price_out.trim() ? Number(form.price_out) : 0
      if (!Number.isFinite(priceIn) || priceIn < 0 || !Number.isFinite(priceOut) || priceOut < 0) {
        setErr('模型标准价必须为非负数字（USD / 百万 token）')
        return
      }
      await putCatalogModel({
        slug, name: form.name.trim(), vendor: form.vendor.trim(),
        description: form.description.trim(), enabled: form.enabled,
        sort_order: form.sort_order,
        price_in_per_mtok: priceIn, price_out_per_mtok: priceOut,
        entries,
      })
      onNotify(`已保存模型目录 ${form.name.trim()} (${entries.length} 个入口)`)
      closeDrawer()
      await load()
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  async function confirmDelete() {
    if (!confirmDel) return
    const target = confirmDel
    setConfirmDel(null)
    try {
      await deleteCatalogModel(target.slug)
      onNotify(`已删除目录模型 ${target.name}，其入口已回到未归类`)
      if (editing?.slug === target.slug) closeDrawer()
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
            <h1 className="text-[22px] font-semibold leading-tight text-[var(--e-text)]">模型目录</h1>
            <Badge tone="primary">{stats.models} 个模型</Badge>
            <Badge tone="outline">{stats.unassigned} 个未归类入口</Badge>
          </div>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            以模型为中心：把可以调用同一模型的虚拟路由与供应商直连挂到同一个条目下；团队门户与本页共用此目录。
          </p>
        </div>
        <Button onClick={openCreate}>
          <IconPlus size={16} />
          <span>新建目录模型</span>
        </Button>
      </div>

      <div className="grid gap-3 sm:grid-cols-4">
        {[
          { label: '目录模型', value: stats.models, hint: '手动维护模型条目' },
          { label: '已挂接路由', value: stats.routes, hint: '虚拟主备 / 加权路由' },
          { label: '已挂接直连', value: stats.direct, hint: '供应商模型标识' },
          { label: '未归类入口', value: stats.unassigned, hint: '可编辑模型挂接' },
        ].map((s) => (
          <div key={s.label} className="rounded-lg border border-[var(--e-border)] bg-[var(--e-surface)] p-4">
            <div className="text-[12px] font-medium text-[var(--e-muted)]">{s.label}</div>
            <div className="mt-1 font-mono text-[24px] font-bold tabular-nums text-[var(--e-text)]">{s.value}</div>
            <div className="mt-0.5 text-[12px] text-[var(--e-muted)]">{s.hint}</div>
          </div>
        ))}
      </div>

      <Alert tone="info">
        目录只是<strong>展示与归类</strong>，不改变调用规则：条目直接显示客户端需要填入 <code className="font-mono">model</code> 字段的标识；路由或供应商被禁用后，门户会自动隐藏不可用入口。
      </Alert>

      <ModelCatalogView
        data={data}
        admin
        onNotify={onNotify}
        onEdit={openEdit}
        onDelete={setConfirmDel}
      />

      <Drawer
        open={drawerOpen}
        title={editing ? `编辑目录模型：${editing.name}` : '新建目录模型'}
        description="模型条目本身不产生新接口；勾选的路由与直连会显示在该模型的可调用入口下。一个入口只能归属一个模型，重复勾选会自动移动。"
        width="max-w-[640px]"
        onClose={closeDrawer}
        footerLeft={
          editing ? (
            <Button
              size="sm"
              variant="ghost"
              className="text-[var(--e-danger)]"
              onClick={() => setConfirmDel(editing)}
            >
              删除目录模型
            </Button>
          ) : undefined
        }
        footer={
          <>
            <Button variant="outline" onClick={closeDrawer}>取消</Button>
            <Button onClick={save} disabled={busy}>
              {busy ? '保存中…' : '保存目录模型'}
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-4">
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="目录标识（slug）" hint="小写字母、数字、点、下划线、短横线；创建后不可修改">
              <Input
                value={form.slug}
                disabled={!!editing}
                placeholder="deepseek-v4.1-flash"
                onChange={(e) => setForm({ ...form, slug: e.target.value })}
              />
            </Field>
            <Field label="展示名称" hint="例如 DeepSeek V4.1 Flash">
              <Input
                value={form.name}
                placeholder="DeepSeek V4.1 Flash"
                onChange={(e) => setForm({ ...form, name: e.target.value })}
              />
            </Field>
            <Field label="厂商 / 家族（可选）" hint="用于目录筛选，如 DeepSeek、千问">
              <Input
                value={form.vendor}
                placeholder="DeepSeek"
                onChange={(e) => setForm({ ...form, vendor: e.target.value })}
              />
            </Field>
            <Field label="排序权重" hint="数字越小越靠前，默认 0">
              <Input
                type="number"
                value={String(form.sort_order)}
                onChange={(e) => setForm({ ...form, sort_order: Number(e.target.value) || 0 })}
              />
            </Field>
            <Field label="模型标准价 · 输入（$/Mtok）" hint="按模型统一计费；留空或 0 保持原价">
              <Input
                value={form.price_in}
                placeholder="0.27"
                inputMode="decimal"
                onChange={(e) => setForm({ ...form, price_in: e.target.value })}
              />
            </Field>
            <Field label="模型标准价 · 输出（$/Mtok）" hint="USD / 百万 token；留空或 0 保持原价">
              <Input
                value={form.price_out}
                placeholder="1.10"
                inputMode="decimal"
                onChange={(e) => setForm({ ...form, price_out: e.target.value })}
              />
            </Field>
          </div>

          <Field label="模型说明（可选）">
            <Input
              value={form.description}
              placeholder="适合哪些场景、使用注意点等"
              onChange={(e) => setForm({ ...form, description: e.target.value })}
            />
          </Field>

          <label className="flex cursor-pointer items-center justify-between gap-3 rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-3.5">
            <div>
              <div className="text-[13.5px] font-semibold text-[var(--e-text)]">在目录中展示</div>
              <p className="mt-0.5 text-[12px] text-[var(--e-muted)]">关闭后团队门户隐藏此模型；超管仍可看到并继续编辑。</p>
            </div>
            <input
              type="checkbox"
              checked={form.enabled}
              onChange={(e) => setForm({ ...form, enabled: e.target.checked })}
              className="h-4 w-4 accent-[var(--e-primary)]"
            />
          </label>

          <div className="flex flex-col gap-2">
            <div className="flex items-center justify-between gap-2">
              <div>
                <div className="text-[13.5px] font-semibold text-[var(--e-text)]">可调用入口</div>
                <div className="mt-0.5 text-[12px] text-[var(--e-muted)]">已选择 {selected.size} 个（路由 + 供应商直连）</div>
              </div>
            </div>
            <Input
              value={pickerQuery}
              onChange={(e) => setPickerQuery(e.target.value)}
              placeholder="搜索路由名或 provider/model…"
            />
            <div className="max-h-[360px] overflow-y-auto rounded-lg border border-[var(--e-border)]">
              {pickerOptions.length === 0 ? (
                <div className="p-4 text-center text-[13px] text-[var(--e-muted)]">没有匹配的路由或直连模型</div>
              ) : pickerOptions.map((o) => {
                const active = selected.has(o.key)
                return (
                  <label
                    key={o.key}
                    className="flex cursor-pointer items-start gap-2.5 border-b border-[var(--e-border)] px-3 py-2.5 last:border-b-0 hover:bg-[var(--e-subtle)]"
                  >
                    <input
                      type="checkbox"
                      checked={active}
                      onChange={() => {
                        const next = new Set(selected)
                        if (active) next.delete(o.key)
                        else next.add(o.key)
                        setSelected(next)
                      }}
                      className="mt-0.5 h-4 w-4 accent-[var(--e-primary)]"
                    />
                    <span className="min-w-0 flex-1">
                      <span className="flex flex-wrap items-center gap-2">
                        <code className="break-all font-mono text-[13px] font-semibold text-[var(--e-text)]">{o.ref}</code>
                        <Badge tone={o.kind === 'route' ? 'primary' : 'outline'}>
                          {o.kind === 'route' ? '路由' : '直连'}
                        </Badge>
                      </span>
                      <span className="mt-0.5 block break-all text-[12px] text-[var(--e-muted)]">{o.meta}</span>
                    </span>
                  </label>
                )
              })}
            </div>
          </div>

          {err && <p className="text-[13px] text-[var(--e-danger)]">{err}</p>}
        </div>
      </Drawer>

      <Dialog
        open={confirmDel !== null}
        title="确认删除目录模型"
        description={`确定要删除 "${confirmDel?.name ?? ''}" 吗？`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmDel(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDel(null)}>取消</Button>
            <Button variant="destructive" onClick={confirmDelete}>删除目录模型</Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">
          仅删除目录归类，不会删除其中的路由、供应商或模型；它们会回到「未归类入口」，仍可正常调用。
        </p>
      </Dialog>
    </div>
  )
}
