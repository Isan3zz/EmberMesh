import { useCallback, useEffect, useState } from 'react'
import { Events } from '@wailsio/runtime'
import { AppService } from '../bindings/embermesh/internal/app'
import type { MeshSnapshot } from '../bindings/embermesh/internal/app/models'
import type { Config } from '../bindings/embermesh/internal/config/models'
import type {
  ActiveStreamInfo,
  FailoverEvent,
  OutboundActivity,
  PeerNode,
} from '../bindings/embermesh/internal/quota/models'
import { NodeCard } from './components/NodeCard'
import { AccountsDrawer } from './components/AccountsDrawer'
import { AgentConfigDrawer } from './components/AgentConfigDrawer'
import { NetworkDrawer } from './components/NetworkDrawer'
import {
  IconArrowRight,
  IconBolt,
  IconBrandMark,
  IconCheck,
  IconChevronDown,
  IconClose,
  IconCoffee,
  IconCopy,
  IconExpand,
  IconKey,
  IconMinus,
  IconNetwork,
  IconPin,
  IconPip,
  IconRefresh,
  IconSliders,
  IconTerminal,
} from './components/Icons'

type DrawerKind = null | 'accounts' | 'agents' | 'network'

function unwrapEventData<T>(raw: unknown): T | null {
  if (raw == null) return null
  if (Array.isArray(raw)) {
    return (raw[0] as T) ?? null
  }
  return raw as T
}

function formatRejectReason(reason: string): string {
  switch (reason) {
    case 'reserve_threshold_reached':
      return '触及保留底线'
    case 'lending_locked':
      return '对方已锁定'
    case 'not_in_expiring_window':
      return '未进入临期窗口'
    case 'max_concurrency_exceeded':
      return '达到并发上限'
    case 'upstream_rate_limited':
      return '上游限流'
    case 'transport_error':
      return '连接超时'
    default:
      return reason || '节点不可用'
  }
}

function formatShortTime(unixSec: number): string {
  if (!unixSec) return '--:--:--'
  const d = new Date(unixSec * 1000)
  return d.toTimeString().slice(0, 8)
}

function formatDurationMs(ms: number): string {
  if (ms < 1000) return `${ms}ms`
  return `${(ms / 1000).toFixed(1)}s`
}

function getBestRemainingPct(node?: PeerNode): number | null {
  const providers = node?.status?.providers ?? []
  let best = -1
  for (const p of providers) {
    for (const w of p.windows ?? []) {
      if (w.id === 'window_5h' && w.remaining_pct > best) {
        best = w.remaining_pct
      }
    }
    if (best < 0 && (p.windows?.length ?? 0) > 0) {
      best = p.windows![0].remaining_pct
    }
  }
  return best >= 0 ? best : null
}

function App() {
  const [snapshot, setSnapshot] = useState<MeshSnapshot | null>(null)
  const [cfg, setCfg] = useState<Config | null>(null)
  const [drawer, setDrawer] = useState<DrawerKind>(null)
  const [refreshing, setRefreshing] = useState(false)
  const [copiedGW, setCopiedGW] = useState(false)
  const [copiedLogin, setCopiedLogin] = useState(false)
  const [showPolicyTuner, setShowPolicyTuner] = useState(false)
  const [showRecentLog, setShowRecentLog] = useState(false)
  const [failoverToast, setFailoverToast] = useState<FailoverEvent | null>(null)
  const [loginURL, setLoginURL] = useState<string>('')
  const [pendingConfirm, setPendingConfirm] = useState<{ mode: string; node: PeerNode } | null>(null)
  const [errorToast, setErrorToast] = useState<string>('')

  const loadAll = useCallback(async () => {
    try {
      const [snap, c] = await Promise.all([AppService.GetMeshSnapshot(), AppService.GetConfig()])
      if (snap) {
        setSnapshot(snap)
        if (snap.mesh_auth_url) setLoginURL(snap.mesh_auth_url)
      }
      if (c) setCfg(c)
    } catch (e) {
      setErrorToast(String(e))
    }
  }, [])

  useEffect(() => {
    void loadAll()

    const unsubPeers = Events.On('mesh:peers_updated', (ev) => {
      const data = unwrapEventData<MeshSnapshot>(ev.data)
      if (data) {
        setSnapshot(data)
        if (data.mesh_auth_url) setLoginURL(data.mesh_auth_url)
      }
    })

    const unsubStreams = Events.On('mesh:active_streams', (ev) => {
      const streams = unwrapEventData<ActiveStreamInfo[]>(ev.data)
      if (Array.isArray(streams)) {
        setSnapshot((prev) => (prev ? { ...prev, active_streams: streams } : prev))
      }
    })

    const unsubOutbound = Events.On('mesh:outbound_updated', (ev) => {
      const outbound = unwrapEventData<OutboundActivity>(ev.data)
      if (outbound) {
        setSnapshot((prev) => (prev ? { ...prev, outbound } : prev))
      }
    })

    const unsubFailover = Events.On('mesh:failover_triggered', (ev) => {
      const fo = unwrapEventData<FailoverEvent>(ev.data)
      if (fo) {
        setFailoverToast(fo)
        window.setTimeout(() => setFailoverToast(null), 6000)
      }
    })

    const unsubLogin = Events.On('mesh:login_required', (ev) => {
      const url = unwrapEventData<string>(ev.data)
      if (url) setLoginURL(url)
    })

    return () => {
      unsubPeers()
      unsubStreams()
      unsubOutbound()
      unsubFailover()
      unsubLogin()
    }
  }, [loadAll])

  const handleRefresh = async () => {
    setRefreshing(true)
    try {
      const snap = await AppService.RefreshMesh()
      if (snap) setSnapshot(snap)
    } catch (e) {
      setErrorToast(String(e))
    } finally {
      setRefreshing(false)
    }
  }

  const handleCopyGateway = async () => {
    const addr = snapshot?.gateway_addr ?? '127.0.0.1:17890'
    await navigator.clipboard.writeText(`http://${addr}/v1`)
    setCopiedGW(true)
    window.setTimeout(() => setCopiedGW(false), 1600)
  }

  const handleCopyLoginURL = async () => {
    if (!loginURL) return
    await navigator.clipboard.writeText(loginURL)
    setCopiedLogin(true)
    window.setTimeout(() => setCopiedLogin(false), 1600)
  }

  const handleRoutingMode = async (mode: string) => {
    const target = snapshot?.target_node_id ?? snapshot?.self.node_id ?? 'self'
    try {
      await AppService.SetRoutingPolicy(mode, target, true)
      await loadAll()
    } catch (e) {
      setErrorToast(String(e))
    }
  }

  const handleSelectNode = async (node: PeerNode) => {
    const mode = snapshot?.routing_mode ?? 'manual'
    try {
      await AppService.SetRoutingPolicy(mode, node.is_self ? 'self' : node.node_id, false)
      await loadAll()
    } catch (e) {
      const msg = String(e)
      if (msg.includes('COMPLIANCE_CONFIRM_REQUIRED')) {
        setPendingConfirm({ mode, node })
      } else {
        setErrorToast(msg)
      }
    }
  }

  const confirmExternalSwitch = async () => {
    if (!pendingConfirm) return
    try {
      await AppService.SetRoutingPolicy(pendingConfirm.mode, pendingConfirm.node.node_id, true)
      setPendingConfirm(null)
      await loadAll()
    } catch (e) {
      setErrorToast(String(e))
    }
  }

  const handleToggleBlock = async (node: PeerNode) => {
    try {
      await AppService.SetPeerBlocked(node.node_id, !node.is_blocked)
      await loadAll()
    } catch (e) {
      setErrorToast(String(e))
    }
  }

  const updateHostPolicyPartial = async (
    patch: Partial<{
      lending_mode: string
      reserve_primary_pct: number
      reserve_secondary_pct: number
      expiring_only_minutes: number
      max_concurrent_streams: number
      keep_awake: boolean
    }>,
  ) => {
    if (!cfg) return
    try {
      await AppService.UpdateHostPolicy({
        lending_mode: patch.lending_mode ?? cfg.lending_mode,
        reserve_primary_pct: patch.reserve_primary_pct ?? cfg.reserve_primary_pct,
        reserve_secondary_pct: patch.reserve_secondary_pct ?? cfg.reserve_secondary_pct,
        expiring_only_minutes: patch.expiring_only_minutes ?? cfg.expiring_only_minutes,
        max_concurrent_streams: patch.max_concurrent_streams ?? cfg.max_concurrent_streams,
        keep_awake: patch.keep_awake ?? cfg.keep_awake,
        owner_label: cfg.owner_label ?? '',
      })
      await loadAll()
    } catch (e) {
      setErrorToast(String(e))
    }
  }

  const handleKillBorrowed = async () => {
    try {
      await AppService.KillBorrowedStreams()
      await loadAll()
    } catch (e) {
      setErrorToast(String(e))
    }
  }

  const handleTailscaleLogin = async () => {
    try {
      const url = await AppService.StartTailscaleLogin(true)
      if (url) setLoginURL(url)
    } catch (e) {
      setErrorToast(String(e))
    }
  }

  const peers = snapshot?.peers ?? []
  const onlinePeers = peers.filter((p) => p.online)
  const partnerCount = peers.filter((p) => p.is_partner).length
  const activeStreams = snapshot?.active_streams ?? []
  const selectedTarget = snapshot?.target_node_id ?? 'self'
  const selfSelected =
    selectedTarget === '' ||
    selectedTarget === 'self' ||
    selectedTarget === snapshot?.self.node_id ||
    selectedTarget === snapshot?.self.hostname

  const routingMode = snapshot?.routing_mode ?? cfg?.routing_mode ?? 'manual'
  const lendingMode = cfg?.lending_mode ?? 'locked'
  const reservePrimary = cfg?.reserve_primary_pct ?? 15
  const windowPinned = snapshot?.window_pinned ?? true
  const miniMode = snapshot?.mini_mode ?? false

  // Live Outbound Quota Source Attribution
  const outbound = snapshot?.outbound
  const inFlight = (outbound?.in_flight_count ?? 0) > 0
  const nextRoute = outbound?.next_route
  const effIsSelf = inFlight ? Boolean(outbound?.active_is_self) : (nextRoute?.is_self ?? true)
  const effIsPartner = inFlight ? Boolean(outbound?.active_is_partner) : Boolean(nextRoute?.is_partner)
  const effNodeName = inFlight
    ? (outbound?.active_node_name || snapshot?.self.hostname || '本机')
    : (nextRoute?.owner_label || nextRoute?.hostname || snapshot?.self.hostname || '本机')
  const effNodeID = inFlight ? outbound?.active_node_id : nextRoute?.node_id
  const effHasCreds = inFlight ? true : Boolean(nextRoute?.has_credentials)
  const recentRecords = outbound?.recent_records ?? []

  const effectivePeerObj = effIsSelf
    ? snapshot?.self
    : peers.find((p) => p.node_id === effNodeID || p.hostname === effNodeName)
  const effRemainingPct = getBestRemainingPct(effectivePeerObj)

  const routeDotColor = !effIsSelf
    ? effIsPartner
      ? 'bg-violet-400'
      : 'bg-sky-400'
    : effHasCreds
      ? 'bg-emerald-400'
      : 'bg-amber-400'

  // Compact Mini Floating HUD Mode (292x72)
  if (miniMode) {
    return (
      <div className="wails-drag h-screen w-screen bg-[#09090b] border border-white/[0.1] text-zinc-50 px-3 py-2.5 flex flex-col justify-between overflow-hidden">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 min-w-0">
            <IconBrandMark size={15} className="shrink-0" />
            <span className={`w-1.5 h-1.5 rounded-full shrink-0 ${routeDotColor} ${inFlight ? 'animate-ping' : ''}`} />
            <span className="text-[11.5px] font-medium text-zinc-100 truncate tracking-tight">
              {effIsSelf
                ? effHasCreds
                  ? '本机自有额度'
                  : '本机 · 未配置凭证'
                : effIsPartner
                  ? `搭子 · ${effNodeName}`
                  : `远端 · ${effNodeName}`}
            </span>
          </div>

          <div className="flex items-center gap-1 shrink-0">
            {inFlight && (
              <span className="text-[10px] font-medium text-zinc-300 px-1.5 py-0.5 rounded bg-white/[0.06] pulse-subtle">
                推理中
              </span>
            )}
            <button
              type="button"
              onClick={() => AppService.SetMiniMode(false)}
              title="展开完整面板"
              className="w-6 h-6 rounded-md hover:bg-white/[0.08] text-zinc-400 hover:text-zinc-100 flex items-center justify-center transition cursor-pointer"
            >
              <IconExpand size={12} />
            </button>
            <button
              type="button"
              onClick={() => AppService.HideToTray()}
              title="收起到系统托盘"
              className="w-6 h-6 rounded-md hover:bg-white/[0.08] text-zinc-400 hover:text-zinc-100 flex items-center justify-center transition cursor-pointer"
            >
              <IconMinus size={13} />
            </button>
          </div>
        </div>

        <div className="flex items-center gap-2.5 text-[10.5px] tabular-nums">
          <div className="flex-1 h-[3px] rounded-full bg-white/[0.08] overflow-hidden">
            <div
              className={`h-full rounded-full transition-all duration-300 ${routeDotColor}`}
              style={{ width: `${effRemainingPct ?? (effHasCreds ? 100 : 0)}%` }}
            />
          </div>
          <span className="font-mono text-zinc-300 shrink-0">
            {effRemainingPct !== null ? `${Math.round(effRemainingPct)}%` : '--'}
          </span>
          <span className="text-zinc-500 shrink-0">
            {outbound?.session_self_count ?? 0}/{outbound?.session_remote_count ?? 0}
          </span>
        </div>
      </div>
    )
  }

  const iconBtnBase =
    'w-7 h-7 rounded-md flex items-center justify-center transition-colors cursor-pointer'

  return (
    <div className="h-screen w-screen bg-[#09090b] text-zinc-50 flex flex-col overflow-hidden relative border border-white/[0.08]">
      {/* Seamless Minimalist Top Bar */}
      <header className="wails-drag h-10 px-3 border-b border-white/[0.06] flex items-center justify-between gap-2 shrink-0">
        <button
          type="button"
          onClick={handleCopyGateway}
          title="点击复制本地网关地址 (/v1)"
          className="group flex items-center gap-1.5 min-w-0 px-1.5 py-1 -ml-1 rounded-md hover:bg-white/[0.05] transition cursor-pointer"
        >
          <IconBrandMark size={16} className="shrink-0" />
          <span
            className={`w-1.5 h-1.5 rounded-full shrink-0 ${
              snapshot?.gateway_running ? 'bg-emerald-400' : 'bg-amber-400'
            }`}
          />
          <span className="text-[11.5px] font-mono text-zinc-300 group-hover:text-zinc-100 truncate tabular-nums">
            {copiedGW ? '已复制 /v1' : snapshot?.gateway_addr ?? '127.0.0.1:17890'}
          </span>
        </button>

        <div className="flex items-center gap-0.5 shrink-0">
          <button
            type="button"
            onClick={() => setDrawer('agents')}
            title="一键接入 Codex / Claude / AGY"
            className="h-6 px-2 rounded-md bg-white/[0.04] hover:bg-white/[0.08] text-[11px] font-medium text-zinc-300 hover:text-zinc-50 inline-flex items-center gap-1 transition cursor-pointer"
          >
            <IconTerminal size={12} />
            <span>接入</span>
          </button>

          <span className="w-px h-3.5 bg-white/[0.07] mx-1" />

          <button
            type="button"
            onClick={() => setDrawer('accounts')}
            title="订阅凭证管理"
            className={`${iconBtnBase} text-zinc-400 hover:text-zinc-100 hover:bg-white/[0.06]`}
          >
            <IconKey size={13.5} />
          </button>

          <button
            type="button"
            onClick={() => updateHostPolicyPartial({ keep_awake: !(cfg?.keep_awake ?? false) })}
            title={cfg?.keep_awake ? '防休眠已开启（点击关闭）' : '开启防系统休眠'}
            className={`${iconBtnBase} ${
              cfg?.keep_awake
                ? 'bg-amber-400/12 text-amber-300'
                : 'text-zinc-400 hover:text-zinc-100 hover:bg-white/[0.06]'
            }`}
          >
            <IconCoffee size={13.5} />
          </button>

          <button
            type="button"
            onClick={() => setDrawer('network')}
            title="网络与搭子配对设置"
            className={`${iconBtnBase} text-zinc-400 hover:text-zinc-100 hover:bg-white/[0.06]`}
          >
            <IconSliders size={13.5} />
          </button>

          <button
            type="button"
            onClick={() => AppService.SetMiniMode(true)}
            title="迷你悬浮条模式"
            className={`${iconBtnBase} text-zinc-400 hover:text-zinc-100 hover:bg-white/[0.06]`}
          >
            <IconPip size={13.5} />
          </button>

          <button
            type="button"
            onClick={() => AppService.SetWindowPinned(!windowPinned)}
            title={windowPinned ? '窗口已置顶（点击取消）' : '窗口置顶'}
            className={`${iconBtnBase} ${
              windowPinned
                ? 'bg-white/[0.08] text-zinc-100'
                : 'text-zinc-500 hover:text-zinc-200 hover:bg-white/[0.06]'
            }`}
          >
            <IconPin size={13} />
          </button>

          <button
            type="button"
            onClick={() => AppService.HideToTray()}
            title="收起到系统托盘"
            className={`${iconBtnBase} text-zinc-500 hover:text-zinc-100 hover:bg-white/[0.06]`}
          >
            <IconMinus size={14} />
          </button>
        </div>
      </header>

      {/* Hero Route Telemetry Section — Calm Typographic Hierarchy */}
      <section className="px-4 pt-3.5 pb-3 border-b border-white/[0.05] shrink-0">
        <div className="flex items-center justify-between text-[11px]">
          <span className="text-zinc-500 font-medium">{inFlight ? '正在消耗' : '当前路由'}</span>
          <div className="flex items-center gap-2 text-zinc-500 tabular-nums">
            <span>
              本机 <span className="text-zinc-300">{outbound?.session_self_count ?? 0}</span> · 远端{' '}
              <span className="text-zinc-300">{outbound?.session_remote_count ?? 0}</span>
            </span>
            <span className="text-zinc-700">·</span>
            <button
              type="button"
              onClick={() => setShowRecentLog((v) => !v)}
              className="inline-flex items-center gap-0.5 text-zinc-400 hover:text-zinc-100 transition cursor-pointer"
            >
              <span>流水 {recentRecords.length}</span>
              <IconChevronDown
                size={12}
                className={`transition-transform duration-150 ${showRecentLog ? 'rotate-180' : ''}`}
              />
            </button>
          </div>
        </div>

        <div className="mt-1.5 flex items-center justify-between gap-2">
          <div className="flex items-center gap-2 min-w-0">
            <span className={`w-2 h-2 rounded-full shrink-0 ${routeDotColor} ${inFlight ? 'pulse-subtle' : ''}`} />
            <div className="flex items-baseline gap-2 min-w-0">
              <span className="text-[14px] font-semibold tracking-tight text-zinc-50 truncate">
                {effIsSelf
                  ? effHasCreds
                    ? '本机自有额度'
                    : '本机'
                  : effIsPartner
                    ? `搭子 · ${effNodeName}`
                    : `远端 · ${effNodeName}`}
              </span>
              {effIsSelf && !effHasCreds && (
                <span className="text-[11px] text-amber-400/90 shrink-0">未配置凭证</span>
              )}
            </div>
          </div>

          {inFlight ? (
            <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-white/[0.06] border border-white/[0.08] text-zinc-200 text-[10.5px] font-medium shrink-0 pulse-subtle">
              <IconBolt size={11} />
              <span>推理中{outbound?.active_provider ? ` · ${outbound.active_provider}` : ''}</span>
            </span>
          ) : effIsSelf && !effHasCreds ? (
            <button
              type="button"
              onClick={() => setDrawer('accounts')}
              className="inline-flex items-center gap-1 text-[11px] text-zinc-400 hover:text-zinc-100 transition shrink-0 cursor-pointer"
            >
              <span>去配置</span>
              <IconArrowRight size={11} />
            </button>
          ) : null}
        </div>

        {/* Expandable Recent Requests Attribution History */}
        {showRecentLog && (
          <div className="mt-2.5 pt-2 border-t border-white/[0.05] max-h-28 overflow-y-auto space-y-1">
            {recentRecords.length === 0 ? (
              <div className="text-[11px] text-zinc-500 py-1">
                暂无请求记录。发起 Agent 对话后将在此显示每轮额度归属。
              </div>
            ) : (
              recentRecords.map((rec) => (
                <div
                  key={rec.id}
                  className="flex items-center justify-between gap-2 text-[10.5px] rounded-md px-2 py-1 bg-white/[0.025] tabular-nums"
                >
                  <div className="flex items-center gap-1.5 min-w-0">
                    <span className="font-mono text-zinc-500 shrink-0">{formatShortTime(rec.timestamp_unix)}</span>
                    <span className="px-1.5 py-0.2 rounded bg-white/[0.06] text-zinc-300 shrink-0">
                      {rec.is_self ? '本机' : rec.node_name}
                    </span>
                    <span className="text-zinc-400 truncate">{rec.model || rec.provider}</span>
                  </div>
                  <div className="flex items-center gap-1 shrink-0 font-mono text-zinc-500">
                    {rec.was_failover && <span className="text-amber-400" title="故障转移">转移</span>}
                    <span>{formatDurationMs(rec.duration_ms)}</span>
                  </div>
                </div>
              ))
            )}
          </div>
        )}
      </section>

      {/* Tailscale Mesh Onboarding Strip */}
      {snapshot && snapshot.mesh_state !== 'Running' && (
        <div className="mx-4 mt-3 px-3 py-2.5 rounded-xl bg-white/[0.025] border border-white/[0.07] flex items-center justify-between gap-3 shrink-0">
          <div className="flex items-center gap-2.5 min-w-0">
            <div className="w-7 h-7 rounded-lg bg-white/[0.04] border border-white/[0.06] flex items-center justify-center text-zinc-300 shrink-0">
              <IconNetwork size={14} />
            </div>
            <div className="min-w-0">
              <div className="text-[12px] font-medium text-zinc-100 truncate">
                {snapshot.mesh_state === 'NeedsLogin' ? '连接 Tailscale 组网' : `组网 · ${snapshot.mesh_state}`}
              </div>
              <div className="text-[10.5px] text-zinc-500 truncate">免管理员权限 · 用户态 WireGuard 直连</div>
            </div>
          </div>
          <div className="flex items-center gap-1.5 shrink-0">
            {loginURL && (
              <button
                type="button"
                onClick={handleCopyLoginURL}
                title="复制组网授权链接"
                className="w-7 h-7 rounded-lg bg-white/[0.05] hover:bg-white/[0.09] text-zinc-300 flex items-center justify-center transition cursor-pointer"
              >
                {copiedLogin ? <IconCheck size={12} /> : <IconCopy size={12} />}
              </button>
            )}
            <button
              type="button"
              onClick={handleTailscaleLogin}
              className="h-7 px-2.5 rounded-lg bg-zinc-100 hover:bg-white text-zinc-950 font-medium text-[11px] transition cursor-pointer"
            >
              登录
            </button>
          </div>
        </div>
      )}

      {/* Failover / Error Notifications */}
      {failoverToast && (
        <div className="mx-4 mt-2.5 px-3 py-2 rounded-lg bg-white/[0.04] border border-white/[0.1] text-[11px] text-zinc-200 flex items-center justify-between gap-2 shrink-0">
          <span className="truncate">
            {failoverToast.from_node} {formatRejectReason(failoverToast.reason)}，已切换至{' '}
            <strong className="font-medium text-white">{failoverToast.to_node}</strong>
          </span>
          <button
            type="button"
            onClick={() => setFailoverToast(null)}
            className="text-zinc-500 hover:text-zinc-200 cursor-pointer"
          >
            <IconClose size={13} />
          </button>
        </div>
      )}
      {errorToast && (
        <div className="mx-4 mt-2.5 px-3 py-2 rounded-lg bg-rose-500/10 border border-rose-500/20 text-[11px] text-rose-200 flex items-center justify-between gap-2 shrink-0">
          <span className="truncate">{errorToast}</span>
          <button
            type="button"
            onClick={() => setErrorToast('')}
            className="text-rose-300/70 hover:text-rose-200 cursor-pointer"
          >
            <IconClose size={13} />
          </button>
        </div>
      )}

      {/* Routing Strategy Segmented Selector */}
      <div className="px-4 pt-3 shrink-0">
        <div className="grid grid-cols-3 p-0.5 rounded-lg bg-white/[0.035] border border-white/[0.05]">
          {[
            { id: 'manual', label: '手动指定' },
            { id: 'failover', label: '自动转移' },
            { id: 'smart_burn', label: '临期优先' },
          ].map((item) => {
            const active = routingMode === item.id
            return (
              <button
                key={item.id}
                type="button"
                onClick={() => handleRoutingMode(item.id)}
                className={`py-1.5 rounded-[6px] text-[11.5px] font-medium transition-all cursor-pointer ${
                  active
                    ? 'bg-zinc-800/95 text-zinc-50 shadow-[0_1px_2px_rgba(0,0,0,0.5),inset_0_1px_0_rgba(255,255,255,0.08)]'
                    : 'text-zinc-500 hover:text-zinc-300'
                }`}
              >
                {item.label}
              </button>
            )
          })}
        </div>
      </div>

      {/* Compute Nodes Section Header */}
      <div className="px-4 pt-3 pb-1.5 flex items-center justify-between text-[11px] text-zinc-500 shrink-0">
        <span className="font-medium tabular-nums">
          算力节点 · {onlinePeers.length + 1} 在线{partnerCount > 0 ? ` (${partnerCount} 搭子)` : ''}
        </span>
        <button
          type="button"
          disabled={refreshing}
          onClick={handleRefresh}
          title="探测链路延迟并刷新额度"
          className="inline-flex items-center gap-1 text-zinc-500 hover:text-zinc-200 transition cursor-pointer disabled:opacity-40"
        >
          <IconRefresh size={12} className={refreshing ? 'animate-spin' : ''} />
          <span>刷新</span>
        </button>
      </div>

      {/* Scrollable Node Cards */}
      <main className="flex-1 overflow-y-auto px-4 pb-3 space-y-2">
        {peers.map((peer) => (
          <NodeCard
            key={peer.node_id}
            node={peer}
            isSelected={selectedTarget === peer.node_id || selectedTarget === peer.hostname}
            routingMode={routingMode}
            onSelect={handleSelectNode}
            onToggleBlock={handleToggleBlock}
          />
        ))}
        {snapshot?.self && (
          <NodeCard
            node={snapshot.self}
            isSelected={selfSelected}
            routingMode={routingMode}
            onSelect={handleSelectNode}
            onManageAccounts={() => setDrawer('accounts')}
          />
        )}
      </main>

      {/* Bottom Lending Policy Footer */}
      <footer className="px-4 py-3 border-t border-white/[0.06] bg-[#09090b] space-y-2 shrink-0">
        <div className="flex items-center justify-between">
          <span className="text-[11px] font-medium text-zinc-400">出借策略</span>
          <button
            type="button"
            onClick={() => setShowPolicyTuner((v) => !v)}
            className="inline-flex items-center gap-1 text-[11px] text-zinc-500 hover:text-zinc-200 transition tabular-nums cursor-pointer"
          >
            <span>
              留底 {reservePrimary}% · 并发 {cfg?.max_concurrent_streams ?? 2}
            </span>
            <IconChevronDown
              size={12}
              className={`transition-transform duration-150 ${showPolicyTuner ? 'rotate-180' : ''}`}
            />
          </button>
        </div>

        <div className="grid grid-cols-3 p-0.5 rounded-lg bg-white/[0.035] border border-white/[0.05]">
          {[
            { id: 'locked', label: '锁定', dot: '' },
            { id: 'shared_with_reserve', label: `常规 · 留${reservePrimary}%`, dot: 'bg-emerald-400' },
            { id: 'expiring_only', label: '仅临期', dot: 'bg-amber-400' },
          ].map((opt) => {
            const active = lendingMode === opt.id
            return (
              <button
                key={opt.id}
                type="button"
                onClick={() => updateHostPolicyPartial({ lending_mode: opt.id })}
                className={`py-1.5 rounded-[6px] text-[11px] font-medium inline-flex items-center justify-center gap-1.5 transition-all cursor-pointer ${
                  active
                    ? 'bg-zinc-800/95 text-zinc-50 shadow-[0_1px_2px_rgba(0,0,0,0.5),inset_0_1px_0_rgba(255,255,255,0.08)]'
                    : 'text-zinc-500 hover:text-zinc-300'
                }`}
              >
                {active && opt.dot && <span className={`w-1.5 h-1.5 rounded-full ${opt.dot}`} />}
                <span>{opt.label}</span>
              </button>
            )
          })}
        </div>

        {showPolicyTuner && cfg && (
          <div className="p-2.5 rounded-xl bg-white/[0.025] border border-white/[0.06] grid grid-cols-3 gap-2 text-[10.5px]">
            <label className="space-y-1">
              <span className="text-zinc-500 block">5h 保留%</span>
              <input
                type="number"
                min={0}
                max={95}
                value={cfg.reserve_primary_pct}
                onChange={(e) => updateHostPolicyPartial({ reserve_primary_pct: Number(e.target.value) })}
                className="w-full px-2 py-1 rounded-md bg-black/40 border border-white/[0.08] text-zinc-100 font-mono tabular-nums outline-none focus:border-white/[0.22]"
              />
            </label>
            <label className="space-y-1">
              <span className="text-zinc-500 block">临期(分钟)</span>
              <input
                type="number"
                min={5}
                max={240}
                value={cfg.expiring_only_minutes}
                onChange={(e) => updateHostPolicyPartial({ expiring_only_minutes: Number(e.target.value) })}
                className="w-full px-2 py-1 rounded-md bg-black/40 border border-white/[0.08] text-zinc-100 font-mono tabular-nums outline-none focus:border-white/[0.22]"
              />
            </label>
            <label className="space-y-1">
              <span className="text-zinc-500 block">并发上限</span>
              <input
                type="number"
                min={1}
                max={3}
                value={cfg.max_concurrent_streams}
                onChange={(e) => updateHostPolicyPartial({ max_concurrent_streams: Number(e.target.value) })}
                className="w-full px-2 py-1 rounded-md bg-black/40 border border-white/[0.08] text-zinc-100 font-mono tabular-nums outline-none focus:border-white/[0.22]"
              />
            </label>
          </div>
        )}

        {/* Active Borrowing Indicator vs Quiet Idle Telemetry */}
        {activeStreams.length > 0 ? (
          <div className="rounded-lg px-2.5 py-1.5 bg-white/[0.04] border border-white/[0.1] flex items-center justify-between gap-2">
            <div className="flex items-center gap-2 min-w-0 text-[11px] text-zinc-200 truncate">
              <span className="w-1.5 h-1.5 rounded-full bg-emerald-400 animate-ping shrink-0" />
              <span className="truncate">
                <strong className="font-medium text-white">{activeStreams[0].caller_name}</strong> 借用中 ×
                {activeStreams.length}
              </span>
            </div>
            <button
              type="button"
              onClick={handleKillBorrowed}
              className="px-2 py-0.5 rounded bg-rose-500/15 hover:bg-rose-500/25 border border-rose-500/30 text-rose-300 font-medium text-[10.5px] shrink-0 transition cursor-pointer"
            >
              断开
            </button>
          </div>
        ) : (
          <div className="text-[10.5px] text-zinc-500 flex items-center justify-between pt-0.5 tabular-nums">
            <span>空闲</span>
            <span>
              今日代跑 {snapshot?.stats.today_served_count ?? 0} · 限流接管{' '}
              {snapshot?.stats.total_failover_saved_count ?? 0}
            </span>
          </div>
        )}
      </footer>

      {/* Drawers */}
      {drawer === 'accounts' && <AccountsDrawer onClose={() => setDrawer(null)} onChanged={() => void loadAll()} />}
      {drawer === 'agents' && <AgentConfigDrawer onClose={() => setDrawer(null)} />}
      {drawer === 'network' && cfg && (
        <NetworkDrawer cfg={cfg} onClose={() => setDrawer(null)} onSaved={() => void loadAll()} />
      )}

      {/* Corporate Code Confidentiality Confirmation Modal (PRD U-03) */}
      {pendingConfirm && (
        <div className="fixed inset-0 z-40 bg-black/80 backdrop-blur-xs flex items-center justify-center p-4">
          <div className="w-full rounded-2xl bg-[#111114] border border-white/[0.1] p-4 space-y-3 shadow-2xl">
            <div className="text-[12.5px] font-semibold text-zinc-100">切换至远端节点确认</div>
            <p className="text-[11px] text-zinc-400 leading-relaxed">
              即将将本机推理请求经端到端加密隧道转发至{' '}
              <strong className="font-medium text-zinc-100">{pendingConfirm.node.hostname}</strong>
              {pendingConfirm.node.is_partner ? '（搭子设备）' : '（你的远端设备）'}。
            </p>
            <ul className="text-[10.5px] text-zinc-500 space-y-1 list-disc pl-4 leading-relaxed">
              <li>文件读写与终端命令均保留在本机执行；</li>
              <li>推理上下文经 WireGuard 内存流透传，对端零正文落盘；</li>
              <li>请确认当前项目符合所在组织的数据合规要求。</li>
            </ul>
            <div className="flex justify-end gap-2 pt-1">
              <button
                type="button"
                onClick={() => setPendingConfirm(null)}
                className="px-3 py-1.5 rounded-lg bg-white/[0.05] hover:bg-white/[0.09] text-[11px] text-zinc-300 transition cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                onClick={confirmExternalSwitch}
                className="px-3 py-1.5 rounded-lg bg-zinc-100 hover:bg-white text-zinc-950 font-medium text-[11px] transition cursor-pointer"
              >
                确认切换
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

export default App
