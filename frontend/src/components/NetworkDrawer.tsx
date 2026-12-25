import { useState } from 'react'
import { AppService } from '../../bindings/embermesh/internal/app'
import type { Config } from '../../bindings/embermesh/internal/config/models'
import { IconChevronLeft } from './Icons'

interface NetworkDrawerProps {
  cfg: Config
  onClose: () => void
  onSaved: () => void
}

export function NetworkDrawer({ cfg, onClose, onSaved }: NetworkDrawerProps) {
  const [ownerLabel, setOwnerLabel] = useState(cfg.owner_label ?? '')
  const [upstreamProxy, setUpstreamProxy] = useState(cfg.upstream_ai_proxy_url ?? '')
  const [meshProxy, setMeshProxy] = useState(cfg.enterprise_mesh_proxy_url ?? '')
  const [pairingSecret, setPairingSecret] = useState(cfg.pairing_secret ?? '')
  const [authKey, setAuthKey] = useState(cfg.tailscale_auth_key ?? '')
  const [controlURL, setControlURL] = useState(cfg.tailscale_control_url ?? '')
  const [localAPIKey, setLocalAPIKey] = useState(cfg.local_gateway_api_key ?? '')
  const [crossProto, setCrossProto] = useState(Boolean(cfg.allow_cross_protocol_fallback))
  const [saving, setSaving] = useState(false)
  const [msg, setMsg] = useState<{ type: 'ok' | 'err'; text: string } | null>(null)

  const handleSave = async () => {
    setSaving(true)
    setMsg(null)
    try {
      await AppService.UpdateNetworkConfig({
        upstream_ai_proxy_url: upstreamProxy.trim(),
        enterprise_mesh_proxy_url: meshProxy.trim(),
        pairing_secret: pairingSecret.trim(),
        tailscale_auth_key: authKey.trim(),
        tailscale_control_url: controlURL.trim(),
        local_gateway_api_key: localAPIKey.trim(),
        allow_cross_protocol_fallback: crossProto,
      })
      await AppService.UpdateHostPolicy({
        lending_mode: cfg.lending_mode,
        reserve_primary_pct: cfg.reserve_primary_pct,
        reserve_secondary_pct: cfg.reserve_secondary_pct,
        expiring_only_minutes: cfg.expiring_only_minutes,
        max_concurrent_streams: cfg.max_concurrent_streams,
        keep_awake: cfg.keep_awake,
        owner_label: ownerLabel.trim(),
      })
      setMsg({ type: 'ok', text: '配置已热更新并保存' })
      onSaved()
    } catch (e) {
      setMsg({ type: 'err', text: String(e) })
    } finally {
      setSaving(false)
    }
  }

  const generateSecret = async () => {
    try {
      const sec = await AppService.GeneratePairingSecret()
      setPairingSecret(sec)
      await navigator.clipboard.writeText(sec)
      setMsg({ type: 'ok', text: '已生成并复制新配对密钥' })
      onSaved()
    } catch (e) {
      setMsg({ type: 'err', text: String(e) })
    }
  }

  const inputCls =
    'w-full px-2.5 py-1.5 rounded-lg bg-white/[0.025] border border-white/[0.07] text-zinc-100 placeholder:text-zinc-600 outline-none focus:border-white/[0.22] transition'

  return (
    <div className="fixed inset-0 z-30 bg-[#09090b] flex flex-col">
      <div className="wails-drag h-11 px-3.5 border-b border-white/[0.06] flex items-center gap-2 shrink-0">
        <button
          type="button"
          onClick={onClose}
          title="返回"
          className="w-7 h-7 -ml-1 rounded-md hover:bg-white/[0.06] text-zinc-400 hover:text-zinc-100 flex items-center justify-center transition cursor-pointer"
        >
          <IconChevronLeft size={15} />
        </button>
        <div className="min-w-0">
          <h2 className="text-[12.5px] font-medium text-zinc-100 leading-tight">网络与配对设置</h2>
        </div>
      </div>

      <div className="flex-1 overflow-y-auto px-4 py-3.5 space-y-3 text-[11px]">
        {msg && (
          <div
            className={`rounded-lg px-3 py-2 border ${
              msg.type === 'ok'
                ? 'bg-emerald-500/10 border-emerald-500/20 text-emerald-300'
                : 'bg-rose-500/10 border-rose-500/20 text-rose-300'
            }`}
          >
            {msg.text}
          </div>
        )}

        <label className="block space-y-1">
          <span className="text-zinc-400">节点备注名（对端可见）</span>
          <input
            value={ownerLabel}
            onChange={(e) => setOwnerLabel(e.target.value)}
            placeholder="例如：家里主力机"
            className={inputCls}
          />
        </label>

        <div className="space-y-1">
          <div className="flex items-center justify-between">
            <span className="text-zinc-400">搭子配对密钥（HMAC-SHA256）</span>
            <div className="flex gap-2">
              <button
                type="button"
                onClick={generateSecret}
                className="text-[10.5px] text-zinc-300 hover:text-white transition cursor-pointer"
              >
                生成密钥
              </button>
              {pairingSecret && (
                <button
                  type="button"
                  onClick={() => navigator.clipboard.writeText(pairingSecret)}
                  className="text-[10.5px] text-zinc-400 hover:text-zinc-100 transition cursor-pointer"
                >
                  复制
                </button>
              )}
            </div>
          </div>
          <input
            value={pairingSecret}
            onChange={(e) => setPairingSecret(e.target.value)}
            placeholder="em_pair_...（同号个人设备免填）"
            className={`${inputCls} font-mono`}
          />
        </div>

        <label className="block space-y-1">
          <span className="text-zinc-400">AI 出站代理（仅用于海外模型 API）</span>
          <input
            value={upstreamProxy}
            onChange={(e) => setUpstreamProxy(e.target.value)}
            placeholder="socks5://127.0.0.1:7890（留空直连）"
            className={`${inputCls} font-mono`}
          />
        </label>

        <label className="block space-y-1">
          <span className="text-zinc-400">内网组网代理（可选，受限办公网连 DERP）</span>
          <input
            value={meshProxy}
            onChange={(e) => setMeshProxy(e.target.value)}
            placeholder="留空默认国内直连（自动隔离系统代理）"
            className={`${inputCls} font-mono`}
          />
        </label>

        <label className="block space-y-1">
          <span className="text-zinc-400">Control URL（可选，私有 Headscale）</span>
          <input
            value={controlURL}
            onChange={(e) => setControlURL(e.target.value)}
            placeholder="默认官方控制面（修改需重启）"
            className={`${inputCls} font-mono`}
          />
        </label>

        <label className="block space-y-1">
          <span className="text-zinc-400">Tailscale AuthKey（可选）</span>
          <input
            type="password"
            value={authKey}
            onChange={(e) => setAuthKey(e.target.value)}
            placeholder="tskey-auth-...（修改需重启）"
            className={`${inputCls} font-mono`}
          />
        </label>

        <label className="block space-y-1">
          <span className="text-zinc-400">本地网关鉴权密钥（可选）</span>
          <input
            value={localAPIKey}
            onChange={(e) => setLocalAPIKey(e.target.value)}
            placeholder="留空则本机 127.0.0.1 免密接入"
            className={`${inputCls} font-mono`}
          />
        </label>

        <button
          type="button"
          role="switch"
          aria-checked={crossProto}
          onClick={() => setCrossProto((v) => !v)}
          className="w-full flex items-center justify-between gap-3 rounded-xl px-3 py-2.5 bg-white/[0.025] border border-white/[0.07] hover:border-white/[0.12] text-left transition cursor-pointer"
        >
          <div className="min-w-0">
            <div className="text-zinc-200 font-medium">同渠道耗尽时允许跨协议兜底</div>
            <div className="mt-0.5 text-[10px] text-zinc-500">例如 Codex 耗尽时自动回退至其他可用渠道</div>
          </div>
          <span
            className={`w-8 h-[18px] rounded-full p-0.5 transition-colors shrink-0 flex items-center ${
              crossProto ? 'bg-zinc-100 justify-end' : 'bg-white/[0.12] justify-start'
            }`}
          >
            <span
              className={`w-3.5 h-3.5 rounded-full transition-transform ${
                crossProto ? 'bg-zinc-950' : 'bg-zinc-400'
              }`}
            />
          </span>
        </button>
      </div>

      <div className="px-4 py-3 border-t border-white/[0.06] shrink-0">
        <button
          type="button"
          disabled={saving}
          onClick={handleSave}
          className="w-full h-8 rounded-lg bg-zinc-100 hover:bg-white text-zinc-950 font-medium text-[11.5px] transition cursor-pointer disabled:opacity-45"
        >
          {saving ? '保存中...' : '保存更改'}
        </button>
      </div>
    </div>
  )
}
