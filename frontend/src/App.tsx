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

  // Compact Mini Floating HUD Mode (288x78) — draggable status capsule while coding!
  if (miniMode) {
    const sourceBadgeColor = !effIsSelf
      ? effIsPartner
        ? 'bg-violet-500/20 text-violet-200 border-violet-400/50'
        : 'bg-orange-500/20 text-orange-200 border-orange-400/50'
      : effHasCreds
        ? 'bg-emerald-500/20 text-emerald-200 border-emerald-400/50'
        : 'bg-amber-500/15 text-amber-200 border-amber-400/40'

    const dotColor = !effIsSelf
      ? effIsPartner
        ? 'bg-violet-400'
        : 'bg-orange-400'
      : effHasCreds
        ? 'bg-emerald-400'
        : 'bg-amber-400'

    return (
      <div className="wails-drag h-screen w-screen bg-[#111520] border border-slate-700/80 text-slate-100 px-2.5 py-2 flex flex-col justify-between overflow-hidden">
        <div className="flex items-center justify-between gap-1.5">
          <div className="flex items-center gap-1.5 min-w-0">
            <span className="text-slate-500 text-xs leading-none">⠿</span>
            <span className={`w-2 h-2 rounded-full shrink-0 ${dotColor} ${inFlight ? 'animate-ping' : ''}`} />
            <span className={`px-1.5 py-0.5 rounded text-[10.5px] font-semibold border truncate ${sourceBadgeColor}`}>
              {effIsSelf
                ? effHasCreds
                  ? '💻 本机额度'
                  : '⚠️ 本机无凭证'
                : effIsPartner
                  ? `🤝 搭子 · ${effNodeName}`
                  : `🏠 远端 · ${effNodeName}`}
            </span>
          </div>

          <div className="flex items-center gap-1 shrink-0">
            {inFlight && (
              <span className="text-[10px] font-medium text-amber-300 animate-pulse">⚡推理中</span>
            )}
            <button
              type="button"
              onClick={() => AppService.SetMiniMode(false)}
              title="展开完整面板"
              className="px-1.5 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-[10px] text-slate-200 cursor-pointer"
            >
              展开
            </button>
            <button
              type="button"
              onClick={() => AppService.HideToTray()}
              title="收起到系统托盘"
              className="w-5 h-5 rounded bg-slate-800 hover:bg-slate-700 text-[10px] text-slate-400 hover:text-slate-100 flex items-center justify-center cursor-pointer"
            >
              —
            </button>
          </div>
        </div>

        <div className="flex items-center gap-2 text-[10px]">
          <div className="flex-1 h-1.5 rounded-full bg-slate-800 overflow-hidden">
            <div
              className={`h-full rounded-full transition-all duration-300 ${dotColor}`}
              style={{ width: `${effRemainingPct ?? (effHasCreds ? 100 : 0)}%` }}
            />
          </div>
          <span className="font-mono text-slate-200 shrink-0">
            {effRemainingPct !== null ? `${Math.round(effRemainingPct)}%` : '--'}
          </span>
          <span className="text-slate-400 shrink-0">
            本机{outbound?.session_self_count ?? 0}/远端{outbound?.session_remote_count ?? 0}
          </span>
        </div>
      </div>
    )
  }

  return (
    <div className="h-screen w-screen bg-[#0f1117] text-slate-100 flex flex-col overflow-hidden relative border border-slate-800/80">
      {/* Draggable Top Header Bar */}
      <header className="wails-drag px-2.5 py-2 border-b border-slate-800/90 bg-[#121620] flex items-center justify-between gap-1 shrink-0">
        <div className="flex items-center gap-1 min-w-0">
          <span className="text-slate-500 text-xs leading-none pl-0.5" title="按住此处拖动窗口">
            ⠿
          </span>
          <button
            type="button"
            onClick={handleCopyGateway}
            title="点击复制本地全协议网关地址"
            className="flex items-center gap-1.5 min-w-0 px-1.5 py-1 rounded-md hover:bg-slate-800/70 transition cursor-pointer"
          >
            <span
              className={`w-2 h-2 rounded-full shrink-0 ${
                snapshot?.gateway_running ? 'bg-emerald-400 shadow-[0_0_8px_#34d399]' : 'bg-amber-400'
              }`}
            />
            <span className="text-[10.5px] font-mono text-slate-200 truncate">
              {copiedGW ? '已复制 /v1' : snapshot?.gateway_addr ?? '127.0.0.1:17890'}
            </span>
          </button>
        </div>

        <div className="flex items-center gap-1 shrink-0">
          <button
            type="button"
            onClick={() => setDrawer('agents')}
            title="一键配置 Codex / Claude Code / Gemini CLI"
            className="px-1.5 py-1 rounded-md bg-slate-800 hover:bg-slate-700 text-[10px] font-medium text-amber-300 border border-slate-700/80 cursor-pointer"
          >
            配Agent
          </button>
          <button
            type="button"
            onClick={() => updateHostPolicyPartial({ keep_awake: !(cfg?.keep_awake ?? false) })}
            title={cfg?.keep_awake ? '防休眠已开启（点击关闭）' : '点击开启防系统休眠'}
            className={`w-6 h-6 rounded-md flex items-center justify-center text-[11px] border transition cursor-pointer ${
              cfg?.keep_awake
                ? 'bg-amber-500/20 border-amber-400/50 text-amber-300'
                : 'bg-slate-800/80 border-slate-700/80 text-slate-400 hover:text-slate-200'
            }`}
          >
            ☕
          </button>
          <button
            type="button"
            onClick={() => setDrawer('accounts')}
            title="管理本机 AI 订阅凭证"
            className="w-6 h-6 rounded-md bg-slate-800/80 hover:bg-slate-700 border border-slate-700/80 flex items-center justify-center text-[11px] cursor-pointer"
          >
            🔑
          </button>
          <button
            type="button"
            onClick={() => setDrawer('network')}
            title="双代理分流与搭子配对设置"
            className="w-6 h-6 rounded-md bg-slate-800/80 hover:bg-slate-700 border border-slate-700/80 flex items-center justify-center text-[11px] cursor-pointer"
          >
            ⚙️
          </button>
          <button
            type="button"
            onClick={() => AppService.SetMiniMode(true)}
            title="切换为迷你悬浮条（写代码时放在屏幕角落实时看消耗哪台机额度）"
            className="w-6 h-6 rounded-md bg-slate-800/80 hover:bg-slate-700 border border-slate-700/80 flex items-center justify-center text-[11px] text-slate-300 cursor-pointer"
          >
            ◱
          </button>
          <button
            type="button"
            onClick={() => AppService.SetWindowPinned(!windowPinned)}
            title={windowPinned ? '当前已置顶（点击取消置顶）' : '点击窗口置顶'}
            className={`w-6 h-6 rounded-md flex items-center justify-center text-[10px] border transition cursor-pointer ${
              windowPinned
                ? 'bg-sky-500/20 border-sky-400/50 text-sky-300'
                : 'bg-slate-800/80 border-slate-700/80 text-slate-500 hover:text-slate-200'
            }`}
          >
            📌
          </button>
          <button
            type="button"
            onClick={() => AppService.HideToTray()}
            title="收起到右下角系统托盘"
            className="w-6 h-6 rounded-md bg-slate-800/80 hover:bg-slate-700 border border-slate-700/80 flex items-center justify-center text-[11px] text-slate-400 hover:text-slate-100 cursor-pointer"
          >
            —
          </button>
        </div>
      </header>

      {/* Prominent Live Quota Source Attribution Banner */}
      <div className="px-3 pt-2 shrink-0">
        <div
          className={`rounded-xl px-2.5 py-2 border transition-colors ${
            !effIsSelf
              ? effIsPartner
                ? 'bg-violet-500/12 border-violet-400/45'
                : 'bg-orange-500/12 border-orange-400/45'
              : effHasCreds
                ? 'bg-emerald-500/10 border-emerald-400/40'
                : 'bg-amber-500/10 border-amber-400/35'
          }`}
        >
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 min-w-0">
              <span className="text-sm leading-none">
                {effIsSelf ? (effHasCreds ? '💻' : '⚠️') : effIsPartner ? '🤝' : '🏠'}
              </span>
              <div className="min-w-0">
                <div
                  className={`text-[11.5px] font-semibold truncate ${
                    !effIsSelf
                      ? effIsPartner
                        ? 'text-violet-200'
                        : 'text-orange-200'
                      : effHasCreds
                        ? 'text-emerald-200'
                        : 'text-amber-200'
                  }`}
                >
                  {inFlight ? '正在消耗：' : '当前走：'}
                  {effIsSelf
                    ? effHasCreds
                      ? '本机自有额度'
                      : '本机（未登录凭证）'
                    : effIsPartner
                      ? `搭子设备 · ${effNodeName}`
                      : `另一台机 · ${effNodeName}`}
                </div>
              </div>
            </div>

            {inFlight ? (
              <span className="px-1.5 py-0.5 rounded bg-amber-400/20 border border-amber-400/40 text-amber-200 text-[10px] font-medium animate-pulse shrink-0">
                ⚡ 推理中{outbound?.active_provider ? ` · ${outbound.active_provider}` : ''}
              </span>
            ) : (
              <button
                type="button"
                onClick={() => AppService.SetMiniMode(true)}
                className="px-1.5 py-0.5 rounded bg-slate-900/70 hover:bg-slate-800 border border-slate-700/80 text-[10px] text-slate-300 shrink-0 cursor-pointer"
              >
                迷你浮窗
              </button>
            )}
          </div>

          <div className="mt-1.5 flex items-center justify-between text-[10px] text-slate-300/90">
            <span>
              本次会话：本机 <strong className="text-emerald-300">{outbound?.session_self_count ?? 0}</strong> 次 ·
              远端 <strong className="text-orange-300">{outbound?.session_remote_count ?? 0}</strong> 次
            </span>
            <button
              type="button"
              onClick={() => setShowRecentLog((v) => !v)}
              className="text-sky-300 hover:text-sky-200 cursor-pointer"
            >
              {showRecentLog ? '收起流水 ▲' : `请求流水 (${recentRecords.length}) ▾`}
            </button>
          </div>

          {/* Expandable Recent 15 Requests Attribution History */}
          {showRecentLog && (
            <div className="mt-2 pt-1.5 border-t border-slate-700/60 max-h-28 overflow-y-auto space-y-1">
              {recentRecords.length === 0 ? (
                <div className="text-[10px] text-slate-400 py-1">
                  尚无本地 Agent 请求。发起一次 Codex / Claude Code 对话后将在此实时显示每轮消耗哪台机的额度。
                </div>
              ) : (
                recentRecords.map((rec) => (
                  <div
                    key={rec.id}
                    className="flex items-center justify-between gap-1.5 text-[10px] bg-slate-950/50 rounded px-1.5 py-1"
                  >
                    <div className="flex items-center gap-1 min-w-0">
                      <span className="font-mono text-slate-500 shrink-0">{formatShortTime(rec.timestamp_unix)}</span>
                      <span
                        className={`px-1 py-0.2 rounded font-medium shrink-0 ${
                          rec.is_self
                            ? 'bg-emerald-500/20 text-emerald-300'
                            : rec.is_partner
                              ? 'bg-violet-500/20 text-violet-300'
                              : 'bg-orange-500/20 text-orange-300'
                        }`}
                      >
                        {rec.is_self ? '本机' : `${rec.is_partner ? '搭子' : '远端'}:${rec.node_name}`}
                      </span>
                      <span className="text-slate-300 truncate">{rec.model || rec.provider}</span>
                    </div>
                    <div className="flex items-center gap-1 shrink-0 font-mono text-slate-400">
                      {rec.was_failover && <span className="text-amber-300" title="故障转移">⚡</span>}
                      <span>{formatDurationMs(rec.duration_ms)}</span>
                    </div>
                  </div>
                ))
              )}
            </div>
          )}
        </div>
      </div>

      {/* Tailscale Mesh Onboarding Banner */}
      {snapshot && snapshot.mesh_state !== 'Running' && (
        <div className="mx-3 mt-2 px-2.5 py-1.5 rounded-lg bg-sky-500/10 border border-sky-500/30 flex items-center justify-between gap-2 shrink-0">
          <div className="min-w-0">
            <div className="text-[11px] font-medium text-sky-300">
              {snapshot.mesh_state === 'NeedsLogin'
                ? '🌐 需要连接 Tailscale 组网'
                : `🌐 组网状态: ${snapshot.mesh_state}`}
            </div>
            <div className="text-[10px] text-slate-400 truncate">免管理员权限 · 用户态 WireGuard 直连</div>
          </div>
          <div className="flex items-center gap-1 shrink-0">
            <button
              type="button"
              onClick={handleTailscaleLogin}
              className="px-2 py-1 rounded bg-sky-500 hover:bg-sky-400 text-slate-950 font-semibold text-[10.5px] cursor-pointer"
            >
              登录组网
            </button>
            {loginURL && (
              <button
                type="button"
                onClick={() => navigator.clipboard.writeText(loginURL)}
                className="px-1.5 py-1 rounded bg-slate-800 text-sky-300 text-[10px] cursor-pointer"
              >
                复制
              </button>
            )}
          </div>
        </div>
      )}

      {/* Failover / Error Notifications */}
      {failoverToast && (
        <div className="mx-3 mt-1.5 px-2.5 py-1.5 rounded-lg bg-amber-500/15 border border-amber-400/40 text-[10.5px] text-amber-200 flex items-center justify-between gap-2 shrink-0">
          <span>
            ⚡ {failoverToast.from_node} {formatRejectReason(failoverToast.reason)}，已无感切至{' '}
            <strong>{failoverToast.to_node}</strong>
          </span>
          <button type="button" onClick={() => setFailoverToast(null)} className="text-amber-300 cursor-pointer">
            ✕
          </button>
        </div>
      )}
      {errorToast && (
        <div className="mx-3 mt-1.5 px-2.5 py-1.5 rounded-lg bg-rose-500/15 border border-rose-500/40 text-[10.5px] text-rose-200 flex items-center justify-between gap-2 shrink-0">
          <span className="truncate">{errorToast}</span>
          <button type="button" onClick={() => setErrorToast('')} className="text-rose-300 cursor-pointer">
            ✕
          </button>
        </div>
      )}

      {/* Routing Strategy Segmented Selector */}
      <div className="px-3 pt-2 pb-1 shrink-0">
        <div className="grid grid-cols-3 gap-1 p-0.5 rounded-lg bg-[#151922] border border-slate-800/90">
          {[
            { id: 'manual', label: '手动指定' },
            { id: 'failover', label: '自动转移' },
            { id: 'smart_burn', label: '🔥 临期优先' },
          ].map((item) => (
            <button
              key={item.id}
              type="button"
              onClick={() => handleRoutingMode(item.id)}
              className={`py-1 rounded-md text-[11px] font-medium transition cursor-pointer ${
                routingMode === item.id
                  ? 'bg-amber-500/20 text-amber-300 border border-amber-400/40 shadow-sm'
                  : 'text-slate-400 hover:text-slate-200 border border-transparent'
              }`}
            >
              {item.label}
            </button>
          ))}
        </div>
      </div>

      {/* Compute Nodes Header */}
      <div className="px-3 py-1 flex items-center justify-between text-[11px] text-slate-400 shrink-0">
        <span>
          可用算力节点 ({onlinePeers.length + 1} 台在线{partnerCount > 0 ? ` · 含 ${partnerCount} 台搭子` : ''})
        </span>
        <button
          type="button"
          disabled={refreshing}
          onClick={handleRefresh}
          title="立即探测链路延迟并刷新额度"
          className="px-1.5 py-0.5 rounded hover:bg-slate-800 text-slate-300 transition cursor-pointer disabled:opacity-40"
        >
          {refreshing ? '刷新中...' : '↻ 刷新'}
        </button>
      </div>

      {/* Scrollable Node Cards */}
      <main className="flex-1 overflow-y-auto px-3 pb-2 space-y-2">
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
          />
        )}
      </main>

      {/* Bottom Sovereign Lending Footer & Active Borrowing Breathing Bar */}
      <footer className="px-3 py-2 border-t border-slate-800/90 bg-[#121620] space-y-1.5 shrink-0">
        <div className="flex items-center justify-between">
          <span className="text-[10.5px] font-medium text-slate-400">本机出借主权</span>
          <button
            type="button"
            onClick={() => setShowPolicyTuner((v) => !v)}
            className="text-[10px] text-slate-400 hover:text-amber-300 cursor-pointer"
          >
            {showPolicyTuner ? '收起参数 ▲' : `底线 ${reservePrimary}% · 并发≤${cfg?.max_concurrent_streams ?? 2} ▾`}
          </button>
        </div>

        <div className="grid grid-cols-3 gap-1">
          {[
            { id: 'locked', label: '🔒 锁定' },
            { id: 'shared_with_reserve', label: `常规 (留${reservePrimary}%)` },
            { id: 'expiring_only', label: '⏳ 仅临期' },
          ].map((opt) => (
            <button
              key={opt.id}
              type="button"
              onClick={() => updateHostPolicyPartial({ lending_mode: opt.id })}
              className={`py-1 rounded-md text-[10.5px] font-medium border transition cursor-pointer ${
                lendingMode === opt.id
                  ? opt.id === 'locked'
                    ? 'bg-slate-700/80 text-slate-100 border-slate-500'
                    : opt.id === 'expiring_only'
                      ? 'bg-amber-500/20 text-amber-300 border-amber-400/50'
                      : 'bg-emerald-500/20 text-emerald-300 border-emerald-400/50'
                  : 'bg-[#151922] text-slate-400 border-slate-800 hover:text-slate-200'
              }`}
            >
              {opt.label}
            </button>
          ))}
        </div>

        {showPolicyTuner && cfg && (
          <div className="p-2 rounded-lg bg-[#151922] border border-slate-800 grid grid-cols-3 gap-2 text-[10px]">
            <label className="space-y-0.5">
              <span className="text-slate-400">5h 保留%</span>
              <input
                type="number"
                min={0}
                max={95}
                value={cfg.reserve_primary_pct}
                onChange={(e) => updateHostPolicyPartial({ reserve_primary_pct: Number(e.target.value) })}
                className="w-full px-1.5 py-0.5 rounded bg-slate-900 border border-slate-700 text-slate-100"
              />
            </label>
            <label className="space-y-0.5">
              <span className="text-slate-400">临期(分钟)</span>
              <input
                type="number"
                min={5}
                max={240}
                value={cfg.expiring_only_minutes}
                onChange={(e) => updateHostPolicyPartial({ expiring_only_minutes: Number(e.target.value) })}
                className="w-full px-1.5 py-0.5 rounded bg-slate-900 border border-slate-700 text-slate-100"
              />
            </label>
            <label className="space-y-0.5">
              <span className="text-slate-400">并发上限</span>
              <input
                type="number"
                min={1}
                max={3}
                value={cfg.max_concurrent_streams}
                onChange={(e) => updateHostPolicyPartial({ max_concurrent_streams: Number(e.target.value) })}
                className="w-full px-1.5 py-0.5 rounded bg-slate-900 border border-slate-700 text-slate-100"
              />
            </label>
          </div>
        )}

        {/* Active Borrowing Breathing Indicator vs Idle Stats */}
        {activeStreams.length > 0 ? (
          <div className="ember-breathe rounded-lg px-2.5 py-1.5 bg-cyan-500/10 border border-cyan-400/50 flex items-center justify-between gap-2">
            <div className="min-w-0 text-[10.5px] text-cyan-200 truncate">
              ⚡ <strong>{activeStreams[0].caller_name}</strong> 正在借用推理 ×{activeStreams.length}
            </div>
            <button
              type="button"
              onClick={handleKillBorrowed}
              className="px-2 py-0.5 rounded bg-rose-600 hover:bg-rose-500 text-white font-semibold text-[10px] shrink-0 cursor-pointer"
            >
              一键掐断
            </button>
          </div>
        ) : (
          <div className="text-[10px] text-slate-400 flex items-center justify-between">
            <span>出借状态: 空闲</span>
            <span>
              今日代跑 {snapshot?.stats.today_served_count ?? 0} 次 · 挽救限流{' '}
              {snapshot?.stats.total_failover_saved_count ?? 0} 次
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
        <div className="fixed inset-0 z-40 bg-black/75 flex items-center justify-center p-4">
          <div className="w-full rounded-xl bg-[#161b26] border border-amber-500/40 p-3.5 space-y-2.5 shadow-2xl">
            <div className="text-xs font-semibold text-amber-300">🛡️ 首次切换至远端节点 · 代码保密确认</div>
            <p className="text-[11px] text-slate-300 leading-relaxed">
              即将将本机推理请求通过端到端加密隧道转发至{' '}
              <strong className="text-slate-100">{pendingConfirm.node.hostname}</strong>
              {pendingConfirm.node.is_partner ? '（搭子外部设备）' : '（你的远端设备）'}。
            </p>
            <ul className="text-[10.5px] text-slate-400 space-y-1 list-disc pl-4">
              <li>所有文件读写与终端工具调用均保留在你的本机执行；</li>
              <li>推理上下文经 WireGuard 加密内存流透传，对端严格遵循零正文日志原则；</li>
              <li>请确认当前代码仓库符合所在组织的数据出境与合规要求。</li>
            </ul>
            <div className="flex justify-end gap-2 pt-1">
              <button
                type="button"
                onClick={() => setPendingConfirm(null)}
                className="px-3 py-1.5 rounded-lg bg-slate-800 hover:bg-slate-700 text-[11px] text-slate-300 cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                onClick={confirmExternalSwitch}
                className="px-3 py-1.5 rounded-lg bg-amber-500 hover:bg-amber-400 text-slate-950 font-semibold text-[11px] cursor-pointer"
              >
                确认并切换
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

export default App
