export const $ = selector => document.querySelector(selector)
export const esc = value => String(value ?? '').replace(/[&<>"']/g, c =>
  ({'&':'&amp;', '<':'&lt;', '>':'&gt;', '"':'&quot;', "'":'&#39;'})[c])

const paths = {
  eye:'M2 12s4-7 10-7 10 7 10 7-4 7-10 7S2 12 2 12ZM15 12a3 3 0 1 1-6 0 3 3 0 1 1 6 0',
  hide:'M3 3l18 18M10 5a10 10 0 0 1 2 0c6 0 10 7 10 7l-3 4M6 6l-4 6s4 7 10 7q3 0 5-2M9 9a4 4 0 0 0 6 6',
  swap:'M3 8h17l-4-4m5 12H4l4 4',
  sort:'M5 4v16m-3-3 3 3 3-3M10 5h12M10 11h8M10 17h4',
  reset:'M3 11a9 9 0 1 1 2 7M3 4v7h7M12 7v5l3 2',
  plus:'M5 12h14M12 5v14',
  refresh:'M20 10a8 8 0 0 0-14-4l-3 4m0-6v6h6m-5 4a8 8 0 0 0 14 4l3-4m0 6v-6h-6',
  moon:'M21 13A9 9 0 0 1 11 3 9 9 0 1 0 21 13Z',
  sun:'M12 8a4 4 0 1 0 .01 0M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5M17.5 17.5 19 19M5 19l1.5-1.5M17.5 6.5 19 5',
  route:'M3 6h4c5 0 5 12 10 12h4m-4-4 4 4-4 4M3 18h4l2-2m6-10h6l-4-4m4 4-4 4',
  pin:'m15 3 6 6-3 1-4 5v4l-9-9h4l5-4zM9 15l-6 6',
  copy:'M9 9h11v12H9zM15 6V3H4v12h2',
  lock:'M5 10h14v11H5zM8 10V7a4 4 0 1 1 8 0v3m-4 4v3',
  rename:'m4 16 12-12a2.8 2.8 0 0 1 4 4L8 20l-5 1zM14 6l4 4M13 21h8',
  trash:'M3 6h18M9 6V3h6v3M5 6l1 15h12l1-15M10 10v7m4-7v7',
  up:'m6 15 6-6 6 6',down:'m6 9 6 6 6-6',
  next:'M5 12h14m-6-6 6 6-6 6',
  search:'M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0Zm-2 5 6 6',
  bolt:'M14 2 4 14h7l-1 8 10-12h-7z',
  power:'M12 2v9m-5-6a9 9 0 1 0 10 0',
  tune:'M3 7h4m4 0h10M3 17h10m4 0h4M7 5h4v4H7zM13 15h4v4h-4z',
  login:'M13 4h7v16h-7M3 12h12m-5-5 5 5-5 5',
  logout:'M11 4H4v16h7m-2-8h12m-5-5 5 5-5 5',
  close:'M5 5l14 14M19 5 5 19',
  clock:'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 7v5l3 2',
  pulse:'M2 12h5l3-8 4 16 3-8h5',
  user:'M16 7a4 4 0 1 1-8 0 4 4 0 1 1 8 0M4 21v-2a8 5 0 0 1 16 0v2',
  layers:'m3 7 9-5 9 5-9 5zM3 12l9 5 9-5M3 17l9 5 9-5',
  link:'M14 3h7v7m0-7L10 14M9 5H4v15h15v-5',
  grip:'M9 5h.1M9 12h.1M9 19h.1M15 5h.1M15 12h.1M15 19h.1',
  terminal:'m4 6 6 6-6 6m9 0h7',
  check:'m4 12 5 5L20 6'
}
export function icon(name) {
  return `<svg class="icon" viewBox="0 0 24 24" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="${name==='grip'?3:1.85}" stroke-linecap="round" stroke-linejoin="round"><path d="${paths[name]}"/></svg>`
}
export function btn(action, symbol, label='', title=label, cls='', disabled=false, pressed) {
  const toggle = pressed===undefined ? '' : ` aria-pressed="${!!pressed}"`
  return `<button type="button" data-action="${action}" class="${cls} ${label?'':'square'}" aria-label="${esc(title)}" title="${esc(title)}"${toggle} ${disabled?'disabled':''}>${symbol?icon(symbol):''}${esc(label)}</button>`
}
export let privacy = false
try { privacy = ['1','true'].includes(window.localStorage.getItem('codex-privacy')) } catch {}
export function setPrivacy(value) {
  privacy = value
  try { window.localStorage.setItem('codex-privacy',value?'1':'0') } catch {}
}
export function maskEmail(email) {
  if (!email) return ''
  const [user,domain] = email.split('@')
  const part = s => s.slice(0,Math.min(2,Math.max(0,s.length-1)))+'***'
  if (!domain) return part(user)
  const dot = domain.lastIndexOf('.')
  return part(user)+'@'+(dot>0 ? part(domain.slice(0,dot))+domain.slice(dot) : part(domain))
}
export function maskPath(home,slot) {
  const name = home?.split('/').pop()
  if (/^\.codex(?:-[\w.-]+)?$/.test(name)) return '~/'+name
  return slot==='acc1' ? '~/.codex' : '~/.codex-'+slot
}
export function maskText(str) {
  return String(str ?? '').replace(/\/(?:Users|home)\/[^/\s]+/g,'~')
    .replace(/[^\s@/]+@[\w.-]+/g,maskEmail)
}
export const displayHome = s => privacy ? maskPath(s.home,s.slot) : s.home
export const displayAccountName = s => privacy ? maskText(s.accountName) : s.accountName
export function slotLabel(s,index) {
  const rank=index==null?s.rank:index+1
  return accountDisplayName(s)+(rank>0?' #'+rank:'')
}
// Index the full overview, so filtering cards never changes their ranks.
export function accountLabels(slots=[],historical=false) {
  const names=new Map()
  slots.forEach((s,i)=>{
    const label=historical?(displayAccountName(s) || '账号')+' #'+(i+1):slotLabel(s,i)
    for (const key of [s.slot,s.canonical,...(s.aliases||[])]) if (key && !names.has(key)) names.set(key,label)
  })
  return key=>names.get(key) || (historical && key?key:'未知账号')
}
export function accountDisplayName(s) {
  if (s.loggedIn!==true) return '空槽位'
  if (s.accountName) return displayAccountName(s)
  return displayEmail(s) || '未命名账号'
}
export const expectedAccount = s => s?.accountRef ? {expectedAccountRef:s.accountRef} : {}
export const displayEmail = s => privacy ? maskEmail(s.account?.email) : s.account?.email
export const displayWorkspace = s => privacy && s.account?.workspaceName ? '已隐藏工作区' : s.account?.workspaceName
export function toast(message, error=false) {
  const el = document.createElement('div')
  el.className = error ? 'toast error' : 'toast'
  el.textContent = message
  const outlet=$('#modal[open] .dialog-toasts') || $('#toasts')
  outlet.append(el)
  setTimeout(()=>el.remove(), 3600)
}
export async function api(path, method='GET', data, keepalive=false) {
  const options = { method, cache:'no-store', signal:AbortSignal.timeout(60000), keepalive }
  if (method !== 'GET') {
    options.headers = {'Content-Type':'application/json'}
    options.body = JSON.stringify(data || {})
  }
  const res = await fetch('/api/' + path, options)
  const result = await res.json()
  if (!res.ok) {
    const errors = result.failed?.map(item=>item.error).join('；')
    let message=result.error || errors || '本地服务请求失败'
    if (res.status===409) {
      if (path.endsWith('/login/start')) message='暂时无法登录，请检查活跃或未知租约及进行中的登录。'+message
      message+='。请刷新后重新确认。'
    }
    const committed=result.committed===true || result.phase==='journal_finalize_failed'
    if (committed) message='文件已经切换，日志收尾失败。请先核对两个槽位的账号，切勿盲目重试互换（swap）！'+message
    if (result.stage) {
      const stage={directory:'目录',metadata:'元数据',routing:'调度',backups:'备份'}[result.stage]
      message+='。失败阶段：'+(stage || result.stage)+'，'+(result.rolledBack?'已回滚':'未回滚')+
        (result.cleanupPending?'，仍需清理':'，无待清理项')+'。请核对目录和备份。'
    }
    throw Object.assign(new Error(message),{status:res.status,details:result,committed})
  }
  return result
}
export async function writeRouting(version,reload,path,method='POST',data={}) {
  try {
    return await api(path,method,{...data,expectedRoutingVersion:version})
  } catch (error) {
    if (error.status===409) {
      toast(error.message,true)
      error.reported=true
      await reload()
    }
    throw error
  }
}
export async function createSlot(slot,{model,effort,service_tier,linkShared}) {
  const created=await api('slots','POST',{slot,model,effort,fast:service_tier==='priority',linkShared})
  const actual=created.slot || slot
  if (service_tier!=='flex') return {slot:actual}
  const path='slots/'+actual+'/config'
  try {
    const {revision}=await api(path)
    const result=await api(path+'/quick','PUT',{changes:{service_tier},revision})
    return {slot:actual,warning:result.warning}
  } catch (error) {
    return {slot:actual,warning:'槽位已创建，但 flex 设置失败，请在配置中核对。'+error.message}
  }
}
export async function copy(text) {
  await navigator.clipboard.writeText(text)
  toast('已复制到剪贴板')
}
export const localTime = sec => sec ? new Date(sec*1000).toLocaleTimeString('zh-CN',{hour12:false}) : '—'
export function localToday() {
  const now = new Date(Date.now())
  return [now.getFullYear(),now.getMonth()+1,now.getDate()].map(n=>String(n).padStart(2,'0')).join('-')
}
const ageSources = {manual:'手动设置',login:'管理器登录',usage:'最早用量估算',session:'最早会话估算',firstSeen:'首次记录估算'}
export const ageDetail = age => age.startDate+' · '+ageSources[age.source]
export const ageLabel = age => '已活 '+(age.days===0?'<1':(age.estimated?'≥':'')+age.days)+' 天'
export const localDate = sec => new Date(sec*1000).toLocaleString('zh-CN',{month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false})
export function tick() {
  document.querySelectorAll('[data-until]').forEach(el => {
    const secs = Math.max(0, Math.ceil(Number(el.dataset.until) - Date.now()/1000))
    const days = Math.floor(secs/86400)
    const time = [Math.floor(secs/3600)%24, Math.floor(secs/60)%60,secs%60]
      .map(x=>String(x).padStart(2,'0')).join(':')
    el.textContent = secs ? (days ? days+' 天 ':'') + time + (el.dataset.reset ? ' 后重置' : '') : '等待刷新'
  })
}
