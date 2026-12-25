import { useEffect, useState } from 'react'
import { AppService } from '../../bindings/embermesh/internal/app'
import type { AgentSnippet } from '../../bindings/embermesh/internal/agentcfg/models'
import { IconCheck, IconChevronLeft, IconCopy } from './Icons'

interface AgentConfigDrawerProps {
  onClose: () => void
}

export function AgentConfigDrawer({ onClose }: AgentConfigDrawerProps) {
  const [snippets, setSnippets] = useState<AgentSnippet[]>([])
  const [statusMsg, setStatusMsg] = useState<{ ok: boolean; text: string } | null>(null)
  const [copiedId, setCopiedId] = useState<string>('')

  useEffect(() => {
    AppService.GetAgentConfigSnippets()
      .then((res) => setSnippets(res ?? []))
      .catch((e) => setStatusMsg({ ok: false, text: String(e) }))
  }, [])

  const applyOneClick = async (id: string) => {
    setStatusMsg(null)
    try {
      const res = await AppService.ApplyAgentConfig(id)
      if (res) {
        setStatusMsg({ ok: true, text: res.message })
      }
    } catch (e) {
      setStatusMsg({ ok: false, text: `写入失败: ${String(e)}` })
    }
  }

  const copySnippet = async (s: AgentSnippet) => {
    await navigator.clipboard.writeText(s.snippet)
    setCopiedId(s.id)
    window.setTimeout(() => setCopiedId(''), 1800)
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
          <h2 className="text-[12.5px] font-medium text-zinc-100 leading-tight">Agent 接入配置</h2>
        </div>
      </div>

      <div className="flex-1 overflow-y-auto px-4 py-3.5 space-y-2.5">
        {statusMsg && (
          <div
            className={`rounded-lg px-3 py-2 text-[11px] border ${
              statusMsg.ok
                ? 'bg-emerald-500/10 border-emerald-500/20 text-emerald-300'
                : 'bg-rose-500/10 border-rose-500/20 text-rose-300'
            }`}
          >
            {statusMsg.text}
          </div>
        )}

        {snippets.map((s) => (
          <div
            key={s.id}
            className="rounded-xl p-3 bg-white/[0.025] border border-white/[0.06] space-y-2"
          >
            <div className="flex items-start justify-between gap-2.5">
              <div className="min-w-0">
                <div className="text-[12px] font-medium text-zinc-100">{s.name}</div>
                <div className="mt-0.5 text-[10.5px] text-zinc-500 leading-snug">{s.description}</div>
              </div>
              <div className="flex items-center gap-1.5 shrink-0">
                <button
                  type="button"
                  onClick={() => copySnippet(s)}
                  className="inline-flex items-center gap-1 px-2 py-1 rounded-md bg-white/[0.05] hover:bg-white/[0.09] text-zinc-300 text-[10.5px] transition cursor-pointer"
                >
                  {copiedId === s.id ? <IconCheck size={11} /> : <IconCopy size={11} />}
                  <span>{copiedId === s.id ? '已复制' : '复制'}</span>
                </button>
                {s.can_auto_write && (
                  <button
                    type="button"
                    onClick={() => applyOneClick(s.id)}
                    className="px-2.5 py-1 rounded-md bg-zinc-100 hover:bg-white text-zinc-950 font-medium text-[10.5px] transition cursor-pointer"
                  >
                    写入
                  </button>
                )}
              </div>
            </div>
            <pre className="p-2.5 rounded-lg bg-black/50 border border-white/[0.05] text-[10px] text-zinc-300 overflow-x-auto leading-relaxed font-mono whitespace-pre-wrap break-all">
              {s.snippet}
            </pre>
          </div>
        ))}
      </div>
    </div>
  )
}
