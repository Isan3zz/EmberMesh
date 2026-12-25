import type { PeerNode, ProviderStatus, QuotaWindow } from '../../bindings/embermesh/internal/quota/models'
import { IconArrowRight, IconLaptop, IconServer, IconShield, IconUsers } from './Icons'

interface NodeCardProps {
  node: PeerNode
  isSelected: boolean
  routingMode: string
  onSelect: (node: PeerNode) => void
  onToggleBlock?: (node: PeerNode) => void
  onManageAccounts?: () => void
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

function formatResetCountdown(win: QuotaWindow): { text: string; tone: 'muted' | 'warn' | 'danger' } {
  if (win.state === 'idle_unstarted') {
    return { text: '未激活', tone: 'muted' }
  }
  if (win.state === 'exhausted') {
    if (win.reset_at_unix > 0) {
      const remSec = Math.max(0, win.reset_at_unix - Math.floor(Date.now() / 1000))
      return { text: `${formatDuration(remSec)}恢复`, tone: 'danger' }
    }
    return { text: '已耗尽', tone: 'danger' }
  }
  if (win.reset_at_unix <= 0) {
    return { text: '运行中', tone: 'muted' }
  }
  const remSec = Math.max(0, win.reset_at_unix - Math.floor(Date.now() / 1000))
  const isExpiringSoon = win.id === 'window_5h' && remSec > 0 && remSec <= 3600
  return {
    text: `${formatDuration(remSec)}重置`,
    tone: isExpiringSoon ? 'warn' : 'muted',
  }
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
  if (state === 'exhausted' || pct <= 15) return 'bg-rose-400'
  if (state === 'idle_unstarted') return 'bg-zinc-500'
  if (pct <= 40) return 'bg-amber-400'
  return 'bg-emerald-400'
}

export function NodeCard({
  node,
  isSelected,
  routingMode,
  onSelect,
  onToggleBlock,
  onManageAccounts,
}: NodeCardProps) {
  const providers = node.status?.providers ?? []
  const hostPolicy = node.status?.host_policy
  const badgeText = node.status?.owner_label || (node.is_self ? '本机' : node.is_partner ? '搭子' : '')
  const canSelect = node.online && !node.is_blocked

  const lendingMeta = (() => {
    if (node.is_self || !hostPolicy) return null
    if (hostPolicy.lending_mode === 'locked') {
      return <span className="text-zinc-500">· 已锁定</span>
    }
    if (hostPolicy.lending_mode === 'expiring_only') {
      return <span className="text-amber-400/90">· 临期开放 (&le;{hostPolicy.expiring_only_minutes}m)</span>
    }
    return <span className="text-zinc-500">· 留底 {hostPolicy.reserve_primary_pct}%</span>
  })()

  return (
    <div
      onClick={() => {
        if (canSelect && !isSelected) onSelect(node)
      }}
      className={`group rounded-xl p-3 border transition-all duration-150 ${
        isSelected
          ? 'bg-white/[0.045] border-white/[0.15] shadow-[inset_0_1px_0_rgba(255,255,255,0.06)]'
          : node.is_blocked
            ? 'bg-white/[0.015] border-white/[0.04] opacity-55'
            : canSelect
              ? 'bg-white/[0.02] border-white/[0.06] hover:bg-white/[0.035] hover:border-white/[0.11] cursor-pointer'
              : 'bg-white/[0.015] border-white/[0.05] opacity-70'
      }`}
    >
      {/* Header Row */}
      <div className="flex items-start justify-between gap-2.5">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2 min-w-0">
            <span className={isSelected ? 'text-zinc-200 shrink-0' : 'text-zinc-500 shrink-0'}>
              {node.is_self ? (
                <IconLaptop size={14} />
              ) : node.is_partner ? (
                <IconUsers size={14} />
              ) : (
                <IconServer size={14} />
              )}
            </span>
            <span className="text-[12.5px] font-medium text-zinc-100 truncate tracking-tight">
              {node.hostname}
            </span>
            {badgeText && (
              <span className="px-1.5 py-0.5 rounded bg-white/[0.06] text-[10px] text-zinc-400 shrink-0 leading-none">
                {badgeText}
              </span>
            )}
          </div>

          <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[11px] tabular-nums">
            {node.is_self ? (
              <span className="text-zinc-500">回环直连 · 0ms</span>
            ) : !node.online ? (
              <span className="text-zinc-600">离线</span>
            ) : node.connection_mode === 'p2p' ? (
              <span className="inline-flex items-center gap-1.5 text-zinc-400">
                <span className="w-1.5 h-1.5 rounded-full bg-emerald-400" />
                P2P 直连 · {node.latency_ms}ms
              </span>
            ) : (
              <span className="inline-flex items-center gap-1.5 text-zinc-400">
                <span className="w-1.5 h-1.5 rounded-full bg-amber-400" />
                中继{node.derp_region ? ` ${node.derp_region}` : ''} · {node.latency_ms}ms
              </span>
            )}
            {lendingMeta}
          </div>
        </div>

        <div className="flex items-center gap-1.5 shrink-0" onClick={(e) => e.stopPropagation()}>
          {!node.is_self && node.is_partner && onToggleBlock && (
            <button
              type="button"
              onClick={() => onToggleBlock(node)}
              title={node.is_blocked ? '解除屏蔽' : '屏蔽该节点'}
              className={`px-2 py-1 rounded-md text-[10.5px] border transition cursor-pointer ${
                node.is_blocked
                  ? 'border-white/[0.12] text-zinc-200 hover:bg-white/[0.06]'
                  : 'border-transparent text-zinc-500 hover:text-rose-300 hover:bg-rose-500/10'
              }`}
            >
              {node.is_blocked ? '恢复' : '屏蔽'}
            </button>
          )}

          {isSelected ? (
            <span className="inline-flex items-center gap-1.5 px-2 py-1 rounded-md bg-white/[0.07] border border-white/[0.08] text-[10.5px] font-medium text-zinc-200">
              <span className="w-1.5 h-1.5 rounded-full bg-emerald-400" />
              {routingMode === 'smart_burn' ? '临期路由' : '当前'}
            </span>
          ) : (
            <button
              type="button"
              disabled={!canSelect}
              onClick={() => onSelect(node)}
              className={`px-2.5 py-1 rounded-md text-[10.5px] font-medium border transition ${
                canSelect
                  ? 'bg-white/[0.04] border-white/[0.08] text-zinc-300 hover:bg-zinc-100 hover:text-zinc-950 hover:border-zinc-100 cursor-pointer'
                  : 'bg-transparent border-white/[0.04] text-zinc-600 cursor-not-allowed'
              }`}
            >
              {node.is_partner ? '借用' : '切换'}
            </button>
          )}
        </div>
      </div>

      {/* Providers & Quota Windows */}
      {providers.length === 0 ? (
        <div className="mt-2.5 pt-2.5 border-t border-white/[0.05] flex items-center justify-between gap-2 text-[11px] text-zinc-500">
          <div className="flex items-center gap-1.5 min-w-0">
            <IconShield size={12} className="text-zinc-500 shrink-0" />
            <span className="truncate">
              {node.is_self
                ? '未配置本地凭证 · 零敏感落盘'
                : node.error
                  ? `同步异常: ${node.error}`
                  : '未共享可用订阅凭证'}
            </span>
          </div>
          {node.is_self && onManageAccounts && (
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation()
                onManageAccounts()
              }}
              className="inline-flex items-center gap-1 text-[11px] text-zinc-400 hover:text-zinc-100 transition shrink-0 cursor-pointer"
            >
              <span>配置</span>
              <IconArrowRight size={11} />
            </button>
          )}
        </div>
      ) : (
        <div className="mt-2.5 pt-2.5 border-t border-white/[0.05] space-y-2.5">
          {providers.map((prov) => {
            const windows = prov.windows ?? []
            return (
              <div key={prov.provider} className="space-y-1.5">
                <div className="flex items-center justify-between">
                  <span className="text-[11px] font-medium text-zinc-200">{providerDisplayName(prov)}</span>
                  {!node.is_self && (
                    <span
                      className={`text-[10px] ${
                        prov.available_for_caller ? 'text-emerald-400/90' : 'text-zinc-600'
                      }`}
                    >
                      {prov.available_for_caller ? '可借用' : '受限'}
                    </span>
                  )}
                </div>

                <div className="space-y-1">
                  {windows.map((w) => {
                    const resetInfo = formatResetCountdown(w)
                    const pct = Math.max(0, Math.min(100, w.remaining_pct))
                    return (
                      <div key={w.id} className="flex items-center gap-2 text-[11px] tabular-nums">
                        <span className="w-10 shrink-0 text-zinc-500 text-[10.5px]">{w.label}</span>
                        <div className="flex-1 h-[3.5px] rounded-full bg-white/[0.07] overflow-hidden">
                          <div
                            className={`h-full rounded-full transition-all duration-300 ${barColor(pct, w.state)}`}
                            style={{ width: `${pct}%` }}
                          />
                        </div>
                        <span className="w-8 text-right font-mono text-[10.5px] text-zinc-300">
                          {Math.round(pct)}%
                        </span>
                        <span
                          className={`w-[68px] text-right truncate text-[10px] ${
                            resetInfo.tone === 'warn'
                              ? 'text-amber-400 font-medium'
                              : resetInfo.tone === 'danger'
                                ? 'text-rose-400'
                                : 'text-zinc-500'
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
          })}
        </div>
      )}
    </div>
  )
}
