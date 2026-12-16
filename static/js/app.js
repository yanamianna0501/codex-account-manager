import { $, api, btn, copy, icon, localTime, privacy, setPrivacy, tick, toast } from './ui.js'
import { render, sortSlotsByQuota } from './cards.js'
import { activateDefault, autoBalanceDialog, balanceStatus, batchConfig, config, confirmAction, deleteSlot,
  login, newSlot, renameSlot } from './dialogs.js'

let state, request=0, dragging
function actions() {
  $('#actions').innerHTML = btn('auto','reset','重置自动路由','清除首选与冷却','ghost')+
    btn('new','plus','新建槽位','新建槽位 (N)')+btn('all','refresh','刷新全部','刷新全部 (R)','primary')+
    btn('privacy',privacy?'hide':'eye','隐私','隐私模式 (P)',privacy?'soft':'ghost',false,privacy)+
    btn('theme',document.documentElement.dataset.theme==='dark'?'sun':'moon','','切换主题','ghost')
}
actions()
$('#lens').innerHTML = icon('search')
$('#quota-sort').innerHTML = icon('sort')+'按额度排序'
$('#batch-config').innerHTML = icon('layers')+'批量配置'
$('#metrics').innerHTML = '<div class="loading"></div>'
$('#cards').innerHTML = '<div class="surface loading"></div>'.repeat(3)
async function reload(refresh=false,announce=false) {
  const id=++request
  $('#sync').textContent='正在同步账号…'
  $('#actions').classList.add('busy')
  try {
    const data = await api('overview?refresh='+(refresh?1:0))
    if (id!==request) return
    state=data
    render(state)
    balanceStatus(state.autoBalance)
    $('#sync').textContent='更新于 '+localTime(Date.now()/1000)
    if (announce) toast('已刷新全部账号')
  } catch (e) {
    if (id!==request) return
    $('#sync').textContent='同步失败'
    if (!state) {
      $('#metrics').textContent='无法连接本地服务'
      $('#cards').innerHTML=btn('all','refresh','重新连接')
    }
    toast(e.message,true)
  } finally { if (id===request) $('#actions').classList.remove('busy') }
}
async function move(slot,to) {
  const list=state.slots.map(s=>s.slot)
  const from=list.indexOf(slot)
  if (from===to || to<0 || to>=list.length || from<0 || state.overrides.CODEX_PRIORITY) return
  if (state.preferred && (slot===state.preferred || list[to]===state.preferred)) return toast('请先取消首选')
  list.splice(from,1)
  list.splice(to,0,slot)
  await api('priority','PUT',{slots:list})
  toast('调度顺序已保存')
  await reload()
}
async function action(name,slot) {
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
    if (state) render(state)
    return
  }
  if (name==='auto-balance') return autoBalanceDialog(state,reload)
  if (name==='batch-config') return batchConfig(state,reload)
  if (name==='disable-duplicates') {
    const conflicts=state.duplicateGroups.filter(g=>g.activeConflict)
    const keep=conflicts.map(g=>g.enabledSlots[0])
    const disable=conflicts.flatMap(g=>g.enabledSlots.slice(1))
    return confirmAction('禁用冗余槽位','每组保留优先级最高的 '+keep.join('、')+'，将禁用 '+disable.join('、')+'。','确认禁用',
      async ()=>{
        const latest=await api('overview?refresh=0')
        const current=latest.duplicateGroups.filter(g=>g.activeConflict)
        if (JSON.stringify(current)!==JSON.stringify(conflicts)) {
          toast('同账号分组或优先级已变化，请核对后重新确认',true)
          return reload()
        }
        try {
          for (const name of disable) await api('slots/'+name+'/disable','POST')
          toast('已禁用 '+disable.length+' 个冗余槽位')
        } finally { await reload() }
      })
  }
  if (name==='quota-sort') {
    if (!state || state.overrides.CODEX_PRIORITY || state.slots.length<2) return
    const mode=$('#quota-sort-mode').value
    const label={fiveHour:'5 小时剩余额度',weekly:'每周剩余额度',combined:'综合剩余额度',weeklyReset:'周重置优先'}[mode]
    const slots=sortSlotsByQuota(state.slots,mode,state.preferred,state.autoBalance).map(s=>s.slot)
    await api('priority','PUT',{slots})
    toast('已按'+label+'重排优先级：'+slots.join(' → '))
    return reload()
  }
  if (name==='all') return reload(true,true)
  if (name==='new') return newSlot(state || {slots:[]},reload)
  if (name==='auto') return confirmAction('重置自动路由','将取消首选并清除所有冷却，保留优先级、禁用列表和租约。','确认重置',
    async ()=>{await api('routing/auto','POST');toast('已恢复自动路由');reload()})
  const index=state.slots.findIndex(s=>s.slot===slot)
  const s=state.slots[index]
  if (!s) return
  const path='slots/'+s.canonical+'/'
  if (name==='copy') return copy(s.command)
  if (name==='activate-default') return activateDefault(s,state,reload)
  if (name==='login') return login(s.canonical,reload)
  if (name==='config') return config(s.canonical,reload)
  if (name==='rename' || name==='delete') {
    if (s.activeLeaseCount>0) return toast('该槽位仍有活跃租约，请等待进程退出后刷新',true)
    return name==='rename' ? renameSlot(s,state,reload) : deleteSlot(s,reload)
  }
  if (name==='logout') return confirmAction('登出 '+slot,'登出后，此槽位需要重新登录才能使用。','确认登出',
    async ()=>{await api(path+'logout','POST');toast('已登出');reload()},true)
  if (name==='up'||name==='down') return move(slot,index+(name==='up'?-1:1))
  if (name==='refresh') {
    await api(path+'refresh','POST')
    await reload() // Recompute account groups for the other cards too.
    toast(slot+' 已刷新')
    return
  }
  const result=name==='pin' && state.preferred===slot ?
    await api('routing/auto','POST',{clearCooldowns:false}) : await api('slots/'+slot+'/'+name,'POST')
  toast(result.disabledByEnv?'文件禁用已清除，环境变量仍在生效':'调度设置已更新')
  await reload()
}
document.addEventListener('click',async e=>{
  const b=e.target.closest('button[data-action]')
  if (!b || b.closest('dialog') || b.disabled) return
  b.disabled=true
  try { await action(b.dataset.action,b.closest('article')?.dataset.slot) }
  catch(error) { toast(error.message,true) }
  finally { b.disabled=false }
})
document.addEventListener('keydown',e=>{
  if (e.ctrlKey||e.altKey||e.metaKey||e.repeat||$('#modal').open||e.target.matches('input,select,textarea')) return
  const name={r:'all',n:'new',p:'privacy'}[e.key.toLowerCase()]
  if (name) $('#actions [data-action="'+name+'"]').click()
})
$('#search').oninput=$('#filter').onchange=()=>{if (state) render(state)}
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
cards.ondrop=e=>{
  e.preventDefault()
  const target=e.target.closest('article')?.dataset.slot
  if (dragging && target) move(dragging,state.slots.findIndex(s=>s.slot===target)).catch(e=>toast(e.message,true))
}
cards.ondragend=()=>{
  dragging=null
  cards.querySelectorAll('article').forEach(el=>el.classList.remove('target','dragging'))
}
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
        } catch (error) { $('#sync').textContent=error.message }
        finally { scheduled.delete(key) }
      },6000+(offset++*500)%4500)
    }
  }
  lastTick=Math.max(lastTick,now)
}
setInterval(()=>{
  tick()
  watchResets()
  if (state?.slots.some(s=>s.cooldown && s.cooldown.until<=Date.now()/1000) && !$('#actions').classList.contains('busy')) reload()
},1000)
setInterval(async ()=>{
  if (!state?.autoBalance?.enabled || document.hidden || dragging || $('#actions').classList.contains('busy')) return
  try {
    const status=await api('auto-balance')
    if (status.lastRunAt!==state.autoBalance.lastRunAt || !status.enabled) await reload()
  } catch (error) { $('#sync').textContent=error.message }
},15000)
reload()
