#!/usr/bin/env node

// EmberMesh Auto-Wake & Offline-Resilient MCP Stdio-to-HTTP Bridge.
// Zero external dependencies; never write anything except JSON-RPC frames to stdout.

import { spawn } from 'node:child_process'
import crypto from 'node:crypto'
import fs from 'node:fs'
import http from 'node:http'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const APP_RESOURCE_URI = 'ui://embermesh/panel.html'
const APP_RESOURCE_MIME = 'text/html;profile=mcp-app'
const SERVER_NAME = 'embermesh'
const SERVER_VERSION = '0.1.0'
const DEFAULT_MCP_URL = 'http://127.0.0.1:17890/mcp'

let lastSpawnAt = 0
let inFlightWake = null

function readBridgeConfig() {
  let fileCfg = {}
  const cfgPath = path.join(__dirname, 'bridge_config.json')
  try {
    if (fs.existsSync(cfgPath)) {
      fileCfg = JSON.parse(fs.readFileSync(cfgPath, 'utf8')) || {}
    }
  } catch {
    // Ignore malformed local override
  }

  const mcpUrl = (process.env.EMBERMESH_MCP_URL || fileCfg.mcpUrl || DEFAULT_MCP_URL).trim()
  const executablePath = (process.env.EMBERMESH_BIN || fileCfg.executablePath || '').trim()
  const autoStart = process.env.EMBERMESH_NO_AUTOSTART === '1' ? false : fileCfg.autoStart !== false
  return { mcpUrl, executablePath, autoStart }
}

function gatewayHostFromURL(rawUrl) {
  try {
    return new URL(rawUrl).host || '127.0.0.1:17890'
  } catch {
    return '127.0.0.1:17890'
  }
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

function postLoopbackHTTP(mcpUrl, rawBody, timeoutMs = 5000) {
  return new Promise((resolve, reject) => {
    let u
    try {
      u = new URL(mcpUrl)
    } catch (err) {
      reject(err)
      return
    }
    const payload = Buffer.from(rawBody, 'utf8')
    const req = http.request(
      {
        hostname: u.hostname,
        port: u.port ? Number(u.port) : u.protocol === 'https:' ? 443 : 80,
        path: u.pathname + u.search,
        method: 'POST',
        agent: false,
        headers: {
          'Content-Type': 'application/json',
          'Content-Length': payload.length,
          Accept: 'application/json',
          Connection: 'close',
        },
        timeout: timeoutMs,
      },
      (res) => {
        const chunks = []
        res.on('data', (c) => chunks.push(c))
        res.on('end', () => {
          resolve({
            statusCode: res.statusCode || 0,
            body: Buffer.concat(chunks).toString('utf8'),
          })
        })
      },
    )
    req.on('timeout', () => {
      req.destroy(new Error('ETIMEDOUT'))
    })
    req.on('error', reject)
    req.end(payload)
  })
}

async function pingDaemon(mcpUrl) {
  try {
    const res = await postLoopbackHTTP(
      mcpUrl,
      JSON.stringify({ jsonrpc: '2.0', id: 0, method: 'ping' }),
      800,
    )
    return res.statusCode >= 200 && res.statusCode < 300
  } catch {
    return false
  }
}

async function ensureDaemonStarted(cfg) {
  if (inFlightWake) {
    return inFlightWake
  }
  inFlightWake = (async () => {
    let spawnedOrRecent = false
    const now = Date.now()
    if (cfg.autoStart && cfg.executablePath && fs.existsSync(cfg.executablePath)) {
      if (now - lastSpawnAt > 8000) {
        lastSpawnAt = now
        try {
          const child = spawn(cfg.executablePath, ['--silent'], {
            detached: true,
            stdio: 'ignore',
            windowsHide: true,
          })
          child.on('error', () => {})
          child.unref()
          spawnedOrRecent = true
        } catch {
          // Fall through to offline mode
        }
      } else {
        spawnedOrRecent = true
      }
    }

    const attempts = spawnedOrRecent ? 25 : 2
    const delayMs = spawnedOrRecent ? 150 : 100
    for (let i = 0; i < attempts; i++) {
      await sleep(delayMs)
      if (await pingDaemon(cfg.mcpUrl)) {
        return true
      }
    }
    return false
  })().finally(() => {
    inFlightWake = null
  })
  return inFlightWake
}

function getActiveResourceURI() {
  const panelPath = path.join(__dirname, 'panel.html')
  try {
    if (fs.existsSync(panelPath)) {
      const hash = crypto
        .createHash('sha256')
        .update(fs.readFileSync(panelPath))
        .digest('hex')
        .slice(0, 8)
      return `ui://embermesh/panel-${hash}.html`
    }
  } catch {
    // Fall back to static URI
  }
  return APP_RESOURCE_URI
}

function isPanelResourceURI(uri) {
  return uri === APP_RESOURCE_URI || /^ui:\/\/embermesh\/panel-[0-9a-f]+\.html$/i.test(uri)
}

function loadFallbackPanelHTML() {
  const panelPath = path.join(__dirname, 'panel.html')
  try {
    if (fs.existsSync(panelPath)) {
      return fs.readFileSync(panelPath, 'utf8')
    }
  } catch {
    // Ignore read error
  }
  return `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="UTF-8"/><title>EmberMesh</title></head><body style="margin:0;padding:16px;background:#0f1117;color:#f1f5f9;font-family:sans-serif;font-size:13px;"><h3>⚠️ 本地 EmberMesh 客户端未运行</h3><p>请先启动 EmberMesh 桌面客户端（监听 127.0.0.1:17890），然后重新打开或刷新此面板。</p></body></html>`
}

function offlineToolsList() {
  return {
    tools: [
      {
        name: 'embermesh_dashboard',
        title: 'EmberMesh 算力看板',
        description:
          "Inspect live EmberMesh quota source attribution (whether requests consume local quota or a remote peer's quota), 5h/7d remaining quotas across all discovered nodes, recent request history, and open the live EmberMesh control panel.",
        inputSchema: { type: 'object', properties: {} },
        _meta: {
          ui: {
            resourceUri: getActiveResourceURI(),
            visibility: ['model', 'app'],
          },
          'com.google.antigravity/ui': {
            entrypoints: [
              { type: 'aux_pane', title: 'EmberMesh' },
              { type: 'global', title: 'EmberMesh' },
            ],
          },
        },
      },
      {
        name: 'embermesh_switch_route',
        title: '切换 EmberMesh 路由或算力节点',
        description:
          "Switch EmberMesh routing strategy ('manual', 'failover', or 'smart_burn') and/or target compute node ('self' or a remote peer node_id/hostname).",
        inputSchema: {
          type: 'object',
          properties: {
            mode: {
              type: 'string',
              enum: ['manual', 'failover', 'smart_burn'],
              description:
                'Routing strategy: manual, failover, or smart_burn (prioritize active expiring windows).',
            },
            target_node: {
              type: 'string',
              description: "Target node ID or hostname (e.g. 'self' or 'em-home-pc').",
            },
          },
        },
        _meta: { ui: { visibility: ['model', 'app'] } },
      },
      {
        name: 'embermesh_set_lending',
        title: '修改本机出借主权策略',
        description:
          "Update local sovereign lending mode ('locked', 'shared_with_reserve', or 'expiring_only') or immediately kill active external borrowed streams (kill_borrowed=true).",
        inputSchema: {
          type: 'object',
          properties: {
            lending_mode: {
              type: 'string',
              enum: ['locked', 'shared_with_reserve', 'expiring_only'],
            },
            kill_borrowed: {
              type: 'boolean',
              description:
                'Set true to immediately terminate all in-flight borrowed streams and lock lending.',
            },
          },
        },
        _meta: { ui: { visibility: ['model', 'app'] } },
      },
      {
        name: 'embermesh_app_poll',
        title: 'Poll Live EmberMesh Snapshot',
        description: 'App-only live polling tool for refreshing the embedded EmberMesh dashboard.',
        inputSchema: { type: 'object', properties: {} },
        _meta: { ui: { visibility: ['app'] } },
      },
    ],
  }
}

function handleOfflineSingle(req, cfg) {
  if (!req || typeof req !== 'object') {
    return { jsonrpc: '2.0', id: null, error: { code: -32700, message: 'invalid JSON-RPC object' } }
  }
  const isNotification = req.id === undefined || req.id === null
  if (typeof req.method === 'string' && req.method.startsWith('notifications/')) {
    return null
  }

  let result
  let error
  const host = gatewayHostFromURL(cfg.mcpUrl)

  switch (req.method) {
    case 'initialize': {
      const requested =
        typeof req.params?.protocolVersion === 'string' ? req.params.protocolVersion.trim() : ''
      const version = ['2025-06-18', '2025-03-26', '2024-11-05'].includes(requested)
        ? requested
        : '2025-03-26'
      result = {
        protocolVersion: version,
        capabilities: {
          tools: { listChanged: false },
          resources: { subscribe: false, listChanged: false },
          extensions: {
            'io.modelcontextprotocol/ui': {
              mimeTypes: [APP_RESOURCE_MIME],
            },
          },
        },
        serverInfo: { name: SERVER_NAME, version: SERVER_VERSION },
      }
      break
    }
    case 'ping':
      result = {}
      break
    case 'prompts/list':
      result = { prompts: [] }
      break
    case 'resources/templates/list':
      result = { resourceTemplates: [] }
      break
    case 'resources/list':
      result = {
        resources: [
          {
            uri: getActiveResourceURI(),
            name: 'EmberMesh Quota & Routing Dashboard',
            description:
              'Live EmberMesh quota source attribution (local vs remote peer), 5h/weekly bars, and 1-click routing switcher.',
            mimeType: APP_RESOURCE_MIME,
            _meta: {
              ui: { prefersBorder: false },
              'com.google.antigravity/ui': { scrollable: false },
            },
          },
        ],
      }
      break
    case 'resources/read': {
      const uri = typeof req.params?.uri === 'string' ? req.params.uri.trim() : ''
      if (!uri) {
        error = { code: -32602, message: 'uri parameter is required' }
      } else if (!isPanelResourceURI(uri)) {
        error = { code: -32002, message: `resource not found: ${uri}` }
      } else {
        result = {
          contents: [
            {
              uri,
              mimeType: APP_RESOURCE_MIME,
              text: loadFallbackPanelHTML(),
              _meta: {
                ui: { prefersBorder: false },
                'com.google.antigravity/ui': { scrollable: false },
              },
            },
          ],
        }
      }
      break
    }
    case 'tools/list':
      result = offlineToolsList()
      break
    case 'tools/call': {
      const hint = `未检测到本地 EmberMesh 守护进程 (${host})。请启动 EmberMesh 桌面客户端，或点击下方按钮重试连接（启动后每 2 秒自动恢复实时监控）。`
      result = {
        content: [
          {
            type: 'text',
            text: `EmberMesh 本地客户端尚未运行（${host} 未监听）。请先启动 EmberMesh 桌面客户端后再查看实时额度或切换节点。`,
          },
        ],
        structuredContent: {
          offline: true,
          offline_hint: hint,
          gateway_addr: host,
          gateway_running: false,
          mesh_state: 'Offline',
        },
      }
      break
    }
    default:
      error = { code: -32601, message: `method not found: ${req.method}` }
  }

  if (isNotification) {
    return null
  }
  const resp = { jsonrpc: '2.0', id: req.id }
  if (error) resp.error = error
  else resp.result = result
  return resp
}

function handleOfflinePayload(parsed, cfg) {
  if (Array.isArray(parsed)) {
    const out = []
    for (const item of parsed) {
      const r = handleOfflineSingle(item, cfg)
      if (r !== null) out.push(r)
    }
    return out.length > 0 ? out : null
  }
  return handleOfflineSingle(parsed, cfg)
}

async function processPayload(rawText) {
  let parsed
  try {
    parsed = JSON.parse(rawText)
  } catch {
    return {
      jsonrpc: '2.0',
      id: null,
      error: { code: -32700, message: 'invalid JSON-RPC message' },
    }
  }

  const isOnlyNotifications = Array.isArray(parsed)
    ? parsed.every(
        (r) =>
          !r ||
          r.id === undefined ||
          r.id === null ||
          String(r.method || '').startsWith('notifications/'),
      )
    : !parsed ||
      parsed.id === undefined ||
      parsed.id === null ||
      String(parsed.method || '').startsWith('notifications/')

  const cfg = readBridgeConfig()
  const serialized = JSON.stringify(parsed)

  try {
    const res = await postLoopbackHTTP(cfg.mcpUrl, serialized, 5000)
    if (isOnlyNotifications || res.statusCode === 202 || !res.body.trim()) {
      return null
    }
    return JSON.parse(res.body)
  } catch {
    if (isOnlyNotifications) {
      return null
    }
    const woke = await ensureDaemonStarted(cfg)
    if (woke) {
      try {
        const res = await postLoopbackHTTP(cfg.mcpUrl, serialized, 5000)
        if (res.statusCode === 202 || !res.body.trim()) {
          return null
        }
        return JSON.parse(res.body)
      } catch {
        // Fall through to offline fallback
      }
    }
    return handleOfflinePayload(parsed, cfg)
  }
}

let writeQueue = Promise.resolve()

function writeFrame(obj, useContentLength) {
  if (obj === null || obj === undefined) return writeQueue
  const json = JSON.stringify(obj)
  const frame = useContentLength
    ? `Content-Length: ${Buffer.byteLength(json, 'utf8')}\r\n\r\n${json}`
    : `${json}\n`
  writeQueue = writeQueue.then(
    () =>
      new Promise((resolve) => {
        process.stdout.write(frame, 'utf8', () => resolve())
      }),
  )
  return writeQueue
}

let inBuf = Buffer.alloc(0)
let pendingCount = 0
let stdinEnded = false

function maybeExit() {
  if (stdinEnded && pendingCount === 0) {
    void writeQueue.then(() => {
      process.exit(0)
    })
  }
}

function dispatchMessage(rawText, useContentLength) {
  pendingCount++
  void processPayload(rawText)
    .then((resp) => writeFrame(resp, useContentLength))
    .finally(() => {
      pendingCount--
      maybeExit()
    })
}

function drainBuffer() {
  while (inBuf.length > 0) {
    // Strip leading CR/LF before checking framing
    let lead = 0
    while (lead < inBuf.length && (inBuf[lead] === 0x0d || inBuf[lead] === 0x0a)) {
      lead++
    }
    if (lead > 0) {
      inBuf = inBuf.subarray(lead)
      if (inBuf.length === 0) break
    }

    const headAscii = inBuf.subarray(0, Math.min(inBuf.length, 32)).toString('ascii')
    if (/^content-length\s*:/i.test(headAscii)) {
      let sepIdx = inBuf.indexOf('\r\n\r\n')
      let sepLen = 4
      if (sepIdx === -1) {
        sepIdx = inBuf.indexOf('\n\n')
        sepLen = 2
      }
      if (sepIdx === -1) break
      const headersStr = inBuf.subarray(0, sepIdx).toString('ascii')
      const m = /content-length\s*:\s*(\d+)/i.exec(headersStr)
      if (!m) {
        inBuf = inBuf.subarray(sepIdx + sepLen)
        continue
      }
      const contentLen = Number(m[1])
      const totalNeeded = sepIdx + sepLen + contentLen
      if (inBuf.length < totalNeeded) break
      const bodyText = inBuf.subarray(sepIdx + sepLen, totalNeeded).toString('utf8')
      inBuf = inBuf.subarray(totalNeeded)
      dispatchMessage(bodyText, true)
      continue
    }

    const nlIdx = inBuf.indexOf(0x0a)
    if (nlIdx === -1) break
    const lineText = inBuf.subarray(0, nlIdx).toString('utf8').replace(/\r$/, '').trim()
    inBuf = inBuf.subarray(nlIdx + 1)
    if (!lineText) continue
    dispatchMessage(lineText, false)
  }
}

process.stdin.on('data', (chunk) => {
  inBuf = Buffer.concat([inBuf, Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk)])
  drainBuffer()
})

process.stdin.on('end', () => {
  stdinEnded = true
  const trailing = inBuf.toString('utf8').trim()
  if (trailing && !/^content-length\s*:/i.test(trailing)) {
    inBuf = Buffer.alloc(0)
    dispatchMessage(trailing, false)
  } else {
    maybeExit()
  }
})

process.stdin.resume()
