import { $, accountLabels, api, btn, copy, expectedAccount, icon, localTime, localToday, privacy, setPrivacy, slotLabel, tick, toast, writeRouting } from './ui.js'
import { availability, canReset, pinned, render, sortSlotsByQuota } from './cards.js'
import { accountAgeDialog, accountNameDialog, activateDefault, autoBalanceDialog, balanceStatus, batchConfig, batchImport, config, confirmAction, deleteSlot,
  login, newSlot, renameSlot, accountMetaDialog, alertsDialog, trendDialog } from './dialogs.js'
import { changeRest, openDegradation, openPelicans } from './degradation.js'
import { openSessions } from './sessions.js'
import { openMaintenance } from './maintenance.js'

let state, dragging, loading, lastRouting, polling=false, busy=0
let refreshPending=false, refreshing=false, announcing=false
function draw(live=false) {
  clearDrag()
  render(state,live)
  balanceStatus(state.autoBalance,state.slots)
}
const notified=new Map()
const notificationsEnabled=alerts=>alerts?.enabled && alerts.browserNotify && window.Notification?.permission==='granted'
function notifyQuota({slots,alerts}) {
  if (!notificationsEnabled(alerts)) return
  const now=Date.now()
  for (const s of slots) {
    const level=s.quotaAlerts?.level
    if (!['warn','crit'].includes(level) || !s.accountRef) continue
    const key=s.accountRef+'-'+level
    if (now-(notified.get(key)??-Infinity)<1800000) continue
    try {
      new window.Notification(level==='crit'?'额度严重不足':'额度预警',{body:slotLabel(s,slots.indexOf(s))+' · '+s.quotaAlerts.reasons.join('，')})
      notified.set(key,now)
    } catch { /* A revoked permission must not interrupt the overview. */ }
  }
}
function syncStatus(message,error=false) {
  $('#sync').textContent=message
  $('#sync').className=error?'sub rose':'sub'
}
function actions() {
  $('#actions').innerHTML = btn('auto','reset','清除首选与冷却','清除首选与冷却','ghost',!canReset(state))+
    btn('new','plus','新建槽位','新建槽位 (N)')+btn('import','login','批量导入登录','批量导入登录 (I)')+
    btn('all','refresh','刷新全部','刷新全部 (R)','primary')+
    btn('canary-batch','layers','批量检测')+
    btn('pelicans',null,'鹈鹕对比')+
    btn('sessions','layers','对话')+
    btn('maintenance','tune','维护与历史','维护与历史','ghost')+
    btn('privacy',privacy?'hide':'eye','隐私','隐私模式 (P)',privacy?'soft':'ghost',false,privacy)+
    btn('theme',document.documentElement.dataset.theme==='dark'?'sun':'moon','','切换主题','ghost')
}
actions()
$('#lens').innerHTML = icon('search')
$('#quota-sort').innerHTML = icon('sort')+'按额度重排全部'
$('#batch-config').innerHTML = icon('layers')+'批量配置'
$('#batch-detection').innerHTML = icon('layers')+'批量检测'
$('#metrics').innerHTML = '<div class="loading"></div>'
$('#cards').innerHTML = '<div class="surface loading"></div>'.repeat(3)
export function reload(refresh=false,announce=false) {
  announcing ||= announce
  if (loading) {
    refreshPending ||= refresh && !refreshing
    return loading
  }
  loading=loadOverview(refresh).finally(()=>{
    loading=null
    announcing=refreshPending=refreshing=false
    $('#actions').classList.remove('busy')
  })
  return loading
}
// A request started before a routing edit may still contain the old state.
async function reloadRouting() {
  if (loading) await loading
  return reload()
}
async function loadOverview(refresh) {
  syncStatus('正在同步账号…')
  $('#actions').classList.add('busy')
  try {
    let data
    do {
      refreshing=refresh
      refreshPending=false
      data=await api('overview?refresh='+(refresh?1:0))
      refresh=true
    } while (refreshPending)
    state=data
    notifyQuota(data)
    lastRouting=null
    draw()
    syncStatus('更新于 '+localTime(Date.now()/1000))
    if (announcing) toast('已刷新全部账号')
    return data
  } catch (e) {
    syncStatus('同步失败',true)
    if (!state) {
      $('#metrics').textContent='无法连接本地服务'
      $('#cards').innerHTML=btn('all','refresh','重新连接')
    }
    toast(e.message,true)
  }
}
function routing(path,method,data) {
  return writeRouting(state.routingVersion,reload,path,method,data)
}
async function move(slot,to) {
  const list=state.slots.map(s=>s.slot)
  const from=list.indexOf(slot)
  if (from===to || to<0 || to>=list.length || from<0 || state.overrides.CODEX_PRIORITY) return
  if (pinned(state.slots[from],state.preferred) || pinned(state.slots[to],state.preferred)) return toast('请先取消首选')
  list.splice(from,1)
  list.splice(to,0,slot)
  await routing('priority','PUT',{slots:list})
  toast('调度顺序已保存')
  await reload()
}
async function action(name,slot) {
  if (name==='clear-search') {
    $('#search').value=$('#filter').value=''
    return draw()
  }
  if (name==='theme') {
    const root=document.documentElement
    root.dataset.theme=root.dataset.theme==='dark'?'light':'dark'
    actions()
    localStorage.setItem('codex-theme',root.dataset.theme)
    return
  }
  if (name==='privacy') {
    setPrivacy(!privacy)
    if (privacy) $('#search').value=''
    actions()
    if (state) draw()
    return
  }
  if (name==='auto-balance') return autoBalanceDialog(state,reload)
  if (name==='alerts') return alertsDialog(reload)
  if (name==='canary-batch') return state ? openDegradation(state.slots,reloadRouting) : toast('请等待账号概览加载完成')
  if (name==='pelicans') return state ? openPelicans(state.slots,reloadRouting) : toast('请等待账号概览加载完成')
  if (name==='maintenance') return openMaintenance(state?.slots,reloadRouting)
  if (name==='sessions') return state ? openSessions(state.slots,slot) : toast('请等待账号概览加载完成')
  const account=accountLabels(state?.slots)
  if (name==='batch-config') return batchConfig(state,reload)
  if (name==='import') return state ? batchImport(state,reload) : toast('请等待账号概览加载完成')
  if (name==='disable-duplicates') {
    const version=state.routingVersion
    const conflicts=state.duplicateGroups.filter(g=>g.activeConflict)
    const keep=conflicts.map(g=>g.enabledSlots[0])
    const disable=conflicts.flatMap(g=>g.enabledSlots.slice(1))
    return confirmAction('禁用冗余槽位','每组保留优先级最高的 '+keep.map(account).join('、')+'，将禁用 '+disable.map(account).join('、')+'。','确认禁用',
      async ()=>{
        const latest=await api('overview?refresh=0')
        const current=latest.duplicateGroups.filter(g=>g.activeConflict)
        const members=groups=>groups.map(g=>[g.groupId,g.enabledSlots])
        if (latest.routingVersion!==version || JSON.stringify(members(current))!==JSON.stringify(members(conflicts))) {
          toast('同账号分组或优先级已变化，请核对后重新确认',true)
          return reload()
        }
        try {
          let expected=version
          for (const [i,name] of disable.entries()) {
            await writeRouting(expected,reload,'slots/'+name+'/disable')
            if (i+1<disable.length) {
              const next=await api('routing/state')
              expected=next.routingVersion
              if (next.slots.some(s=>keep.includes(s.slot) && s.disabled)) throw new Error('保留槽位已被禁用，请刷新后重新确认')
            }
          }
          toast('已禁用 '+disable.length+' 个冗余槽位')
        } catch (error) {
          if (!error.reported) await reload()
          throw error
        }
        await reload()
      })
  }
  if (name==='quota-sort') {
    if (!state || state.overrides.CODEX_PRIORITY || state.slots.length<2) return
    const mode=$('#quota-sort-mode').value
    const label={fiveHour:'5 小时剩余额度',weekly:'每周剩余额度',combined:'综合剩余额度',weeklyReset:'周重置优先'}[mode]
    const slots=sortSlotsByQuota(state.slots,mode,state.effectivePreferred,state.autoBalance).map(s=>s.slot)
    await routing('priority','PUT',{slots})
    toast('已按'+label+'重排优先级：'+slots.map(account).join(' → '))
    return reload()
  }
  if (name==='all') return reload(true,true)
  if (name==='new') return newSlot(state || {slots:[]},reload)
  if (name==='auto') {
    if (!canReset(state)) return
    const version=state.routingVersion
    return confirmAction('清除首选与冷却','将取消首选并清除所有冷却，保留优先级、禁用列表和租约。','确认清除',
      async ()=>{await writeRouting(version,reload,'routing/auto');toast('已恢复自动路由');reload()})
  }
  const index=state.slots.findIndex(s=>s.slot===slot)
  if (index<0) return
  const s={...state.slots[index],rank:index+1}
  const path='slots/'+s.canonical+'/'
  if (name==='degradation') return openDegradation(state.slots,reloadRouting,s.canonical)
  if (name==='trend') return trendDialog(s)
  if (name==='copy') return copy(s.command)
  if (name==='account-name') return accountNameDialog(s,reload)
  if (name==='account-meta') return accountMetaDialog(s,reload)
  if (name==='account-age') return accountAgeDialog(s,reload)
  if (name==='activate-default') return activateDefault(s,state,reload)
  if (name==='login') return login(s.canonical,reload,s)
  if (name==='config') return config(s,reload)
  if (name==='rename' || name==='delete') {
    if (s.activeLeaseCount>0 || s.unknownLeaseCount>0) return toast('该槽位仍有活跃或未知租约，请等待进程退出后刷新',true)
    return name==='rename' ? renameSlot(s,state,reload) : deleteSlot(s,reload)
  }
  if (name==='logout') return confirmAction('登出 '+slotLabel(s),'登出后需要重新登录才能使用。','确认登出',
    async ()=>{await api(path+'logout','POST',expectedAccount(s));toast('已登出');reload()},true)
  if (name==='up'||name==='down') return move(slot,index+(name==='up'?-1:1))
  if (name==='refresh') {
    await api(path+'refresh','POST')
    await reload() // Recompute account groups for the other cards too.
    toast(slotLabel(s)+' 已刷新')
    return
  }
  if (name==='enable' || name==='disable') return changeRest([{...s,disabled:name==='enable'}],accountLabels(state.slots),false,reloadRouting)
  if (name==='pin' && s.disabled) return
  const unpin=name==='pin' && pinned(s,state.preferred)
  const result=unpin ? await routing('routing/auto','POST',{clearCooldowns:false}) : await routing('slots/'+slot+'/'+name)
  if (name==='pin' && !unpin && availability(s)!=='ready') {
    toast('已保存首选，当前不可用，就绪前将优先调度健康槽位')
    return reload()
  }
  toast(result.disabledByEnv?'文件禁用已清除，环境变量仍在生效':'调度设置已更新')
  await reload()
}
document.addEventListener('click',async e=>{
  const b=e.target.closest('button[data-action]')
  if (!b || b.closest('dialog') || b.disabled) return
  b.disabled=true
  busy++
  try { await action(b.dataset.action,b.closest('article')?.dataset.slot) }
  catch(error) { if (!error.reported) toast(error.message,true) }
  finally {
    busy--
    if (b.dataset.action==='auto') b.disabled=!canReset(state)
    else if (b.dataset.action==='quota-sort') b.disabled=!!state.overrides.CODEX_PRIORITY || state.slots.length<2
    else b.disabled=false
  }
})
document.addEventListener('keydown',e=>{
  if (e.ctrlKey||e.altKey||e.metaKey||e.repeat||$('#modal').open||e.target.isContentEditable||e.target.matches('input,select,textarea')) return
  const name={r:'all',n:'new',p:'privacy',i:'import'}[e.key.toLowerCase()]
  if (name) $('#actions [data-action="'+name+'"]').click()
})
$('#search').oninput=$('#filter').onchange=$('#tag-filter').onchange=()=>{if (state) draw()}
const cards=$('#cards')
cards.ondragstart=e=>{
  const card=e.target.closest('article')
  if (!card?.draggable) return e.preventDefault()
  dragging=card.dataset.slot
  e.dataTransfer.setData('text/plain',dragging)
  e.dataTransfer.effectAllowed='move'
  card.classList.add('dragging')
}
cards.ondragover=e=>{
  if (!dragging) return
  e.preventDefault()
  cards.querySelector('.target')?.classList.remove('target')
  e.target.closest('article')?.classList.add('target')
}
function clearDrag() {
  if (!dragging) return
  dragging=null
  cards.querySelectorAll('article').forEach(el=>el.classList.remove('target','dragging'))
}
cards.ondrop=async e=>{
  e.preventDefault()
  const target=e.target.closest('article')?.dataset.slot
  const slot=dragging
  clearDrag()
  if (!slot || !target) return
  busy++
  try { await move(slot,state.slots.findIndex(s=>s.slot===target)) }
  catch (error) { if (!error.reported) toast(error.message,true) }
  finally { busy-- }
}
cards.ondragend=clearDrag
window.addEventListener('blur',clearDrag)
let lastTick=Date.now()/1000
const scheduled=new Set()
function watchResets() {
  const now=Date.now()/1000
  const eligible=s=>s.loggedIn===true && !s.disabled
  const windows=s=>[s.rateLimits?.fiveHour?.resetsAt,s.rateLimits?.weekly?.resetsAt]
  let offset=0
  for (const s of state?.slots || []) {
    if (!eligible(s)) continue
    const slot=s.canonical || s.slot
    for (const reset of windows(s)) {
      if (!Number.isFinite(reset) || reset<=lastTick || reset>now) continue
      const key=slot+'@'+reset
      if (scheduled.has(key)) continue
      scheduled.add(key)
      setTimeout(async ()=>{
        try {
          const current=state.slots.find(item=>(item.canonical || item.slot)===slot)
          if (!current || !eligible(current) || !windows(current).includes(reset)) return
          await api('slots/'+slot+'/refresh','POST',{automatic:true})
          await reload()
        } catch (error) { syncStatus(error.message,true) }
        finally { scheduled.delete(key) }
      },6000+(offset++*500)%4500)
    }
  }
  lastTick=Math.max(lastTick,now)
}
function mergeRouting(snapshot) {
  const old=new Map(state.slots.map(s=>[s.slot,s]))
  const slots=snapshot.slots.map(live=>{
    const prior=old.get(live.slot)
    const s={...(prior?.canonical===live.canonical?prior:{}),...live,leases:live.activeLeases}
    // Lightweight slots omit probe evidence. Refresh only the mutable blockers.
    const reasons=(s.blockingReasons || []).filter(r=>r!=='disabled' && r!=='cooling')
    s.availability=reasons[0]
    if (pinned(s,snapshot.preferred) && snapshot.preferredUnavailableReason==='unknown') s.availability='unknown'
    s.availability=availability(s)
    s.eligible=s.availability==='ready'
    return s
  })
  const groups=(state.duplicateGroups || []).map(group=>{
    const members=slots.filter(s=>s.accountGroupKey===group.groupId)
    const names=members.map(s=>s.slot)
    const enabledSlots=members.filter(s=>!s.disabled).map(s=>s.slot)
    for (const s of members) {
      s.duplicatePeers=names.filter(name=>name!==s.slot)
      s.duplicateEnabledPeers=enabledSlots.filter(name=>name!==s.slot)
    }
    return {...group,slots:names,enabledSlots,activeConflict:enabledSlots.length>1}
  }).filter(g=>g.slots.length>1)
  state={...state,...snapshot,slots,duplicateGroups:groups}
}
// Hidden pages need poll completions only for opted-in browser notifications.
const idle=()=>state && (!document.hidden || (state.alerts?.backgroundPollSec>0 && notificationsEnabled(state.alerts))) &&
  !dragging && !busy && !loading && !$('#modal').querySelector('form')?.hasAttribute('aria-busy')
async function pollRouting() {
  if (polling || !idle()) return
  const before=state
  polling=true
  try {
    const snapshot=await api('routing/state')
    if (!idle() || state!==before) return
    if (snapshot.pollRevision && snapshot.pollRevision!==state.pollRevision) return reload()
    // The one-second timer already updates countdowns.
    const signature=JSON.stringify(snapshot,(key,value)=>key==='observedAt' || key==='remainingSec'?undefined:value)
    mergeRouting(snapshot)
    if (signature!==lastRouting) draw(true)
    lastRouting=signature
    if ($('#sync').textContent.startsWith('路由同步失败')) syncStatus('路由已更新于 '+localTime(Date.now()/1000))
  } catch (error) {
    if (state===before) syncStatus('路由同步失败 · '+error.message,true)
  } finally { polling=false }
}
let today=localToday()
const expired=new Map()
setInterval(()=>{
  tick()
  watchResets()
  if (!idle() || polling) return
  const day=localToday()
  if (day!==today) {
    today=day
    return reload()
  }
  let due=false
  for (const {slot,cooldown} of state.slots) {
    if (cooldown && cooldown.until<=Date.now()/1000 && expired.get(slot)!==cooldown.until) {
      expired.set(slot,cooldown.until)
      due=true
    }
  }
  if (due) return pollRouting()
},1000)
setInterval(pollRouting,5000)
reload()
