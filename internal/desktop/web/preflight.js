import { el, div, span, clip, icon, tag, button, call, copy, segmented, toast } from './ui.js'

// Labels only. The Go results determine findings, order, counts and suggestions.
const labels = {
  prefix: 'NFSv3 同前缀碰撞', bytes: '字节超限', units: 'UTF-16 超限', normalization: 'Unicode 规范化',
  fold: '同目录重名', syntax: 'Windows 非法字符', tail: '末尾空格或句点', control: '控制字符',
  reserved: '保留设备名', boundary: '恰达上限', invalid: '无法解码', changed: '目录已改变',
  offline: '离线条目', mount: '其他挂载点', linked: '未跟随链接', special: '特殊文件', inaccessible: '无访问权限',
}

function prefixWarning(rawPrefix, previewPrefix) {
  if (rawPrefix > 0 && previewPrefix > 0) return '原文与修正预览均存在同前缀碰撞，请先在能显示完整原名的环境备份核对，勿直接依赖该预览改名或写入 NFS 挂载'
  if (previewPrefix > 0) return '修正预览新引入了同前缀碰撞，请勿直接依赖该预览改名或写入 NFS 挂载'
  if (rawPrefix > 0) return '原文存在同前缀高风险，请先在能显示完整原名的环境备份核对，勿在可疑挂载中直接操作；当前修正预览已消除同前缀碰撞'
  return ''
}

function folded(name, collision) {
  const text = Array.from(name)
  const tail = text.length > 40 ? text.slice(-12).join('') : ''
  const head = tail ? text.slice(0, -12).join('') : name
  const line = div('name-mid-row', clip(head, collision ? 'hi-prefix' : ''), tail && span(collision ? 'hi-tail' : '', tail))
  line.title = name
  return line
}
function issue(row, paste) {
  const original = paste ? row.issues.some(f => f.rule === 'nfs-prefix') : row.findings.includes('prefix')
  const preview = paste && row.issues.some(f => f.rule === 'nfs-preview-prefix')
  const collision = original || preview
  const scope = preview ? (original ? '原名与预览' : '预览') : '原名'
  const tone = collision || row.severity === 'error' ? 'danger' : 'caution'
  const title = paste ? `第 ${row.line} 行` : (labels[row.findings[0]] || '需复核')
  const detail = paste ? row.issues.map(i => i.text).join(' ') : row.findings.map(f => labels[f] || f).join(' · ')
  const suggestion = paste ? row.suggestion : row.proposed
  const name = paste ? row.raw : row.relative
  const peers = row.peer_count ? ` · 同组另 ${row.peer_count} 项` : ''
  return div('issue-row', div('issue-head', span('issue-left', tag(title, tone), collision && span('risk', `${scope}同前缀${peers}`)),
    row.counts && span(`issue-bytes ${tone}`, `${row.counts.raw_utf8} B / 255 B`)), folded(name, collision),
    div('issue-sub', span('', detail)), suggestion && suggestion !== (paste ? name : row.component) &&
      (preview ? clip(`高危预览 · ${suggestion}`, 'fix-chip risk selectable') : clip(`建议 · ${suggestion}`, 'fix-chip selectable')))
}

function results(report, paste) {
  if (!report || report.limit || paste && !report.rows.length) {
    return div('pf-blank', icon('file', 26), report?.limit || (paste ? '粘贴相对路径后自动检查，每行一条。' : '选择本机目录或载入示例，预检只读取目录元数据。'))
  }
  const summary = report.summary
  const rows = paste ? report.rows.filter(r => r.issues.length) : report.rows
  const scanned = paste ? report.rows.length : summary.scanned
  const rawPrefix = paste ? report.nfs_prefix_rows || 0 : summary.same_prefix
  const previewPrefix = report.nfs_preview_prefix_rows || 0
  const warning = paste && prefixWarning(rawPrefix, previewPrefix)
  const totals = div('metric-group', span('', `共 ${scanned} 项`),
    tag(`原名同前缀 ${rawPrefix}`, rawPrefix ? 'danger' : 'muted'),
    paste && tag(`预览同前缀 ${previewPrefix}`, previewPrefix ? 'danger' : 'muted'),
    paste ? span('', `错误 ${report.errors} · 警告 ${report.warnings}`) : span('', `需复核 ${summary.risk} · 通过 ${summary.regular}`))
  const list = div('issue-table v2-scroll')
  let count = 0
  function page() {
    list.querySelector('button')?.remove()
    const batch = rows.slice(count, count + 60)
    count += batch.length
    list.append(...batch.map(r => issue(r, paste)))
    if (count < rows.length) list.append(button(`继续显示 · 剩余 ${rows.length - count} 项`, page, 'ghost'))
  }
  page()
  if (!rows.length) list.append(div('pf-blank', icon('check', 24), '本次检查未发现风险项。'))
  const copyPreview = paste && button('复制修正预览', () => copy(report.preview), 'secondary sm', 'copy', !report.preview)
  const result = div('pf-results', div('summary-strip', totals, !warning && copyPreview))
  if (warning) {
    const alert = span('', warning)
    alert.id = 'preview-warning'
    alert.setAttribute('role', 'alert')
    copyPreview.setAttribute('aria-describedby', alert.id)
    result.append(div('preview-risk', icon('warning'), alert, copyPreview))
  }
  result.append(list)
  if (paste && report.preview) {
    const preview = el('textarea', 'preview')
    preview.readOnly = true
    preview.setAttribute('aria-label', '修正预览')
    preview.value = report.preview
    result.append(el('details', '', el('summary', '', `修正预览 · ${report.changed} 项建议更改`),
      warning && div('rule-hint', warning), preview))
  }
  return result
}

export function preflight(state) {
  const source = div('source-slot')
  const output = div('pf-output')
  let version = 0
  let timer
  const command = () => state.mode === 'dir' ? 'ntfsgo preflight --dir "$HOME/Desktop" --json' : 'ntfsgo preflight --stdin --json'
  const commandText = clip(command(), 'mono')
  const change = mode => {
    ++version
    clearTimeout(timer)
    state.mode = mode
    commandText.textContent = commandText.title = command()
    source.replaceChildren()
    output.replaceChildren(results(state[mode], mode === 'paste'))
    if (mode === 'dir') {
      const scan = async method => {
        const seq = ++version
        const result = await call(method)
        if (seq !== version || !result.format || !source.isConnected) return
        state.dir = result
        change('dir')
      }
      source.append(div('source-folder', span('folder-tile', icon('folder', 20)), div('folder-meta',
        el('code', '', state.dir?.example ? '示例目录' : '本机目录'), span('', '只读扫描，不跟随链接，不改名。'))),
      div('cli-act-group', button('示例', () => scan('PreflightSample'), 'ghost sm'),
        button(state.dir ? '重新选择…' : '选择目录…', () => scan('PreflightPickDir'), 'primary sm')))
    } else {
      const input = el('textarea', 'paste-area')
      input.placeholder = '每行一个相对路径，最多 500 条'
      input.setAttribute('aria-label', '粘贴路径清单')
      input.spellcheck = false
      input.value = state.text
      input.oninput = () => {
        state.text = input.value
        state.paste = null
        output.replaceChildren()
        const seq = ++version
        clearTimeout(timer)
        timer = setTimeout(async () => {
          try {
            const result = await call('PreflightLines', input.value)
            if (seq !== version || !source.isConnected) return
            state.paste = result
            output.replaceChildren(results(result, true))
          } catch (e) { toast(e.message, true) }
        }, 160)
      }
      source.append(input)
      if (state.text && !state.paste) input.oninput()
      requestAnimationFrame(() => input.focus())
    }
  }
  const modes = segmented([['dir', '扫描本机目录'], ['paste', '粘贴路径清单']], state.mode, change)
  change(state.mode)
  return div('pf-stack', div('pf-head-row', modes, div('cli-pill', commandText, button('复制预检命令', () => copy(command()), 'ghost icon-only sm', 'copy'))),
    source, output, div('v2-foot-note', icon('info'), 'Windows 单段上限 255 个 UTF-16 单元，NFSv3 上限 255 字节。请备份后再手动调整。'))
}
