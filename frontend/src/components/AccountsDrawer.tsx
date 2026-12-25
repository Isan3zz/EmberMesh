import { useEffect, useRef, useState } from 'react'
import { AppService } from '../../bindings/embermesh/internal/app'
import type { CredentialSummary, OAuthStartResult } from '../../bindings/embermesh/internal/cpa/models'
import { IconChevronLeft, IconCopy, IconShield } from './Icons'

interface AccountsDrawerProps {
  onClose: () => void
  onChanged: () => void
}

const PROVIDERS = [
  { id: 'codex', name: 'OpenAI Codex', badge: '推荐', desc: 'ChatGPT Plus / Pro' },
  { id: 'claude', name: 'Claude Code', badge: 'Anthropic', desc: 'Claude Pro / Max' },
  { id: 'gemini', name: 'Gemini CLI', badge: 'Google', desc: 'Google AI / Antigravity' },
  { id: 'copilot', name: 'GitHub Copilot', badge: 'GitHub', desc: 'Copilot Subscription' },
]

export function AccountsDrawer({ onClose, onChanged }: AccountsDrawerProps) {
  const [creds, setCreds] = useState<CredentialSummary[]>([])
  const [oauth, setOauth] = useState<OAuthStartResult | null>(null)
  const [oauthStatus, setOauthStatus] = useState<string>('')
  const [callbackInput, setCallbackInput] = useState('')
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState<{ type: 'ok' | 'err'; text: string } | null>(null)
  const onChangedRef = useRef(onChanged)
  onChangedRef.current = onChanged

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
    const state = oauth?.state
    const provider = oauth?.provider
    if (!state) return
    let stopped = false
    const timer = window.setInterval(async () => {
      if (stopped) return
      try {
        const res = await AppService.PollProviderOAuth(state)
        if (!res || stopped) return
        if (res.status === 'ok') {
          setOauthStatus('授权完成')
          setOauth(null)
          setMessage({ type: 'ok', text: `${provider} 凭证已保存至本机隔离目录` })
          await loadCreds()
          onChangedRef.current()
        } else if (res.status === 'error') {
          setOauthStatus(`授权失败: ${res.error || '未知错误'}`)
          setOauth(null)
        }
      } catch {
        // transient poll error
      }
    }, 1000)
    return () => {
      stopped = true
      window.clearInterval(timer)
    }
  }, [oauth?.state, oauth?.provider])

  const startLogin = async (providerId: string) => {
    setBusy(true)
    setMessage(null)
    setOauthStatus('')
    try {
      const res = await AppService.StartProviderOAuth(providerId, true)
      if (res) {
        setOauth(res)
        setOauthStatus(
          res.flow === 'device' || res.user_code
            ? '请在浏览器中输入设备验证码完成授权'
            : '等待浏览器完成授权...',
        )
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
      setMessage({ type: 'ok', text: '回调 URL 验证通过，凭证已导入' })
      await loadCreds()
      onChangedRef.current()
    } catch (e) {
      if (String(e).toLowerCase().includes('already completed')) {
        setCallbackInput('')
        setOauth(null)
        setOauthStatus('')
        setMessage({ type: 'ok', text: '授权已自动完成，凭证已保存至本机隔离目录' })
        await loadCreds()
        onChangedRef.current()
      } else {
        setMessage({ type: 'err', text: String(e) })
      }
    } finally {
      setBusy(false)
    }
  }

  const importLocalCodex = async () => {
    setBusy(true)
    setMessage(null)
    try {
      await AppService.ImportLocalCodexAuth('')
      setMessage({ type: 'ok', text: '已从 ~/.codex/auth.json 导入至隔离目录' })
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
          <h2 className="text-[12.5px] font-medium text-zinc-100 leading-tight">订阅凭证</h2>
        </div>
      </div>

      <div className="flex-1 overflow-y-auto px-4 py-3.5 space-y-4">
        {message && (
          <div
            className={`rounded-lg px-3 py-2 text-[11px] border ${
              message.type === 'ok'
                ? 'bg-emerald-500/10 border-emerald-500/20 text-emerald-300'
                : 'bg-rose-500/10 border-rose-500/20 text-rose-300'
            }`}
          >
            {message.text}
          </div>
        )}

        {/* Active OAuth Flow */}
        {oauth && (
          <div className="rounded-xl p-3 bg-white/[0.03] border border-white/[0.1] space-y-2.5">
            <div className="flex items-center justify-between text-[11.5px]">
              <span className="inline-flex items-center gap-2 font-medium text-zinc-200">
                <span className="w-1.5 h-1.5 rounded-full bg-amber-400 pulse-subtle" />
                {oauthStatus}
              </span>
              <button
                type="button"
                onClick={() => navigator.clipboard.writeText(oauth.url)}
                className="inline-flex items-center gap-1 px-2 py-1 rounded-md bg-white/[0.06] hover:bg-white/[0.1] text-zinc-200 text-[10.5px] transition cursor-pointer"
              >
                <IconCopy size={11} />
                <span>复制链接</span>
              </button>
            </div>
            {oauth.user_code && (
              <div className="rounded-lg px-3 py-2 bg-black/40 border border-amber-500/25 flex items-center justify-between gap-2">
                <div>
                  <div className="text-[10px] text-zinc-400">GitHub 设备验证码</div>
                  <div className="text-[15px] font-mono font-semibold tracking-wider text-amber-300">
                    {oauth.user_code}
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => navigator.clipboard.writeText(oauth.user_code || '')}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md bg-amber-500/15 hover:bg-amber-500/25 text-amber-200 text-[10.5px] transition cursor-pointer"
                >
                  <IconCopy size={11} />
                  <span>复制验证码</span>
                </button>
              </div>
            )}
            {oauth.flow !== 'device' && (
              <>
                <div className="text-[10.5px] text-zinc-500 leading-relaxed">
                  若隐私浏览器未自动触发本地回调，可在此粘贴跳转后的完整回调 URL：
                </div>
                <div className="flex gap-1.5">
                  <input
                    type="text"
                    value={callbackInput}
                    onChange={(e) => setCallbackInput(e.target.value)}
                    placeholder="http://localhost:1455/auth/callback?..."
                    className="flex-1 px-2.5 py-1.5 rounded-lg bg-black/40 border border-white/[0.08] text-[11px] text-zinc-200 placeholder:text-zinc-600 outline-none focus:border-white/[0.22]"
                  />
                  <button
                    type="button"
                    disabled={busy || !callbackInput.trim()}
                    onClick={submitManualCallback}
                    className="px-3 py-1.5 rounded-lg bg-zinc-100 hover:bg-white text-zinc-950 font-medium text-[11px] disabled:opacity-35 cursor-pointer"
                  >
                    提交
                  </button>
                </div>
              </>
            )}
          </div>
        )}

        {/* OAuth Login Grid */}
        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <span className="text-[11px] font-medium text-zinc-500">添加订阅账号</span>
            <button
              type="button"
              disabled={busy}
              onClick={importLocalCodex}
              className="text-[11px] text-zinc-400 hover:text-zinc-100 transition cursor-pointer"
            >
              导入 ~/.codex/auth.json
            </button>
          </div>
          <div className="grid grid-cols-2 gap-2">
            {PROVIDERS.map((p) => (
              <button
                key={p.id}
                type="button"
                disabled={busy}
                onClick={() => startLogin(p.id)}
                className="text-left p-2.5 rounded-xl bg-white/[0.025] hover:bg-white/[0.05] border border-white/[0.06] hover:border-white/[0.13] transition cursor-pointer"
              >
                <div className="flex items-center justify-between gap-1">
                  <span className="text-[12px] font-medium text-zinc-100 truncate">{p.name}</span>
                  <span className="text-[9.5px] px-1.5 py-0.5 rounded bg-white/[0.06] text-zinc-400 shrink-0">
                    {p.badge}
                  </span>
                </div>
                <div className="mt-1 text-[10.5px] text-zinc-500 truncate">{p.desc}</div>
              </button>
            ))}
          </div>
        </div>

        {/* Managed Credentials */}
        <div className="space-y-2">
          <div className="text-[11px] font-medium text-zinc-500">
            本机已托管 ({creds.length})
          </div>
          {creds.length === 0 ? (
            <div className="rounded-xl p-3 bg-white/[0.02] border border-white/[0.06] text-[11px] text-zinc-400 leading-relaxed flex items-start gap-2.5">
              <IconShield size={14} className="text-zinc-500 shrink-0 mt-0.5" />
              <div>
                当前为<span className="text-zinc-200 font-medium">零落盘无号模式</span>。本机不保存任何账号 Token，可直接借用远端主力机算力；凭证仅保存在本机隔离目录，永不跨设备同步。
              </div>
            </div>
          ) : (
            <div className="space-y-1.5">
              {creds.map((c) => (
                <div
                  key={c.id}
                  className="flex items-center justify-between gap-2 rounded-xl px-3 py-2.5 bg-white/[0.025] border border-white/[0.06]"
                >
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5">
                      <span className="text-[11.5px] font-medium text-zinc-100 uppercase">{c.provider}</span>
                      {c.plan_type && (
                        <span className="text-[9.5px] px-1.5 py-0.5 rounded bg-white/[0.06] text-zinc-300">
                          {c.plan_type}
                        </span>
                      )}
                    </div>
                    <div className="mt-0.5 text-[10.5px] text-zinc-500 truncate">{c.email || c.file_name || c.id}</div>
                  </div>
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => removeCred(c.file_name || c.id)}
                    className="px-2 py-1 rounded-md text-[10.5px] text-zinc-500 hover:text-rose-300 hover:bg-rose-500/10 transition cursor-pointer"
                  >
                    移除
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
