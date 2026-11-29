// 集群节点运维与 Mesh 拓扑台：主机（node-1）集中管配置与全部上游 Key，
// 副机（二/三/四号机等无限扩展）无库内存运行，经 Tailscale 内网互通直连出站与按需开放外部接入。
import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  createNode,
  deleteNode,
  listNodes,
  probeNodes,
  rotateNodeToken,
  updateNode,
  type CreateNodeResult,
  type NodeRow,
} from '../api'
import {
  IconCheck,
  IconChevronRight,
  IconCopy,
  IconKey,
  IconPlus,
  IconRefresh,
} from '../components/icons'
import {
  Alert,
  Badge,
  Button,
  Card,
  CardContent,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Input,
  Segmented,
} from '../components/ui'
import { fmtTime } from '../lib/utils'

interface Props {
  onError: (e: unknown) => void
  onNotify: (msg: string) => void
}

type DrawerMode = 'closed' | 'create' | 'edit'

interface NodeFormState {
  id: string
  name: string
  description: string
  internal_url: string
  public_url: string
  ingress_enabled: boolean
  enabled: boolean
}

const EMPTY_FORM: NodeFormState = {
  id: '',
  name: '',
  description: '',
  internal_url: '',
  public_url: '',
  ingress_enabled: true,
  enabled: true,
}

function circuitBadge(state: string): { tone: 'success' | 'warning' | 'destructive'; label: string } {
  switch (state) {
    case 'open':
      return { tone: 'destructive', label: '熔断开启' }
    case 'half-open':
      return { tone: 'warning', label: '半开探测' }
    default:
      return { tone: 'success', label: '正常' }
  }
}

function buildWorkerLaunchBash(node: NodeRow, token: string): string {
  const internalAddr = (() => {
    try {
      const u = new URL(node.internal_url || 'http://100.64.0.2:9090')
      return `:${u.port || '9090'}`
    } catch {
      return ':9090'
    }
  })()
  const listenLine = node.ingress_enabled ? 'VEYRA_LISTEN=":8080" \\\n' : 'VEYRA_LISTEN="off" \\\n'
  return `VEYRA_ROLE="worker" \\
VEYRA_NODE_ID="${node.id}" \\
VEYRA_HUB_URL="http://<主机Tailscale内网IP>:8081" \\
VEYRA_NODE_TOKEN="${token}" \\
VEYRA_INTERNAL_LISTEN="${internalAddr}" \\
VEYRA_INTERNAL_URL="${node.internal_url || 'http://<本机TailscaleIP>:9090'}" \\
${listenLine}./veyra serve`
}

function buildWorkerLaunchPwsh(node: NodeRow, token: string): string {
  const internalAddr = (() => {
    try {
      const u = new URL(node.internal_url || 'http://100.64.0.2:9090')
      return `:${u.port || '9090'}`
    } catch {
      return ':9090'
    }
  })()
  const listenLine = node.ingress_enabled ? '$env:VEYRA_LISTEN=":8080"\n' : '$env:VEYRA_LISTEN="off"\n'
  return `$env:VEYRA_ROLE="worker"
$env:VEYRA_NODE_ID="${node.id}"
$env:VEYRA_HUB_URL="http://<主机Tailscale内网IP>:8081"
$env:VEYRA_NODE_TOKEN="${token}"
$env:VEYRA_INTERNAL_LISTEN="${internalAddr}"
$env:VEYRA_INTERNAL_URL="${node.internal_url || 'http://<本机TailscaleIP>:9090'}"
${listenLine}.\\veyra.exe serve`
}

export default function Nodes({ onError, onNotify }: Props) {
  const [rows, setRows] = useState<NodeRow[]>([])
  const [probing, setProbing] = useState(false)
  const [probingId, setProbingId] = useState('')
  const [drawerMode, setDrawerMode] = useState<DrawerMode>('closed')
  const [editingNode, setEditingNode] = useState<NodeRow | null>(null)
  const [form, setForm] = useState<NodeFormState>(EMPTY_FORM)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  const [credModal, setCredModal] = useState<CreateNodeResult | null>(null)
  const [cmdShell, setCmdShell] = useState<'bash' | 'pwsh'>('bash')
  const [copiedKey, setCopiedKey] = useState('')
  const [confirmDel, setConfirmDel] = useState<NodeRow | null>(null)

  const load = useCallback(async () => {
    try {
      const data = await listNodes()
      setRows(data ?? [])
    } catch (e) {
      onError(e)
    }
  }, [onError])

  useEffect(() => {
    void load()
  }, [load])

  const stats = useMemo(() => {
    const total = rows.length
    const online = rows.filter((n) => n.enabled && (n.is_hub || n.status === 'online')).length
    const ingressCount = rows.filter((n) => n.enabled && n.ingress_enabled).length
    const totalProviders = rows.reduce((sum, n) => sum + (n.provider_count || 0), 0)
    return { total, online, ingressCount, totalProviders }
  }, [rows])

  async function handleProbeAll() {
    setProbing(true)
    try {
      const res = await probeNodes()
      setRows(res.nodes ?? [])
      onNotify('已完成全集群节点探活')
    } catch (e) {
      onError(e)
    } finally {
      setProbing(false)
    }
  }

  async function handleProbeOne(n: NodeRow) {
    setProbingId(n.id)
    try {
      await probeNodes(n.id)
      await load()
      onNotify(`已刷新节点 ${n.name} (${n.id}) 状态`)
    } catch (e) {
      onError(e)
    } finally {
      setProbingId('')
    }
  }

  function openCreate() {
    setEditingNode(null)
    const nextNum = rows.length + 1
    setForm({
      ...EMPTY_FORM,
      id: `node-${nextNum}`,
      name: `${nextNum}号机`,
    })
    setErr('')
    setDrawerMode('create')
  }

  function openEdit(n: NodeRow) {
    setEditingNode(n)
    setForm({
      id: n.id,
      name: n.name,
      description: n.description || '',
      internal_url: n.internal_url || '',
      public_url: n.public_url || '',
      ingress_enabled: n.ingress_enabled,
      enabled: n.enabled,
    })
    setErr('')
    setDrawerMode('edit')
  }

  function closeDrawer() {
    setDrawerMode('closed')
    setEditingNode(null)
    setErr('')
  }

  async function handleSave() {
    setErr('')
    const trimmedId = form.id.trim().toLowerCase()
    const trimmedName = form.name.trim()
    if (!trimmedId || !trimmedName) {
      setErr('节点 ID 与名称必填')
      return
    }
    setBusy(true)
    try {
      if (drawerMode === 'create') {
        const res = await createNode({
          id: trimmedId,
          name: trimmedName,
          description: form.description.trim(),
          internal_url: form.internal_url.trim(),
          public_url: form.public_url.trim(),
          ingress_enabled: form.ingress_enabled,
        })
        onNotify(`已新增副机节点 ${res.node.name} (${res.node.id})`)
        closeDrawer()
        setCredModal(res)
        await load()
      } else if (editingNode) {
        await updateNode({
          id: editingNode.id,
          name: trimmedName,
          description: form.description.trim(),
          internal_url: form.internal_url.trim(),
          public_url: form.public_url.trim(),
          ingress_enabled: form.ingress_enabled,
          enabled: editingNode.is_hub ? true : form.enabled,
        })
        onNotify(`已保存节点 ${trimmedName} (${editingNode.id})`)
        closeDrawer()
        await load()
      }
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  async function handleRotateToken(n: NodeRow) {
    setBusy(true)
    setErr('')
    try {
      const res = await rotateNodeToken(n.id)
      onNotify(`已轮换 ${n.name} (${n.id}) 接入令牌，旧令牌立即失效`)
      closeDrawer()
      setCredModal(res)
      await load()
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  async function handleConfirmDelete() {
    if (!confirmDel) return
    const target = confirmDel
    setConfirmDel(null)
    try {
      await deleteNode(target.id)
      onNotify(`已删除节点 ${target.name} (${target.id})`)
      if (editingNode?.id === target.id) {
        closeDrawer()
      }
      await load()
    } catch (e) {
      onError(e)
    }
  }

  async function copyText(key: string, val: string) {
    try {
      await navigator.clipboard.writeText(val)
      setCopiedKey(key)
      setTimeout(() => setCopiedKey((prev) => (prev === key ? '' : prev)), 1800)
    } catch {
      onError(new Error('复制失败，请手动选中复制'))
    }
  }

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-[22px] font-semibold leading-tight text-[var(--e-text)]">
              集群节点
            </h1>
            <Badge tone="primary">{rows.length}</Badge>
            <Badge tone="outline">Hub + 无库副机 Mesh</Badge>
          </div>
          <p className="mt-0.5 text-[13px] text-[var(--e-muted)]">
            一号机为主机（唯一数据库、控制台与管理面），可无限扩展二/三/四号副机节点按区域直连出站或共同开放同一套 Key 接入
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" onClick={handleProbeAll} disabled={probing}>
            <IconRefresh size={15} className={probing ? 'animate-spin' : ''} />
            <span>{probing ? '探活中…' : '立即探活全部'}</span>
          </Button>
          <Button onClick={openCreate}>
            <IconPlus size={16} />
            <span>新增副机节点</span>
          </Button>
        </div>
      </div>

      {/* 4 个 KPI 概览卡 */}
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Card>
          <CardContent className="pt-4 pb-4">
            <div className="text-[12px] font-medium text-[var(--e-muted)]">总节点数</div>
            <div className="mt-1 font-mono text-[24px] font-bold text-[var(--e-text)] tabular-nums">
              {stats.total}
            </div>
            <div className="mt-0.5 text-[12px] text-[var(--e-muted)]">1 台主机 + {Math.max(0, stats.total - 1)} 台扩展副机</div>
          </CardContent>
        </Card>
        <Card>
          <CardContent className="pt-4 pb-4">
            <div className="text-[12px] font-medium text-[var(--e-muted)]">在线可用节点</div>
            <div className="mt-1 font-mono text-[24px] font-bold text-[var(--e-success)] tabular-nums">
              {stats.online}
            </div>
            <div className="mt-0.5 text-[12px] text-[var(--e-muted)]">每 15s 自动经内网口探活</div>
          </CardContent>
        </Card>
        <Card>
          <CardContent className="pt-4 pb-4">
            <div className="text-[12px] font-medium text-[var(--e-muted)]">对外 API 接入节点</div>
            <div className="mt-1 font-mono text-[24px] font-bold text-[var(--e-primary)] tabular-nums">
              {stats.ingressCount}
            </div>
            <div className="mt-0.5 text-[12px] text-[var(--e-muted)]">共享同一套团队、预算与 vk 密钥</div>
          </CardContent>
        </Card>
        <Card>
          <CardContent className="pt-4 pb-4">
            <div className="text-[12px] font-medium text-[var(--e-muted)]">已绑定供应商数</div>
            <div className="mt-1 font-mono text-[24px] font-bold text-[var(--e-text)] tabular-nums">
              {stats.totalProviders}
            </div>
            <div className="mt-0.5 text-[12px] text-[var(--e-muted)]">跨节点自动直连 Mesh 中继</div>
          </CardContent>
        </Card>
      </div>

      <Alert tone="info">
        副机无需部署数据库、无需单独登记 Provider 占位记录，也不暴露管理控制台——它每 10 秒从主机内网同步加密内存快照，支持直接对外服务{' '}
        <code className="font-mono">vk-...</code>，命中其他节点的供应商时经 Tailscale 直连目标节点的{' '}
        <code className="font-mono">/internal/relay</code> 出站，绝不额外绕回主机。
      </Alert>

      {rows.length === 0 ? (
        <EmptyState
          title="尚未发现任何集群节点"
          description="请检查数据库迁移或点击右上角新增副机节点。"
        />
      ) : (
        <div className="e-table-wrap">
          <table className="e-table">
            <thead>
              <tr>
                <th>节点</th>
                <th>在线状态 / 延迟</th>
                <th>Tailscale 内网地址</th>
                <th>对外业务接入</th>
                <th>挂载上游</th>
                <th>节点熔断</th>
                <th className="num">操作</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((n) => {
                const cb = circuitBadge(n.circuit_state)
                return (
                  <tr
                    key={n.id}
                    onClick={() => openEdit(n)}
                    className="cursor-pointer transition-colors hover:bg-[var(--e-subtle)]"
                  >
                    <td>
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-semibold text-[var(--e-text)]">{n.name}</span>
                        {n.is_hub ? (
                          <Badge tone="primary">主机</Badge>
                        ) : (
                          <Badge tone="outline">副机</Badge>
                        )}
                      </div>
                      <div className="mt-0.5 font-mono text-[12px] text-[var(--e-muted)]">
                        {n.id}
                        {n.description ? ` · ${n.description}` : ''}
                      </div>
                    </td>

                    <td>
                      {!n.enabled ? (
                        <Badge tone="warning">已停用</Badge>
                      ) : n.is_hub ? (
                        <div className="flex items-center gap-2">
                          <Badge tone="success">主机常在线</Badge>
                        </div>
                      ) : n.status === 'online' ? (
                        <div className="flex flex-col gap-0.5">
                          <div className="flex items-center gap-1.5">
                            <Badge tone="success">在线</Badge>
                            <span className="font-mono text-[12px] text-[var(--e-muted)] tabular-nums">
                              {n.last_rtt_ms} ms
                            </span>
                          </div>
                          {n.last_seen_at > 0 && (
                            <span className="text-[11px] text-[var(--e-muted)]">
                              最近心跳 {fmtTime(n.last_seen_at)}
                            </span>
                          )}
                        </div>
                      ) : (
                        <div className="flex flex-col gap-0.5">
                          <Badge tone="destructive">离线</Badge>
                          {n.last_seen_at > 0 && (
                            <span className="text-[11px] text-[var(--e-muted)]">
                              失联于 {fmtTime(n.last_seen_at)}
                            </span>
                          )}
                        </div>
                      )}
                    </td>

                    <td>
                      {n.internal_url ? (
                        <span className="font-mono text-[12.5px] text-[var(--e-text)]">
                          {n.internal_url}
                        </span>
                      ) : (
                        <span className="text-[12px] text-[var(--e-muted)]">尚未设置</span>
                      )}
                    </td>

                    <td>
                      <div className="flex flex-col gap-1">
                        <div>
                          <Badge tone={n.ingress_enabled ? 'accent' : 'outline'}>
                            {n.ingress_enabled ? '已开放 /v1 接入' : '仅作内网出站'}
                          </Badge>
                        </div>
                        {n.public_url && (
                          <span className="max-w-[220px] truncate font-mono text-[11.5px] text-[var(--e-muted)]">
                            {n.public_url}
                          </span>
                        )}
                      </div>
                    </td>

                    <td>
                      <span className="font-mono text-[13px] font-semibold text-[var(--e-text)] tabular-nums">
                        {n.provider_count} 个
                      </span>
                    </td>

                    <td>
                      {n.is_hub ? (
                        <span className="text-[12px] text-[var(--e-muted)]">—</span>
                      ) : (
                        <Badge tone={cb.tone}>{cb.label}</Badge>
                      )}
                    </td>

                    <td className="num" onClick={(e) => e.stopPropagation()}>
                      <div className="inline-flex items-center gap-1">
                        {!n.is_hub && (
                          <Button
                            size="sm"
                            variant="ghost"
                            className="gap-1 px-2"
                            disabled={probingId === n.id}
                            onClick={() => handleProbeOne(n)}
                          >
                            <IconRefresh
                              size={13}
                              className={probingId === n.id ? 'animate-spin' : ''}
                            />
                            <span>探活</span>
                          </Button>
                        )}
                        <Button
                          size="sm"
                          variant="ghost"
                          className="gap-0.5 px-2"
                          onClick={() => openEdit(n)}
                        >
                          <span>配置</span>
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

      {/* 右侧抽屉：创建或编辑集群节点 */}
      <Drawer
        open={drawerMode !== 'closed'}
        title={
          drawerMode === 'create'
            ? '新增副机节点'
            : `节点配置：${editingNode?.name ?? ''}`
        }
        description={
          drawerMode === 'create'
            ? '登记后将签发一次性 vn-... 节点凭证，副机只需配置环境变量即可零库运行。'
            : editingNode?.is_hub
              ? '一号机为主机节点：托管数据库与管理台；可控制是否直接面向终端用户开放业务端口。'
              : '修改副机的 Tailscale 内网基址、对外接入开关与启停状态；变更通常在 10 秒内同步生效。'
        }
        width="max-w-[560px]"
        onClose={closeDrawer}
        footerLeft={
          drawerMode === 'edit' && editingNode && !editingNode.is_hub ? (
            <>
              <Button
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => handleRotateToken(editingNode)}
              >
                <IconKey size={14} />
                <span>轮换令牌</span>
              </Button>
              <Button
                size="sm"
                variant="ghost"
                className="text-[var(--e-danger)]"
                onClick={() => setConfirmDel(editingNode)}
              >
                删除节点
              </Button>
            </>
          ) : undefined
        }
        footer={
          <>
            <Button variant="outline" onClick={closeDrawer}>
              取消
            </Button>
            <Button onClick={handleSave} disabled={busy}>
              {busy ? '保存中…' : drawerMode === 'create' ? '创建节点并生成令牌' : '保存修改'}
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-4">
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="节点 ID" hint="小写字母、数字和短横线，如 node-2、jp-edge">
              <Input
                value={form.id}
                disabled={drawerMode !== 'create'}
                placeholder="node-2"
                onChange={(e) => setForm({ ...form, id: e.target.value })}
              />
            </Field>
            <Field label="显示名称" hint="展示在供应商配置与节点拓扑中">
              <Input
                value={form.name}
                placeholder="二号机 · 海外出口"
                onChange={(e) => setForm({ ...form, name: e.target.value })}
              />
            </Field>
          </div>

          <Field label="Tailscale 内网基址" hint="其他节点跨机中继与主机探活的直连地址，例如 http://100.64.0.2:9090">
            <Input
              value={form.internal_url}
              placeholder="http://100.64.0.2:9090"
              onChange={(e) => setForm({ ...form, internal_url: e.target.value })}
            />
          </Field>

          <Field label="对外业务接入地址备注（可选）" hint="仅用于团队/管理员识别该节点面向客户端的域名或入口地址">
            <Input
              value={form.public_url}
              placeholder="https://edge2.example.com"
              onChange={(e) => setForm({ ...form, public_url: e.target.value })}
            />
          </Field>

          <Field label="备注说明（可选）">
            <Input
              value={form.description}
              placeholder="Tokyo / AWS ap-northeast-1"
              onChange={(e) => setForm({ ...form, description: e.target.value })}
            />
          </Field>

          {/* 对外 API 接入开关 */}
          <label className="flex cursor-pointer items-start justify-between gap-3 rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-3.5">
            <div className="min-w-0">
              <div className="text-[13.5px] font-semibold text-[var(--e-text)]">
                开放对外 API 业务接入（/v1/* &amp; /v1beta/*）
              </div>
              <p className="mt-0.5 text-[12px] text-[var(--e-muted)]">
                开启后应用端可直接连本机地址使用同一套 vk 密钥；关闭时对外请求返回 503，但仍保留内网出口中继能力。
              </p>
            </div>
            <input
              type="checkbox"
              checked={form.ingress_enabled}
              onChange={(e) => setForm({ ...form, ingress_enabled: e.target.checked })}
              className="mt-1 h-4 w-4 shrink-0 accent-[var(--e-primary)]"
            />
          </label>

          {!(drawerMode === 'edit' && editingNode?.is_hub) && drawerMode === 'edit' && (
            <label className="flex cursor-pointer items-start justify-between gap-3 rounded-lg border border-[var(--e-border)] bg-[var(--e-bg)] p-3.5">
              <div className="min-w-0">
                <div className="text-[13.5px] font-semibold text-[var(--e-text)]">
                  启用该副机节点
                </div>
                <p className="mt-0.5 text-[12px] text-[var(--e-muted)]">
                  停用后该节点令牌立即失效，且主机将自动轮换集群共享中继密钥以踢出离线节点。
                </p>
              </div>
              <input
                type="checkbox"
                checked={form.enabled}
                onChange={(e) => setForm({ ...form, enabled: e.target.checked })}
                className="mt-1 h-4 w-4 shrink-0 accent-[var(--e-primary)]"
              />
            </label>
          )}

          {err && <p className="text-[13px] text-[var(--e-danger)]">{err}</p>}
        </div>
      </Drawer>

      {/* 一次性节点令牌与启动命令弹窗 */}
      <Dialog
        open={credModal !== null}
        title={`节点凭证已就绪：${credModal?.node.name ?? ''} (${credModal?.node.id ?? ''})`}
        description="节点令牌仅展示这一次，请立即复制并在目标机器设置环境变量启动副机。"
        maxWidth="max-w-2xl"
        onClose={() => setCredModal(null)}
        footer={
          <Button onClick={() => setCredModal(null)}>我已保存并关闭</Button>
        }
      >
        {credModal && (
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-1.5">
              <div className="flex items-center justify-between">
                <span className="text-[12.5px] font-semibold text-[var(--e-text)]">
                  VEYRA_NODE_TOKEN
                </span>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => copyText('token', credModal.token)}
                >
                  {copiedKey === 'token' ? <IconCheck size={13} /> : <IconCopy size={13} />}
                  <span>{copiedKey === 'token' ? '已复制' : '复制令牌'}</span>
                </Button>
              </div>
              <pre className="overflow-x-auto rounded-md border border-[var(--e-border)] bg-[var(--e-bg)] px-3 py-2 font-mono text-[12.5px] text-[var(--e-primary)]">
                {credModal.token}
              </pre>
            </div>

            <div className="flex flex-col gap-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-[12.5px] font-semibold text-[var(--e-text)]">
                  副机一键启动示例命令
                </span>
                <div className="flex items-center gap-2">
                  <Segmented<'bash' | 'pwsh'>
                    value={cmdShell}
                    onChange={setCmdShell}
                    options={[
                      { value: 'bash', label: 'Linux / Bash' },
                      { value: 'pwsh', label: 'Windows PowerShell' },
                    ]}
                  />
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() =>
                      copyText(
                        'cmd',
                        cmdShell === 'bash'
                          ? buildWorkerLaunchBash(credModal.node, credModal.token)
                          : buildWorkerLaunchPwsh(credModal.node, credModal.token),
                      )
                    }
                  >
                    {copiedKey === 'cmd' ? <IconCheck size={13} /> : <IconCopy size={13} />}
                    <span>{copiedKey === 'cmd' ? '已复制' : '复制命令'}</span>
                  </Button>
                </div>
              </div>
              <pre className="overflow-x-auto rounded-md border border-[var(--e-border)] bg-[var(--e-bg)] p-3 font-mono text-[12px] leading-relaxed text-[var(--e-text)]">
                {cmdShell === 'bash'
                  ? buildWorkerLaunchBash(credModal.node, credModal.token)
                  : buildWorkerLaunchPwsh(credModal.node, credModal.token)}
              </pre>
            </div>
          </div>
        )}
      </Dialog>

      {/* 删除节点确认弹窗 */}
      <Dialog
        open={confirmDel !== null}
        title="确认删除副机节点"
        description={`确定要移除 "${confirmDel?.name ?? ''} (${confirmDel?.id ?? ''})" 吗？`}
        maxWidth="max-w-sm"
        onClose={() => setConfirmDel(null)}
        footer={
          <>
            <Button variant="outline" onClick={() => setConfirmDel(null)}>
              取消
            </Button>
            <Button variant="destructive" onClick={handleConfirmDelete}>
              删除节点
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-[var(--e-muted)]">
          若该节点上仍绑定了 Provider，系统将拒绝删除——请先在 Providers 页面将其迁移到主机或其他节点。
        </p>
      </Dialog>
    </div>
  )
}
