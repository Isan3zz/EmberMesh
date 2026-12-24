import { useState } from 'react'
import { AppService } from '../../bindings/embermesh/internal/app'
import type { Config } from '../../bindings/embermesh/internal/config/models'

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
      setMsg({ type: 'ok', text: '网络与配对配置已热更新并保存' })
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
      setMsg({ type: 'ok', text: '已生成并复制新搭子配对密钥' })
      onSaved()
    } catch (e) {
      setMsg({ type: 'err', text: String(e) })
    }
  }

  return (
    <div className="fixed inset-0 z-30 bg-[#0f1117] flex flex-col">
      <div className="wails-drag flex items-center justify-between px-3 py-2.5 border-b border-slate-800">
        <div>
          <h2 className="text-xs font-semibold text-slate-100">⚙️ 双代理分流与搭子配对设置</h2>
          <p className="text-[10px] text-slate-400">国内 tsnet 组网与 AI 出海通道物理隔离</p>
        </div>
        <button
          type="button"
          onClick={onClose}
          className="px-2 py-1 rounded bg-slate-800 hover:bg-slate-700 text-[11px] text-slate-200 cursor-pointer"
        >
          返回
        </button>
      </div>

      <div className="flex-1 overflow-y-auto p-3 space-y-2.5 text-[11px]">
        {msg && (
          <div
            className={`rounded-lg px-2.5 py-1.5 border ${
              msg.type === 'ok'
                ? 'bg-emerald-500/10 border-emerald-500/30 text-emerald-300'
                : 'bg-rose-500/10 border-rose-500/30 text-rose-300'
            }`}
          >
            {msg.text}
          </div>
        )}

        <label className="block space-y-1">
          <span className="text-slate-300 font-medium">本机备注名（对端可见）</span>
          <input
            value={ownerLabel}
            onChange={(e) => setOwnerLabel(e.target.value)}
            placeholder="例如：我的家里主力机"
            className="w-full px-2.5 py-1.5 rounded-lg bg-[#151922] border border-slate-800 text-slate-100 outline-none focus:border-amber-400"
          />
        </label>

        <label className="block space-y-1">
          <span className="text-slate-300 font-medium">AI 上游出站代理（仅作用于 CPA 访问海外 AI）</span>
          <input
            value={upstreamProxy}
            onChange={(e) => setUpstreamProxy(e.target.value)}
            placeholder="socks5://127.0.0.1:7890（留空直连）"
            className="w-full px-2.5 py-1.5 rounded-lg bg-[#151922] border border-slate-800 text-slate-100 font-mono outline-none focus:border-amber-400"
          />
        </label>

        <label className="block space-y-1">
          <span className="text-slate-300 font-medium">企业内网组网代理（可选，供受限办公网连 DERP）</span>
          <input
            value={meshProxy}
            onChange={(e) => setMeshProxy(e.target.value)}
            placeholder="留空强制国内宽带直连（忽略系统代理）"
            className="w-full px-2.5 py-1.5 rounded-lg bg-[#151922] border border-slate-800 text-slate-100 font-mono outline-none focus:border-amber-400"
          />
        </label>

        <div className="space-y-1">
          <div className="flex items-center justify-between">
            <span className="text-slate-300 font-medium">搭子互借配对密钥（HMAC-SHA256）</span>
            <div className="flex gap-1.5">
              <button
                type="button"
                onClick={generateSecret}
                className="text-[10px] text-amber-400 hover:text-amber-300 cursor-pointer"
              >
                随机生成
              </button>
              {pairingSecret && (
                <button
                  type="button"
                  onClick={() => navigator.clipboard.writeText(pairingSecret)}
                  className="text-[10px] text-sky-400 hover:text-sky-300 cursor-pointer"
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
            className="w-full px-2.5 py-1.5 rounded-lg bg-[#151922] border border-slate-800 text-slate-100 font-mono outline-none focus:border-amber-400"
          />
        </div>

        <label className="block space-y-1">
          <span className="text-slate-300 font-medium">Tailscale Control URL（可选，接入私有 Headscale）</span>
          <input
            value={controlURL}
            onChange={(e) => setControlURL(e.target.value)}
            placeholder="默认官方 Tailscale 控制面（修改后需重启）"
            className="w-full px-2.5 py-1.5 rounded-lg bg-[#151922] border border-slate-800 text-slate-100 font-mono outline-none focus:border-amber-400"
          />
        </label>

        <label className="block space-y-1">
          <span className="text-slate-300 font-medium">Tailscale AuthKey（可选，免浏览器登录）</span>
          <input
            type="password"
            value={authKey}
            onChange={(e) => setAuthKey(e.target.value)}
            placeholder="tskey-auth-...（修改后需重启）"
            className="w-full px-2.5 py-1.5 rounded-lg bg-[#151922] border border-slate-800 text-slate-100 font-mono outline-none focus:border-amber-400"
          />
        </label>

        <label className="block space-y-1">
          <span className="text-slate-300 font-medium">本地网关校验密钥（可选）</span>
          <input
            value={localAPIKey}
            onChange={(e) => setLocalAPIKey(e.target.value)}
            placeholder="留空则本机 127.0.0.1 免密接入"
            className="w-full px-2.5 py-1.5 rounded-lg bg-[#151922] border border-slate-800 text-slate-100 font-mono outline-none focus:border-amber-400"
          />
        </label>

        <label className="flex items-center justify-between rounded-lg px-2.5 py-2 bg-[#151922] border border-slate-800 cursor-pointer">
          <div>
            <div className="text-slate-200 font-medium">同渠道全空时允许跨协议兜底</div>
            <div className="text-[10px] text-slate-400">例如 Codex 耗尽时自动映射至其他可用渠道</div>
          </div>
          <input
            type="checkbox"
            checked={crossProto}
            onChange={(e) => setCrossProto(e.target.checked)}
            className="accent-amber-400 w-4 h-4"
          />
        </label>
      </div>

      <div className="p-3 border-t border-slate-800">
        <button
          type="button"
          disabled={saving}
          onClick={handleSave}
          className="w-full py-2 rounded-lg bg-amber-500 hover:bg-amber-400 text-slate-950 font-semibold text-xs transition cursor-pointer disabled:opacity-50"
        >
          {saving ? '保存中...' : '保存并热生效'}
        </button>
      </div>
    </div>
  )
}
