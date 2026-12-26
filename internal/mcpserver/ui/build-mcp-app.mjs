import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const entryFile = path.join(__dirname, 'main.ts')
const outFile = path.resolve(__dirname, '..', 'panel.html')
const agyOutFile = path.resolve(
  __dirname,
  '..',
  '..',
  '..',
  'integrations',
  'antigravity',
  'panel.html',
)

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
<title>EmberMesh</title>
<style>
  :root {
    --bg: var(--color-background-primary, #09090b);
    --surface: rgba(255, 255, 255, 0.025);
    --surface-active: rgba(255, 255, 255, 0.05);
    --seg-track: rgba(255, 255, 255, 0.035);
    --seg-active: #27272a;
    --fg: var(--color-text-primary, #fafafa);
    --fg2: var(--color-text-secondary, #a1a1aa);
    --fg3: #71717a;
    --border: var(--color-border-primary, rgba(255, 255, 255, 0.07));
    --border-active: rgba(255, 255, 255, 0.16);
    --font: var(--font-sans, "Inter", -apple-system, BlinkMacSystemFont, "PingFang SC", "HarmonyOS Sans SC", "Microsoft YaHei UI", "Segoe UI", sans-serif);
  }
  [data-theme="light"] {
    --bg: var(--color-background-primary, #fafafa);
    --surface: #ffffff;
    --surface-active: #f4f4f5;
    --seg-track: #eeeef0;
    --seg-active: #ffffff;
    --fg: var(--color-text-primary, #09090b);
    --fg2: var(--color-text-secondary, #3f3f46);
    --fg3: #71717a;
    --border: var(--color-border-primary, rgba(24, 24, 27, 0.09));
    --border-active: rgba(24, 24, 27, 0.28);
  }
  * { box-sizing: border-box; }
  html, body {
    margin: 0; padding: 0;
    background: var(--bg); color: var(--fg);
    font-family: var(--font); font-size: 12px; line-height: 1.45;
    -webkit-font-smoothing: antialiased;
    font-variant-numeric: tabular-nums;
  }
  .wrap { padding: 12px 14px 16px; display: flex; flex-direction: column; gap: 11px; }
  .loading { padding: 28px 14px; text-align: center; color: var(--fg3); font-size: 11.5px; }
  .top-bar { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding-bottom: 10px; border-bottom: 1px solid var(--border); }
  .top-left { display: flex; align-items: center; gap: 7px; min-width: 0; }
  .brand { font-weight: 600; font-size: 12.5px; letter-spacing: -0.01em; }
  .mono { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 11px; }
  .txt-fg { color: var(--fg); font-weight: 500; }
  .txt-muted { color: var(--fg3); }
  .txt-green { color: #10b981; }
  .dot { width: 7px; height: 7px; border-radius: 50%; flex-shrink: 0; }
  .mini-dot { width: 6px; height: 6px; border-radius: 50%; flex-shrink: 0; display: inline-block; }
  .dot-green { background: #10b981; }
  .dot-amber { background: #f59e0b; }
  .dot-sky { background: #0ea5e9; }
  .dot-violet { background: #8b5cf6; }
  .hero { padding: 2px 0 10px; border-bottom: 1px solid var(--border); }
  .hero-top { display: flex; align-items: center; justify-content: space-between; font-size: 11px; }
  .eyebrow { color: var(--fg3); font-weight: 500; }
  .hero-main-row { margin-top: 5px; display: flex; align-items: center; justify-content: space-between; gap: 8px; }
  .hero-main { display: flex; align-items: center; gap: 8px; min-width: 0; }
  .hero-title { font-weight: 600; font-size: 14px; letter-spacing: -0.01em; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .hero-desc { margin-top: 6px; font-size: 11px; color: var(--fg2); line-height: 1.5; }
  .pulse-tag { background: var(--surface-active); border: 1px solid var(--border); color: var(--fg); padding: 2px 8px; border-radius: 999px; font-size: 10.5px; font-weight: 500; flex-shrink: 0; }
  .mesh-tag { font-size: 10.5px; color: var(--fg3); flex-shrink: 0; }
  .seg-group { display: grid; grid-template-columns: repeat(3, 1fr); gap: 2px; background: var(--seg-track); padding: 2px; border-radius: 8px; border: 1px solid var(--border); }
  .seg-btn { border: none; background: transparent; color: var(--fg3); padding: 6px 4px; border-radius: 6px; font-size: 11px; font-weight: 500; cursor: pointer; transition: all 0.15s; }
  .seg-btn:hover { color: var(--fg2); }
  .seg-active { background: var(--seg-active); color: var(--fg); box-shadow: 0 1px 2px rgba(0,0,0,0.18); }
  .section-title { font-size: 11px; font-weight: 500; color: var(--fg3); margin-top: 2px; }
  .cards { display: flex; flex-direction: column; gap: 8px; }
  .card { background: var(--surface); border: 1px solid var(--border); border-radius: 12px; padding: 11px 12px; transition: border-color 0.15s; }
  .card-active { background: var(--surface-active); border-color: var(--border-active); }
  .card-head { display: flex; justify-content: space-between; align-items: flex-start; gap: 8px; }
  .card-title-wrap { min-width: 0; flex: 1; }
  .card-title { display: flex; align-items: center; gap: 6px; font-weight: 500; font-size: 12.5px; }
  .node-ico { color: var(--fg3); display: inline-flex; align-items: center; flex-shrink: 0; }
  .card-active .node-ico { color: var(--fg); }
  .node-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .node-badge { font-size: 10px; font-weight: 400; padding: 1px 6px; border-radius: 4px; background: var(--surface-active); color: var(--fg2); flex-shrink: 0; }
  .card-sub { font-size: 11px; color: var(--fg3); margin-top: 4px; }
  .link-pill { display: inline-flex; align-items: center; gap: 5px; color: var(--fg2); }
  .current-tag { display: inline-flex; align-items: center; gap: 5px; padding: 3px 8px; border-radius: 6px; background: var(--surface-active); border: 1px solid var(--border); font-size: 10.5px; font-weight: 500; color: var(--fg); flex-shrink: 0; }
  .btn { background: var(--surface-active); color: var(--fg2); border: 1px solid var(--border); border-radius: 6px; padding: 4px 10px; font-size: 10.5px; font-weight: 500; cursor: pointer; flex-shrink: 0; transition: all 0.15s; }
  .btn:hover:not(:disabled) { background: var(--fg); color: var(--bg); border-color: var(--fg); }
  .btn:disabled { opacity: 0.4; cursor: not-allowed; }
  .btn-ghost { display: inline-flex; align-items: center; gap: 4px; background: transparent; color: var(--fg3); border: none; border-radius: 6px; padding: 4px 6px; font-size: 11px; cursor: pointer; transition: color 0.15s; }
  .btn-ghost:hover:not(:disabled) { color: var(--fg); }
  .btn-primary { background: var(--fg); color: var(--bg); border: none; border-radius: 7px; padding: 5px 11px; font-size: 11px; font-weight: 500; cursor: pointer; flex-shrink: 0; }
  .btn-danger { background: rgba(244,63,94,0.14); color: #e11d48; border: 1px solid rgba(244,63,94,0.3); border-radius: 6px; padding: 3px 8px; font-size: 10.5px; font-weight: 500; cursor: pointer; }
  .prov-list { margin-top: 10px; padding-top: 10px; border-top: 1px solid var(--border); display: flex; flex-direction: column; gap: 8px; }
  .prov-box { background: var(--surface); border: 1px solid var(--border); border-radius: 9px; padding: 8px 10px; display: flex; flex-direction: column; gap: 7px; }
  .prov-toggle { width: 100%; display: flex; justify-content: space-between; align-items: center; gap: 8px; background: transparent; border: none; padding: 0; color: var(--fg); font-family: inherit; font-size: 11px; font-weight: 500; cursor: pointer; text-align: left; }
  .prov-toggle:hover .prov-chevron { color: var(--fg); }
  .prov-toggle-left { display: inline-flex; align-items: center; gap: 5px; min-width: 0; }
  .prov-toggle-right { display: inline-flex; align-items: center; gap: 6px; min-width: 0; flex-shrink: 1; }
  .prov-chevron { display: inline-flex; align-items: center; color: var(--fg3); transition: transform 0.15s ease, color 0.15s ease; flex-shrink: 0; }
  .prov-chevron-collapsed { transform: rotate(-90deg); }
  .pool-summary { font-size: 10px; font-weight: 400; color: var(--fg3); font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .pool-list { display: flex; flex-direction: column; gap: 7px; padding-top: 6px; border-top: 1px solid var(--border); }
  .pool-item { display: flex; flex-direction: column; gap: 4px; }
  .pool-item + .pool-item { padding-top: 7px; border-top: 1px dashed var(--border); }
  .pool-head { display: flex; justify-content: space-between; align-items: center; font-size: 10.5px; font-weight: 500; color: var(--fg2); }
  .win-row { display: flex; align-items: center; gap: 7px; font-size: 10.5px; }
  .win-lbl { width: 40px; color: var(--fg3); flex-shrink: 0; }
  .bar-track { flex: 1; height: 3.5px; border-radius: 999px; background: var(--border); overflow: hidden; }
  .bar-fill { height: 100%; border-radius: 999px; }
  .bar-green { background: #10b981; }
  .bar-amber { background: #f59e0b; }
  .bar-red { background: #f43f5e; }
  .bar-zinc { background: #71717a; }
  .win-pct { width: 32px; text-align: right; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; color: var(--fg2); }
  .win-reset { width: 64px; text-align: right; font-size: 10px; }
  .tag-warn { color: #d97706; font-weight: 500; }
  .tag-err { color: #e11d48; }
  .tag-muted { color: var(--fg3); }
  .empty-row { margin-top: 9px; padding-top: 9px; border-top: 1px solid var(--border); display: flex; align-items: center; gap: 6px; font-size: 11px; color: var(--fg3); }
  .empty-box { font-size: 11px; color: var(--fg3); padding: 8px 10px; border-radius: 8px; background: var(--surface); border: 1px solid var(--border); }
  .borrow-bar { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 7px 10px; border-radius: 8px; background: var(--surface-active); border: 1px solid var(--border-active); font-size: 11px; }
  .borrow-txt { display: inline-flex; align-items: center; gap: 6px; }
  .logs { display: flex; flex-direction: column; gap: 4px; }
  .log-row { display: flex; align-items: center; gap: 7px; background: var(--surface); border-radius: 6px; padding: 5px 8px; font-size: 10.5px; }
  .log-model { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--fg2); }
  .pill { padding: 1px 6px; border-radius: 4px; font-size: 10px; background: var(--surface-active); color: var(--fg2); flex-shrink: 0; }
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
console.log(
  `Built MCP App bundle -> ${outFile} & ${agyOutFile} (${Buffer.byteLength(html, 'utf8')} bytes)`,
)
