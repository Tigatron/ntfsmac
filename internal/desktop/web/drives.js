import { el, div, span, dot, clip, button, icon, tag, fact, call, copy, loader, diskArt, menu, confirmAt, dialog } from './ui.js'

export const phases = { probing: '探测设备', booting_vm: '启动 microVM', mounting_nfs: '挂载 NFS', securing: '核验网络隔离', unmounting: '安全卸载', done: '完成', failed: '失败' }
export const live = op => op && !['done', 'failed'].includes(op.phase)
export const shimLabel = s => ({ managed: 'CLI 已托管', stale: 'CLI 待修复', conflict: 'CLI 入口冲突', missing: '未安装 CLI' })[s.shim_status.state]
const can = (d, action) => d.actions.includes(action)
const status = d => live(d.active_op) ? phases[d.active_op.phase] : d.dirty ? '只读 · 脏卷保护' :
  ({ rw: '可读写', ro: d.managed ? '只读' : '系统只读', off: '未挂载', locked: '待解锁', unknown: '状态未核实' })[d.access]
const tone = d => live(d.active_op) ? 'info' : ({ rw: 'ok', ro: 'caution', locked: 'caution' })[d.access] || 'muted'
const size = n => n ? new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 }).format(n / (n >= 1e12 ? 1e12 : 1e9)) + (n >= 1e12 ? ' TB' : ' GB') : '0 B'
const title = d => d.name || d.device
const source = op => op.source === 'cli' ? 'CLI' : '工作台'

function meter(pct, mini, caution) {
  const fill = el(mini ? 'i' : 'div', mini ? '' : `v2-meter-fill ${caution ? 'caution' : ''}`)
  fill.style.width = `${pct}%`
  return div(mini ? 'vol-mini-bar' : 'v2-meter', fill)
}
function capacity(d, mini = false) {
  const total = d.bytes ? size(d.bytes) : '未知'
  if (!d.has_free || !d.bytes) return mini ? div('vol-meter-row', `总容量 ${total}`) : div('unknown-cap',
    div('', el('b', '', '卷总容量'), span('', '尚未取得可用空间。')), el('strong', '', total))
  const used = d.bytes - d.free
  const pct = (100 * used / d.bytes).toFixed(1)
  const bar = meter(pct, mini, d.access === 'ro')
  return mini ? div('vol-meter-row', bar, `${size(d.free)} 可用 · 共 ${total}`) : div('v2-cap',
    div('v2-cap-head', el('h2', '', '存储空间'), span('', `共 ${total}`)), bar,
    div('v2-cap-legend', span('', '已用', el('strong', '', size(used))), span('', '可用', el('strong', '', size(d.free))), span('end', `${pct}%`)))
}

export function driveRow(d, selected, select) {
  const op = live(d.active_op) && d.active_op
  const row = button(title(d), () => select(d.device))
  row.className = 'v2-drive-row'
  row.setAttribute('aria-current', selected ? 'page' : 'false')
  row.replaceChildren(op ? loader(op, 30) : diskArt(d.access, true), span('v2-drive-text',
    span('v2-drive-name-line', clip(title(d), 'v2-drive-name'), op && tag(source(op))),
    span('v2-drive-sub', `${d.format} · ${status(d)}`)))
  return row
}

export function progress(op) {
  const action = op.action === 'unmount' ? '卸载' : op.mode === 'read-only' ? '只读挂载' : '读写挂载'
  const line = `${phases[op.phase]}${op.pid ? ` · PID ${op.pid}` : ''}`
  return div('v2-notif-card', div('v2-notif-top', loader(op, 34), div('v2-notif-copy',
    div('v2-notif-title-row', el('b', '', `${source(op)} ${action} ${op.device}`)), div('v2-notif-sub', line))))
}

function empty(s, ui) {
  return div('empty-wrap', div('empty-stage', diskArt('off', false, true), el('h1', '', '接入 NTFS 或 ext4 外置磁盘'),
    el('p', '', '接入后会自动识别分区、显示可用空间，并同步终端发起的挂载操作。'),
    div('empty-actions', button('重新扫描外置盘', ui.refresh, 'primary', 'refresh'),
      button('加载示例磁盘', () => ui.demo(true), 'secondary', 'drive'))),
    div('empty-health', clip(`${s.diagnose.runtime_exists ? '运行时就绪' : '未部署运行时'} · ${s.diagnose.helper === 'available' ? '助手可用' : '助手不可用'} · ${shimLabel(s)}`),
      button('查看诊断', () => ui.go('system'), 'text-link sm')))
}

function controls(d, ui) {
  const act = (action, key = '') => ui.mutate('Act', d.device, d.token, action, key)
  function mount(btn, action) {
    const write = ['mount', 'remountReadWrite'].includes(action)
    const accept = write ? '确认读写挂载' : '确认只读挂载'
    const proceed = () => {
      if (d.format !== 'BitLocker') return act(action)
      const input = el('input', 'unlock')
      input.type = 'password'
      input.autocomplete = 'off'
      input.spellcheck = false
      input.placeholder = 'BitLocker 密码或恢复密钥'
      input.setAttribute('aria-label', input.placeholder)
      dialog('解锁 BitLocker 卷', `${title(d)} · ${d.device}`, '凭据仅用于本次挂载，不会保存在设置或操作记录中。', accept, key => act(action, key), input)
    }
    if (d.managed || write) {
      const risk = d.access === 'ro' && write ? '若 Windows 尚未完全关机，写入可能导致数据丢失。脏卷仍可能保持只读。' : '请先关闭正在使用此卷的文件。'
      confirmAt(btn, `${write ? '读写' : '只读'}挂载 ${d.device}？`, `${risk}${d.managed ? '将先卸载，再单独授权挂载。' : ''}`, accept, proceed)
    } else return proceed()
  }
  const reveal = button('在访达中打开', () => act('reveal'), 'primary', 'folder', !can(d, 'reveal'))
  const eject = button('安全卸载', () => act('unmount'), 'secondary', 'eject', !d.managed || !can(d, 'unmount'))
  const more = button('更多磁盘操作', btn => {
    const entries = []
    if (can(d, 'remountReadOnly')) entries.push(['切换为只读挂载…', 'lock', b => mount(b, 'remountReadOnly')])
    if (can(d, 'remountReadWrite')) entries.push(['尝试读写重挂…', 'drive', b => mount(b, 'remountReadWrite')])
    if (can(d, 'reveal')) entries.push(['在访达中打开', 'folder', () => act('reveal')])
    entries.push(['文件名预检', 'file', () => ui.go('preflight')])
    if (d.managed) entries.push(['复制 CLI 卸载命令', 'terminal', () => copy(`ntfsgo unmount ${d.device} --json`)])
    menu(btn, entries)
  }, 'tertiary icon-only', 'more')
  if (live(d.active_op)) return div('v2-actions', loader(d.active_op), `${source(d.active_op)} · ${status(d)}…`)
  if (d.managed) return div('v2-actions', reveal, eject, more, d.dirty && can(d, 'remountReadWrite') &&
    button('尝试读写重挂…', b => mount(b, 'remountReadWrite'), 'secondary caution-ink'))
  if (d.access === 'rw' || (d.access === 'ro' && d.format !== 'NTFS')) return div('v2-actions', reveal, more)
  return div('v2-actions', button('只读挂载', b => mount(b, 'mountReadOnly'), 'primary', 'lock', !can(d, 'mountReadOnly')),
    button('读写挂载…', b => mount(b, 'mount'), 'secondary', 'drive', !can(d, 'mount')),
    can(d, 'reveal') ? button('在访达中打开', () => act('reveal'), 'tertiary icon-only', 'folder') : more)
}

export function drives(s, d, ui) {
  if (!d) return empty(s, ui)
  const sec = s.security[d.device]
  const protectedLink = sec?.overall === 'enforced'
  const hint = d.managed ? protectedLink ? '网络隔离与 PF 已启用' : '网络隔离尚未核实' : d.access === 'ro' ? 'macOS 原生只读' : '尚未托管'
  const message = d.managed ? '关闭主窗口后，仍可从菜单栏打开或安全卸载受管卷。' : d.protected ? '介质已写保护，仅允许只读访问。' :
    d.access === 'ro' ? '选择挂载模式后，由 NTFSGo 接管此卷。只有受管卷才能在这里安全卸载。' :
      d.actions.length ? '挂载需要系统授权。请核对设备和访问模式。' : '无法核实目标或挂载状态，请检查连接后重新扫描。'
  return div('wb-stack', d.access === 'ro' && d.managed && d.format === 'NTFS' && div('caution-strip', icon('warning'),
    d.dirty ? '示例卷存在 Windows 脏标记，已只读保护。请先在 Windows 中完全关机。' : '当前为只读。如果此前请求了读写，请先在 Windows 中完全关机并检查卷状态。'),
    div('v2-hero', diskArt(live(d.active_op) ? 'sync' : d.access), div('v2-hero-copy',
      div('v2-hero-top', el('h1', 'selectable', clip(title(d))), span(`v2-status-tag ${tone(d)}`, dot(tone(d)), status(d))),
      div('v2-hero-meta', span('', d.format), span('sep', '·'), span('', d.transport || '未知接口'),
        span(protectedLink ? 'v2-sec-inline' : '', icon(protectedLink ? 'shield' : 'info', 13), hint)), controls(d, ui))),
    capacity(d), div('v2-fact-block', div('v2-fact-grid', fact('设备节点', d.device), fact('物理介质', d.model),
      fact('PF 隔离策略', !d.managed ? '未托管' : ({ enforced: '已启用', notRequired: '无需启用', notEnforced: '未启用' })[sec?.pf_policy] || '未知')),
      d.mount_point && div('v2-fact-path-row', div('v2-fact-path-left', span('v2-fact-label', '挂载位置'), clip(d.mount_point, 'mono selectable')),
        button('复制路径', () => ui.mutate('Act', d.device, d.token, 'copy', ''), 'secondary sm', 'copy', !can(d, 'copy')))),
    div('v2-foot-note', icon('info'), span('', message)))
}

export function popover(s, ui) {
  const rows = s.drives.map(d => {
    const op = live(d.active_op) && d.active_op
    const act = action => ui.mutate('Act', d.device, d.token, action, '')
    const buttons = op ? tag(source(op)) : can(d, 'reveal') ? div('vol-acts',
      button('在访达中打开', () => act('reveal'), 'secondary sm icon-only', 'folder'),
      button('安全卸载', () => act('unmount'), 'secondary sm', 'eject', !d.managed || !can(d, 'unmount'))) :
      d.format === 'BitLocker' ? button('前往解锁', () => call('OpenMainWindow', 'drives', d.device), 'secondary sm', 'lock') :
        button('只读挂载', () => act('mountReadOnly'), 'secondary sm', 'lock', !can(d, 'mountReadOnly'))
    return div(`vol-row${op ? ' syncing' : ''}`, div('vol-main', op ? loader(op, 30) : diskArt(d.access, true),
      div('vol-copy', div('vol-title-line', dot(tone(d)), el('b', '', title(d))), div('vol-sub', `${d.format} · ${status(d)}`)), buttons), capacity(d, true))
  })
  return div('pop-shell', div('pop-head', div('pop-brand', el('b', '', 'NTFSGo'), tag(s.demo ? '演示' : `${rows.length} 个卷`)),
    div('vol-acts', button('打开工作台', () => call('OpenMainWindow', 'drives', ''), 'secondary sm', 'window'), button('设置', () => call('OpenMainWindow', 'settings', ''), 'ghost sm icon-only', 'settings'))),
    div('pop-body v2-scroll', s.fault && div('caution-strip', s.fault), ...rows, !rows.length && div('empty-stage', diskArt('off', false, true), '等待接入外置磁盘',
      button('重新扫描', ui.refresh, 'secondary sm', 'refresh'))),
    div('pop-foot', span('', `${shimLabel(s)} · ${s.config.confirm_cli_mutations ? '目标核对已开启' : '目标核对已关闭'}`),
      button('刷新', ui.refresh, 'ghost sm icon-only', 'refresh'), button('退出', () => call('QuitApp'), 'ghost sm', 'power')))
}
