import { $, el, div, span, dot, button, icon, call, toast, dismiss, render } from './ui.js'
import { drives, driveRow, progress, popover, shimLabel, live } from './drives.js'
import { settings, system } from './settings.js'
import { preflight } from './preflight.js'

const root = $('#app')
const params = new URLSearchParams(location.search)
const tray = params.get('view') === 'popover' || params.get('mode') === 'tray'
const scheme = matchMedia('(prefers-color-scheme: dark)')
function appearance() {
  const prefs = window.mygo.preferences
  const html = document.documentElement
  html.dataset.appearance = scheme.matches ? 'dark' : 'light'
  html.classList.toggle('contrast', prefs.highContrast)
  html.classList.toggle('opaque', prefs.reduceTransparency)
  html.classList.toggle('still', prefs.reduceMotion)
}
appearance()
scheme.addEventListener('change', appearance)
window.mygo.on('mygo:preferences', appearance)

const pages = {
  drives: ['磁盘', 'drive', '1', '磁盘详情'],
  preflight: ['文件名预检', 'file', '2', '文件名与目录预检'],
  system: ['系统与诊断', 'pulse', '3', '系统与诊断'],
  settings: ['设置', 'settings', ',', '设置'],
}
let snapshot, selected, unlockTarget, pending, refreshing, repeat, lastView
let page = 'drives'
const names = { mode: 'dir', text: '' }
const ui = { go, refresh, mutate, panel: 'env', demo: flag => mutate('SetDemo', flag) }
const sidebar = el('aside', 'v2-sidebar')
const header = el('header', 'v2-topbar')
const content = div('v2-content v2-scroll')
const notice = div('notice')
const warning = div('warning-slot')
let noticeTimer

function showProgress(ops) {
  clearTimeout(noticeTimer)
  const cli = ops.filter(o => o.source === 'cli').sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at))
  const op = cli.find(live) || cli[0]
  const remaining = op && Date.parse(op.updated_at) + 5000 - Date.now()
  const show = page === 'drives' && op && (live(op) || remaining > 0)
  render(notice, ...(show ? [progress(op)] : []))
  root.classList.toggle('progress', Boolean(show))
  // A terminal record stays in ops/ for 30 seconds and may generate no more events.
  if (show && !live(op)) noticeTimer = setTimeout(() => showProgress([]), remaining)
}

if (!tray) {
  const fold = button('折叠或展开侧边栏', () => {
    sidebar.inert = !sidebar.inert
    root.dataset.folded = sidebar.inert
    fold.setAttribute('aria-expanded', !sidebar.inert)
  }, 'icon-only', 'panel')
  fold.className = 'v2-fold-btn'
  root.className = 'v2-shell'
  root.replaceChildren(fold, sidebar, el('main', 'v2-main-card', header, warning, content, notice))
} else {
  document.documentElement.classList.add('tray')
}

function go(next, device) {
  if ($('dialog').open) return
  dismiss()
  if (next === 'refresh') return refresh()
  if (!Object.hasOwn(pages, next)) return
  page = next
  if (device) selected = device
  if (page !== 'drives' || selected !== unlockTarget) unlockTarget = null
  content.scrollTop = 0
  draw(true)
}
function draw(force = false) {
  const s = snapshot
  if (!s) return
  root.dataset.mode = s.demo ? 'demo' : 'live'
  root.setAttribute('aria-busy', Boolean(pending))
  if (tray) {
    render(root, popover(s, ui))
    return
  }
  // A tray command may arrive before the main window's refreshed drive list.
  // Keep the target until the user navigates away, even if the disk disappears.
  const current = s.drives.find(d => d.device === selected) || (!unlockTarget && s.drives[0])
  const missingTarget = unlockTarget && !current
  if (missingTarget && $('dialog[open] .unlock')) $('dialog').close()
  if (!missingTarget) selected = current?.device
  const list = div('v2-side-list-area v2-scroll', div('v2-side-group-head', span('', '外置磁盘'), span('v2-count-pill', s.drives.length)),
    div('v2-drive-list', ...s.drives.map(d => driveRow(d, selected === d.device && page === 'drives', id => go('drives', id))),
      !s.drives.length && span('v2-side-empty', '等待接入外置盘')))
  const nav = el('nav', 'v2-side-nav')
  for (const [key, [title, glyph, shortcut]] of Object.entries(pages)) {
    const btn = button(title, () => go(key), '', glyph)
    btn.className = 'v2-nav-row'
    btn.dataset.tab = key
    btn.setAttribute('aria-current', page === key ? 'page' : 'false')
    btn.append(el('kbd', '', `⌘${shortcut}`))
    nav.append(btn)
  }
  const lastScroll = sidebar.querySelector('.v2-side-list-area')?.scrollTop || 0
  const revealTarget = unlockTarget && current && (force || !sidebar.querySelector('.v2-drive-row[aria-current="page"]'))
  render(sidebar, div('v2-side-top', span('v2-brand', 'ntfsgo')), list, nav)
  list.scrollTop = lastScroll
  if (revealTarget) list.querySelector('.v2-drive-row[aria-current="page"]')?.scrollIntoView({ block: 'nearest' })
  const ops = s.ops || []
  const syncing = ops.some(o => live(o) && o.source === 'cli')
  const status = pending ? '正在处理…' : syncing ? 'CLI 同步中' : shimLabel(s)
  const controls = div('v2-topbar-right', span('v2-quiet-status', dot(pending || syncing ? 'info' : s.shim_status.state === 'managed' ? 'ok' : 'muted'), status),
    span('sync-clock', new Date(s.updated).toLocaleTimeString('zh-CN', { hour12: false })), button('重新扫描', refresh, 'ghost sm icon-only', 'refresh'))
  if (s.demo) {
    controls.prepend(button(syncing ? '停止模拟' : '模拟 CLI', () => mutate('DemoSync', !syncing), 'tertiary sm', 'terminal'),
      s.pinned ? span('demo', '演示') : button('退出演示', () => ui.demo(false), 'ghost sm'))
  }
  header.replaceChildren(span('v2-topbar-title', page === 'drives' && !current ? '外置磁盘' : pages[page][3]), controls)
  warning.replaceChildren()
  if (s.fault) warning.append(div('caution-strip', icon('warning'), s.fault))
  showProgress(ops)
  const key = JSON.stringify([page, s.demo, page === 'settings' ? [s.config, s.shim_status, s.audit, s.ds_store_network_disabled] : page === 'preflight' ? [] :
    [selected, s.drives, s.security, s.diagnose, ops, page === 'system' && s.ds_store_network_disabled]])
  if (force || key !== lastView) {
    dismiss()
    lastView = key
    const scroll = content.scrollTop
    const view = { drives: () => missingTarget ? div('caution-strip', icon('warning'), `未找到目标磁盘 ${unlockTarget}，请检查连接并重新扫描。`) : drives(s, current, ui), system: () => system(s, ui), settings: () => settings(s, ui), preflight: () => preflight(names) }
    render(content, view[page]())
    content.scrollTop = scroll
  }
}

async function refresh() {
  if (refreshing) { repeat = true; return refreshing }
  refreshing = (async () => {
    do {
      repeat = false
      try {
        snapshot = await call('Refresh')
        draw()
      } catch (e) { toast(e.message, true) }
    } while (repeat)
  })()
  try { await refreshing } finally { refreshing = null }
}

async function mutate(method, ...args) {
  if (pending) throw new Error('操作正在进行，请稍后再试。')
  pending = method
  root.setAttribute('aria-busy', 'true')
  let result
  try {
    result = await call(method, ...args)
  } finally {
    args.length = 0
    pending = null
    await refresh()
    root.setAttribute('aria-busy', 'false')
  }
  if (result?.message && result.code !== 'ERR_SHIM_CONFLICT') toast(result.message)
  return result
}
window.mygo.on('command', ({ tab, device }) => {
  if (device && tab === 'drives') {
    if ($('dialog').open) $('dialog').close()
    if (sidebar.inert) $('.v2-fold-btn').click()
    unlockTarget = device
  }
  go(tab, device)
  if (unlockTarget) refresh()
})
window.mygo.on('refresh', refresh)
window.mygo.on('state-hint', refresh)
document.addEventListener('visibilitychange', () => {
  if (document.hidden) {
    dismiss()
    if ($('dialog').open) $('dialog').close()
  }
})
window.addEventListener('keydown', e => {
  if (e.isComposing) return
  if (tray && e.key === 'Escape') { e.preventDefault(); call('HidePopover'); return }
  if (!e.metaKey || e.altKey || e.ctrlKey || e.shiftKey) return
  const key = e.key.toLowerCase()
  const next = Object.keys(pages).find(k => pages[k][2] === key)
  if (!next && !['r', 'w', 'q'].includes(key)) return
  e.preventDefault()
  if (next) return tray ? call('OpenMainWindow', next, '') : go(next)
  if (key === 'r') refresh()
  if (key === 'w') tray ? call('HidePopover') : window.mygo.window.close()
  if (key === 'q') call('QuitApp')
})
refresh()
