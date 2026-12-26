import { App, applyDocumentTheme, applyHostStyleVariables } from '@modelcontextprotocol/ext-apps'

interface QuotaWindow {
  id: string
  label: string
  state: 'idle_unstarted' | 'active' | 'exhausted' | string
  remaining_pct: number
  reset_at_unix: number
}

interface QuotaPool {
  id: string
  label: string
  available_for_caller: boolean
  windows?: QuotaWindow[] | null
}

interface ProviderStatus {
  provider: string
  display_name?: string
  plan_type: string
  available_for_caller: boolean
  windows?: QuotaWindow[] | null
  pools?: QuotaPool[] | null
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

const SVG_BRAND = `<svg width="16" height="16" viewBox="0 0 24 24" fill="none"><defs><linearGradient id="emMcpS" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="#ECEEF2"/><stop offset="100%" stop-color="#CFD4DC"/></linearGradient><linearGradient id="emMcpF" x1="0.2" y1="0" x2="0.5" y2="1"><stop offset="0%" stop-color="#FFB11B"/><stop offset="52%" stop-color="#FF7A18"/><stop offset="100%" stop-color="#F44316"/></linearGradient></defs><path d="M7.68 9.05 C8.32 8.33 9.02 7.65 9.62 6.90 C9.87 6.59 10.11 6.26 10.32 5.92 C10.46 5.70 10.58 5.48 10.69 5.24 C10.82 4.97 10.94 4.68 11.03 4.39 C11.10 4.15 11.17 3.91 11.19 3.66 C11.26 3.03 11.20 2.39 11.20 1.76 C11.60 2.16 12.05 2.52 12.39 2.97 C12.65 3.31 12.86 3.68 13.04 4.07 C13.15 4.31 13.24 4.57 13.30 4.83 C13.36 5.07 13.41 5.30 13.42 5.54 C13.44 5.95 13.40 6.37 13.32 6.77 C13.27 7.04 13.19 7.31 13.08 7.56 C12.93 7.93 12.75 8.29 12.54 8.62 C12.36 8.92 12.15 9.19 11.94 9.46 C11.56 9.92 11.14 10.34 10.74 10.79 L11.54 11.77 L9.96 13.28 L9.14 12.44 C8.78 12.89 8.37 13.32 8.06 13.81 C7.92 14.04 7.80 14.29 7.70 14.55 C7.60 14.82 7.52 15.09 7.47 15.37 C7.43 15.63 7.41 15.89 7.42 16.15 C7.43 16.37 7.46 16.60 7.52 16.82 C7.62 17.21 7.75 17.59 7.94 17.94 C8.08 18.21 8.27 18.46 8.48 18.68 C8.69 18.91 8.92 19.12 9.17 19.30 C9.55 19.57 9.99 19.76 10.40 19.99 C10.67 19.79 10.95 19.60 11.20 19.38 C11.44 19.18 11.65 18.96 11.86 18.73 C12.02 18.54 12.18 18.34 12.31 18.13 C12.42 17.96 12.52 17.77 12.59 17.58 C12.65 17.41 12.69 17.22 12.71 17.04 C12.73 16.84 12.72 16.64 12.68 16.45 C12.62 16.16 12.47 15.90 12.37 15.62 L13.95 14.18 C14.08 14.34 14.23 14.50 14.34 14.68 C14.50 14.95 14.64 15.25 14.75 15.55 C14.83 15.80 14.90 16.07 14.93 16.33 C14.96 16.59 14.98 16.85 14.95 17.11 C14.91 17.52 14.80 17.93 14.66 18.33 C14.59 18.54 14.49 18.74 14.37 18.93 C14.22 19.19 14.05 19.44 13.86 19.68 C13.46 20.17 13.01 20.61 12.54 21.04 C12.07 21.48 11.55 21.85 11.06 22.26 C10.73 22.20 10.40 22.17 10.08 22.10 C9.75 22.02 9.42 21.92 9.11 21.79 C8.69 21.62 8.29 21.41 7.91 21.18 C7.62 21.00 7.35 20.79 7.09 20.57 C6.86 20.38 6.64 20.17 6.44 19.94 C6.14 19.60 5.86 19.24 5.62 18.86 C5.45 18.60 5.29 18.32 5.17 18.03 C5.01 17.68 4.88 17.32 4.79 16.94 C4.70 16.59 4.64 16.23 4.60 15.87 C4.57 15.55 4.56 15.23 4.58 14.91 C4.60 14.52 4.66 14.13 4.74 13.75 C4.80 13.47 4.88 13.21 4.98 12.95 C5.11 12.58 5.28 12.22 5.46 11.88 C5.61 11.61 5.77 11.36 5.94 11.12 C6.16 10.80 6.39 10.50 6.64 10.21 C6.97 9.81 7.33 9.44 7.68 9.05 Z" fill="url(#emMcpS)"/><path d="M13.11 22.23 C13.06 22.24 13.00 22.25 12.94 22.26 L12.50 21.83 C12.97 21.39 13.48 20.99 13.91 20.51 C14.26 20.13 14.50 19.67 14.84 19.29 C15.09 19.01 15.41 18.81 15.65 18.53 C15.87 18.26 16.06 17.97 16.21 17.65 C16.36 17.33 16.46 16.99 16.53 16.65 C16.61 16.27 16.64 15.89 16.63 15.50 C16.61 15.10 16.53 14.69 16.44 14.29 C16.36 13.95 16.25 13.60 16.11 13.28 C15.89 12.77 15.60 12.30 15.34 11.82 C15.31 11.82 15.26 11.82 15.23 11.84 C14.84 12.08 14.68 12.57 14.37 12.90 C13.68 13.66 12.84 14.28 12.14 15.03 C11.98 15.21 11.81 15.39 11.68 15.60 C11.55 15.80 11.45 16.02 11.37 16.25 C11.32 16.41 11.28 16.57 11.27 16.74 C11.26 16.95 11.28 17.15 11.32 17.35 C11.38 17.62 11.51 17.86 11.61 18.12 C11.35 18.38 11.11 18.67 10.84 18.92 C10.62 19.13 10.43 19.41 10.14 19.51 C10.11 19.53 10.07 19.51 10.03 19.51 C9.91 19.34 9.78 19.18 9.67 19.00 C9.49 18.68 9.33 18.34 9.21 17.99 C9.13 17.71 9.07 17.42 9.05 17.13 C9.02 16.84 9.03 16.55 9.07 16.26 C9.13 15.87 9.24 15.49 9.40 15.13 C9.56 14.76 9.79 14.42 10.03 14.10 C10.24 13.82 10.49 13.56 10.74 13.30 C11.46 12.55 12.30 11.92 13.00 11.15 C13.39 10.72 13.75 10.27 14.06 9.78 C14.24 9.49 14.38 9.19 14.51 8.87 C14.60 8.65 14.68 8.41 14.74 8.17 C14.83 7.86 14.89 7.55 14.93 7.23 C14.98 6.85 14.98 6.46 15.00 6.07 C15.40 6.51 15.82 6.93 16.20 7.39 C16.53 7.80 16.84 8.24 17.13 8.68 C17.44 9.15 17.73 9.64 17.99 10.13 C18.16 10.44 18.31 10.76 18.44 11.08 C18.63 11.52 18.81 11.96 18.95 12.42 C19.07 12.77 19.16 13.13 19.23 13.49 C19.33 13.99 19.40 14.49 19.42 15.00 C19.43 15.34 19.42 15.69 19.37 16.03 C19.32 16.48 19.23 16.92 19.09 17.35 C18.98 17.71 18.83 18.06 18.65 18.40 C18.43 18.81 18.18 19.20 17.89 19.56 C17.69 19.82 17.46 20.06 17.22 20.29 C16.96 20.53 16.68 20.76 16.39 20.97 C16.05 21.21 15.69 21.42 15.32 21.60 C14.95 21.77 14.56 21.91 14.17 22.02 C13.82 22.12 13.47 22.16 13.11 22.23 Z" fill="url(#emMcpF)"/></svg>`
const SVG_REFRESH = `<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><polyline points="21 3 21 9 15 9"/></svg>`
const SVG_LAPTOP = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="12" rx="2"/><line x1="2" y1="20" x2="22" y2="20"/></svg>`
const SVG_SERVER = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="7" rx="1.8"/><rect x="3" y="14" width="18" height="7" rx="1.8"/><line x1="7" y1="6.5" x2="7.01" y2="6.5"/><line x1="7" y1="17.5" x2="7.01" y2="17.5"/></svg>`
const SVG_USERS = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"><path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/></svg>`
const SVG_SHIELD = `<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/></svg>`
const SVG_CHEVRON = `<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><polyline points="6 9 12 15 18 9"/></svg>`

const root = document.getElementById('app') as HTMLElement
let currentSnapshot: MeshSnapshot | null = null
let busyAction = false
let polling = false
const collapsedProviders = new Set<string>()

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

function fmtPlanBadge(planType?: string): string {
  const s = (planType ?? '').trim().toLowerCase()
  if (!s || s === 'standard') return ''
  switch (s) {
    case 'pro':
      return 'Pro'
    case 'ultra':
      return 'Ultra'
    case 'max':
      return 'Max'
    case 'plus':
      return 'Plus'
    case 'team':
      return 'Team'
    case 'enterprise':
      return 'Enterprise'
    case 'free':
      return 'Free'
    default:
      return s.charAt(0).toUpperCase() + s.slice(1)
  }
}

function fmtProviderTitle(p: ProviderStatus): string {
  const plan = fmtPlanBadge(p.plan_type)
  if (p.display_name) {
    return plan ? `${p.display_name} · ${plan}` : p.display_name
  }
  const base =
    p.provider === 'codex'
      ? 'Codex'
      : p.provider === 'claude'
        ? 'Claude'
        : p.provider === 'gemini'
          ? 'Gemini'
          : p.provider === 'agy_claude_gpt'
            ? 'Claude 与 GPT'
            : p.provider === 'gemini_argon'
              ? 'Gemini Argon'
              : p.provider === 'copilot'
                ? 'Copilot'
                : p.provider
  return plan ? `${base} ${plan}` : base
}

function fmtReset(w: QuotaWindow): { text: string; cls: string } {
  if (w.state === 'idle_unstarted') return { text: '未激活', cls: 'tag-muted' }
  if (w.state === 'exhausted') {
    if (w.reset_at_unix > 0) {
      const rem = Math.max(0, w.reset_at_unix - Math.floor(Date.now() / 1000))
      return { text: `${fmtDur(rem)}恢复`, cls: 'tag-err' }
    }
    return { text: '已耗尽', cls: 'tag-err' }
  }
  if (!w.reset_at_unix) return { text: '运行中', cls: 'tag-muted' }
  const rem = Math.max(0, w.reset_at_unix - Math.floor(Date.now() / 1000))
  const soon = w.id === 'window_5h' && rem > 0 && rem <= 3600
  return {
    text: `${fmtDur(rem)}重置`,
    cls: soon ? 'tag-warn' : 'tag-muted',
  }
}

function fmtTime(unixSec: number): string {
  if (!unixSec) return '--:--:--'
  return new Date(unixSec * 1000).toTimeString().slice(0, 8)
}

function barCls(pct: number, state: string): string {
  if (state === 'exhausted' || pct <= 15) return 'bar-red'
  if (state === 'idle_unstarted') return 'bar-zinc'
  if (pct <= 40) return 'bar-amber'
  return 'bar-green'
}

function poolShortSummary(pools: QuotaPool[]): string {
  const parts: string[] = []
  for (const pool of pools) {
    const wins = pool.windows ?? []
    const primary = wins.find((w) => w.id === 'window_5h') ?? wins[0]
    if (!primary) continue
    const pct = Math.max(0, Math.min(100, Math.round(primary.remaining_pct)))
    parts.push(`${pool.label} ${pct}%`)
  }
  return parts.join(' · ')
}

function windowShortSummary(windows?: QuotaWindow[] | null): string {
  const parts: string[] = []
  for (const w of windows ?? []) {
    const pct = Math.max(0, Math.min(100, Math.round(w.remaining_pct)))
    const shortLbl = w.id === 'window_5h' ? '5h' : w.label
    parts.push(`${shortLbl} ${pct}%`)
  }
  return parts.join(' · ')
}

function renderNodeCard(node: PeerNode, selectedTarget: string): string {
  const icon = node.is_self ? SVG_LAPTOP : node.is_partner ? SVG_USERS : SVG_SERVER
  const badge = node.status?.owner_label || (node.is_self ? '本机' : node.is_partner ? '搭子' : '')
  const isSelected = node.is_self
    ? selectedTarget === '' ||
      selectedTarget === 'self' ||
      selectedTarget === node.node_id ||
      selectedTarget === node.hostname
    : selectedTarget === node.node_id || selectedTarget === node.hostname

  const linkLine = node.is_self
    ? `<span class="txt-muted">回环直连 · 0ms</span>`
    : !node.online
      ? `<span class="txt-muted">离线</span>`
      : node.connection_mode === 'p2p'
        ? `<span class="link-pill"><span class="mini-dot dot-green"></span>P2P 直连 · ${node.latency_ms}ms</span>`
        : `<span class="link-pill"><span class="mini-dot dot-amber"></span>中继${node.derp_region ? ` ${esc(node.derp_region)}` : ''} · ${node.latency_ms}ms</span>`

  const renderWindows = (windows?: QuotaWindow[] | null) =>
    (windows ?? [])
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

  const providers = node.status?.providers ?? []
  const provHTML =
    providers.length === 0
      ? `<div class="empty-row">${SVG_SHIELD}<span>${node.is_self ? '未配置本地凭证 · 零敏感落盘' : '未共享可用订阅凭证'}</span></div>`
      : `<div class="prov-list">${providers
          .map((p) => {
            const pools = p.pools ?? []
            const collapseKey = `${node.node_id || node.hostname}:${p.provider}`
            const isCollapsed = collapsedProviders.has(collapseKey)
            const summary = isCollapsed
              ? pools.length > 0
                ? poolShortSummary(pools)
                : windowShortSummary(p.windows)
              : ''
            const bodyHTML = isCollapsed
              ? ''
              : pools.length > 0
                ? `<div class="pool-list">${pools
                    .map(
                      (pool) => `
                  <div class="pool-item">
                    <div class="pool-head">
                      <span>${esc(pool.label)}</span>
                      ${!node.is_self ? `<span class="${pool.available_for_caller ? 'txt-green' : 'txt-muted'}">${pool.available_for_caller ? '可借用' : '受限'}</span>` : ''}
                    </div>
                    ${renderWindows(pool.windows)}
                  </div>`,
                    )
                    .join('')}</div>`
                : `<div class="pool-list"><div class="pool-item">${renderWindows(p.windows)}</div></div>`
            return `
              <div class="prov-box">
                <button type="button" class="prov-toggle" data-action="toggle-prov" data-key="${esc(collapseKey)}" aria-expanded="${!isCollapsed}">
                  <span class="prov-toggle-left">
                    <span class="prov-chevron ${isCollapsed ? 'prov-chevron-collapsed' : ''}">${SVG_CHEVRON}</span>
                    <span>${esc(fmtProviderTitle(p))}</span>
                  </span>
                  <span class="prov-toggle-right">
                    ${summary ? `<span class="pool-summary" title="${esc(summary)}">${esc(summary)}</span>` : ''}
                    ${!node.is_self ? `<span class="${p.available_for_caller ? 'txt-green' : 'txt-muted'}">${p.available_for_caller ? '可借用' : '受限'}</span>` : ''}
                  </span>
                </button>
                ${bodyHTML}
              </div>`
          })
          .join('')}</div>`

  const targetVal = node.is_self ? 'self' : node.node_id
  const disabledAttr = !node.online || node.is_blocked ? 'disabled' : ''

  const rightControl = isSelected
    ? `<span class="current-tag"><span class="mini-dot dot-green"></span>当前</span>`
    : `<button class="btn" data-action="route-node" data-node="${esc(targetVal)}" ${disabledAttr}>${node.is_partner ? '借用' : '切换'}</button>`

  return `
    <div class="card ${isSelected ? 'card-active' : ''}">
      <div class="card-head">
        <div class="card-title-wrap">
          <div class="card-title">
            <span class="node-ico">${icon}</span>
            <span class="node-name">${esc(node.hostname)}</span>
            ${badge ? `<span class="node-badge">${esc(badge)}</span>` : ''}
          </div>
          <div class="card-sub">${linkLine}</div>
        </div>
        ${rightControl}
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
      '未检测到本地 EmberMesh 守护进程 (127.0.0.1:17890)。请启动客户端或点击下方按钮自动唤醒（启动后每 2 秒自动恢复实时监控）。'
    root.innerHTML = `
      <div class="wrap">
        <div class="top-bar">
          <div class="top-left">
            ${SVG_BRAND}
            <span class="brand">EmberMesh</span>
            <span class="dot dot-amber"></span>
            <span class="mono txt-muted">${esc(snap.gateway_addr || '127.0.0.1:17890')}</span>
          </div>
          <button class="btn-ghost" data-action="refresh" ${busyAction ? 'disabled' : ''}>${SVG_REFRESH}<span>重试</span></button>
        </div>

        <div class="hero">
          <div class="hero-top">
            <span class="eyebrow">服务状态</span>
            <span class="txt-muted">离线</span>
          </div>
          <div class="hero-main">
            <span class="dot dot-amber"></span>
            <span class="hero-title">本地守护进程未运行</span>
          </div>
          <div class="hero-desc">${esc(hint)}</div>
        </div>

        <div class="card">
          <div class="card-head" style="align-items:center;">
            <div class="card-title-wrap">
              <div class="card-title"><span class="node-name">自动唤醒守护进程</span></div>
              <div class="card-sub"><span class="txt-muted">静默拉起后台托盘服务并恢复连接</span></div>
            </div>
            <button class="btn-primary" data-action="refresh" ${busyAction ? 'disabled' : ''}>唤醒连接</button>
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

  const dotCls = !effIsSelf
    ? effIsPartner
      ? 'dot-violet'
      : 'dot-sky'
    : effHasCreds
      ? 'dot-green'
      : 'dot-amber'

  const sourceTitle = effIsSelf
    ? effHasCreds
      ? '本机自有额度'
      : '本机 · 未配置凭证'
    : effIsPartner
      ? `搭子 · ${effName}`
      : `远端 · ${effName}`

  const peers = snap.peers ?? []
  const lendingMode = snap.self.status?.host_policy?.lending_mode ?? 'locked'
  const reservePct = snap.self.status?.host_policy?.reserve_primary_pct ?? 15
  const activeStreams = snap.active_streams ?? []
  const records = ob?.recent_records ?? []

  const recordsHTML =
    records.length === 0
      ? `<div class="empty-box">暂无请求记录，发起对话后实时显示每轮额度归属。</div>`
      : records
          .slice(0, 10)
          .map((r) => {
            const pillTxt = r.is_self ? '本机' : r.node_name
            const dur =
              r.duration_ms < 1000 ? `${r.duration_ms}ms` : `${(r.duration_ms / 1000).toFixed(1)}s`
            return `
              <div class="log-row">
                <span class="mono txt-muted">${fmtTime(r.timestamp_unix)}</span>
                <span class="pill">${esc(pillTxt)}</span>
                <span class="log-model">${esc(r.model || r.provider)}</span>
                <span class="mono txt-muted">${r.was_failover ? '转移 · ' : ''}${dur}</span>
              </div>`
          })
          .join('')

  root.innerHTML = `
    <div class="wrap">
      <div class="top-bar">
        <div class="top-left">
          ${SVG_BRAND}
          <span class="brand">EmberMesh</span>
          <span class="dot ${snap.gateway_running ? 'dot-green' : 'dot-amber'}"></span>
          <span class="mono txt-muted">${esc(snap.gateway_addr)}</span>
        </div>
        <button class="btn-ghost" data-action="refresh" ${busyAction ? 'disabled' : ''}>${SVG_REFRESH}<span>刷新</span></button>
      </div>

      <div class="hero">
        <div class="hero-top">
          <span class="eyebrow">${inFlight ? '正在消耗' : '当前路由'}</span>
          <span class="txt-muted">本机 <b class="txt-fg">${ob?.session_self_count ?? 0}</b> · 远端 <b class="txt-fg">${ob?.session_remote_count ?? 0}</b></span>
        </div>
        <div class="hero-main-row">
          <div class="hero-main">
            <span class="dot ${dotCls}"></span>
            <span class="hero-title">${esc(sourceTitle)}</span>
          </div>
          ${inFlight ? `<span class="pulse-tag">推理中${ob.active_provider ? ` · ${esc(ob.active_provider)}` : ''}</span>` : `<span class="mesh-tag">${esc(snap.mesh_state)}</span>`}
        </div>
      </div>

      <div class="seg-group">
        <button class="seg-btn ${snap.routing_mode === 'manual' ? 'seg-active' : ''}" data-action="route-mode" data-mode="manual">手动指定</button>
        <button class="seg-btn ${snap.routing_mode === 'failover' ? 'seg-active' : ''}" data-action="route-mode" data-mode="failover">自动转移</button>
        <button class="seg-btn ${snap.routing_mode === 'smart_burn' ? 'seg-active' : ''}" data-action="route-mode" data-mode="smart_burn">临期优先</button>
      </div>

      <div class="section-title">算力节点 · ${peers.filter((p) => p.online).length + 1} 在线</div>
      <div class="cards">
        ${peers.map((p) => renderNodeCard(p, snap.target_node_id)).join('')}
        ${renderNodeCard(snap.self, snap.target_node_id)}
      </div>

      <div class="section-title">出借策略</div>
      <div class="seg-group">
        <button class="seg-btn ${lendingMode === 'locked' ? 'seg-active' : ''}" data-action="lending" data-mode="locked">锁定</button>
        <button class="seg-btn ${lendingMode === 'shared_with_reserve' ? 'seg-active' : ''}" data-action="lending" data-mode="shared_with_reserve">常规 · 留${reservePct}%</button>
        <button class="seg-btn ${lendingMode === 'expiring_only' ? 'seg-active' : ''}" data-action="lending" data-mode="expiring_only">仅临期</button>
      </div>

      ${
        activeStreams.length > 0
          ? `<div class="borrow-bar">
               <span class="borrow-txt"><span class="mini-dot dot-green"></span><b>${esc(activeStreams[0].caller_name)}</b> 借用中 ×${activeStreams.length}</span>
               <button class="btn-danger" data-action="kill-borrowed">断开</button>
             </div>`
          : ''
      }

      <div class="section-title">请求流水 (${records.length})</div>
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
  if (action === 'toggle-prov' && target.dataset.key) {
    const key = target.dataset.key
    if (collapsedProviders.has(key)) {
      collapsedProviders.delete(key)
    } else {
      collapsedProviders.add(key)
    }
    render(currentSnapshot)
  } else if (action === 'refresh') {
    void callAction('embermesh_app_poll', { refresh: true })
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

    if (!currentSnapshot) {
      await callAction('embermesh_app_poll', {})
    }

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
