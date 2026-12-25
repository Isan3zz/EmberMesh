import {
  App,
  applyDocumentTheme,
  applyHostStyleVariables,
} from '@modelcontextprotocol/ext-apps'

interface QuotaWindow {
  id: string
  label: string
  state: 'idle_unstarted' | 'active' | 'exhausted' | string
  remaining_pct: number
  reset_at_unix: number
}

interface ProviderStatus {
  provider: string
  plan_type: string
  available_for_caller: boolean
  windows?: QuotaWindow[] | null
}

interface PeerNode {
  node_id: string
  hostname: string
  is_self: boolean
  is_partner: boolean
  is_blocked: boolean
  online: boolean
  connection_mode: string
  derp_region?: string
  latency_ms: number
  status?: {
    owner_label?: string
    host_policy?: {
      lending_mode: string
      reserve_primary_pct: number
      expiring_only_minutes: number
      max_concurrent_streams: number
    }
    providers?: ProviderStatus[] | null
  } | null
}

interface OutboundRecord {
  id: string
  timestamp_unix: number
  node_id: string
  node_name: string
  is_self: boolean
  is_partner: boolean
  provider: string
  model?: string
  status_code: number
  duration_ms: number
  remaining_pct?: number
  was_failover?: boolean
}

interface MeshSnapshot {
  offline?: boolean
  offline_hint?: string
  gateway_addr: string
  gateway_running: boolean
  mesh_state: string
  routing_mode: string
  target_node_id: string
  self: PeerNode
  peers?: PeerNode[] | null
  active_streams?: Array<{
    stream_id: string
    caller_name: string
    provider: string
  }> | null
  outbound: {
    in_flight_count: number
    active_node_id?: string
    active_node_name?: string
    active_is_self: boolean
    active_is_partner: boolean
    active_provider?: string
    session_self_count: number
    session_remote_count: number
    next_route: {
      node_id: string
      hostname: string
      owner_label?: string
      is_self: boolean
      is_partner: boolean
      has_credentials: boolean
    }
    recent_records?: OutboundRecord[] | null
  }
  stats?: {
    today_served_count: number
    total_failover_saved_count: number
  }
}

const root = document.getElementById('app') as HTMLElement
let currentSnapshot: MeshSnapshot | null = null
let busyAction = false
let polling = false

const app = new App({ name: 'EmberMesh', version: '0.1.0' }, {})

function esc(str: string): string {
  return String(str ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
}

function fmtDur(sec: number): string {
  if (sec < 60) return `${sec}s`
  const m = Math.floor(sec / 60)
  if (m < 60) return `${m}m`
  const h = Math.floor(m / 60)
  const rm = m % 60
  if (h < 24) return rm > 0 ? `${h}h${rm}m` : `${h}h`
  const d = Math.floor(h / 24)
  return `${d}d${h % 24}h`
}

function fmtReset(w: QuotaWindow): { text: string; cls: string } {
  if (w.state === 'idle_unstarted') return { text: '💤 未激活', cls: 'tag-idle' }
  if (w.state === 'exhausted') return { text: '⛔ 已耗尽', cls: 'tag-err' }
  if (!w.reset_at_unix) return { text: '运行中', cls: 'tag-muted' }
  const rem = Math.max(0, w.reset_at_unix - Math.floor(Date.now() / 1000))
  const soon = w.id === 'window_5h' && rem > 0 && rem <= 3600
  return {
    text: `${soon ? '🔥 ' : ''}${fmtDur(rem)}重置`,
    cls: soon ? 'tag-fire' : 'tag-muted',
  }
}

function fmtTime(unixSec: number): string {
  if (!unixSec) return '--:--:--'
  return new Date(unixSec * 1000).toTimeString().slice(0, 8)
}

function barCls(pct: number, state: string): string {
  if (state === 'exhausted' || pct <= 15) return 'bar-red'
  if (state === 'idle_unstarted') return 'bar-sky'
  if (pct <= 40) return 'bar-amber'
  return 'bar-green'
}

function renderNodeCard(node: PeerNode, selectedTarget: string): string {
  const icon = node.is_self ? '💻' : node.is_partner ? '🤝' : '🏠'
  const label = node.status?.owner_label
    ? `${node.hostname} (${node.status.owner_label})`
    : node.is_self
      ? `${node.hostname} (本机)`
      : node.hostname
  const isSelected = node.is_self
    ? selectedTarget === '' || selectedTarget === 'self' || selectedTarget === node.node_id || selectedTarget === node.hostname
    : selectedTarget === node.node_id || selectedTarget === node.hostname

  const linkLine = node.is_self
    ? '本机回环直连 (0ms)'
    : !node.online
      ? '离线'
      : node.connection_mode === 'p2p'
        ? `● P2P 直连 (${node.latency_ms}ms)`
        : `● DERP 中继${node.derp_region ? ' · ' + node.derp_region : ''} (${node.latency_ms}ms)`

  const providers = node.status?.providers ?? []
  const provHTML =
    providers.length === 0
      ? `<div class="empty-box">${node.is_self ? '🛡️ 未登录本地凭证（办公机零敏感落盘保护中）' : '该节点暂无可借用订阅凭证'}</div>`
      : providers
          .map((p) => {
            const wins = (p.windows ?? [])
              .map((w) => {
                const pct = Math.max(0, Math.min(100, Math.round(w.remaining_pct)))
                const r = fmtReset(w)
                return `
                  <div class="win-row">
                    <span class="win-lbl">${esc(w.label)}</span>
                    <div class="bar-track"><div class="bar-fill ${barCls(pct, w.state)}" style="width:${pct}%"></div></div>
                    <span class="win-pct">${pct}%</span>
                    <span class="win-reset ${r.cls}">${esc(r.text)}</span>
                  </div>`
              })
              .join('')
            return `
              <div class="prov-box">
                <div class="prov-head">
                  <span>${esc(p.provider.toUpperCase())} ${esc(p.plan_type || '')}</span>
                  ${!node.is_self ? `<span class="${p.available_for_caller ? 'txt-green' : 'txt-muted'}">${p.available_for_caller ? '可借用' : '不可借'}</span>` : ''}
                </div>
                ${wins}
              </div>`
          })
          .join('')

  const targetVal = node.is_self ? 'self' : node.node_id
  const disabledAttr = !node.online || node.is_blocked ? 'disabled' : ''

  return `
    <div class="card ${isSelected ? 'card-active' : ''}">
      <div class="card-head">
        <div class="card-title-wrap">
          <div class="card-title">${icon} ${esc(label)}</div>
          <div class="card-sub ${node.connection_mode === 'p2p' ? 'txt-green' : ''}">${esc(linkLine)}</div>
        </div>
        <button class="btn ${isSelected ? 'btn-active' : ''}" data-action="route-node" data-node="${esc(targetVal)}" ${disabledAttr}>
          ${isSelected ? '● 当前路由' : node.is_partner ? '借用此机' : '切换至此'}
        </button>
      </div>
      ${provHTML}
    </div>`
}

function render(snap: MeshSnapshot | null, statusText?: string) {
  if (!snap) {
    root.innerHTML = `<div class="loading">${esc(statusText || '正在连接本地 EmberMesh (127.0.0.1:17890)...')}</div>`
    return
  }

  if (snap.offline) {
    const hint =
      snap.offline_hint ||
      '未检测到本地 EmberMesh 守护进程 (127.0.0.1:17890)。请启动 EmberMesh 桌面客户端，或点击下方按钮尝试唤醒/重连（启动后每 2 秒自动恢复实时监控）。'
    root.innerHTML = `
      <div class="wrap">
        <div class="top-bar">
          <div class="top-left">
            <span class="dot dot-amber"></span>
            <span class="brand">EmberMesh</span>
            <span class="mono txt-muted">${esc(snap.gateway_addr || '127.0.0.1:17890')}</span>
          </div>
          <button class="btn" data-action="refresh" ${busyAction ? 'disabled' : ''}>↻ 重试</button>
        </div>

        <div class="banner banner-amber">
          <div class="banner-row">
            <div class="banner-title">⚠️ 本地 EmberMesh 守护进程未运行</div>
            <span class="mesh-tag">离线</span>
          </div>
          <div class="banner-sub">
            <span>${esc(hint)}</span>
          </div>
        </div>

        <div class="card">
          <div class="card-head" style="margin-bottom:0;align-items:center;">
            <div class="card-title-wrap">
              <div class="card-title">自动唤醒与重连</div>
              <div class="card-sub">通过客户端一键安装插件后，点击按钮可静默拉起托盘进程</div>
            </div>
            <button class="btn btn-active" data-action="refresh" ${busyAction ? 'disabled' : ''}>🚀 唤醒 / 重新连接 EmberMesh</button>
          </div>
        </div>
      </div>`
    return
  }

  const ob = snap.outbound
  const inFlight = (ob?.in_flight_count ?? 0) > 0
  const nr = ob?.next_route
  const effIsSelf = inFlight ? Boolean(ob.active_is_self) : (nr?.is_self ?? true)
  const effIsPartner = inFlight ? Boolean(ob.active_is_partner) : Boolean(nr?.is_partner)
  const effName = inFlight
    ? ob.active_node_name || snap.self.hostname
    : nr?.owner_label || nr?.hostname || snap.self.hostname
  const effHasCreds = inFlight ? true : Boolean(nr?.has_credentials)

  const bannerCls = !effIsSelf
    ? effIsPartner
      ? 'banner-violet'
      : 'banner-orange'
    : effHasCreds
      ? 'banner-green'
      : 'banner-amber'

  const sourceTitle = effIsSelf
    ? effHasCreds
      ? '💻 本机自有额度'
      : '⚠️ 本机未登录凭证'
    : effIsPartner
      ? `🤝 搭子设备 · ${effName}`
      : `🏠 另一台机 · ${effName}`

  const peers = snap.peers ?? []
  const lendingMode = snap.self.status?.host_policy?.lending_mode ?? 'locked'
  const reservePct = snap.self.status?.host_policy?.reserve_primary_pct ?? 15
  const activeStreams = snap.active_streams ?? []
  const records = ob?.recent_records ?? []

  const recordsHTML =
    records.length === 0
      ? `<div class="empty-box">尚无本地 Agent 请求，发起一次对话后实时显示每轮消耗本机还是远端机额度。</div>`
      : records
          .slice(0, 10)
          .map((r) => {
            const pillCls = r.is_self ? 'pill-green' : r.is_partner ? 'pill-violet' : 'pill-orange'
            const pillTxt = r.is_self ? '本机' : `${r.is_partner ? '搭子' : '远端'}:${r.node_name}`
            const dur = r.duration_ms < 1000 ? `${r.duration_ms}ms` : `${(r.duration_ms / 1000).toFixed(1)}s`
            return `
              <div class="log-row">
                <span class="mono txt-muted">${fmtTime(r.timestamp_unix)}</span>
                <span class="pill ${pillCls}">${esc(pillTxt)}</span>
                <span class="log-model">${esc(r.model || r.provider)}</span>
                <span class="mono txt-muted">${r.was_failover ? '⚡' : ''}${dur}</span>
              </div>`
          })
          .join('')

  root.innerHTML = `
    <div class="wrap">
      <div class="top-bar">
        <div class="top-left">
          <span class="dot ${snap.gateway_running ? 'dot-green' : 'dot-amber'}"></span>
          <span class="brand">EmberMesh</span>
          <span class="mono txt-muted">${esc(snap.gateway_addr)}</span>
        </div>
        <button class="btn" data-action="refresh" ${busyAction ? 'disabled' : ''}>↻ 刷新</button>
      </div>

      <div class="banner ${bannerCls}">
        <div class="banner-row">
          <div class="banner-title">${inFlight ? '正在消耗：' : '当前走：'}${esc(sourceTitle)}</div>
          ${inFlight ? `<span class="pulse-tag">⚡ 推理中 ${esc(ob.active_provider || '')}</span>` : `<span class="mesh-tag">组网: ${esc(snap.mesh_state)}</span>`}
        </div>
        <div class="banner-sub">
          <span>本次会话：本机 <b>${ob?.session_self_count ?? 0}</b> 次 · 远端 <b>${ob?.session_remote_count ?? 0}</b> 次</span>
          <span>今日代跑 ${snap.stats?.today_served_count ?? 0} 次</span>
        </div>
      </div>

      <div class="seg-group">
        <button class="seg-btn ${snap.routing_mode === 'manual' ? 'seg-active' : ''}" data-action="route-mode" data-mode="manual">手动指定</button>
        <button class="seg-btn ${snap.routing_mode === 'failover' ? 'seg-active' : ''}" data-action="route-mode" data-mode="failover">自动转移</button>
        <button class="seg-btn ${snap.routing_mode === 'smart_burn' ? 'seg-active' : ''}" data-action="route-mode" data-mode="smart_burn">🔥 临期优先</button>
      </div>

      <div class="section-title">可用算力节点 (${peers.filter((p) => p.online).length + 1} 台在线)</div>
      <div class="cards">
        ${peers.map((p) => renderNodeCard(p, snap.target_node_id)).join('')}
        ${renderNodeCard(snap.self, snap.target_node_id)}
      </div>

      <div class="section-title">本机出借主权</div>
      <div class="seg-group">
        <button class="seg-btn ${lendingMode === 'locked' ? 'seg-active' : ''}" data-action="lending" data-mode="locked">🔒 锁定</button>
        <button class="seg-btn ${lendingMode === 'shared_with_reserve' ? 'seg-active' : ''}" data-action="lending" data-mode="shared_with_reserve">常规 (留${reservePct}%)</button>
        <button class="seg-btn ${lendingMode === 'expiring_only' ? 'seg-active' : ''}" data-action="lending" data-mode="expiring_only">⏳ 仅临期</button>
      </div>

      ${
        activeStreams.length > 0
          ? `<div class="borrow-bar">
               <span>⚡ <b>${esc(activeStreams[0].caller_name)}</b> 正在借用本机推理 ×${activeStreams.length}</span>
               <button class="btn btn-danger" data-action="kill-borrowed">一键掐断</button>
             </div>`
          : ''
      }

      <div class="section-title">最近请求归属流水 (${records.length})</div>
      <div class="logs">${recordsHTML}</div>
    </div>`
}

async function callAction(name: string, args: Record<string, unknown>) {
  if (busyAction) return
  busyAction = true
  try {
    const res = await app.callServerTool({ name, arguments: args })
    if (res?.structuredContent) {
      currentSnapshot = res.structuredContent as unknown as MeshSnapshot
      render(currentSnapshot)
    }
  } catch (err) {
    render(currentSnapshot, `调用失败: ${String(err)}`)
  } finally {
    busyAction = false
  }
}

root.addEventListener('click', (ev) => {
  const target = (ev.target as HTMLElement | null)?.closest<HTMLElement>('[data-action]')
  if (!target) return
  const action = target.dataset.action
  if (action === 'refresh') {
    void callAction('embermesh_app_poll', {})
  } else if (action === 'route-mode' && target.dataset.mode) {
    void callAction('embermesh_switch_route', { mode: target.dataset.mode })
  } else if (action === 'route-node' && target.dataset.node) {
    void callAction('embermesh_switch_route', {
      mode: currentSnapshot?.routing_mode || 'manual',
      target_node: target.dataset.node,
    })
  } else if (action === 'lending' && target.dataset.mode) {
    void callAction('embermesh_set_lending', { lending_mode: target.dataset.mode })
  } else if (action === 'kill-borrowed') {
    void callAction('embermesh_set_lending', { kill_borrowed: true })
  }
})

app.ontoolinput = () => {
  if (!currentSnapshot) {
    render(null, '正在读取 EmberMesh 实时额度状态...')
  }
}

app.ontoolresult = (result) => {
  if (result?.structuredContent) {
    currentSnapshot = result.structuredContent as unknown as MeshSnapshot
    render(currentSnapshot)
  }
}

app.onhostcontextchanged = (ctx) => {
  if (ctx.theme) applyDocumentTheme(ctx.theme)
  if (ctx.styles?.variables) applyHostStyleVariables(ctx.styles.variables)
}

async function boot() {
  render(null, '正在连接 EmberMesh 算力网格...')
  try {
    await app.connect()
    const ctx = app.getHostContext()
    if (ctx?.theme) applyDocumentTheme(ctx.theme)
    if (ctx?.styles?.variables) applyHostStyleVariables(ctx.styles.variables)

    // Initial poll in case entrypoint launched without structuredContent yet.
    if (!currentSnapshot) {
      await callAction('embermesh_app_poll', {})
    }

    // Live 2s auto-refresh while panel stays open in AGY side pane / global view.
    window.setInterval(async () => {
      if (polling || busyAction) return
      polling = true
      try {
        const res = await app.callServerTool({ name: 'embermesh_app_poll', arguments: {} })
        if (res?.structuredContent) {
          currentSnapshot = res.structuredContent as unknown as MeshSnapshot
          render(currentSnapshot)
        }
      } catch {
        // Ignore transient disconnect while embermesh.exe restarts
      } finally {
        polling = false
      }
    }, 2000)
  } catch (err) {
    render(null, `MCP App 初始化失败: ${String(err)}`)
  }
}

void boot()
