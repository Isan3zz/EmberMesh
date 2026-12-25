import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const frontendDir = path.resolve(__dirname, '..')
const entryFile = path.join(frontendDir, 'mcp-app', 'main.ts')
const outFile = path.resolve(frontendDir, '..', 'internal', 'mcpserver', 'panel.html')
const agyOutFile = path.resolve(frontendDir, '..', 'integrations', 'antigravity', 'panel.html')

const result = await build({
  entryPoints: [entryFile],
  bundle: true,
  minify: true,
  format: 'iife',
  target: ['es2020'],
  write: false,
})

const bundledJS = result.outputFiles[0].text.replace(/<\/script>/gi, '<\\/script>')

const html = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>EmberMesh 算力看板</title>
<style>
  :root {
    --bg: var(--color-background-primary, #0f1117);
    --bg2: var(--color-background-secondary, #151922);
    --bg3: var(--color-background-tertiary, #1b2130);
    --fg: var(--color-text-primary, #f1f5f9);
    --fg2: var(--color-text-secondary, #94a3b8);
    --border: var(--color-border-primary, rgba(148,163,184,0.2));
    --font: var(--font-sans, -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif);
  }
  * { box-sizing: border-box; }
  html, body {
    margin: 0; padding: 0;
    background: var(--bg); color: var(--fg);
    font-family: var(--font); font-size: 12px; line-height: 1.45;
  }
  .wrap { padding: 10px 12px 14px; display: flex; flex-direction: column; gap: 10px; }
  .loading { padding: 24px 12px; text-align: center; color: var(--fg2); }
  .top-bar { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
  .top-left { display: flex; align-items: center; gap: 6px; min-width: 0; }
  .brand { font-weight: 700; font-size: 13px; }
  .mono { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 11px; }
  .txt-muted { color: var(--fg2); }
  .txt-green { color: #34d399; }
  .dot { width: 8px; height: 8px; border-radius: 50%; flex-shrink: 0; }
  .dot-green { background: #34d399; box-shadow: 0 0 8px rgba(52,211,153,0.6); }
  .dot-amber { background: #fbbf24; }
  .banner { border-radius: 10px; padding: 10px 11px; border: 1px solid var(--border); }
  .banner-green { background: rgba(16,185,129,0.12); border-color: rgba(52,211,153,0.45); }
  .banner-orange { background: rgba(249,115,22,0.14); border-color: rgba(251,146,60,0.5); }
  .banner-violet { background: rgba(139,92,246,0.14); border-color: rgba(167,139,250,0.5); }
  .banner-amber { background: rgba(245,158,11,0.12); border-color: rgba(251,191,36,0.45); }
  .banner-row { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
  .banner-title { font-weight: 700; font-size: 12.5px; }
  .banner-sub { margin-top: 5px; display: flex; justify-content: space-between; font-size: 11px; color: var(--fg2); }
  .pulse-tag { background: rgba(251,191,36,0.22); color: #fcd34d; padding: 2px 6px; border-radius: 6px; font-size: 10.5px; font-weight: 600; }
  .mesh-tag { font-size: 10.5px; color: var(--fg2); }
  .seg-group { display: grid; grid-template-columns: repeat(3, 1fr); gap: 5px; background: var(--bg2); padding: 3px; border-radius: 8px; border: 1px solid var(--border); }
  .seg-btn { border: 1px solid transparent; background: transparent; color: var(--fg2); padding: 5px 4px; border-radius: 6px; font-size: 11px; font-weight: 600; cursor: pointer; }
  .seg-btn:hover { color: var(--fg); }
  .seg-active { background: rgba(245,158,11,0.2); color: #fbbf24; border-color: rgba(251,191,36,0.45); }
  .section-title { font-size: 11px; font-weight: 600; color: var(--fg2); margin-top: 2px; }
  .cards { display: flex; flex-direction: column; gap: 8px; }
  .card { background: var(--bg2); border: 1px solid var(--border); border-radius: 10px; padding: 9px 10px; }
  .card-active { border-color: rgba(251,191,36,0.65); }
  .card-head { display: flex; justify-content: space-between; align-items: flex-start; gap: 8px; margin-bottom: 7px; }
  .card-title-wrap { min-width: 0; }
  .card-title { font-weight: 600; font-size: 12px; word-break: break-all; }
  .card-sub { font-size: 10.5px; color: var(--fg2); margin-top: 2px; }
  .btn { background: var(--bg3); color: var(--fg); border: 1px solid var(--border); border-radius: 6px; padding: 4px 8px; font-size: 11px; cursor: pointer; flex-shrink: 0; }
  .btn:hover:not(:disabled) { filter: brightness(1.12); }
  .btn:disabled { opacity: 0.45; cursor: not-allowed; }
  .btn-active { background: rgba(251,191,36,0.2); color: #fbbf24; border-color: rgba(251,191,36,0.45); }
  .btn-danger { background: #e11d48; color: #fff; border-color: #f43f5e; font-weight: 600; }
  .prov-box { background: rgba(128,128,128,0.06); border: 1px solid var(--border); border-radius: 7px; padding: 6px 8px; margin-top: 5px; }
  .prov-head { display: flex; justify-content: space-between; font-size: 11px; font-weight: 600; margin-bottom: 4px; }
  .win-row { display: flex; align-items: center; gap: 6px; font-size: 10.5px; margin-top: 3px; }
  .win-lbl { width: 42px; color: var(--fg2); flex-shrink: 0; }
  .bar-track { flex: 1; height: 6px; border-radius: 999px; background: rgba(148,163,184,0.2); overflow: hidden; }
  .bar-fill { height: 100%; border-radius: 999px; }
  .bar-green { background: #34d399; }
  .bar-amber { background: #fbbf24; }
  .bar-red { background: #f43f5e; }
  .bar-sky { background: #38bdf8; }
  .win-pct { width: 32px; text-align: right; font-family: monospace; }
  .win-reset { width: 72px; text-align: right; font-size: 10px; }
  .tag-fire { color: #fb923c; font-weight: 600; }
  .tag-idle { color: #38bdf8; }
  .tag-err { color: #fb7185; }
  .tag-muted { color: var(--fg2); }
  .empty-box { font-size: 11px; color: var(--fg2); padding: 6px 8px; border-radius: 7px; background: rgba(128,128,128,0.06); border: 1px dashed var(--border); }
  .borrow-bar { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 7px 9px; border-radius: 8px; background: rgba(6,182,212,0.14); border: 1px solid rgba(34,211,238,0.5); font-size: 11px; }
  .logs { display: flex; flex-direction: column; gap: 4px; }
  .log-row { display: flex; align-items: center; gap: 6px; background: var(--bg2); border: 1px solid var(--border); border-radius: 6px; padding: 4px 7px; font-size: 10.5px; }
  .log-model { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .pill { padding: 1px 5px; border-radius: 4px; font-size: 10px; font-weight: 600; flex-shrink: 0; }
  .pill-green { background: rgba(16,185,129,0.2); color: #34d399; }
  .pill-orange { background: rgba(249,115,22,0.2); color: #fb923c; }
  .pill-violet { background: rgba(139,92,246,0.2); color: #c4b5fd; }
</style>
</head>
<body>
<div id="app"></div>
<script>${bundledJS}</script>
</body>
</html>
`

fs.mkdirSync(path.dirname(outFile), { recursive: true })
fs.writeFileSync(outFile, html, 'utf8')
fs.mkdirSync(path.dirname(agyOutFile), { recursive: true })
fs.writeFileSync(agyOutFile, html, 'utf8')
console.log(`Built MCP App bundle -> ${outFile} & ${agyOutFile} (${Buffer.byteLength(html, 'utf8')} bytes)`)
