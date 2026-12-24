import { el, div, span, dot, clip, button, icon, tag, fact, clock, call, copy, toast, confirmAt, dialog, segmented } from './ui.js'
import { live, phases, shimLabel } from './drives.js'

const row = (title, text, control) => div('set-row', div('set-copy', el('b', '', title), span('', text)), control)
const section = (glyph, title, control, ...rows) => div('set-sec', div('set-sec-head', el('h2', '', icon(glyph), title), control), div('set-group', ...rows))
const entry = '/usr/local/bin/ntfsgo'
const backup = '/Library/Application Support/io.github.tigatron.ntfsgo/cli-backups/'

function audit(s) {
  if (!s.audit?.length) return row('暂无操作记录', '完成挂载或助手操作后，这里会显示最近十条脱敏记录。')
  return el('table', 'audit-table', el('tbody', '', ...s.audit.map(a => el('tr', '',
    el('td', 'mono', clock(a.timestamp)), el('td', '', tag(a.source.toUpperCase())),
    el('td', 'mono', `${a.action}${a.mode ? ` --${a.mode}` : ''}`), el('td', 'mono', a.device),
    el('td', 'r', tag(a.result_code, a.result_code === 'OK' ? 'ok' : 'danger'), ` · ${a.duration_ms} ms`)))))
}

export function settings(s, ui) {
  const state = s.shim_status.state
  const owned = ['managed', 'stale'].includes(state)
  const install = async () => {
    const r = await ui.mutate('InstallCLIShim', false)
    if (r.code !== 'ERR_SHIM_CONFLICT') return
    const kind = ({ foreign_file: '外部文件', symlink: '外部符号链接' })[r.conflict_type]
    if (!kind) { toast('此类型无法接管，请先核对命令行入口。', true); return }
    dialog('检测到已有命令行入口，确认备份并接管？', '助手会先归档原有入口，再安装指向当前应用的 ntfsgo 命令。',
      div('takeover', div('v2-fact-grid cols-2', fact('冲突路径', entry), fact('检测类型', kind)),
        fact('备份位置', backup), div('backup-strip', icon('info'), '仅卸载 CLI 时，可选择恢复最近备份。')),
      '备份并接管 CLI', async () => {
        const result = await ui.mutate('InstallCLIShim', true)
        if (result.code !== 'OK') toast('接管未完成，请重新核对入口。', true)
      })
  }
  const remove = btn => confirmAt(btn, '仅移除托管 CLI 入口？', `助手将核验 ${entry} 的托管标记。应用和共享运行时会保留。`,
    '确认卸载 CLI', restore => ui.mutate('UninstallCLIShim', restore), '恢复最近一次备份（如有）')
  const save = async (key, value) => {
    s.config = await call('UpdateConfig', key, String(value))
    toast(s.demo ? '已更新示例设置' : '设置已即时生效')
  }
  function switchRow(label, help, checked, onClick) {
    const control = button(label, onClick)
    control.className = 'v2-switch'
    control.setAttribute('role', 'switch')
    control.setAttribute('aria-checked', checked)
    control.replaceChildren(span('v2-switch-knob'))
    return row(label, help, control)
  }
  function toggle(key, label, help) {
    return switchRow(label, help, s.config[key], async btn => {
      await save(key, !s.config[key])
      btn.setAttribute('aria-checked', s.config[key])
    })
  }
  const driver = segmented([['ntfs-3g', 'ntfs-3g 推荐'], ['ntfs3', 'ntfs3']], s.config.default_fs_driver, v => save('default_fs_driver', v))
  const environment = div('', row('默认 NTFS 驱动', '下次挂载生效。ext 卷由系统自动选择对应驱动。', driver),
    row('共享运行时与助手', '需要保留 CLI 备份时，请先选择仅卸载 CLI 并恢复备份。',
      button('完全卸载…', () => dialog('移除运行时和助手？', '请先安全卸载所有受管卷。此操作将移除共享运行时、托管命令行入口、备份和助手。',
        '完成后可将 NTFSGo.app 移至废纸篓。', '确认移除', () => ui.mutate('UninstallAll')), 'secondary sm danger-ink')))
  const panel = div('set-group panel-fixed')
  const panels = segmented([['env', '运行环境与卸载'], ['audit', `近期脱敏审计 (${s.audit?.length || 0})`]], ui.panel,
    name => { ui.panel = name; panel.replaceChildren(name === 'env' ? environment : audit(s)) })
  panel.append(ui.panel === 'env' ? environment : audit(s))
  return div('set-stack', section('terminal', '命令行工具（CLI）', tag(shimLabel(s), state === 'managed' ? 'ok' : 'caution'),
    row(entry, s.shim_status.target || '安装后，终端和工作台使用同一份 NTFSGo。', div('cli-act-group',
      button(owned ? '修复 / 重装' : '安装 CLI…', install, 'primary sm'), owned && button('仅卸载 CLI', remove, 'secondary sm'))),
    s.shim_status.shadowed_by && row('PATH 中存在更早的同名命令', s.shim_status.shadowed_by),
    row('支持 --json、--jsonl 和 --dry-run', '适用于终端和本地 Agent。', button('复制调用示例', () => copy('ntfsgo list --json'), 'text-link sm', 'copy'))),
  section('folder', '桌面防干扰', null,
    toggle('auto_open_finder', '挂载后自动在访达中打开', '从工作台或菜单栏挂载成功后，打开该卷。'),
    switchRow('禁止访达在网络卷写入 .DS_Store', '影响当前用户的所有网络卷。重启访达或重新登录后生效。',
      s.ds_store_network_disabled, () => ui.mutate('SetDSStoreNetworkDisabled', !s.ds_store_network_disabled))),
  section('shield', 'Agent 与 CLI 安全策略', span('foot-note-sm', '每次变更均需单独授权'),
    toggle('allow_cli_mutations', '允许 CLI / Agent 发起挂载与卸载', '关闭后仍能执行只读查询和文件名预检。'),
    toggle('confirm_cli_mutations', 'CLI 变更前显示目标核对框', '在系统授权前确认卷名、设备和访问模式。'),
    toggle('cli_default_read_only', 'CLI 默认只读挂载', '显式使用 --read-write 时才请求写入权限。'),
    toggle('preserve_private_relay', '保留 iCloud 专用代理', '挂载期间保持专用代理设置。')),
  div('set-sec', div('set-sec-head', el('h2', '', icon('settings'), '共享环境与脱敏审计'), panels), panel))
}

const statusLabel = value => ({ available: '可用', unavailable: '不可用', granted: '已授权', denied: '未授权',
  enforced: '已启用', notEnforced: '未启用', notRequired: '无需启用' })[value] || '未知'

export function system(s, ui) {
  const h = s.diagnose
  const status = value => span('v2-quiet-status', dot(['available', 'granted', 'enforced'].includes(value) ? 'ok' : 'caution'), statusLabel(value))
  const sessions = s.drives.filter(d => d.managed).map(d => {
    const sec = s.security[d.device]
    return row(d.device, `专用链路 ${statusLabel(sec?.private_link)} · VPN 路由 ${statusLabel(sec?.vpn_route)} · PF ${statusLabel(sec?.pf_policy)}`, status(sec?.overall))
  })
  const ops = (s.ops || []).map(op => row(`${op.device} · ${op.source.toUpperCase()}`, `${op.action} ${op.mode}`, tag(phases[op.phase], op.phase === 'failed' ? 'danger' : 'info')))
  return div('set-stack', section('pulse', `NTFSGo ${s.version}`, button('复制脱敏摘要', async () => copy(await call('InspectReport')), 'secondary sm', 'copy'),
    row('同包 XPC 桥接', 'ntfsgo-xpc', status(h.bridge)),
    row('特权助手', 'io.github.tigatron.ntfsgo.helper', status(h.helper)),
    row('共享运行时', h.runtime_exists ? '已找到运行时目录' : '尚未部署', button('安装或修复助手…', () => ui.mutate('SetupHelper'), 'primary sm')),
    row('完全磁盘访问权限', statusLabel(h.fda), button('打开系统设置', () => call('OpenSystemSettingsFDA'), 'secondary sm', 'window', s.demo)),
    row('命令行入口', s.shim_status.shadowed_by ? `PATH 优先命中 ${s.shim_status.shadowed_by}` : shimLabel(s), button('管理 CLI', () => ui.go('settings'), 'text-link sm')),
    row('网络卷 .DS_Store 抑制', '可在「设置」的「桌面防干扰」中更改。',
      span('v2-quiet-status', dot(s.ds_store_network_disabled ? 'ok' : 'muted'), s.ds_store_network_disabled ? '已开启' : '未开启'))),
  section('shield', '挂载会话安全状态', null, ...(sessions.length ? sessions : [row('暂无受管卷', '挂载后显示独立助手核验的网络隔离状态。')])),
  section('terminal', '近期操作', null, ...(ops.length ? ops : [row('当前没有进行中的操作', '这里只显示近期进度，历史记录可在设置中查看。')])),
  div('v2-foot-note', icon('info'), `${ops.length ? (s.ops || []).filter(live).length : 0} 项进行中 · 摘要不含卷名、UUID、路径或凭据。`))
}
