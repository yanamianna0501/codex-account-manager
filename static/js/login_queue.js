import { accountLabels, api, btn, copy, createSlot, esc, expectedAccount, icon, maskEmail, maskText, privacy, toast } from './ui.js'
import { loginWarning, targetSlot, wipe } from './import_helper.js'
import { totp } from './totp.js'

const identity=value=>esc(privacy ? maskEmail(value) : value)
const device='chatgptDeviceCode'

const labels={done:'已登录',skip:'已跳过',failed:'失败'}
const colors={done:'green',skip:'neutral',failed:'rose'}
const cancel=id=>api('login-sessions/'+id+'/cancel','POST',undefined,true)

export function startQueue(modal,items,defaults,defaultMode,reload) {
  const find=key=>modal.querySelector(key)
  const button=name=>find('[data-action="'+name+'"]')
  const body=find('.body'), foot=find('.dialog-foot')
  let index=0, item, mode, timer, active, clearCredentials, dirty=false, stopped=false, generation=0

  function counts() {
    const count=status=>items.filter(row=>row.status===status).length
    return `已完成 ${count('done')}　已跳过 ${count('skip')}　失败 ${count('failed')}`
  }
  function progress() {
    find('#import-counts').textContent=counts()
    find('#queue-strip').innerHTML=items.map((row,i)=>{
      const current=index===i
      const label=labels[row.status] || (current?'进行中':'等待')
      return `<span class="badge ${colors[row.status] || (current?'purple':'neutral')}" title="第 ${i+1} 项 · ${label}">${i+1} ${label}</span>`
    }).join('')
    find('#queue-strip').children[index]?.scrollIntoView({block:'nearest',inline:'nearest'})
  }
  function summary() {
    const remaining=items.flatMap((row,i)=>row.created && row.status!=='done'?['第 '+(i+1)+' 项']:[])
    body.innerHTML=`<h2>导入完成</h2><p>${counts()}</p>
      <div class="import-results">${items.map((row,i)=>`<div class="line"><b class="mono">第 ${i+1} 项</b>
        <span class="badge ${colors[row.status]}">${labels[row.status]}</span></div>`).join('')}</div>
      ${remaining.length?'<aside>以下新建槽位已跳过或失败，仍保留在本机，请核对后按需删除：'+esc(remaining.join('、'))+'</aside>':''}
      <span class="green">${icon('check')} 已清空导入界面中的凭据，请留意剪贴板内容。</span>`
    foot.innerHTML=btn('close',null,'完成并关闭','完成并关闭','primary')
    if (dirty) { dirty=false; reload(true) }
  }
  function enter() {
    if (stopped) return
    item=items[index]
    if (!item) return summary()
    mode=defaultMode
    body.innerHTML=`<div class="line"><h3>${index+1} / ${items.length}</h3><small id="import-counts"></small></div>
      <div id="queue-strip" aria-label="队列状态"></div>
      <aside><b>请为每个账号使用全新的无痕窗口</b>，复制授权链接后粘贴打开，避免沿用上一个 OpenAI 账号的 Cookie。换号前请关闭所有无痕窗口。</aside>
      <div id="import-auth" role="status"></div><div id="credentials"></div>`
    body.scrollTop=0
    foot.innerHTML=btn('close',null,'结束并清空导入')+btn('retry','refresh','重试当前')+btn('skip','next','跳过此账号')
    button('skip').onclick=()=>advance('skip')
    clearCredentials=credentials(modal,item)
    run(begin)
  }

  function lock(busy) {
    button('skip').disabled=button('retry').disabled=busy
  }
  // Only the newest attempt can render, poll or advance. A late start still
  // owns a server session, even when the dialog has already been dismissed.
  async function run(operation) {
    const token=++generation
    const current=()=>token===generation && !stopped
    clearTimeout(timer)
    item.status=null
    progress()
    lock(true)
    find('#import-auth').textContent='正在连接 Codex…'
    try {
      await operation(current)
    } catch (error) {
      if (current()) fail(error,operation)
    }
  }
  function fail(error,operation) {
    item.status='failed'
    progress()
    const message=privacy?maskText(error.message):error.message
    find('#import-auth').innerHTML=`<span class="rose" role="alert">${esc(message)}</span>
      ${btn('failed',null,'记为失败并继续')}`
    button('failed').onclick=()=>advance('failed')
    lock(false)
    button('retry').onclick=()=>run(operation)
    if (operation===begin) {
      find('#import-auth').insertAdjacentHTML('beforeend',switchButton())
      button('switch').onclick=switchMode
    }
  }
  function switchButton() {
    return btn('switch','swap',mode===device?'改用浏览器授权':'改用设备码')
  }
  function switchMode() {
    mode=mode===device?'chatgpt':device
    return run(begin)
  }
  async function begin(current) {
    if (active) {
      await cancel(active)
      if (!current()) return
      active=null
    }
    const slot=item.slot
    if (item.reuse || item.created) {
      find('#import-auth').textContent='正在确认槽位仍未登录…'
      const overview=await reload(true)
      if (!current()) return
      if (!overview || !targetSlot(slot,overview.slots).reuse) throw new Error('无法确认槽位仍可复用，请刷新后检查。')
    } else {
      find('#import-auth').textContent='正在新建槽位…'
      const created=await createSlot(slot,defaults)
      if (!current()) return
      item.slot=created.slot
      item.created=dirty=true
      if (created.warning) item.configWarning=created.warning
    }
    const data=await api('slots/'+item.slot+'/login/start','POST',{mode})
    if (!current()) return cancel(data.sessionId)
    active=data.sessionId
    const isDevice=mode===device
    const url=new URL(isDevice?data.verificationUrl:data.authUrl)
    if (url.protocol!=='https:') throw new Error('授权链接无效')
    find('#import-auth').innerHTML=`${item.configWarning?'<aside>'+esc(item.configWarning)+'</aside>':''}<div class="line"><b class="dot purple">等待授权 · 10 分钟内有效</b>
      ${switchButton()}</div>
      <div class="import-actions"><a class="button primary" href="${esc(url.href)}" target="_blank" rel="noopener noreferrer">${icon('link')}${isDevice?'打开验证页':'打开授权页'}</a>
      ${isDevice?`<strong class="mono">${esc(data.userCode)}</strong>`:''}
      ${btn('auth-copy','copy',isDevice?'复制设备码':'复制授权链接')}</div>`
    button('auth-copy').onclick=()=>copyValue(isDevice?data.userCode:url.href)
    button('switch').onclick=switchMode
    lock(false)
    button('retry').onclick=()=>run(begin)
    async function poll() {
      if (!current()) return
      try {
        const session=await api('login-sessions/'+data.sessionId)
        if (!current()) return
        if (session.status==='pending') {
          timer=setTimeout(poll,1200)
          return
        }
        active=null
        if (session.status!=='completed') throw new Error(session.error || '登录已结束')
        item.warning=session.warning
        dirty=true
        return run(verify)
      } catch (error) {
        if (current()) fail(error,begin)
      }
    }
    timer=setTimeout(poll,1200)
  }
  async function verify(current) {
    find('#import-auth').textContent='授权完成，正在核对账号和重复槽位…'
    await api('slots/'+item.slot+'/refresh','POST')
    if (!current()) return
    const overview=await reload(true)
    if (!current()) return
    if (!overview) throw new Error('概览刷新失败，请重试核对。')
    dirty=false
    const {actual,mismatch,peers,needsConfirm}=loginWarning(item,overview)
    item.binding=expectedAccount(overview.slots.find(s=>s.slot===item.slot))
    if (!needsConfirm && !item.warning) return advance('done')
    const warning=mismatch || peers.length?'疑似浏览器 Cookie 串号导致重复登录或账号不一致':needsConfirm?'无法确认登录身份，请核对后继续':'登录完成，请核对提示后继续'
    find('#import-auth').innerHTML=`<aside role="alert"><b>${warning}</b><br>
      ${item.warning?esc(privacy?maskText(item.warning):item.warning)+'<br>':''}导入账号 ${identity(item.account)} · 当前登录 ${actual?identity(actual):'未知'}
      ${peers.length?' · 同账号槽位 '+esc(peers.map(accountLabels(overview.slots)).join('、')):''}</aside>
      <div class="import-actions">${btn('again','logout','登出并重登当前槽位')}
        ${btn('accept','next','确认无误，继续下一个','确认无误，继续下一个','primary')}</div>`
    button('again').onclick=()=>run(logout)
    button('accept').onclick=()=>advance('done')
    // A completed session must be rechecked, never silently overwritten.
    button('retry').disabled=false
    button('retry').onclick=()=>run(verify)
  }
  async function logout(current) {
    try { await api('slots/'+item.slot+'/logout','POST',item.binding) }
    catch (error) {
      if (error.status===409 && current()) return fail(error,verify)
      throw error
    }
    if (!current()) return
    dirty=true
    return run(begin)
  }
  async function advance(status) {
    generation++
    clearTimeout(timer)
    lock(true)
    clearCredentials()
    clearCredentials=null
    wipe(item)
    item.status=status
    progress()
    find('#import-auth').textContent=labels[status]+' · 已清除本行凭据'
    if (active) {
      const id=active
      active=null
      try { await cancel(id) } catch { toast('取消登录失败，请检查本地服务',true) }
    }
    if (stopped) return
    index++
    if (status==='done') timer=setTimeout(enter,700)
    else enter()
  }
  enter()
  return leaving=>{
    stopped=true
    generation++
    clearTimeout(timer)
    clearCredentials?.()
    items.forEach(wipe)
    if (active) cancel(active).catch(()=>toast('取消登录失败，请检查本地服务',true))
    if (dirty && !leaving) reload(true)
  }
}

function copyValue(value) {
  return copy(value).catch(()=>toast('复制失败，请检查剪贴板权限',true))
}

// Clear rendered values as well as releasing the underlying row on advance.
function credentials(modal,item) {
  const find=key=>modal.querySelector(key)
  const button=name=>find('[data-action="'+name+'"]')
  const copyButton=(name,label)=>btn(name,'copy','复制',label,'ghost')
  const factor=item.factor
  const live=factor.type==='totp'
  find('#credentials').innerHTML=`<div><small>账号 / 邮箱</small><b>${identity(item.account)}</b>${copyButton('account','复制账号')}</div>
    <div><small>密码</small><code id="password"></code>
      ${item.password?btn('reveal',null,'显示')+copyButton('password','复制密码'):''}</div>
    <div><small>${live?'实时验证码':factor.type==='raw'?'原始 2FA':'2FA'}</small>
      <div id="factor"><code id="factor-value"></code>${live?'<span id="remaining"></span><progress aria-label="验证码剩余时间"></progress>':''}</div>
      ${factor.type!=='none'?copyButton('factor',live?'复制验证码':'复制原始 2FA'):''}</div>`
  const password=find('#password'), value=find('#factor-value')
  let visible=false, timer, stopped=false, counter, code=''
  button('account').onclick=()=>copyValue(item.account)
  password.textContent=item.password?'••••••••':'无'
  if (item.password) {
    const reveal=button('reveal')
    reveal.onclick=()=>{
      visible=!visible
      reveal.textContent=visible?'隐藏':'显示'
      reveal.setAttribute('aria-label',reveal.textContent)
      reveal.title=reveal.textContent
      password.textContent=visible?item.password:'••••••••'
    }
    button('password').onclick=()=>copyValue(item.password)
  }
  if (live) {
    const progress=find('#factor progress'), copyCode=button('factor')
    progress.max=factor.period
    async function tick() {
      const now=Math.floor(Date.now()/1000), left=factor.period-now%factor.period
      find('#factor').className=left<=5?'rose':'purple'
      find('#remaining').textContent=left+' 秒'
      progress.value=left
      const step=Math.floor(now/factor.period)
      if (step===counter) return
      counter=step
      copyCode.disabled=true
      value.textContent='…'
      try {
        const result=await totp(factor,now)
        if (stopped || step!==counter) return
        code=result
        const middle=Math.ceil(code.length/2)
        value.textContent=code.slice(0,middle)+' '+code.slice(middle)
        copyCode.disabled=false
      } catch {
        if (!stopped) value.textContent='无法生成，请使用验证器'
      }
    }
    copyCode.onclick=()=>{
      if (counter!==Math.floor(Date.now()/1000/factor.period)) return tick()
      return copyValue(code)
    }
    tick()
    timer=setInterval(tick,1000)
  } else if (factor.type==='raw') {
    value.textContent=privacy?'••••••••':factor.value
    button('factor').onclick=()=>copyValue(factor.value)
  } else value.textContent='无'
  return ()=>{
    stopped=true
    clearInterval(timer)
    code=password.textContent=value.textContent=''
    find('#credentials').replaceChildren()
  }
}
