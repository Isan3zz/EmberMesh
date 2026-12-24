import type { PeerNode, ProviderStatus, QuotaWindow } from '../../bindings/embermesh/internal/quota/models'

interface NodeCardProps {
  node: PeerNode
  isSelected: boolean
  routingMode: string
  onSelect: (node: PeerNode) => void
  onToggleBlock?: (node: PeerNode) => void
}

function formatResetCountdown(win: QuotaWindow): { text: string; isExpiringSoon: boolean } {
  if (win.state === 'idle_unstarted') {
    return { text: '💤 窗口未激活', isExpiringSoon: false }
  }
  if (win.state === 'exhausted') {
    if (win.reset_at_unix > 0) {
      const remSec = Math.max(0, win.reset_at_unix - Math.floor(Date.now() / 1000))
      return { text: `⛔ 已耗尽 (${formatDuration(remSec)}后恢复)`, isExpiringSoon: false }
    }
    return { text: '⛔ 已耗尽', isExpiringSoon: false }
  }
  if (win.reset_at_unix <= 0) {
    return { text: '运行中', isExpiringSoon: false }
  }
  const remSec = Math.max(0, win.reset_at_unix - Math.floor(Date.now() / 1000))
  const isExpiringSoon = win.id === 'window_5h' && remSec > 0 && remSec <= 3600
  const prefix = isExpiringSoon ? '🔥 ' : ''
  return {
    text: `${prefix}${formatDuration(remSec)} 后重置`,
    isExpiringSoon,
  }
}

function formatDuration(sec: number): string {
  if (sec < 60) return `${sec}s`
  const mins = Math.floor(sec / 60)
  if (mins < 60) return `${mins}m`
  const hours = Math.floor(mins / 60)
  const remMins = mins % 60
  if (hours < 24) return remMins > 0 ? `${hours}h${remMins}m` : `${hours}h`
  const days = Math.floor(hours / 24)
  const remHours = hours % 24
  return remHours > 0 ? `${days}d${remHours}h` : `${days}d`
}

function providerDisplayName(p: ProviderStatus): string {
  const base =
    p.provider === 'codex'
      ? 'Codex'
      : p.provider === 'claude'
        ? 'Claude'
        : p.provider === 'gemini'
          ? 'Gemini'
          : p.provider === 'copilot'
            ? 'Copilot'
            : p.provider
  if (!p.plan_type) return base
  return `${base} ${p.plan_type.charAt(0).toUpperCase()}${p.plan_type.slice(1)}`
}

function barColor(pct: number, state: string): string {
  if (state === 'exhausted' || pct <= 15) return 'bg-rose-500'
  if (state === 'idle_unstarted') return 'bg-sky-400'
  if (pct <= 40) return 'bg-amber-400'
  return 'bg-emerald-400'
}

export function NodeCard({ node, isSelected, routingMode, onSelect, onToggleBlock }: NodeCardProps) {
  const providers = node.status?.providers ?? []
  const hostPolicy = node.status?.host_policy
  const icon = node.is_self ? '💻' : node.is_partner ? '🤝' : '🏠'
  const label = node.status?.owner_label
    ? `${node.hostname} (${node.status.owner_label})`
    : node.is_self
      ? `${node.hostname} (本机)`
      : node.hostname

  const canSelect = node.online && !node.is_blocked

  const lendingBadge = (() => {
    if (node.is_self || !hostPolicy) return null
    if (hostPolicy.lending_mode === 'locked') {
      return <span className="text-[10px] px-1.5 py-0.5 rounded bg-slate-800 text-slate-400">对方已锁定</span>
    }
    if (hostPolicy.lending_mode === 'expiring_only') {
      return (
        <span className="text-[10px] px-1.5 py-0.5 rounded bg-amber-500/15 text-amber-300 border border-amber-500/25">
          仅临期开放 (&le;{hostPolicy.expiring_only_minutes}m)
        </span>
      )
    }
    return (
      <span className="text-[10px] px-1.5 py-0.5 rounded bg-slate-800/90 text-slate-300">
        留底 {hostPolicy.reserve_primary_pct}%
      </span>
    )
  })()

  return (
    <div
      className={`rounded-xl p-2.5 border transition-colors ${
        isSelected
          ? 'bg-[#171d29] border-amber-400/60 shadow-[0_0_16px_rgba(251,191,36,0.08)]'
          : node.is_blocked
            ? 'bg-[#14171f]/60 border-rose-900/40 opacity-65'
            : 'bg-[#151922] border-slate-800/90 hover:border-slate-700'
      }`}
    >
      {/* Header Row */}
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5">
            <span className="text-sm leading-none">{icon}</span>
            <span className="text-[12.5px] font-semibold text-slate-100 truncate">{label}</span>
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[10.5px]">
            {node.is_self ? (
              <span className="text-slate-400">本机回环直连 (0ms)</span>
            ) : !node.online ? (
              <span className="text-slate-500">离线</span>
            ) : node.connection_mode === 'p2p' ? (
              <span className="text-emerald-400">● P2P 直连 ({node.latency_ms}ms)</span>
            ) : (
              <span className="text-amber-300">
                ● DERP 中继{node.derp_region ? ` · ${node.derp_region}` : ''} ({node.latency_ms}ms)
              </span>
            )}
            {lendingBadge}
          </div>
        </div>

        <div className="flex items-center gap-1 shrink-0">
          {!node.is_self && node.is_partner && onToggleBlock && (
            <button
              type="button"
              onClick={() => onToggleBlock(node)}
              title={node.is_blocked ? '解除拉黑' : '拉黑该搭子设备'}
              className={`px-1.5 py-1 rounded-md text-[10px] border transition ${
                node.is_blocked
                  ? 'border-emerald-500/40 text-emerald-300 hover:bg-emerald-500/15'
                  : 'border-slate-700 text-slate-400 hover:border-rose-500/50 hover:text-rose-300'
              }`}
            >
              {node.is_blocked ? '解封' : '拉黑'}
            </button>
          )}
          <button
            type="button"
            disabled={!canSelect}
            onClick={() => onSelect(node)}
            className={`px-2 py-1 rounded-md text-[10.5px] font-medium transition ${
              isSelected
                ? 'bg-amber-400/20 text-amber-300 border border-amber-400/40'
                : canSelect
                  ? 'bg-slate-800 hover:bg-slate-700 text-slate-200 border border-slate-700 cursor-pointer'
                  : 'bg-slate-900 text-slate-600 border border-slate-800 cursor-not-allowed'
            }`}
          >
            {isSelected
              ? routingMode === 'smart_burn'
                ? '● 临期优先'
                : '● 当前路由'
              : node.is_partner
                ? '点击借用'
                : '点击切换'}
          </button>
        </div>
      </div>

      {/* Providers & Dynamic Quota Windows */}
      <div className="mt-2 space-y-2">
        {providers.length === 0 ? (
          <div className="rounded-lg bg-slate-900/70 border border-slate-800/80 px-2.5 py-1.5 text-[11px] text-slate-400">
            {node.is_self
              ? '🛡️ 未登录本地凭证 (零敏感文件落盘保护中)'
              : node.error
                ? `状态同步失败: ${node.error}`
                : '该节点未登录可共享订阅凭证'}
          </div>
        ) : (
          providers.map((prov) => {
            const windows = prov.windows ?? []
            return (
              <div key={prov.provider} className="rounded-lg bg-slate-900/60 border border-slate-800/70 px-2 py-1.5">
                <div className="flex items-center justify-between mb-1">
                  <span className="text-[11px] font-medium text-slate-200">{providerDisplayName(prov)}</span>
                  {!node.is_self && (
                    <span
                      className={`text-[10px] ${
                        prov.available_for_caller ? 'text-emerald-400' : 'text-slate-500'
                      }`}
                    >
                      {prov.available_for_caller ? '可借用' : '不可借'}
                    </span>
                  )}
                </div>
                <div className="space-y-1">
                  {windows.map((w) => {
                    const resetInfo = formatResetCountdown(w)
                    const pct = Math.max(0, Math.min(100, w.remaining_pct))
                    return (
                      <div key={w.id} className="flex items-center gap-2 text-[10.5px]">
                        <span className="w-11 shrink-0 text-slate-400">{w.label}</span>
                        <div className="flex-1 h-1.5 rounded-full bg-slate-800 overflow-hidden">
                          <div
                            className={`h-full rounded-full transition-all duration-300 ${barColor(pct, w.state)}`}
                            style={{ width: `${pct}%` }}
                          />
                        </div>
                        <span className="w-9 text-right font-mono text-slate-200">{Math.round(pct)}%</span>
                        <span
                          className={`w-[86px] text-right truncate text-[10px] ${
                            resetInfo.isExpiringSoon
                              ? 'text-orange-400 font-medium'
                              : w.state === 'idle_unstarted'
                                ? 'text-sky-300'
                                : w.state === 'exhausted'
                                  ? 'text-rose-400'
                                  : 'text-slate-400'
                          }`}
                          title={resetInfo.text}
                        >
                          {resetInfo.text}
                        </span>
                      </div>
                    )
                  })}
                </div>
              </div>
            )
          })
        )}
      </div>
    </div>
  )
}
