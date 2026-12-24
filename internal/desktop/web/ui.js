import { hardwareSVG, miniDriveSVG, createCurveLoader } from './graphics.js'

export const call = (method, ...args) => window.mygo.call(`Desktop.${method}`, ...args)
export const $ = selector => document.querySelector(selector)

// Strings, including all system-provided values, are always text nodes.
export function el(tag, cls, ...children) {
  const node = document.createElement(tag)
  if (cls) node.className = cls
  node.append(...children.filter(value => value !== null && value !== undefined && value !== false))
  return node
}
export const div = (cls, ...children) => el('div', cls, ...children)
export const span = (cls, ...children) => el('span', cls, ...children)
export const dot = color => el('i', `v2-dot ${color}`)
export function clip(text, cls = '') {
  const node = span(`clip ${cls}`, text)
  node.title = text
  return node
}

const paths = {
  drive: 'M3 14l3-10h12l3 10v5a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1zM3 14h18M6 17h4m7 0h1',
  folder: 'M3 18V5a1 1 0 0 1 1-1h5l3 3h7a1 1 0 0 1 1 1v2M3 19l3-8h16l-3 8z',
  file: 'M5 2h9l5 5v15H5zM14 2v6h5M8 14l3 3 5-5',
  pulse: 'M2 12h5l3-9 4 18 3-9h5',
  settings: 'M10 2h4l1 3 3-1 3 3-1 3 2 1v3l-3 1 1 3-3 3-3-1-1 2h-3l-1-3-3 1-3-3 1-3-2-1v-3l3-1-1-3 3-3 3 1zM15.5 12a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0',
  panel: 'M4 4h16q1 0 1 1v14q0 1-1 1H4q-1 0-1-1V5q0-1 1-1zM9 4v16',
  refresh: 'M20 9a8.5 8.5 0 1 0 0 6M20 3v6h-6',
  eject: 'M3 15l9-10 9 10zM3 19h18',
  more: 'M5 11a1 1 0 1 0 0 2 1 1 0 1 0 0-2M12 11a1 1 0 1 0 0 2 1 1 0 1 0 0-2M19 11a1 1 0 1 0 0 2 1 1 0 1 0 0-2',
  lock: 'M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3M12 14v2',
  shield: 'M12 2l8 3v6q0 7-8 11-8-4-8-11V5zM8 11l3 3 5-5',
  copy: 'M8 8h12v13H8zM4 16V3h11',
  terminal: 'M4 5l7 7-7 7m9 0h7',
  info: 'M22 12a10 10 0 1 1-20 0 10 10 0 1 1 20 0M12 11v5m0-9v.3',
  warning: 'M12 3l10 17H2zM12 9v4m0 3v.3',
  check: 'M4 12l6 6L21 6', close: 'M6 6l12 12M18 6L6 18',
  window: 'M13 4h7v7m0-7L10 14m-1-9H4v15h15v-5',
  power: 'M12 2v10m-5-7a9 9 0 1 0 10 0',
}
export function icon(name, size = 15) {
  const ns = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(ns, 'svg')
  for (const [k, v] of Object.entries({ width: size, height: size, viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor',
    'stroke-width': 1.8, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': true })) svg.setAttribute(k, v)
  const path = document.createElementNS(ns, 'path')
  path.setAttribute('d', paths[name])
  svg.append(path)
  return svg
}

export function diskArt(access, mini = false, empty = false) {
  // The only parsed markup is local artwork. Its input is a closed lamp state.
  const state = ['rw', 'ro', 'sync'].includes(access) ? access : 'off'
  const template = document.createElement('template')
  template.innerHTML = mini ? miniDriveSVG(state) : hardwareSVG(state, { unplugged: empty, muted: empty })
  return template.content.firstElementChild
}

export function loader(op, size = 28) {
  const canvas = el('canvas')
  canvas.dataset.size = size
  canvas.dataset.curve = ({ probing: 'thinking', securing: 'waiting', done: 'done', failed: 'error' })[op.phase] || 'working'
  canvas.dataset.job = op.op_id
  canvas.setAttribute('aria-hidden', 'true')
  return canvas
}

// Preserve motion across phase updates, even when the surrounding view changes.
export function render(root, ...nodes) {
  const old = Array.from(root.querySelectorAll('canvas[data-job]'))
  root.replaceChildren(...nodes)
  for (const canvas of root.querySelectorAll('canvas[data-job]')) {
    const index = old.findIndex(c => c.dataset.job === canvas.dataset.job && c.dataset.size === canvas.dataset.size)
    if (index < 0) canvas.loader = createCurveLoader(canvas, canvas.dataset.curve)
    else {
      const [prior] = old.splice(index, 1)
      const nextState = canvas.dataset.curve
      canvas.replaceWith(prior)
      prior.dataset.curve = nextState
      prior.loader.setState(nextState)
    }
  }
}

let toastTimer
export function toast(message, error = false) {
  const box = $('.v2-toast')
  box.classList.toggle('error', error)
  box.replaceChildren(span('v2-toast-tile', icon(error ? 'warning' : 'check')), clip(message))
  box.classList.add('show')
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => box.classList.remove('show'), error ? 5200 : 2300)
}

export function button(label, fn, cls = 'secondary', glyph, disabled = false) {
  const btn = el('button', `kbtn ${cls}`)
  btn.type = 'button'
  btn.disabled = disabled
  btn.title = label
  btn.setAttribute('aria-label', label)
  if (glyph) btn.append(icon(glyph))
  if (!cls.includes('icon-only')) btn.append(label)
  btn.addEventListener('click', async () => {
    if (btn.disabled || btn.ariaBusy === 'true') return
    const width = btn.offsetWidth
    try {
      const task = fn(btn)
      if (!task?.then) return
      btn.style.width = `${width}px`
      btn.setAttribute('aria-busy', 'true')
      await task
    } catch (e) {
      toast(e.message, true)
    } finally {
      btn.removeAttribute('aria-busy')
      btn.style.removeProperty('width')
    }
  })
  return btn
}
export const copy = async text => toast(await call('CopyText', text))
export const clock = t => new Date(t).toLocaleTimeString('zh-CN', { hour12: false })
export const tag = (name, tone = 'info') => span(`v2-tag ${tone}`, name)
export const fact = (label, value) => div('v2-fact', span('v2-fact-label', label), clip(value || '未知', 'v2-fact-val selectable'))

export function segmented(items, selected, onChange) {
  const group = div('v2-segmented', span('v2-seg-thumb'))
  function set(value) {
    for (const btn of group.querySelectorAll('button')) btn.setAttribute('aria-pressed', btn.value === value)
  }
  for (const [key, title] of items) {
    const btn = button(title, async () => {
      const last = group.querySelector('[aria-pressed=true]').value
      if (last === key) return
      set(key)
      try { await onChange(key) } catch (e) { set(last); throw e }
    })
    btn.className = 'v2-seg-btn'
    btn.value = key
    group.append(btn)
  }
  set(selected)
  return group
}

let floating, anchor
export function dismiss() {
  if (!floating) return
  floating.remove()
  floating = null
  anchor.setAttribute('aria-expanded', 'false')
  anchor.focus({ preventScroll: true })
}
function float(btn, node) {
  dismiss()
  anchor = btn
  floating = node
  btn.setAttribute('aria-expanded', 'true')
  document.body.append(node)
  const r = btn.getBoundingClientRect()
  node.style.left = `${Math.max(10, Math.min(innerWidth - node.offsetWidth - 10, r.right - node.offsetWidth))}px`
  node.style.top = `${Math.max(8, r.bottom + node.offsetHeight + 16 < innerHeight ? r.bottom + 8 : r.top - node.offsetHeight - 8)}px`
  node.querySelector('button')?.focus({ preventScroll: true })
}
export function menu(btn, entries) {
  const items = entries.map(([label, glyph, handler]) => {
    const item = button(label, () => { dismiss(); return handler(btn) }, '', glyph)
    item.className = 'v2-menu-item'
    return item
  })
  float(btn, div('v2-menu', ...items))
}
export function confirmAt(btn, title, description, accept, fn, option) {
  const check = el('input')
  check.type = 'checkbox'
  float(btn, div('v2-popconfirm', div('v2-popconfirm-head', span('pop-icon-danger', icon('warning')),
    div('', el('b', '', title), el('p', '', description))), option && el('label', '', check, option),
    div('v2-popconfirm-foot', button('取消', dismiss, 'ghost sm'),
      button(accept, () => { dismiss(); return fn(check.checked) }, 'secondary sm danger-ink'))))
}

export function dialog(title, description, content, accept, fn, input) {
  const box = $('dialog')
  const cancel = button('取消', () => box.close(), 'secondary')
  const ok = button(accept, () => {
    const key = input?.value || ''
    if (input && !key) { input.focus(); return }
    if (input) input.value = ''
    box.close()
    return fn(key)
  }, 'primary')
  const heading = el('h1', '', title)
  heading.id = 'dialog-title'
  box.replaceChildren(div('v2-dialog', div('v2-dialog-head', span('v2-dialog-icon caution', icon(input ? 'lock' : 'warning', 20)),
    div('', heading, el('p', '', description))), div('v2-dialog-body', content, input),
    div('v2-dialog-foot', span('foot-note-sm', icon('shield'), '需系统授权'), div('dlg-btns', cancel, ok))))
  box.onclose = () => {
    if (input) input.value = ''
    box.replaceChildren()
    box.onclose = null
  }
  box.showModal()
  if (input) {
    input.focus()
    input.onkeydown = e => { if (e.key === 'Enter' && !e.isComposing) ok.click() }
  } else cancel.focus()
}

document.addEventListener('pointerdown', e => {
  if (floating && !floating.contains(e.target)) dismiss()
}, true)
document.addEventListener('keydown', e => {
  if (e.key === 'Escape' && floating) { e.preventDefault(); dismiss() }
})
window.addEventListener('resize', dismiss)
window.addEventListener('blur', dismiss)
