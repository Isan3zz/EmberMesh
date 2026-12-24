import { useEffect, useState } from 'react'
import { AppService } from '../../bindings/embermesh/internal/app'
import type { AgentSnippet } from '../../bindings/embermesh/internal/agentcfg/models'

interface AgentConfigDrawerProps {
  onClose: () => void
}

export function AgentConfigDrawer({ onClose }: AgentConfigDrawerProps) {
  const [snippets, setSnippets] = useState<AgentSnippet[]>([])
  const [statusMsg, setStatusMsg] = useState<string>('')
  const [copiedId, setCopiedId] = useState<string>('')

  useEffect(() => {
    AppService.GetAgentConfigSnippets()
      .then((res) => setSnippets(res ?? []))
      .catch((e) => setStatusMsg(String(e)))
  }, [])

  const applyOneClick = async (id: string) => {
    setStatusMsg('')
    try {
      const res = await AppService.ApplyAgentConfig(id)
      if (res) {
        setStatusMsg(res.message)
      }
    } catch (e) {
      setStatusMsg(`写入失败: ${String(e)}`)
    }
  }

  const copySnippet = async (s: AgentSnippet) => {
    await navigator.clipboard.writeText(s.snippet)
    setCopiedId(s.id)
    window.setTimeout(() => setCopiedId(''), 1800)
  }

  return (
    <div className="fixed inset-0 z-30 bg-[#0f1117] flex flex-col">
      <div className="wails-drag flex items-center justify-between px-3 py-2.5 border-b border-slate-800">
        <div>
          <h2 className="text-xs font-semibold text-slate-100">⚡ 多 Agent 一键接入配置</h2>
          <p className="text-[10px] text-slate-400">自动备份原文件，Codex 自动写入 supports_websockets = false</p>
        </div>
        <button
          type="button"
          onClick={onClose}
          className="px-2 py-1 rounded bg-slate-800 hover:bg-slate-700 text-[11px] text-slate-200 cursor-pointer"
        >
          返回
        </button>
      </div>

      <div className="flex-1 overflow-y-auto p-3 space-y-2.5">
        {statusMsg && (
          <div className="rounded-lg px-2.5 py-1.5 text-[11px] bg-emerald-500/10 border border-emerald-500/30 text-emerald-300">
            {statusMsg}
          </div>
        )}

        {snippets.map((s) => (
          <div key={s.id} className="rounded-xl p-2.5 bg-[#151922] border border-slate-800 space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <div>
                <div className="text-[12px] font-semibold text-slate-100">{s.name}</div>
                <div className="text-[10px] text-slate-400">{s.description}</div>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                {s.can_auto_write && (
                  <button
                    type="button"
                    onClick={() => applyOneClick(s.id)}
                    className="px-2 py-1 rounded bg-amber-500 hover:bg-amber-400 text-slate-950 font-medium text-[10.5px] cursor-pointer"
                  >
                    一键写入
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => copySnippet(s)}
                  className="px-2 py-1 rounded bg-slate-800 hover:bg-slate-700 text-slate-200 text-[10.5px] cursor-pointer"
                >
                  {copiedId === s.id ? '已复制' : '复制'}
                </button>
              </div>
            </div>
            <pre className="p-2 rounded-lg bg-slate-950/90 border border-slate-800/80 text-[10px] text-emerald-300 overflow-x-auto leading-relaxed font-mono whitespace-pre-wrap break-all">
              {s.snippet}
            </pre>
          </div>
        ))}
      </div>
    </div>
  )
}
