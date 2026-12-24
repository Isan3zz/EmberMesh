import { useEffect, useState } from 'react'
import { AppService } from '../../bindings/embermesh/internal/app'
import type { CredentialSummary, OAuthStartResult } from '../../bindings/embermesh/internal/cpa/models'

interface AccountsDrawerProps {
  onClose: () => void
  onChanged: () => void
}

const PROVIDERS = [
  { id: 'codex', name: 'OpenAI Codex', badge: 'P0 主推', desc: 'ChatGPT Plus / Pro OAuth' },
  { id: 'claude', name: 'Claude Code', badge: 'Anthropic', desc: 'Claude Pro / Max OAuth' },
  { id: 'gemini', name: 'Gemini CLI', badge: 'Google', desc: 'Google AI / Antigravity OAuth' },
  { id: 'copilot', name: 'GitHub Copilot', badge: 'GitHub', desc: 'Copilot 订阅 OAuth' },
]

export function AccountsDrawer({ onClose, onChanged }: AccountsDrawerProps) {
  const [creds, setCreds] = useState<CredentialSummary[]>([])
  const [oauth, setOauth] = useState<OAuthStartResult | null>(null)
  const [oauthStatus, setOauthStatus] = useState<string>('')
  const [callbackInput, setCallbackInput] = useState('')
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState<{ type: 'ok' | 'err'; text: string } | null>(null)

  const loadCreds = async () => {
    try {
      const list = await AppService.ListLocalCredentials()
      setCreds(list ?? [])
    } catch (e) {
      setMessage({ type: 'err', text: String(e) })
    }
  }

  useEffect(() => {
    void loadCreds()
  }, [])

  useEffect(() => {
    if (!oauth?.state) return
    let stopped = false
    const timer = window.setInterval(async () => {
      if (stopped) return
      try {
        const res = await AppService.PollProviderOAuth(oauth.state)
        if (!res || stopped) return
        if (res.status === 'ok') {
          setOauthStatus('登录成功！')
          setOauth(null)
          setMessage({ type: 'ok', text: `${oauth.provider} 凭证已安全保存至隔离目录` })
          await loadCreds()
          onChanged()
        } else if (res.status === 'error') {
          setOauthStatus(`登录失败: ${res.error || '未知错误'}`)
          setOauth(null)
        }
      } catch {
        // transient poll error
      }
    }, 1500)
    return () => {
      stopped = true
      window.clearInterval(timer)
    }
  }, [oauth, onChanged])

  const startLogin = async (providerId: string) => {
    setBusy(true)
    setMessage(null)
    setOauthStatus('')
    try {
      const res = await AppService.StartProviderOAuth(providerId, true)
      if (res) {
        setOauth(res)
        setOauthStatus('等待浏览器完成授权...')
      }
    } catch (e) {
      setMessage({ type: 'err', text: String(e) })
    } finally {
      setBusy(false)
    }
  }

  const submitManualCallback = async () => {
    if (!oauth || !callbackInput.trim()) return
    setBusy(true)
    try {
      await AppService.SubmitProviderOAuthCallback(oauth.provider, oauth.state, callbackInput.trim())
      setCallbackInput('')
      setOauth(null)
      setOauthStatus('')
      setMessage({ type: 'ok', text: '回调 URL 提交成功，凭证已导入' })
      await loadCreds()
      onChanged()
    } catch (e) {
      setMessage({ type: 'err', text: String(e) })
    } finally {
      setBusy(false)
    }
  }

  const importLocalCodex = async () => {
    setBusy(true)
    setMessage(null)
    try {
      await AppService.ImportLocalCodexAuth('')
      setMessage({ type: 'ok', text: '已从 ~/.codex/auth.json 安全导入至隔离目录' })
      await loadCreds()
      onChanged()
    } catch (e) {
      setMessage({ type: 'err', text: String(e) })
    } finally {
      setBusy(false)
    }
  }

  const removeCred = async (name: string) => {
    setBusy(true)
    try {
      await AppService.RemoveLocalCredential(name)
      await loadCreds()
      onChanged()
    } catch (e) {
      setMessage({ type: 'err', text: String(e) })
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="fixed inset-0 z-30 bg-[#0f1117] flex flex-col">
      <div className="wails-drag flex items-center justify-between px-3 py-2.5 border-b border-slate-800">
        <div>
          <h2 className="text-xs font-semibold text-slate-100">🔑 本机订阅凭证管理</h2>
          <p className="text-[10px] text-slate-400">凭证严格保存在本机隔离目录，永不跨设备同步</p>
        </div>
        <button
          type="button"
          onClick={onClose}
          className="px-2 py-1 rounded bg-slate-800 hover:bg-slate-700 text-[11px] text-slate-200 cursor-pointer"
        >
          返回
        </button>
      </div>

      <div className="flex-1 overflow-y-auto p-3 space-y-3">
        {message && (
          <div
            className={`rounded-lg px-2.5 py-1.5 text-[11px] border ${
              message.type === 'ok'
                ? 'bg-emerald-500/10 border-emerald-500/30 text-emerald-300'
                : 'bg-rose-500/10 border-rose-500/30 text-rose-300'
            }`}
          >
            {message.text}
          </div>
        )}

        {/* Active OAuth Flow */}
        {oauth && (
          <div className="rounded-xl p-2.5 bg-amber-500/10 border border-amber-500/30 space-y-2">
            <div className="flex items-center justify-between text-[11px]">
              <span className="font-medium text-amber-300">⏳ {oauthStatus}</span>
              <button
                type="button"
                onClick={() => navigator.clipboard.writeText(oauth.url)}
                className="px-1.5 py-0.5 rounded bg-amber-500/20 text-amber-200 hover:bg-amber-500/30 text-[10px] cursor-pointer"
              >
                复制登录链接
              </button>
            </div>
            <div className="text-[10px] text-slate-400">
              如使用独立隐私浏览器导致本地回调未触发，可粘贴浏览器跳转后的完整回调 URL：
            </div>
            <div className="flex gap-1.5">
              <input
                type="text"
                value={callbackInput}
                onChange={(e) => setCallbackInput(e.target.value)}
                placeholder="http://localhost:1455/auth/callback?..."
                className="flex-1 px-2 py-1 rounded bg-slate-900 border border-slate-700 text-[11px] text-slate-200 outline-none focus:border-amber-400"
              />
              <button
                type="button"
                disabled={busy || !callbackInput.trim()}
                onClick={submitManualCallback}
                className="px-2 py-1 rounded bg-amber-500 text-slate-950 font-medium text-[11px] disabled:opacity-40 cursor-pointer"
              >
                提交
              </button>
            </div>
          </div>
        )}

        {/* OAuth Login Buttons */}
        <div className="space-y-1.5">
          <div className="flex items-center justify-between">
            <span className="text-[11px] font-medium text-slate-300">登录新订阅账号</span>
            <button
              type="button"
              disabled={busy}
              onClick={importLocalCodex}
              className="text-[10.5px] text-sky-400 hover:text-sky-300 cursor-pointer"
            >
              导入 ~/.codex/auth.json
            </button>
          </div>
          <div className="grid grid-cols-2 gap-1.5">
            {PROVIDERS.map((p) => (
              <button
                key={p.id}
                type="button"
                disabled={busy}
                onClick={() => startLogin(p.id)}
                className="text-left p-2 rounded-lg bg-[#151922] hover:bg-[#1b2130] border border-slate-800 hover:border-slate-700 transition cursor-pointer"
              >
                <div className="flex items-center justify-between">
                  <span className="text-[11.5px] font-medium text-slate-100">{p.name}</span>
                  <span className="text-[9.5px] px-1 py-0.5 rounded bg-slate-800 text-amber-300">{p.badge}</span>
                </div>
                <div className="mt-0.5 text-[10px] text-slate-400 truncate">{p.desc}</div>
              </button>
            ))}
          </div>
        </div>

        {/* Managed Credentials */}
        <div className="space-y-1.5">
          <div className="text-[11px] font-medium text-slate-300">
            已托管本机凭证 ({creds.length})
          </div>
          {creds.length === 0 ? (
            <div className="rounded-lg p-3 bg-slate-900/60 border border-slate-800 text-[11px] text-slate-400 leading-relaxed">
              🛡️ 当前处于<strong className="text-slate-200">纯借用无号模式</strong>（办公电脑推荐）：本机硬盘无任何 AI 账号 Token 文件，直接借用家里主力机算力即可。
            </div>
          ) : (
            creds.map((c) => (
              <div
                key={c.id}
                className="flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 bg-[#151922] border border-slate-800"
              >
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5">
                    <span className="text-[11.5px] font-medium text-slate-100 uppercase">{c.provider}</span>
                    {c.plan_type && (
                      <span className="text-[9.5px] px-1 py-0.5 rounded bg-emerald-500/15 text-emerald-300">
                        {c.plan_type}
                      </span>
                    )}
                  </div>
                  <div className="text-[10.5px] text-slate-400 truncate">{c.email || c.file_name || c.id}</div>
                </div>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => removeCred(c.file_name || c.id)}
                  className="px-2 py-1 rounded text-[10px] border border-slate-700 text-slate-400 hover:border-rose-500/50 hover:text-rose-300 cursor-pointer"
                >
                  移除
                </button>
              </div>
            ))
          )}
        </div>
      </div>
    </div>
  )
}
