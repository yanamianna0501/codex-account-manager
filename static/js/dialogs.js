import { mountTrend, trendBody } from './quota_chart.js'
import { importFields, mountImport } from './batch_import.js'
import { parseSingleCredential, wipe } from './import_helper.js'
import { totp } from './totp.js'
import { $, accountLabels, ageDetail, ageLabel, api, btn, copy, createSlot, displayAccountName, displayEmail, displayHome, displayWorkspace, esc, expectedAccount, icon, localDate, localToday, maskEmail, privacy, slotLabel, toast, writeRouting } from './ui.js'

const modal = $('#modal')
let teardown, generation = 0
function close() {
  generation++
  teardown?.()
  teardown = null
  modal.close()
  modal.replaceChildren()
  modal.onclick = modal.onsubmit = null
}
function dismiss() {
  if (!modal.querySelector('form')?.hasAttribute('aria-busy')) close()
}
modal.oncancel = event => { event.preventDefault(); dismiss() }

async function withLock(form,operation) {
  if (form.hasAttribute('aria-busy')) return
  const id=generation
  const controls=Array.from(form.elements,el=>[el,el.disabled])
  form.setAttribute('aria-busy','true')
  for (const [el] of controls) el.disabled=true
  $('#form-error').textContent=''
  let error
  try { await operation() }
  catch (e) {
    error=e
    if (generation===id) $('#form-error').textContent=e.message
  } finally {
    form.removeAttribute('aria-busy')
    for (const [el,disabled] of controls) el.disabled=disabled
    if (generation===id && (error?.committed || error?.details?.stage)) {
      modal.querySelector('[type=submit]').disabled=true
    }
  }
}

export function open(title, body, submit, label, drawer=false, secondary='',settled) {
  close()
  modal.className = drawer?'drawer':''
  modal.innerHTML = `<form><div class="dialog-head"><h2 id="modal-title">${esc(title)}</h2>
    ${btn('close','close','','关闭','ghost')}</div><div class="body">${body}</div>
    <div class="dialog-toasts" role="status"></div>
    <p id="form-error" role="alert"></p><div class="dialog-foot">${btn('close',null,'取消')}
    ${secondary?btn('secondary',null,secondary):''}
    ${label?`<button class="primary" type="submit">${esc(label)}</button>`:''}</div></form>`
  const id = generation
  modal.onclick = e => {
    if (e.target===modal || e.target.closest('[data-action="close"]')) dismiss()
  }
  const extra = secondary && modal.querySelector('[data-action="secondary"]')
  async function run(form, alternate=false) {
    if (!submit || modal.querySelector('[type=submit]').disabled || form.hasAttribute('aria-busy')) return
    const data=new FormData(form)
    await withLock(form,()=>submit(data,id,alternate))
    if (generation===id) settled?.()
  }
  modal.onsubmit = e => { e.preventDefault(); return run(e.target) }
  if (extra) extra.onclick = () => run(extra.form,true)
  modal.showModal()
  return id
}
export function confirmAction(title, text, label, run, danger=false) {
  open(title,`<p>${esc(text)}</p>`,async (_,id)=>{
    await run()
    if (generation===id) close()
  },label)
  if (danger) modal.querySelector('[type=submit]').className='danger'
}
const models = '<datalist id="models"><option value="gpt-6.3-astra"><option value="gpt-5.4"><option value="gpt-5.3-codex"></datalist>'
const efforts = ['minimal','low','medium','high','xhigh','max']
const quickFields = [
  ['model','模型'],
  ['model_reasoning_effort','推理强度',['',...efforts]],
  ['service_tier','服务层级',['','priority','flex']],
  ['model_provider','模型提供商'],
  ['cli_auth_credentials_store','凭据存储方式',['','file','keyring','auto','ephemeral']]
]
function control(name, value, options, extra='',emptyLabel='默认') {
  value ??= ''
  const attrs = `name="${name}" autocomplete="off" ${extra}`
  return options ? `<select ${attrs}>${[...new Set([...options,value])].map(v=>
    `<option value="${esc(v)}" ${v===value?'selected':''}>${esc(v||emptyLabel)}</option>`).join('')}</select>` :
    `<input ${attrs} ${name==='model'?'list="models"':''} value="${esc(value)}">`
}
function field(name, label, value='', options) {
  return `<label class="field">${label}${control(name,value,options)}</label>`
}
function slotError(name,state,current) {
  if (!name) return current ? '名称不能为空' : ''
  if (name.length>248) return '槽位名称不能超过 248 个字符'
  if (!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(name)) return '须以字母或数字开头，仅可包含字母、数字、点、短横线和下划线'
  if (['acc1','auto','default'].includes(name)) return '该名称已保留'
  if (name===current) return '新名称须与当前名称不同'
  if (state.slots.some(s=>s.slot===name || s.canonical===name)) return '该槽位已存在'
  return ''
}
function slotDefaults() {
  return `
    ${field('model','模型','gpt-6.3-astra')}${models}${field('effort','推理强度','max',efforts)}
    ${field('service_tier','服务层级','',['','priority','flex'])}
    <label class="toggle"><input type="checkbox" name="linkShared" checked>共享默认槽位的 AGENTS.md 和 rules</label>`
}
export function batchImport(state,reload) {
  open('批量导入登录',importFields(slotDefaults()))
  modal.className='import-dialog'
  teardown=mountImport(modal,state.slots,reload,close)
}
export function newSlot(state,reload) {
  open('新建槽位',`
    <small id="preview">将自动分配空闲目录</small>
    <details><summary>高级：自定义目录名</summary>
      <label class="field">目录名<input name="slot" placeholder="例如 work" maxlength="248" autocomplete="off"></label>
      <small>使用字母或数字开头，可包含点、短横线和下划线</small>
    </details>
    ${slotDefaults()}`,
    async (form,id)=>{
      const slot = form.get('slot')
      const created=await createSlot(slot,{model:form.get('model'),effort:form.get('effort'),
        service_tier:form.get('service_tier'),linkShared:form.has('linkShared')})
      const actual=created.slot
      reload()
      if (generation===id) {
        open('槽位已创建',`<p>初始化完成，现在可以登录 ChatGPT。</p>${created.warning?'<aside>'+esc(created.warning)+'</aside>':''}`,
          ()=>login(actual,reload),'立即登录')
        modal.querySelector('.dialog-foot button').textContent = '稍后登录'
      }
    },'创建槽位')
  const input = modal.querySelector('[name=slot]')
  modal.querySelector('[name=model]').required=true
  input.oninput = ()=>{
    const name=input.value
    const invalid=slotError(name,state)
    input.setCustomValidity(invalid)
    $('#preview').textContent = invalid ? input.validationMessage : name ? '使用自定义目录名' : '将自动分配空闲目录'
    $('#preview').className = invalid?'rose':'purple'
  }
}
function validateChange(name,validate) {
  const input=modal.querySelector('[name='+name+']')
  input.dataset.validate=''
  const button=modal.querySelector('[type=submit]')
  input.oninput=()=>{
    const error=validate(input.value)
    input.setCustomValidity(error)
    button.disabled=!!error || input.form.hasAttribute('aria-busy')
    $('#form-error').textContent=''
  }
  input.oninput()
}
function changed(id,result,message,reload) {
  if (generation===id) close()
  toast(message)
  for (const warning of result.warnings || []) toast(warning,true)
  reload()
}
export function renameSlot(s,state,reload) {
  open('重命名'+slotLabel(s),`
    <div class="slot-info">${accountTitle(s)}<code>${esc(displayHome(s))}</code></div>
    <label class="field">新槽位名称<input name="newSlot" autocomplete="off" spellcheck="false"
      aria-describedby="preview" placeholder="例如 work" required maxlength="248" autofocus></label>
    <small id="preview" aria-live="polite"></small>
    <p class="sub">此操作会重命名目录，账号显示名保持不变。优先级、禁用列表、首选、冷却时间和配置历史备份会自动迁移。</p>`,
    async (form,id)=>{
      const newSlot=form.get('newSlot')
      const result=await api('slots/'+s.slot+'/rename','POST',{newSlot})
      changed(id,result,'目录已重命名',reload)
    },'确认重命名')
  validateChange('newSlot',name=>{
    const error=slotError(name,state,s.slot)
    $('#preview').textContent=error || '~/.codex-'+name
    $('#preview').className=!name?'':error?'rose':'purple mono'
    return error
  })
}
function accountTitle(s,index) {
  return `<strong>${esc(slotLabel(s,index))}</strong>`
}
function accountInfo(s) {
  const account=[displayEmail(s) || s.account?.type,s.account?.planType || s.rateLimits?.planType]
    .filter(Boolean).join(' · ')
  const workspace=displayWorkspace(s)
  return `<span>${esc(account || (s.loggedIn===false?'尚未登录':'账号信息未知'))}</span>
    ${workspace?'<small>'+esc(workspace)+'</small>':''}`
}
export function accountNameDialog(s,reload) {
  const name=displayAccountName(s)
  // Never prefill an unmasked email or home path in privacy mode.
  open('编辑账号显示名',`
    <div class="slot-info">${accountTitle(s)}${accountInfo(s)}</div>
    <label class="field">账号显示名<input name="accountName" value="${name===s.accountName?esc(name):''}"
      maxlength="248" autocomplete="off" spellcheck="false" placeholder="留空恢复自动显示" autofocus></label>
    <p class="sub">显示名跟随账号，切到 App 或复制到其他槽位时保持不变。槽位名称和目录不变。</p>`,
    async (form,id,clear)=>{
      const accountName=clear?'':form.get('accountName').trim()
      const result=await api('slots/'+(s.canonical || s.slot)+'/account-name','PUT',{accountName,accountRef:s.accountRef})
      changed(id,result,accountName?'账号显示名已保存':'已恢复自动账号显示名',reload)
    },'保存',false,s.accountName?'恢复默认/清空':'')
}
export function accountMetaDialog(s,reload) {
  const meta=s.accountMeta || {}, tags=(meta.tags || []).join(', ')
  open('编辑账号标签与备注',`
    <div class="slot-info">${accountTitle(s)}${accountInfo(s)}</div>
    <label class="field">标签（逗号或换行分隔）<textarea name="tags" rows="3" maxlength="600" autocomplete="off" spellcheck="false">${esc(tags)}</textarea></label>
    <label class="field">备注<textarea name="note" rows="7" maxlength="1000" autocomplete="off" spellcheck="false" placeholder="可留空清除">${esc(meta.note || '')}</textarea></label>
    <p class="sub">标签和备注跟随账号身份保存。隐私模式只影响显示，不改变保存内容。</p>`,
    async (form,id)=>{
      const tags=form.get('tags').split(/[，,\n]/).map(v=>v.trim()).filter(Boolean)
      const note=form.get('note')
      const result=await api('slots/'+(s.canonical || s.slot)+'/account-meta','PUT',{accountRef:s.accountRef,tags,note})
      changed(id,result,'账号标签与备注已保存',reload)
    },'保存')
}
export function accountAgeDialog(s,reload) {
  const age=s.accountAge
  open('设置账号存活日期',`
    <div class="slot-info">${accountTitle(s)}<small>${esc(ageLabel(age))}</small>${accountInfo(s)}
      <span>当前起始日期　${esc(ageDetail(age))}</span></div>
    <label class="field">起始日期<input type="date" name="startDate" value="${esc(age.startDate)}"
      min="2020-01-01" max="${localToday()}" required></label>
    <p class="sub">存活日期按账号身份绑定，切号、复制或重命名槽位时自动跟随账号。</p>`,
    async (form,id,reset)=>{
      const startDate=reset?'':form.get('startDate')
      const result=await api('slots/'+(s.canonical || s.slot)+'/account-age','PUT',{startDate,...expectedAccount(s)})
      changed(id,result,reset?'已恢复自动估算':'账号存活日期已保存',reload)
    },'保存',false,age.manualStartDate?'恢复自动估算':'')
}
export function activateDefault(s,state,reload) {
  const primary=state.slots.find(item=>item.canonical==='acc1' && item.slot==='acc1') ||
    state.slots.find(item=>item.protected) || state.slots.find(item=>item.slot==='acc1' || item.canonical==='acc1') || {slot:'acc1'}
  // The backend checks for local auth.json before copying to a keyring-backed primary.
  const sourceKeyring=s.config?.quick?.cli_auth_credentials_store==='keyring'
  const targetKeyring=primary.config?.quick?.cli_auth_credentials_store==='keyring'
  const canSwap=!sourceKeyring && !targetKeyring
  const canCopy=!sourceKeyring
  const from=s.accountId ?? s.account?.accountId, to=primary.accountId ?? primary.account?.accountId
  const same=s.accountRef && primary.accountRef ? s.accountRef===primary.accountRef : from!=null && to!=null ? from===to :
    s.account?.email && s.account.email.toLowerCase()===primary.account?.email?.toLowerCase()
  const oldName=displayAccountName(primary)
  const swapNote=primary.loggedIn===false ? '切换后来源槽位将变为未登录。' :
    '原 App 账号'+(oldName?'「'+oldName+'」':'')+'将与所选账号互换位置。'
  open('切换 Codex App 账号 · '+slotLabel(s),`
    <div class="transfer">
      <div class="slot-info">${accountTitle(s)}${accountInfo(s)}</div>
      ${icon('next')}
      <div class="slot-info"><small>App · 默认 · ~/.codex</small>${accountTitle(primary,state.slots.indexOf(primary))}${accountInfo(primary)}</div>
    </div>
    ${same?'<aside>默认账号与所选账号已登录同一账号</aside>':''}
    ${sourceKeyring?'<aside>来源槽位使用系统钥匙串（keyring），请改为 file 并重新登录后再切换。</aside>':''}
    ${targetKeyring?'<aside>默认账号使用系统钥匙串（keyring），不能互换。仅当默认目录已有本地凭据时可复制。</aside>':''}
    <label class="choice"><input type="radio" name="mode" value="swap"${canSwap?' checked':' disabled'}>
      <span>与默认账号互换登录态${canSwap?'（推荐）':''}<small>${esc(swapNote)}显示名跟随账号。</small></span></label>
    <label class="choice"><input type="radio" name="mode" value="copy"${!canCopy?' disabled':canSwap?'':' checked'}>
      <span>仅复制到 ~/.codex<small>来源槽位保留账号，与 App 共用显示名和额度。原 App 登录凭据会自动备份到本机。</small></span></label>
    <label class="toggle"><input type="checkbox" name="restartDaemon">切换后重启本地 Codex app-server 守护进程</label>
    <small>若 Codex 桌面端已打开，重启守护进程或重开窗口即可生效</small>`,
    async (form,id)=>{
      const mode=form.get('mode')
      if (!(mode==='swap' && canSwap || mode==='copy' && canCopy)) throw new Error('当前凭据存储方式不支持此操作')
      const result=await api('slots/'+s.slot+'/activate-default','POST',{
        mode,restartDaemon:form.has('restartDaemon'),...expectedAccount(s),
        expectedTargetAccountRef:primary.accountRef || undefined
      })
      if (generation===id) close()
      toast('已将 '+slotLabel(s)+' 切到 App'+(result.daemonRestarted?'，守护进程已重启':''))
      if (result.daemonNote) toast(result.daemonNote,true)
      await reload(true)
    },'确认切换')
  modal.className='activate-dialog'
  modal.querySelector('[type=submit]').disabled=!canCopy
}
export function deleteSlot(s,reload) {
  open('删除'+slotLabel(s),`
    <div class="slot-info">${accountTitle(s)}${accountInfo(s)}</div>
    <div class="delete-warning">将永久删除该目录及其中的配置、会话和本地登录状态，无法撤销。默认账号不受影响。若登出失败或仍有受保护的凭据文件，删除将中止。</div>
    <label class="toggle"><input type="checkbox" name="autoLogout"${s.loggedIn!==false?' checked':''}>删除前自动通过 Codex 登出该槽位</label>
    <label class="toggle"><input type="checkbox" name="deleteBackups">同时删除该槽位的配置历史备份</label>
    <label class="field"><span>输入 删除 确认永久删除</span>
      <input name="confirmSlot" autocomplete="off" spellcheck="false" required autofocus></label>`,
    async (form,id)=>{
      const confirmSlot=form.get('confirmSlot')
      if (confirmSlot!=='删除') throw new Error('请输入 删除')
      const result=await api('slots/'+s.slot,'DELETE',{
        confirmSlot:s.slot,...expectedAccount(s),autoLogout:form.has('autoLogout'),deleteBackups:form.has('deleteBackups')
      })
      changed(id,result,'已删除 '+slotLabel(s),reload)
    },'确认删除')
  modal.className='delete-dialog'
  modal.querySelector('[type=submit]').className='danger'
  validateChange('confirmSlot',value=>value==='删除'?'':'请输入 删除')
}
function tabs(labels) {
  return '<div class="tabs">'+labels.map((name,i)=>btn('tab'+i,null,name,name,i?'ghost':'selected')).join('')+'</div>'
}
function selectTab(n) {
  modal.querySelectorAll('.tabs button').forEach((button,i)=>button.className=i===n?'selected':'ghost')
}
export function login(slot,reload,currentSlot) {
  const replacement=currentSlot?.loggedIn ? `<aside><b>${esc(slotLabel(currentSlot))}</b> 当前已登录 ${esc(displayEmail(currentSlot)||'账号未知')}。完成登录会替换当前登录会话。</aside>` : ''
  const id = open('登录 '+(currentSlot?slotLabel(currentSlot):'新账号'), `<div id="login-setup">${replacement}
    <label class="field">账号显示名<input name="accountName" maxlength="248" autocomplete="off">
      <small>留空时：已有名字的账号保留原名，新账号登录完成后会提示命名</small></label>
    ${tabs(['浏览器授权','设备码'])}<div id="login-credentials">
    <div class="single-import-row">
      <label class="field">粘贴卡密（自动提取并计算验证码）
        <textarea id="single-import-text" class="${privacy?'obscured':''}" autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false"
          placeholder="邮箱----密码----Base32 密钥&#10;邮箱|密码|otpauth://totp/…"></textarea></label>
      <label class="field">分隔符<select id="single-delimiter"><option value="auto">自动识别</option><option value="----">----</option><option value="-">单个 -</option><option value=":">:</option><option value="|">|</option><option value="tab">Tab</option><option value=",">逗号</option></select></label>
    </div>
    <div id="single-credentials" aria-live="polite"></div></div></div><div id="auth"></div>`)
  modal.className='login-dialog'
  let task=0, active, timer, credential, credentialTimer, credentialStopped=false
  const cancel=async sid=>{
    clearTimeout(timer)
    if (sid) await api('login-sessions/'+sid+'/cancel','POST')
  }
  const wipeCredential=()=>{
    credentialStopped=true
    clearInterval(credentialTimer)
    if (credential) wipe(credential)
    credential=null
    const box=modal.querySelector('#single-credentials')
    if (box) box.replaceChildren()
    const input=modal.querySelector('#single-import-text')
    if (input) input.value=''
  }
  const copyValue=value=>copy(value).catch(e=>toast(e.message,true))
  function showCredential(parsed) {
    const box=modal.querySelector('#single-credentials')
    if (!box) return
    credentialStopped=false
    clearInterval(credentialTimer)
    if (credential) wipe(credential)
    credential=parsed
    if (!parsed) {
      box.replaceChildren()
      return
    }
    const factor=parsed.factor || {type:'none'}, live=factor.type==='totp'
    box.innerHTML=`<div class="single-cred-card">
      <div><small>账号 / 邮箱</small><b id="single-account">${esc(privacy?maskEmail(parsed.account):parsed.account||'未提供')}</b>${parsed.account?btn('single-copy-account','copy','复制'):''}</div>
      <div><small>密码</small><code id="single-password">${parsed.password?'••••••••':'无'}</code>${parsed.password?btn('single-reveal',null,'显示')+btn('single-copy-password','copy','复制'):''}</div>
      <div><small>${live?'2FA 验证码':factor.type==='raw'?'备注':'2FA'}</small><div id="single-factor-wrap"><code id="single-factor">${factor.type==='raw'?(privacy?'••••••••':esc(factor.value)):'无'}</code>${live?'<span id="single-remaining"></span><progress id="single-progress" max="30"></progress>':''}</div>${factor.type!=='none'?btn('single-copy-factor','copy','复制'):''}</div></div>`
    const find=k=>modal.querySelector(k)
    const copyAccountBtn=find('[data-action="single-copy-account"]')
    if (parsed.account && copyAccountBtn) copyAccountBtn.onclick=()=>copyValue(parsed.account)
    if (parsed.password) {
      let visible=false
      const revealBtn=find('[data-action="single-reveal"]')
      const copyPwBtn=find('[data-action="single-copy-password"]')
      if (revealBtn) revealBtn.onclick=()=>{visible=!visible;find('#single-password').textContent=visible?parsed.password:'••••••••';revealBtn.textContent=visible?'隐藏':'显示'}
      if (copyPwBtn) copyPwBtn.onclick=()=>copyValue(parsed.password)
    }
    const copyFactorBtn=find('[data-action="single-copy-factor"]')
    if (factor.type==='raw' && copyFactorBtn) copyFactorBtn.onclick=()=>copyValue(factor.value)
    if (!live) return
    const progress=find('#single-progress'), value=find('#single-factor')
    async function tickCode() {
      if (credentialStopped || credential!==parsed) return
      const remaining=find('#single-remaining')
      if (!remaining) return
      const now=Math.floor(Date.now()/1000), left=factor.period-now%factor.period
      remaining.textContent=left+' 秒'; progress.max=factor.period; progress.value=left
      const code=await totp(factor,now).catch(()=>'无法生成')
      if (!credentialStopped && credential===parsed) value.textContent=code
    }
    if (copyFactorBtn) copyFactorBtn.onclick=()=>{if (/^\d+$/.test(value.textContent)) copyValue(value.textContent)}
    tickCode(); credentialTimer=setInterval(tickCode,1000)
  }
  const parseInput=()=>{
    const input=modal.querySelector('#single-import-text'), mode=modal.querySelector('#single-delimiter').value
    if (!input.value.trim()) { showCredential(null); return }
    const parsed=parseSingleCredential(input.value,mode==='tab'?'\t':mode)
    showCredential(parsed.item)
    const box=modal.querySelector('#single-credentials')
    if (parsed.notice) box.insertAdjacentHTML('afterbegin',`<aside role="status">${esc(parsed.notice)}</aside>`)
    else if (!parsed.item) box.innerHTML='<span class="rose">未识别到内容</span>'
  }
  modal.querySelector('#single-import-text').oninput=parseInput
  modal.querySelector('#single-delimiter').onchange=parseInput
  teardown=()=>{task++; wipeCredential(); cancel(active).catch(e=>toast(e.message,true))}
  async function completeLogin(panel,session,current) {
    const name=modal.querySelector('[name=accountName]').value.trim()
    const expected=credential?.account?.trim()
    wipeCredential()
    modal.querySelector('#login-setup').replaceChildren()
    panel.textContent='登录完成，正在核对账号…'
    const overview=await reload(true)
    if (!current()) return
    const findTarget=data=>data?.slots?.find(s=>s.slot===slot || s.canonical===slot)
    let target=findTarget(overview)
    const actual=target?.account?.email?.trim()
    const looksEmail=/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(expected||'')
    let alert=''
    if (looksEmail && actual && expected.toLowerCase()!==actual.toLowerCase()) {
      alert=`<aside role="alert"><b>登录账号与卡密邮箱不一致</b><br>卡密 ${esc(privacy?maskEmail(expected):expected)} · 当前 ${esc(privacy?maskEmail(actual):actual)}</aside>`
    } else if (looksEmail && !actual) {
      alert='<aside role="alert"><b>登录完成，但无法确认当前邮箱</b>，请核对账号后关闭。</aside>'
    } else if (expected && !looksEmail) {
      alert='<aside role="alert"><b>登录完成，请核对当前邮箱</b><br>卡密账号不是邮箱格式，无法自动比对。当前：'+esc(privacy?maskEmail(actual):actual||'未知')+'</aside>'
    }
    const notices=(session.warning?'<aside>'+esc(session.warning)+'</aside>':'')+alert
    const finish=()=>{
      if (!current()) return
      if (alert) {
        panel.innerHTML=notices+btn('close',null,'关闭','关闭','primary')
      } else {
        close()
        toast(session.warning || '登录成功',!!session.warning)
      }
    }
    if (!name && !(target?.loggedIn && target.accountRef && !target.accountName)) return finish()
    panel.innerHTML=notices+`<label class="field">登录成功，请给这个账号起个名字
      <input name="accountName" maxlength="248" autocomplete="off" value="${esc(name)}"></label>
      <p id="name-error" class="rose" role="alert"></p>
      ${btn('save-name',null,'保存','保存','primary')} ${btn('skip-name',null,'跳过')}`
    const field=panel.querySelector('[name=accountName]')
    const save=panel.querySelector('[data-action="save-name"]')
    const skip=panel.querySelector('[data-action="skip-name"]')
    skip.onclick=finish
    const saveName=async accountName=>{
      if (!current() || save.disabled) return
      const error=panel.querySelector('#name-error')
      if (!accountName) {
        error.textContent='请填写账号显示名，或选择跳过'
        field.focus()
        return
      }
      save.disabled=skip.disabled=field.disabled=true
      error.textContent=''
      try {
        if (!target?.accountRef) target=findTarget(await reload(true))
        if (!current()) return
        if (!target?.loggedIn || !target.accountRef) throw new Error('无法确认登录账号，请重试')
        const result=await api('slots/'+(target.canonical || target.slot)+'/account-name','PUT',{accountName,accountRef:target.accountRef})
        await reload()
        finish()
        if (result.warning) toast(result.warning,true)
      } catch (e) {
        if (!current()) return
        error.textContent='账号显示名保存失败，'+e.message
        save.textContent='重试保存'
        save.disabled=skip.disabled=field.disabled=false
        field.focus()
      }
    }
    save.onclick=()=>saveName(field.value.trim())
    field.onkeydown=e=>{if (e.key==='Enter' && !e.isComposing) { e.preventDefault(); save.onclick() }}
    if (name) await saveName(name)
    else field.focus()
  }
  async function begin(index) {
    const token=++task
    const current=()=>id===generation && token===task
    const panel=$('#auth')
    selectTab(index)
    panel.innerHTML='<p>正在连接 Codex…</p>'
    const buttons=modal.querySelectorAll('.tabs button')
    buttons.forEach(b=>b.disabled=true)
    try {
      await cancel(active)
      active=null
      if (!current()) return
      const mode=index?'chatgptDeviceCode':'chatgpt'
      const data=await api('slots/'+slot+'/login/start','POST',{mode})
      if (!current()) return await cancel(data.sessionId)
      active=data.sessionId
      const url=new URL(index ? data.verificationUrl || data.authUrl : data.authUrl || data.verificationUrl)
      if (url.protocol!=='https:') throw new Error('授权链接无效')
      panel.innerHTML=`<p>${index?'复制一次性设备码，在验证页面输入。':'在浏览器中完成授权，登录结果会自动同步。'}</p>
        ${index?btn('code','copy',data.userCode,'复制设备码','code'):''}
        <div class="auth-actions"><a class="button primary" href="${esc(url.href)}" target="_blank" rel="noopener noreferrer">${icon('link')}${index?'打开验证页面':'打开浏览器授权'}</a>
        ${btn('copy-auth-url','copy',index?'复制验证链接':'复制授权链接')}</div>
        <p class="sub dot purple" role="status">等待授权 · 10 分钟内有效</p>`
      const copyAuth=value=>copy(value).catch(()=>toast('复制失败，请检查剪贴板权限',true))
      panel.querySelector('[data-action="copy-auth-url"]').onclick=()=>copyAuth(url.href)
      if (index) panel.querySelector('[data-action="code"]').onclick=()=>copyAuth(data.userCode)
      async function poll() {
        if (!current()) return
        try {
          const session=await api('login-sessions/'+active)
          if (!current()) return
          if (session.status==='pending') timer=setTimeout(poll,1200)
          else {
            active=null
            if (session.status==='completed') {
              await completeLogin(panel,session,current)
            } else panel.textContent=session.error || '登录已结束'
          }
        } catch(e) { if (current()) panel.textContent=e.message }
      }
      timer=setTimeout(poll,800)
    } catch(e) { if (current()) panel.textContent=e.message }
    finally { buttons.forEach(b=>b.disabled=false) }
  }
  modal.querySelectorAll('.tabs button').forEach((button,i)=>button.onclick=()=>begin(i))
  begin(0)
}

export function trendDialog(s) {
  const slot=s.canonical || s.slot
  open('额度趋势 · '+slotLabel(s),trendBody)
  modal.className='trend-dialog'
  return mountTrend(modal,slot)
}

export async function alertsDialog(reload) {
  const before=generation
  const cfg=await api('alerts')
  if (generation!==before || modal.open) return
  const fields=[
    ['fiveHourWarn','5 小时预警 (%)',100],['fiveHourCrit','5 小时严重 (%)',100],
    ['weeklyWarn','每周预警 (%)',100],['weeklyCrit','每周严重 (%)',100],
    ['etaWarnMinutes','预计耗尽提醒 (分钟)',10080],['backgroundPollSec','后台轮询 (秒)',1800]
  ]
  const toggle=(key,label)=>`<label class="toggle"><input type="checkbox" name="${esc(key)}"${cfg[key]?' checked':''}>${esc(label)}</label>`
  const body=`${cfg.warning?`<aside>${esc(cfg.warning)}</aside>`:''}
    ${toggle('enabled','启用额度告警')}
    <p>按剩余额度触发，严重阈值不能高于预警阈值。</p>
    <div class="alert-fields">${fields.map(([key,label,max])=>`<label class="field">${esc(label)}
      <input type="number" required min="0" max="${max}" step="1" name="${esc(key)}" value="${esc(cfg[key])}"></label>`).join('')}</div>
    <small>预计耗尽提醒可设为 0 关闭。后台轮询可设为 300–1800 秒，0 为关闭。</small>
    ${toggle('browserNotify','浏览器通知')}
    <small>页面打开时，同一账号同级别告警每 30 分钟最多通知一次。</small>`
  const id=open('额度告警',body,async data=>{
    const settings={enabled:data.has('enabled'),browserNotify:data.has('browserNotify')}
    for (const [key] of fields) settings[key]=Number(data.get(key))
    if (settings.browserNotify && window.Notification?.permission!=='granted') throw new Error('请先允许浏览器通知或关闭通知选项')
    await api('alerts','PUT',settings)
    close()
    toast('额度告警设置已保存')
    await reload()
  },cfg.warning?'':'保存设置')
  if (cfg.warning) {
    modal.querySelectorAll('input').forEach(field=>field.disabled=true)
    return
  }
  const notify=modal.querySelector('[name="browserNotify"]')
  notify.onchange=async()=>{
    if (!notify.checked) return
    try {
      const N=window.Notification
      if (!N || (N.permission!=='granted' && await N.requestPermission()!=='granted')) throw new Error()
    } catch {
      notify.checked=false
      if (generation===id) toast('无法启用通知，请检查浏览器权限',true)
    }
  }
}

export function balanceStatus(status,slots) {
  const box=$('#balance-status')
  if (!box || !status) return
  box.innerHTML=`<div class="line"><b>上次均衡</b><small>${status.lastRunAt?localDate(status.lastRunAt):'尚未运行'}</small></div>
    <code>${esc(status.lastOrder?.map(accountLabels(slots)).join(' → ') || '暂无排序记录')}</code>
    ${status.lastError?`<span class="rose">${esc(status.lastError)}</span>`:`<span>${esc(status.lastReason)}</span>`}`
}
export function autoBalanceDialog(state,reload) {
  const settings=state.autoBalance
  const toggle=(key,label)=>`<label class="toggle"><input type="checkbox" name="${key}"${settings[key]?' checked':''}>${label}</label>`
  const select=(key,label,choices)=>`<label class="field">${label}<select name="${key}">${choices.map(([value,text])=>
    `<option value="${esc(value)}"${settings[key]===value?' selected':''}>${esc(text)}</option>`).join('')}</select></label>`
  const seconds=new Set([60,120,300,600,900,1800,settings.intervalSec])
  const id=open('自动额度均衡',`
    ${state.overrides.CODEX_PRIORITY?'<aside>CODEX_PRIORITY 已生效，自动均衡将跳过写入。</aside>':''}
    ${toggle('enabled','开启后台自动均衡')}
    ${select('mode','均衡策略',[['fiveHour','5 小时剩余优先'],['weekly','每周剩余优先'],['combined','综合剩余（5h 65% + 周 35%）'],['weeklyReset','周重置优先']])}
    ${select('intervalSec','运行间隔',[...seconds].map(n=>[n,n%60?n+' 秒':n/60+' 分钟']))}
    ${toggle('respectPreferred','就绪时优先使用首选槽位')}
    ${toggle('demoteDuplicates','同账号冗余槽位自动后置（优先分散独立额度池）')}
    <div class="slot-info" id="balance-status" role="status"></div>
    ${btn('balance-run','refresh','立即均衡一次','立即均衡一次','soft',!!state.overrides.CODEX_PRIORITY)}`,
    form=>save(form,form.has('enabled') && !state.overrides.CODEX_PRIORITY),'保存设置')
  modal.className='balance-dialog'
  balanceStatus(settings,state.slots)
  const run=modal.querySelector('[data-action="balance-run"]')
  const form=run.form
  let version=state.routingVersion
  const values=data=>({enabled:data.has('enabled'),mode:data.get('mode'),intervalSec:Number(data.get('intervalSec')),
    respectPreferred:data.has('respectPreferred'),demoteDuplicates:data.has('demoteDuplicates')})
  const dirty=data=>Object.entries(values(data)).some(([key,value])=>value!==settings[key])
  async function save(data,runNow) {
    const result=await writeRouting(version,reload,'auto-balance','PUT',{...values(data),runNow})
    if (generation===id) close()
    toast('均衡设置已保存'+(runNow?' · '+(result.lastError || result.lastReason):''),runNow && !!result.lastError)
    await reload()
  }
  form.onchange=()=>{
    const label=dirty(new FormData(form))?'保存并立即均衡':'立即均衡一次'
    run.innerHTML=icon('refresh')+label
    run.setAttribute('aria-label',label)
    run.title=label
  }
  run.onclick=()=>{
    if (run.disabled) return
    const data=new FormData(form)
    return withLock(form,async ()=>{
      if (dirty(data)) return save(data,true)
      const result=await writeRouting(version,reload,'auto-balance/run')
      if (generation===id) balanceStatus(result,state.slots)
      const latest=await reload()
      if (latest) version=latest.routingVersion
    })
  }
}

const primarySlot=s=>s.slot==='acc1' || s.protected
function batchPanel(items,targets,preview) {
  const labels={created:preview?'将新建':'已新建',changed:preview?'将修改':'已修改',unchanged:'无变化',failed:'失败'}
  const value=v=>v==null?'未设置':esc(JSON.stringify(v))
  const unchanged=items.filter(item=>item.status==='unchanged').length
  return `<b>${preview?'预览变更':'应用结果'} · ${unchanged} 个槽位无变化</b>`+items.map(item=>{
    const s=targets.get(item.slot)
    const diffs=(item.diffs || []).map(d=>`<div><code>${esc(d.key)}</code>　
      <code>${value(d.before)}</code> → <code>${d.action==='delete'?'删除':value(d.after)}</code></div>`).join('')
    return `<section class="${primarySlot(s)?'app-target':''}"><b>${esc(slotLabel(s))}${primarySlot(s)?' · App 默认槽位':''}</b>
      <span class="${item.ok?'green':'rose'}">${labels[item.status]} (${esc(item.status)})</span>${diffs}
      ${item.warning?'<span class="amber">'+esc(item.warning)+'</span>':''}
      ${item.error?'<span class="rose">'+esc(item.error)+'</span>':''}</section>`
  }).join('')
}

export function batchConfig(state,reload) {
  let reviewed, version=0, loading=false
  const targets=new Map(state.slots.map((s,i)=>[s.slot,{...s,rank:i+1}]))
  const choices=[...targets.values()].map(s=>{
    const q=s.config.quick
    const tag=[q.model || '默认模型',q.model_reasoning_effort || '默认',q.service_tier].filter(Boolean).join(' · ')
    return `<label class="choice ${primarySlot(s)?'app-target':''}"><input type="checkbox" name="slots" value="${esc(s.slot)}"${s.disabled?'':' checked'}>
      <span><b>${esc(slotLabel(s))}</b> ${primarySlot(s)?'<span class="badge purple">App 默认槽位</span>':''}
      <span class="badge ${s.disabled?'neutral':'green'}">${s.disabled?'已禁用':'已启用'}</span>
      <small>${esc(s.config.error?'配置异常':tag)}</small></span></label>`
  }).join('')
  const fields=quickFields.map(([key,label,opts])=>`<div class="batch-field">
    <label>${label}<select data-field="${key}" aria-label="${label}操作">
      <option value="keep">保持原值</option><option value="set">设置</option><option value="delete">删除</option></select></label>
    ${control(key,'',opts,`aria-label="${label}" disabled`,'请选择')}</div>`).join('')
  const id=open('批量修改配置',`
    <div class="line batch-head"><b>目标槽位</b><div>${btn('select-all',null,'全选')}${btn('select-enabled',null,'仅已启用')}${btn('select-none',null,'清空')}</div></div>
    <div class="batch-targets">${choices}</div>
    <b>修改字段</b><p class="sub">选择“设置”后须填写值。删除字段请明确选择“删除”。修改后须重新预览。</p>
    ${fields}${models}
    <p class="sub batch-note">仅修改所选槽位的 config.toml 顶层字段，保留注释及 plugins、mcp_servers 和 projects 等配置表。修改前自动备份各槽位的原文件。</p>
    ${btn('batch-preview',null,'预览变更')}
    <div class="batch-preview" id="batch-preview" role="status"></div>`,
    apply,'应用到 0 个槽位',true,'',sync)
  const save=modal.querySelector('[type=submit]')
  const boxes=[...modal.querySelectorAll('[name=slots]')]
  const modes=[...modal.querySelectorAll('[data-field]')]
  const input=mode=>modal.querySelector('[name='+mode.dataset.field+']')
  const preview=modal.querySelector('[data-action="batch-preview"]')
  const panel=$('#batch-preview')
  function selection() {
    const changes={}
    for (const mode of modes) {
      if (mode.value!=='keep') changes[mode.dataset.field]=mode.value==='delete'?'':input(mode).value
    }
    return {slots:boxes.filter(b=>b.checked).map(b=>b.value),changes}
  }
  function sync() {
    const {slots,changes}=selection()
    for (const mode of modes) input(mode).disabled=mode.value!=='set'
    save.textContent=(reviewed?'确认应用到 ':'应用到 ')+slots.length+' 个槽位'
    preview.disabled=loading || !slots.length || !Object.keys(changes).length ||
      modes.some(m=>m.value==='set' && !input(m).value.trim())
    save.disabled=preview.disabled || !reviewed
  }
  function invalidate() {
    version++
    reviewed=null
    panel.innerHTML=''
    $('#form-error').textContent=''
    sync()
  }
  preview.onclick=async ()=>{
    if (preview.disabled) return
    const serial=version, data=selection()
    reviewed=null
    loading=true
    sync()
    panel.textContent='正在预览…'
    $('#form-error').textContent=''
    try {
      const {items}=await api('config/batch-quick/preview','POST',data)
      if (id!==generation || serial!==version) return
      panel.innerHTML=batchPanel(items,targets,true)
      const revisions=Object.fromEntries(items.filter(i=>i.ok && i.revision).map(i=>[i.slot,i.revision]))
      if (data.slots.every(slot=>Object.hasOwn(revisions,slot))) reviewed={...data,revisions}
      else $('#form-error').textContent='请处理预览失败的槽位后重新预览。'
      panel.scrollIntoView({block:'nearest'})
    } catch (error) {
      if (id===generation && serial===version) panel.textContent=error.message
    } finally {
      loading=false
      if (id===generation) sync()
    }
  }
  async function apply() {
    const data=reviewed
    reviewed=null
    panel.innerHTML=''
    if (!data || JSON.stringify(selection())!==JSON.stringify({slots:data.slots,changes:data.changes})) {
      throw new Error('请重新预览变更')
    }
    let result
    try { result=await api('config/batch-quick','POST',data) }
    catch (error) {
      if (error.status!==400 || !error.details?.items) throw error
      result=error.details
    }
    if (id!==generation) return
    const failed=new Set(result.items.filter(i=>!i.ok).map(i=>i.slot))
    panel.innerHTML=batchPanel(result.items,targets,false)+(failed.size?btn('batch-retry',null,'仅重试失败项'):'')
    if (failed.size) modal.querySelector('[data-action="batch-retry"]').onclick=()=>{
      boxes.forEach(b=>b.checked=failed.has(b.value))
      invalidate()
      return preview.onclick()
    }
    panel.scrollIntoView({block:'nearest'})
    reload()
  }
  for (const mode of modes) {
    const field=input(mode)
    field.oninput=field.onchange=invalidate
  }
  for (const control of [...boxes,...modes]) control.onchange=invalidate
  for (const mode of ['all','enabled','none']) {
    modal.querySelector('[data-action="select-'+mode+'"]').onclick=()=>{
      boxes.forEach((box,i)=>box.checked=mode==='all' || (mode==='enabled' && !state.slots[i].disabled))
      invalidate()
    }
  }
  sync()
}

export async function config(s,reload) {
  const slot=s.canonical || s.slot, title=slotLabel(s)+' · config.toml'
  const base='slots/'+slot+'/config'
  const id=open(title,'正在读取配置…',null,null,true)
  let data
  try { data=await api(base) }
  catch(e) { if (generation===id) { close(); toast(e.message,true) }; return }
  if (generation!==id) return
  function editor(tab) {
    let selected=tab
    const q=data.quick
    const sections=Object.entries(data.sections).map(([k,v])=>esc(k)+' ('+v+')').join(' · ')
    const history=data.backups.map(file=>`<div class="line backup"><code>${esc(file)}</code>
      <button type="button" data-file="${esc(file)}">恢复</button></div>`).join('')
    const editorId=open(title,`${tabs(['快捷配置','原始 TOML','备份记录'])}
      <section>${quickFields.map(([k,label,opts])=>field(k,label,q[k],opts)).join('')}${models}
        <p class="sub">${esc(data.provider.name)} ${esc(data.provider.wire_api)}<br>保留所有注释与配置表。留空可移除顶层字段。</p>
        <small>${sections}</small></section>
      <section><textarea spellcheck="false" aria-label="原始 TOML"></textarea></section>
      <section><p>每次保存前自动备份，保留最近 20 份。</p>${history||'<small>暂无备份</small>'}</section>`,
      async (form,id)=>{
        const changes=Object.fromEntries([...form].filter(([k,v])=>v!==(q[k]??'')))
        const payload=selected?{raw:modal.querySelector('textarea').value}:{changes}
        data=await api(base+(selected?'/raw':'/quick'),'PUT',{...payload,revision:data.revision})
        if (generation===id) close()
        toast(data.warning || '配置已保存',!!data.warning)
        reload()
      },'保存配置',true)
    modal.querySelector('textarea').value=data.raw
    function switchTo(i) {
      selected=i
      selectTab(i)
      modal.querySelectorAll('section').forEach((s,j)=>s.hidden=j!==i)
      $('#form-error').textContent=data.error || ''
      const save=modal.querySelector('[type=submit]')
      save.hidden=i===2
      save.disabled=i===2 || (i===0 && !!data.error)
    }
    modal.querySelectorAll('.tabs button').forEach((button,i)=>button.onclick=()=>switchTo(i))
    modal.querySelectorAll('[data-file]').forEach(button=>button.onclick=()=>withLock(button.form,async ()=>{
      data=await api(base+'/restore','POST',{filename:button.dataset.file,revision:data.revision})
      toast(data.warning || '已恢复备份',!!data.warning)
      if (generation===editorId) editor(0)
      reload()
    }))
    switchTo(tab)
  }
  editor(data.error?1:0)
}
