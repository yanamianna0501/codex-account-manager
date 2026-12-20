import { btn, esc, icon, maskEmail, privacy } from './ui.js'
import { assignSlots, parseAccounts, targetSlot, wipe } from './import_helper.js'
import { startQueue } from './login_queue.js'

export function importFields(defaults) {
  return `<aside class="import-notice">${icon('lock')} 导入的账号、密码和 2FA 密钥不会作为登录凭据提交给管理器 API。槽位名称和配置会提交，邮箱前缀命名也会提交该前缀。关闭时清空界面和导入状态。复制内容可能留在剪贴板。</aside>
    <label class="field">每行一个账号，依次填写账号、密码和可选的 2FA
      <textarea id="import-text" class="${privacy?'obscured':''}" autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false" autofocus
        placeholder="alice@example.com----密码----Base32 密钥&#10;bob@example.com|密码|otpauth://totp/…&#10;carol@example.com,密码"></textarea>
    </label>
    <div class="import-options">
      <label class="field">分隔符<select id="delimiter">
        <option value="auto">自动识别</option><option>----</option><option value="-">单个 -</option>
        <option>:</option><option>|</option><option value="tab">Tab</option><option value=",">逗号</option>
      </select></label>
      <label class="field">槽位命名<select id="naming"><option value="sequence">自动编号</option><option value="email">邮箱前缀</option></select></label>
      <label class="field">登录方式<select id="login-mode"><option value="chatgpt">浏览器授权</option><option value="chatgptDeviceCode">设备码</option></select></label>
    </div>
    <details><summary>新建槽位默认配置 · 不影响复用槽位</summary><div class="import-defaults">${defaults}</div></details>
    <div class="line import-heading"><b>导入预览</b><small>可改为未登录槽位。密码含分隔符时请核对提取结果</small></div>
    <aside id="import-issues" role="status" hidden></aside>
    <div class="import-scroll"><table><thead><tr><th>选用</th><th>导入目标</th><th>账号 / 邮箱</th><th>密码</th><th>2FA</th></tr></thead>
      <tbody id="import-rows"></tbody></table></div>`
}

export function mountImport(modal,slots,reload,close) {
  const find=key=>modal.querySelector(key)
  const text=find('#import-text'), delimiter=find('#delimiter'), naming=find('#naming')
  const model=find('[name=model]'), rows=find('#import-rows')
  find('.dialog-foot').innerHTML=btn('close',null,'取消')+btn('start',null,'开始批量导入登录','开始批量导入登录','primary',true)
  const start=find('[data-action="start"]')
  let items=[], stop, leaving=false

  function validate() {
    const names=new Set(), duplicates=new Set()
    let count=0, invalid=false, creating=false
    for (const item of items) {
      if (!item.checked) continue
      count++
      if (names.has(item.slot)) duplicates.add(item.slot)
      names.add(item.slot)
    }
    const badges=rows.querySelectorAll('.badge-target')
    items.forEach((item,i)=>{
      const target=targetSlot(item.slot,slots)
      const error=item.checked && duplicates.has(item.slot) ? '批内重复' : target.error
      item.reuse=target.reuse
      badges[i].textContent=error || (item.reuse?'复用未登录':'新建')
      badges[i].className='badge badge-target '+(error?'rose':item.reuse?'purple':'green')
      if (item.checked && error) invalid=true
      if (item.checked && !item.reuse) creating=true
    })
    const badModel=creating && !/^[a-zA-Z0-9._:/-]{1,128}$/.test(model.value)
    find('#form-error').textContent=invalid?'请修改冲突或无效的槽位名称，或取消勾选该行。':
      badModel?'请检查新建槽位的模型名称。':text.value.trim() && !items.length?'未识别到账号，请检查分隔符。':''
    start.disabled=!count || invalid || badModel
    start.textContent=`开始批量导入登录 (${count})`
  }

  function preview() {
    assignSlots(items,slots,naming.value)
    rows.innerHTML=items.map(item=>`<tr>
      <td><input type="checkbox" aria-label="选用第 ${item.line} 行" ${item.checked?'checked':''}></td>
      <td><details class="import-target"><summary><span>高级设置</span> <span class="badge-target"></span></summary>
        <input class="mono" autocomplete="off" spellcheck="false" aria-label="第 ${item.line} 行槽位名称" maxlength="248" placeholder="自动分配" value="${item.manual?esc(item.slot):''}">
      </details></td>
      <td>${esc(privacy?maskEmail(item.account):item.account)}</td><td><span class="badge neutral">${item.password?'已填写':'无'}</span></td>
      <td><span class="badge ${item.factor.type==='totp'?'purple':'neutral'}">${({totp:'TOTP 实时码',raw:'原始 2FA',none:'无'})[item.factor.type]}</span></td></tr>`).join('')
    rows.querySelectorAll('input[type=checkbox]').forEach((box,i)=>{
      box.onchange=()=>{items[i].checked=box.checked;validate()}
    })
    rows.querySelectorAll('input.mono').forEach((input,i)=>{
      input.oninput=()=>{
        items[i].manual=!!input.value
        items[i].slot=input.value
        assignSlots(items,slots,naming.value)
        validate()
      }
    })
    validate()
  }

  text.oninput=delimiter.onchange=()=>{
    const issues=[], previous=items, report=find('#import-issues')
    items=parseAccounts(text.value,delimiter.value==='tab'?'\t':delimiter.value,issues,previous)
    previous.forEach(wipe)
    const errors=issues.filter(i=>i.error).length
    report.hidden=!issues.length
    report.textContent=`${errors} 行错误（已跳过），${issues.length-errors} 行警告。`+
      issues.map(i=>'第 '+i.line+' 行：'+(i.error || i.warning)).join('；')
    preview()
  }
  naming.onchange=preview
  model.oninput=validate
  validate()
  start.onclick=()=>{
    if (start.disabled || stop) return
    text.value=''
    const selected=items.filter(item=>item.checked)
    for (const item of items) if (!item.checked) wipe(item)
    items=[]
    // Explicit allowlist. Never serialize a form, a parsed row or the queue.
    const defaults={model:model.value,effort:find('[name=effort]').value,
      service_tier:find('[name=service_tier]').value,linkShared:find('[name=linkShared]').checked}
    stop=startQueue(modal,selected,defaults,find('#login-mode').value,reload)
  }

  const leave=()=>{leaving=true;close()}
  window.addEventListener('pagehide',leave)
  window.addEventListener('beforeunload',leave)
  modal.onclose=()=>{if (!modal.open) close()}
  return ()=>{
    window.removeEventListener('pagehide',leave)
    window.removeEventListener('beforeunload',leave)
    modal.onclose=null
    text.value=''
    items.forEach(wipe)
    stop?.(leaving)
  }
}
