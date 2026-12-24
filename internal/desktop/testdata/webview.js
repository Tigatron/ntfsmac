const finish = message => window.webkit.messageHandlers.result.postMessage(message)
const check = (ok, message) => { if (!ok) throw new Error(message) }
const events = {}
const calls = []
let copied
const locked = { device: 'disk82s1', name: '保险箱', format: 'BitLocker', access: 'locked', actions: ['mountReadOnly'] }
const snapshot = { drives: [{ ...locked, device: 'disk81s1', name: '另一块盘' }], updated: Date.now(),
  shim_status: { state: 'missing' }, config: { auto_open_finder: false, default_fs_driver: 'ntfs-3g' },
  ds_store_network_disabled: false, diagnose: {}, security: {}, ops: [] }
window.mygo = {
  preferences: {}, on: (name, handler) => { events[name] = handler },
  call: async (method, ...args) => {
    if (method === 'Desktop.Refresh') return structuredClone(snapshot)
    if (method === 'Desktop.OpenMainWindow') { calls.push(args); return }
    if (method === 'Desktop.UpdateConfig' && args[0] === 'auto_open_finder') {
      snapshot.config.auto_open_finder = args[1] === 'true'
      return structuredClone(snapshot.config)
    }
    if (method === 'Desktop.SetDSStoreNetworkDisabled') {
      check(typeof args[0] === 'boolean', 'network policy requires a boolean')
      snapshot.ds_store_network_disabled = args[0]
      return { message: '已模拟更新网络卷偏好' }
    }
    if (method === 'Desktop.CopyText') { copied = args[0]; return '模拟复制' }
    throw new Error('unexpected native call ' + method)
  },
}
window.addEventListener('error', e => finish(e.message))
window.addEventListener('load', () => testDesktop().then(finish, e => finish(`${e.message}\n${e.stack}`)))

async function testTray() {
  snapshot.drives.push(locked)
  await events.refresh()
  const tray = document.querySelector('.pop-shell')
  for (const name of ['打开工作台', '设置', '前往解锁']) {
    const buttons = tray.querySelectorAll(`button[aria-label="${name}"]`)
    buttons[buttons.length - 1].click()
  }
  check(JSON.stringify(calls) === JSON.stringify([['drives', ''], ['settings', ''], ['drives', locked.device]]), 'tray target')
  const [tab, device] = calls.at(-1)
  for (const key of ['1', '2', '3', ',']) window.dispatchEvent(new KeyboardEvent('keydown', { metaKey: true, key }))
  check(JSON.stringify(calls.slice(3)) === JSON.stringify([['drives', ''], ['preflight', ''], ['system', ''], ['settings', '']]), 'shortcut target')
  return { tab, device }
}

async function testDesktop() {
  const params = new URLSearchParams(location.search)
  if (params.get('view') === 'popover') return testTray()
  const { preflight } = await import('mygo://localhost/preflight.js')
  const $ = selector => document.querySelector(selector)
  const tab = params.get('tab'), device = params.get('device')
  await events.refresh()
  events.command({ tab: 'settings', device: '' })
  const finder = () => $('[role="switch"][aria-label="挂载后自动在访达中打开"]')
  const stores = () => $('[role="switch"][aria-label="禁止访达在网络卷写入 .DS_Store"]')
  check(finder().getAttribute('aria-checked') === 'false' && stores().getAttribute('aria-checked') === 'false', 'unexpected switch defaults')
  finder().click()
  await events.refresh()
  check(snapshot.config.auto_open_finder && finder().getAttribute('aria-checked') === 'true', 'Finder toggle not saved')
  stores().click()
  await new Promise(resolve => setTimeout(resolve, 0))
  check(snapshot.ds_store_network_disabled && stores().getAttribute('aria-checked') === 'true', 'network store toggle not refreshed')
  events.command({ tab: 'system', device: '' })
  const policy = [...document.querySelectorAll('.set-row')].find(r => r.textContent.includes('网络卷 .DS_Store 抑制'))
  check(policy?.textContent.includes('已开启') && !policy.querySelector('button'), 'network policy is not read-only')
  snapshot.ds_store_network_disabled = false
  await events.refresh()
  check($('.v2-content').textContent.includes('未开启'), 'stale network store diagnosis')
  events.command({ tab: 'settings', device: '' })
  check(stores().getAttribute('aria-checked') === 'false', 'stale network store switch')
  $('.v2-fold-btn').click()
  const checkMissing = () => {
    check(!$('.v2-drive-row[aria-current="page"]') && !$('.v2-actions'), 'fell back to another disk')
    check($('.v2-content .caution-strip').textContent.includes(device), 'missing target not identified')
  }
  events.command({ tab, device })
  await events.refresh()
  checkMissing()
  snapshot.drives.push(locked)
  await events.refresh()
  check(!$('.v2-sidebar').inert && $('.v2-drive-row[aria-current="page"]').title === locked.name, 'wrong selected disk after refresh')
  $('.v2-actions button[aria-label="只读挂载"]').click()
  check($('dialog').open && $('dialog').textContent.includes(locked.device), 'wrong unlock dialog')
  snapshot.drives.pop()
  await events.refresh()
  checkMissing()
  check(!$('dialog').open, 'unlock dialog left open for missing disk')
  $('.v2-drive-row').click()
  check($('.v2-drive-row[aria-current="page"]').title === snapshot.drives[0].name, 'cannot explicitly change disks')
  snapshot.drives.push(locked)

  for (const [action, steps] of Object.entries({
    mount: [['probing', '探测设备', 'thinking'], ['booting_vm', '启动 microVM', 'working'], ['done', '完成', 'done']],
    unmount: [['unmounting', '安全卸载', 'working'], ['failed', '失败', 'error']],
  })) {
    let canvas, animation
    for (const [phase, label, curve] of steps) {
      snapshot.ops = [{ source: 'cli', device: locked.device, op_id: action, action, phase, updated_at: new Date().toISOString() }]
      await events.refresh()
      const current = $('.notice canvas')
      if (!canvas) {
        const change = current.loader.setState
        current.loader.setState = next => { animation = next; change(next) }
      } else {
        check(canvas === current && animation === curve, 'animation state not updated at ' + phase)
      }
      check(current.dataset.curve === curve, 'stale loader at ' + phase)
      check($('.v2-notif-sub').textContent === label && !$('.v2-notif-bar'), `invented progress at ${phase}`)
      canvas = current
    }
  }

  events.command({ tab: 'preflight', device: '' })
  for (const [name, tags, warning] of [
    ['original', ['原名同前缀 2'], '原文存在同前缀高风险，请先在能显示完整原名的环境备份核对，勿在可疑挂载中直接操作；当前修正预览已消除同前缀碰撞'],
    ['preview', ['预览同前缀 2'], '修正预览新引入了同前缀碰撞，请勿直接依赖该预览改名或写入 NFS 挂载'],
    ['both', ['原名同前缀 2', '预览同前缀 2'], '原文与修正预览均存在同前缀碰撞，请先在能显示完整原名的环境备份核对，勿直接依赖该预览改名或写入 NFS 挂载'],
    ['safe', [], null],
  ]) {
    $('.v2-content').replaceChildren(preflight({ mode: 'paste', text: '', paste: reports[name] }))
    const actual = [...document.querySelectorAll('.metric-group .danger')].map(el => el.textContent)
    check(JSON.stringify(actual) === JSON.stringify(tags), `${name} summary: ${actual}`)
    const counts = [...document.querySelectorAll('.metric-group .v2-tag')].map(el => el.textContent)
    check(counts[0] === '原名同前缀 ' + reports[name].nfs_prefix_rows &&
      counts[1] === '预览同前缀 ' + reports[name].nfs_preview_prefix_rows, 'missing counts on ' + name)
    const alert = $('.preview-risk [role=alert]')
    const hint = $('details .rule-hint')
    const button = $('button[aria-label="复制修正预览"]')
    const box = $('.preview-risk')
    if (warning === null) {
      check(!box && !alert && !hint && !button.hasAttribute('aria-describedby'), 'warning on safe input')
    } else {
      check(alert?.textContent === warning, `${name} banner: ${alert?.textContent}`)
      check(hint?.textContent === warning, `${name} preview: ${hint?.textContent}`)
      check(box.contains(button) && button.getAttribute('aria-describedby') === alert.id, `${name} copy warning`)
      check(!$('.metric-group .ok'), 'misleading all-clear')
    }
    copied = undefined
    button.click()
    check(copied === reports[name].preview && $('.preview').value === copied, `${name} preview differs from Go`)
    if (!box) continue
    check(box.scrollWidth <= box.clientWidth && alert.scrollHeight <= alert.clientHeight &&
      box.getBoundingClientRect().bottom <= innerHeight && $('.issue-table').clientHeight > 0, 'clipped risk details')
    if (name === 'preview') {
      check($('.issue-row .risk').textContent === '预览同前缀', 'wrong row risk')
      const suggestion = $('.issue-row .fix-chip')
      check(suggestion.textContent.startsWith('高危预览') && getComputedStyle(suggestion).color === getComputedStyle(alert).color, 'unsafe green suggestion')
    }
  }
  return 'PASS'
}
