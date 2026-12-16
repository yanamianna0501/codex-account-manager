import { $, api, btn, copy, displayEmail, displayHome, displayWorkspace, esc, icon, localDate, toast } from './ui.js'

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
modal.oncancel = event => { event.preventDefault(); close() }

function open(title, body, submit, label, drawer=false) {
  close()
  modal.className = drawer?'drawer':''
  modal.innerHTML = `<form><div class="dialog-head"><h2 id="modal-title">${esc(title)}</h2>
    ${btn('close','close','','关闭','ghost')}</div><div class="body">${body}</div>
    <p id="form-error" role="alert"></p><div class="dialog-foot">${btn('close',null,'取消')}
    ${label?`<button class="primary" type="submit">${esc(label)}</button>`:''}</div></form>`
  const id = generation
  modal.onclick = e => {
    if (e.target===modal || e.target.closest('[data-action="close"]')) close()
  }
  modal.onsubmit = async e => {
    e.preventDefault()
    if (!submit) return
    const button = modal.querySelector('[type=submit]')
    if (button.disabled) return
    button.disabled = true
    const form = e.target
    form.setAttribute('aria-busy','true')
    $('#form-error').textContent = ''
    try { await submit(new FormData(form),id) }
    catch (error) { if (generation===id) $('#form-error').textContent = error.message }
    finally {
      form.removeAttribute('aria-busy')
      button.disabled = !!form.querySelector('[data-validate]:invalid')
    }
  }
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
function control(name, value, options, extra='') {
  value ??= ''
  const attrs = `name="${name}" autocomplete="off" ${extra}`
  return options ? `<select ${attrs}>${[...new Set([...options,value])].map(v=>
    `<option value="${esc(v)}" ${v===value?'selected':''}>${esc(v||'默认')}</option>`).join('')}</select>` :
    `<input ${attrs} ${name==='model'?'list="models"':''} value="${esc(value)}">`
}
function field(name, label, value='', options) {
  return `<label class="field">${label}${control(name,value,options)}</label>`
}
function slotError(name,state,current) {
  if (!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(name)) return '须以字母或数字开头，仅可包含字母、数字、点、短横线和下划线'
  if (['acc1','auto','default'].includes(name)) return '该名称已保留'
  if (name===current) return '新名称须与当前名称不同'
  if (state.slots.some(s=>s.slot===name || s.canonical===name)) return '该槽位已存在'
  return ''
}
export function newSlot(state,reload) {
  open('新建槽位',`
    <label class="field">槽位名称<input name="slot" placeholder="例如 acc4 或 work" required maxlength="240" autofocus></label>
    <small id="preview">使用字母或数字开头，可包含点、短横线和下划线</small>
    ${field('model','模型','gpt-6.3-astra')}${models}${field('effort','推理强度','max',efforts)}
    <label class="toggle"><input type="checkbox" name="fast">启用 Priority 快速服务</label>
    <label class="toggle"><input type="checkbox" name="linkShared" checked>共享主账号的 AGENTS.md 和 rules</label>`,
    async (form,id)=>{
      const slot = form.get('slot')
      await api('slots','POST',{slot,model:form.get('model'),effort:form.get('effort'),
        fast:form.has('fast'),linkShared:form.has('linkShared')})
      reload()
      if (generation===id) {
        open('槽位已创建',`<p>已初始化 <b>${esc(slot)}</b>，现在可以登录 ChatGPT。</p>`,
          ()=>login(slot,reload),'立即登录')
        modal.querySelector('.dialog-foot button').textContent = '稍后登录'
      }
    },'创建槽位')
  const input = modal.querySelector('[name=slot]')
  modal.querySelector('[name=model]').required=true
  input.oninput = ()=>{
    const name=input.value
    const invalid=slotError(name,state)
    input.setCustomValidity(invalid)
    $('#preview').textContent = invalid ? input.validationMessage : '~/.codex-'+name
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
  open('重命名槽位',`
    <div class="slot-info"><strong>${esc(s.slot)}</strong><code>${esc(displayHome(s))}</code></div>
    <label class="field">新槽位名称<input name="newSlot" autocomplete="off" spellcheck="false"
      aria-describedby="preview" placeholder="例如 work" required maxlength="248" autofocus></label>
    <small id="preview" aria-live="polite"></small>
    <p class="sub">优先级、禁用列表、首选、冷却时间和配置历史备份会自动迁移。</p>`,
    async (form,id)=>{
      const newSlot=form.get('newSlot')
      const result=await api('slots/'+s.slot+'/rename','POST',{newSlot})
      changed(id,result,s.slot+' 已重命名为 '+newSlot,reload)
    },'确认重命名')
  validateChange('newSlot',name=>{
    const error=slotError(name,state,s.slot)
    $('#preview').textContent=error || '~/.codex-'+name
    $('#preview').className=!name?'':error?'rose':'purple mono'
    return error
  })
}
function accountInfo(s) {
  const account=[displayEmail(s) || s.account?.type,s.account?.planType || s.rateLimits?.planType]
    .filter(Boolean).join(' · ')
  const workspace=displayWorkspace(s)
  return `<span>${esc(account || (s.loggedIn===false?'尚未登录':'账号信息未知'))}</span>
    ${workspace?'<small>'+esc(workspace)+'</small>':''}`
}
export function activateDefault(s,state,reload) {
  const primary=state.slots.find(item=>item.slot==='acc1' || item.canonical==='acc1') || {}
  const from=s.accountId ?? s.account?.accountId, to=primary.accountId ?? primary.account?.accountId
  const same=from!=null && to!=null ? from===to :
    s.account?.email && s.account.email.toLowerCase()===primary.account?.email?.toLowerCase()
  open('切换 Codex App 账号',`
    <div class="transfer">
      <div class="slot-info"><strong>${esc(s.slot)}</strong>${accountInfo(s)}</div>
      ${icon('next')}
      <div class="slot-info"><strong>acc1 · ~/.codex</strong>${accountInfo(primary)}</div>
    </div>
    ${same?'<aside>当前主目录 acc1 与该槽位已登录同一账号</aside>':''}
    ${s.config?.quick?.cli_auth_credentials_store==='keyring'?'<aside>来源槽位使用系统钥匙串（keyring），请改为 file 并重新登录后再切换。</aside>':''}
    ${primary.config?.quick?.cli_auth_credentials_store==='keyring'?'<aside>acc1 使用系统钥匙串（keyring），不能互换。仅当 acc1 已有本地凭据时可复制。</aside>':''}
    <label class="choice"><input type="radio" name="mode" value="swap" checked>
      <span>与 acc1 互换登录态（推荐）<small>把原 ~/.codex 账号保留到 ${esc(s.slot)}，不丢失任何本地登录</small></span></label>
    <label class="choice"><input type="radio" name="mode" value="copy">
      <span>仅复制到 ~/.codex<small>覆盖默认目录登录态（原 ~/.codex 凭据会自动保留本地 0600 备份）</small></span></label>
    <label class="toggle"><input type="checkbox" name="restartDaemon">切换后重启本地 Codex app-server 守护进程</label>
    <small>若 Codex 桌面端已打开，重启守护进程或重开窗口即可生效</small>`,
    async (form,id)=>{
      const result=await api('slots/'+s.slot+'/activate-default','POST',{
        mode:form.get('mode'),restartDaemon:form.has('restartDaemon')
      })
      if (generation===id) close()
      toast('已将 '+s.slot+' 的账号切到 App'+(result.daemonRestarted?'，守护进程已重启':''))
      if (result.daemonNote) toast(result.daemonNote,true)
      await reload(true)
    },'确认切换')
  modal.className='activate-dialog'
}
export function deleteSlot(s,reload) {
  open('删除槽位',`
    <div class="slot-info"><strong>${esc(s.slot)}</strong>${accountInfo(s)}
      <code title="${esc(displayHome(s))}">~/.codex-${esc(s.slot)}</code></div>
    <div class="delete-warning">将永久删除该目录及其中的配置、会话和本地登录状态，无法撤销。主账号 acc1 不受影响。若登出失败或仍有受保护的凭据文件，删除将中止。</div>
    <label class="toggle"><input type="checkbox" name="autoLogout"${s.loggedIn!==false?' checked':''}>删除前自动通过 Codex 登出该槽位</label>
    <label class="toggle"><input type="checkbox" name="deleteBackups">同时删除该槽位的配置历史备份</label>
    <label class="field"><span>输入 <b class="mono">${esc(s.slot)}</b> 确认删除</span>
      <input name="confirmSlot" autocomplete="off" spellcheck="false" required autofocus></label>`,
    async (form,id)=>{
      const confirmSlot=form.get('confirmSlot')
      if (confirmSlot!==s.slot) throw new Error('请准确输入槽位名称')
      const result=await api('slots/'+s.slot,'DELETE',{
        confirmSlot,autoLogout:form.has('autoLogout'),deleteBackups:form.has('deleteBackups')
      })
      changed(id,result,'已删除槽位 '+s.slot,reload)
    },'确认删除')
  modal.className='delete-dialog'
  modal.querySelector('[type=submit]').className='danger'
  validateChange('confirmSlot',value=>value===s.slot?'':'请准确输入槽位名称')
}
function tabs(labels) {
  return '<div class="tabs">'+labels.map((name,i)=>btn('tab'+i,null,name,name,i?'ghost':'selected')).join('')+'</div>'
}
function selectTab(n) {
  modal.querySelectorAll('.tabs button').forEach((button,i)=>button.className=i===n?'selected':'ghost')
}
export function login(slot,reload) {
  const id = open('登录 '+slot, tabs(['浏览器授权','设备码'])+'<div id="auth"></div>')
  let task=0, active, timer
  const cancel=async sid=>{
    clearTimeout(timer)
    if (sid) await api('login-sessions/'+sid+'/cancel','POST')
  }
  teardown=()=>{task++; cancel(active).catch(e=>toast(e.message,true))}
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
      const url=new URL(data.authUrl || data.verificationUrl)
      if (url.protocol!=='https:') throw new Error('授权链接无效')
      panel.innerHTML=`<p>${index?'复制一次性设备码，在验证页面输入。':'在浏览器中完成授权，登录结果会自动同步。'}</p>
        ${index?btn('code','copy',data.userCode,'复制设备码','code'):''}
        <a class="button primary" href="${esc(url.href)}" target="_blank" rel="noopener noreferrer">${icon('link')}${index?'打开验证页面':'打开浏览器授权'}</a>
        <p class="sub dot purple" role="status">等待授权 · 10 分钟内有效</p>`
      if (index) panel.querySelector('button').onclick=()=>copy(data.userCode).catch(e=>toast(e.message,true))
      async function poll() {
        if (!current()) return
        try {
          const session=await api('login-sessions/'+active)
          if (!current()) return
          if (session.status==='pending') timer=setTimeout(poll,1200)
          else {
            active=null
            if (session.status==='completed') {
              close()
              toast('登录成功')
              reload()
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

export function balanceStatus(status) {
  const box=$('#balance-status')
  if (!box || !status) return
  box.innerHTML=`<div class="line"><b>上次均衡</b><small>${status.lastRunAt?localDate(status.lastRunAt):'尚未运行'}</small></div>
    <code>${esc(status.lastOrder?.join(' → ') || '暂无排序记录')}</code>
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
    ${toggle('respectPreferred','保持首选槽位在首位')}
    ${toggle('demoteDuplicates','同账号冗余槽位自动后置（优先分散独立额度池）')}
    <div class="slot-info" id="balance-status" role="status"></div>
    <div class="line">${btn('balance-run','refresh','立即均衡一次','使用已保存的设置运行','soft')}<small>按已保存的设置运行</small></div>`,
    async (form,id)=>{
      const enabled=form.has('enabled')
      const result=await api('auto-balance','PUT',{enabled,mode:form.get('mode'),
        intervalSec:Number(form.get('intervalSec')),respectPreferred:form.has('respectPreferred'),
        demoteDuplicates:form.has('demoteDuplicates'),runNow:enabled})
      if (generation===id) close()
      toast('均衡设置已保存'+(enabled?' · '+(result.lastError || result.lastReason):''),enabled && !!result.lastError)
      await reload()
    },'保存设置')
  modal.className='balance-dialog'
  balanceStatus(settings)
  const run=modal.querySelector('[data-action="balance-run"]')
  const save=modal.querySelector('[type=submit]')
  run.onclick=async ()=>{
    if (save.disabled) return
    run.disabled=save.disabled=true
    $('#form-error').textContent=''
    try {
      const result=await api('auto-balance/run','POST')
      if (generation===id) balanceStatus(result)
      await reload()
    } catch (error) { if (generation===id) $('#form-error').textContent=error.message }
    finally { run.disabled=save.disabled=false }
  }
}

function batchPreview(items) {
  const unchanged=items.filter(item=>item.ok && !item.changed).length
  const value=v=>v==null?'未设置':esc(JSON.stringify(v))
  return `<b>预览变更 · ${unchanged} 个槽位无变化</b>`+items.map(item=>{
    const diffs=item.diffs.map(d=>`<div><code>${esc(d.key)}</code>　
      <code>${value(d.before)}</code> → <code>${d.action==='delete'?'删除':value(d.after)}</code></div>`).join('')
    return `<section><b>${esc(item.slot)}</b>${item.ok?diffs || '无变化':'<span class="rose">'+esc(item.error)+'</span>'}</section>`
  }).join('')
}

export function batchConfig(state,reload) {
  let reviewed=false, revisions, version=0, loading=false
  const payload=form=>({
    slots:form.getAll('slots'),
    changes:Object.fromEntries(quickFields.filter(([key])=>form.has(key)).map(([key])=>[key,form.get(key)]))
  })
  const targets=state.slots.map(s=>{
    const q=s.config.quick
    const tag=[q.model || '默认模型',q.model_reasoning_effort || '默认',q.service_tier].filter(Boolean).join(' · ')
    return `<label class="choice"><input type="checkbox" name="slots" value="${esc(s.slot)}"${s.disabled?'':' checked'}>
      <span><b class="mono">${esc(s.slot)}</b> <span class="badge ${s.disabled?'neutral':'green'}">${s.disabled?'已禁用':'已启用'}</span>
      <small>${esc(s.config.error?'配置异常':tag)}</small></span></label>`
  }).join('')
  const fields=quickFields.map(([key,label,opts])=>`<div class="batch-field">
    <label class="toggle"><input type="checkbox" data-field="${key}">${label}</label>
    ${control(key,'',opts,`aria-label="${label}" disabled`)}</div>`).join('')
  const id=open('批量修改配置',`
    <div class="line batch-head"><b>目标槽位</b><div>${btn('select-all',null,'全选')}${btn('select-enabled',null,'仅已启用')}${btn('select-none',null,'清空')}</div></div>
    <div class="batch-targets">${targets}</div>
    <b>修改字段</b><p class="sub">未勾选的字段保持原值不变。勾选后留空或选择默认，将移除该顶层字段。</p>
    ${fields}${models}
    <p class="sub batch-note">仅修改 config.toml 顶层字段，保留注释和所有配置表，包括 acc1 的 plugins、mcp_servers 和 projects。修改前自动备份各槽位的原文件。</p>
    ${btn('batch-preview',null,'预览变更')}
    <div class="batch-preview" id="batch-preview" role="status"></div>`,
    async (form,id)=>{
      if (reviewed && !revisions) throw new Error('请重新预览变更')
      const result=await api('config/batch-quick','POST',{...payload(form),revisions})
      if (generation===id) close()
      toast('已应用到 '+result.updated.length+' 个槽位')
      for (const item of result.failed) toast(item.slot+'：'+item.error,true)
      await reload()
    },'应用到 0 个槽位',true)
  const save=modal.querySelector('[type=submit]')
  const boxes=[...modal.querySelectorAll('[name=slots]')]
  const checks=[...modal.querySelectorAll('[data-field]')]
  const preview=modal.querySelector('[data-action="batch-preview"]')
  const panel=$('#batch-preview')
  function sync(invalidate=true) {
    if (invalidate) {
      version++
      revisions=undefined
      panel.textContent=reviewed?'选择或内容已变化，请重新预览。':''
    }
    const count=boxes.filter(b=>b.checked).length
    for (const check of checks) modal.querySelector('[name='+check.dataset.field+']').disabled=!check.checked
    save.textContent=(revisions?'确认应用到 ':'应用到 ')+count+' 个槽位'
    preview.disabled=loading || !count || !checks.some(c=>c.checked) || save.form.hasAttribute('aria-busy')
    save.disabled=preview.disabled || (reviewed && !revisions)
  }
  preview.onclick=async ()=>{
    const serial=version
    reviewed=loading=true
    revisions=undefined
    sync(false)
    panel.textContent='正在预览…'
    $('#form-error').textContent=''
    try {
      const {items}=await api('config/batch-quick/preview','POST',payload(new FormData(save.form)))
      if (id!==generation || serial!==version) return
      panel.innerHTML=batchPreview(items)
      if (items.every(item=>item.ok)) revisions=Object.fromEntries(items.map(item=>[item.slot,item.revision]))
      else $('#form-error').textContent='请取消选择预览失败的槽位后重新预览。'
    } catch (error) {
      if (id===generation && serial===version) panel.textContent=error.message
    } finally {
      loading=false
      if (id===generation) sync(false)
    }
  }
  for (const check of checks) modal.querySelector('[name='+check.dataset.field+']').oninput=sync
  for (const checkbox of [...boxes,...checks]) checkbox.onchange=sync
  for (const mode of ['all','enabled','none']) {
    modal.querySelector('[data-action="select-'+mode+'"]').onclick=()=>{
      boxes.forEach((box,i)=>box.checked=mode==='all' || (mode==='enabled' && !state.slots[i].disabled))
      sync()
    }
  }
  sync()
}

export async function config(slot,reload) {
  const base='slots/'+slot+'/config'
  const id=open(slot+' · config.toml','正在读取配置…',null,null,true)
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
    const editorId=open(slot+' · config.toml',`${tabs(['快捷配置','原始 TOML','备份记录'])}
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
        toast('配置已保存')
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
    modal.querySelectorAll('[data-file]').forEach(button=>button.onclick=async ()=>{
      button.disabled=true
      try {
        data=await api(base+'/restore','POST',{filename:button.dataset.file,revision:data.revision})
        toast('已恢复备份')
        if (generation===editorId) editor(0)
        reload()
      } catch(e) { if (generation===editorId) $('#form-error').textContent=e.message }
      finally { button.disabled=false }
    })
    switchTo(tab)
  }
  editor(data.error?1:0)
}
