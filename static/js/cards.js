import { $, btn, displayEmail, displayHome, displayWorkspace, esc, icon, localDate, localTime,
  maskText, privacy, tick } from './ui.js'

const remaining = window => Number.isFinite(window?.usedPercent) ? 100-window.usedPercent : null
const exhausted = limits => [limits?.fiveHour,limits?.weekly].some(w=>Number.isFinite(w?.usedPercent) && w.usedPercent>=100)
const offline = s => (s.quotaSource || s.source)==='rollout_cache'

export function sortSlotsByQuota(slots, mode, preferred, {demoteDuplicates=false}={}) {
  const now = Date.now()/1000
  const ranked = slots.map((s,index)=>{
    const five = remaining(s.rateLimits?.fiveHour), week = remaining(s.rateLimits?.weekly)
    let score = mode==='weekly' ? week : five
    if (mode==='combined' || mode==='weeklyReset') score = five!=null && week!=null ? .65*five+.35*week : five??week
    const secondary = mode==='weekly' ? five : week
    const limited = exhausted(s.rateLimits) || s.cooldown?.until>now || s.ordinaryUsageAllowed===false || s.rateLimits?.spendControlReached
    const tier = s.slot===preferred ? -1 : s.disabled ? 4 : s.loggedIn===false ? 3 :
      limited ? 2 : Number.isFinite(score) ? 0 : 1
    const reset = s.rateLimits?.weekly?.resetsAt
    if (mode==='weeklyReset' && week>0 && Number.isFinite(reset) && reset>now &&
        (s.rateLimits.fiveHour==null || five>=20)) {
      return {s,index,tier,reset,score:week,secondary:five??-Infinity}
    }
    return {s,index,tier,reset:Infinity,score,secondary:secondary??-Infinity}
  }).sort((a,b)=>a.tier-b.tier || (a.tier===0 && (a.reset-b.reset || b.score-a.score || b.secondary-a.secondary)) ||
    a.index-b.index)
  if (demoteDuplicates) {
    const seen = new Set()
    for (const item of ranked) {
      const key = item.s.accountGroupKey
      if (!key || item.tier>0) continue
      if (seen.has(key)) item.tier=1.5
      seen.add(key)
    }
    ranked.sort((a,b)=>a.tier-b.tier)
  }
  return ranked.map(item=>item.s)
}

const pct = n => Number(n.toFixed(2)) + '%'
function health(s) {
  if (s.disabled) return ['已禁用','neutral']
  if (s.cooldown?.until > Date.now()/1000) return ['冷却中','amber']
  if (s.loggedIn === false) return ['未登录','neutral']
  if (exhausted(s.rateLimits)) return ['额度耗尽','rose']
  if (s.ordinaryUsageAllowed === false || s.rateLimits?.spendControlReached) return ['额度受限','rose']
  if (!s.loggedIn) return ['状态未知','amber']
  if (remaining(s.rateLimits?.fiveHour)==null && remaining(s.rateLimits?.weekly)==null) return ['额度未知','amber']
  if (offline(s)) return ['离线快照','amber']
  if (s.stale) return ['数据过期','amber']
  return ['就绪','green']
}
function average(slots, key) {
  const seen = new Set()
  let total = 0
  for (const s of slots) {
    const used = s.rateLimits?.[key]?.usedPercent
    const account = s.accountGroupKey || s
    if (s.disabled || s.loggedIn===false || !Number.isFinite(used) || seen.has(account)) continue
    seen.add(account)
    total += Math.max(0,100-used)
  }
  return seen.size ? total/seen.size : null
}
function meter(slots, key, title, color) {
  const avg = average(slots,key)
  return `<div class="metric" title="按独立账号去重统计已启用槽位，含离线快照">
    <div><small>${title}平均剩余</small><strong>${avg===null?'—':pct(avg)}</strong></div>
    <svg class="ring ${color}" viewBox="0 0 40 40" aria-hidden="true"><circle cx="20" cy="20" r="16"/>
    <circle cx="20" cy="20" r="16" pathLength="100" stroke-dasharray="${avg??0} 100"/></svg></div>`
}
function metrics({slots,order,overrides,preferred,version,switchWarning}) {
  $('#version').textContent = version
  $('#routing').innerHTML = preferred ? icon('pin')+' 首选 '+esc(preferred) : icon('route')+' 自动路由'
  const env = Object.keys(overrides).length ? '环境变量生效　' + Object.entries(overrides).map(([k,v])=>k+'='+v).join('　') +
    '　环境优先级覆盖文件设置，环境禁用项需在启动环境中解除。' : ''
  $('#notice').hidden = !env && !switchWarning
  $('#notice').textContent = [switchWarning,env].filter(Boolean).join('　')
  const ready = slots.filter(s=>health(s)[0]==='就绪').length
  const cool = slots.filter(s=>s.cooldown?.until>Date.now()/1000).length
  const leases = slots.reduce((sum,s)=>sum+s.activeLeaseCount,0)
  $('#metrics').innerHTML = `
    <div class="metric"><div><small>总槽位</small><strong>${slots.length}<span class="green dot">${ready} 就绪</span></strong></div></div>
    <div class="metric chain" title="同等负载下的调度顺序，实际调度还会考虑冷却及租约"><div><small>当前调度顺序</small>
      <div class="flow">${order.map(s=>'<b>'+esc(s)+'</b>').join(icon('next')) || '暂无启用槽位'}</div></div></div>
    ${meter(slots,'fiveHour','5 小时','green')}${meter(slots,'weekly','每周','purple')}
    <div class="metric counts"><div><small>活跃租约</small><strong>${leases}</strong></div>
    <div><small>冷却中</small><strong class="${cool?'amber':''}">${cool}</strong></div></div>`
}
function bar(title, data) {
  const used = data?.usedPercent
  const ok = Number.isFinite(used)
  const remaining = ok ? Math.min(100, Math.max(0, 100 - used)) : 0
  const tone = !ok ? 'neutral' : used>=85?'rose':used>=60?'amber':'green'
  return `<section class="quota ${tone}"><div class="line"><b>${esc(title)}</b>
    ${ok?`<small>已用 ${pct(used)}</small><strong>剩余 ${pct(remaining)}</strong>`:'<small>暂无额度数据</small>'}</div>
    ${ok?`<progress max="100" value="${remaining}" aria-label="${esc(title)}剩余"></progress>`:'<div class="missing-quota"></div>'}
    <div class="line sub">${data?.resetsAt?`<span>${icon('clock')}<time data-reset="1" data-until="${esc(data.resetsAt)}"></time></span><span>${localDate(data.resetsAt)}</span>`:'重置时间未知'}</div></section>`
}
function poolBars(pool, main=false) {
  return ((main || pool?.fiveHour)?bar('5 小时额度',pool?.fiveHour):'') +
    ((main || pool?.weekly)?bar('每周额度',pool?.weekly):'') +
    (pool?.otherWindows || []).map(w=>bar(w.windowDurationMins ? w.windowDurationMins+' 分钟额度':'其他额度',w)).join('')
}
function credits(pool) {
  const c = pool?.credits
  return [c && '积分 '+ (c.unlimited?'不限':c.balance ?? (c.hasCredits?'可用':'无')),
    pool?.rateLimitReachedType, pool?.spendControlReached && '已达消费上限',
    pool?.individualLimit && '个人剩余 '+pool.individualLimit.remainingPercent+'%']
}
function quota(s) {
  const pool = s.rateLimits
  const extra = Object.entries(s.rateLimitsByLimitId || {}).filter(([key])=> key!==(pool?.limitId || 'codex'))
  const tags = [...credits(pool), s.ordinaryUsageAllowed!=null && (s.ordinaryUsageAllowed?'常规用量可用':'常规用量受限'),
    s.rateLimitResetCredits && '重置次数 '+s.rateLimitResetCredits.availableCount].filter(Boolean)
  const live = ['rpc','live'].includes(s.quotaSource || s.source) && !s.stale, cached = offline(s)
  const error = s.probeError || s.warning
  const stamp = typeof s.snapshotTimestamp==='number' ? s.snapshotTimestamp : Date.parse(s.snapshotTimestamp)/1000
  return `<div class="quotas">${poolBars(pool,true)}
    ${tags.length?`<div class="tags">${tags.map(t=>'<small>'+esc(t)+'</small>').join('')}</div>`:''}
    ${extra.length?`<details><summary>其他额度池 · ${extra.length}</summary>${extra.map(([k,p])=>
      '<h4>'+esc(p.limitName||k)+'</h4>'+poolBars(p)+'<small>'+esc(credits(p).filter(Boolean).join(' · '))+'</small>').join('')}</details>`:''}
    ${s.stale || error ? `<div class="probe-note" role="status">
      ${s.stale?'<b>数据过期'+(s.lastGoodAt?' · 上次成功 '+localDate(s.lastGoodAt):'')+'</b>':''}
      ${error?`<span>${esc(privacy?maskText(error):error)}</span>`:''}</div>`:''}
    <div class="line source"><span class="dot ${live?'green':cached || s.stale?'amber':'neutral'}">${live?'实时 RPC':cached?'离线快照':s.stale?'上次实时额度':'实时查询不可用'}</span>
    ${cached && Number.isFinite(stamp) ? '<small>快照 '+localDate(stamp)+'</small>' : ''}
    <small>${error?'尝试于':'刷新于'} ${localTime(s.lastAttemptAt ?? s.refreshedAt)}</small></div></div>`
}
function tokens(n) {
  if (!Number.isFinite(n)) return '—'
  for (const [base,suffix] of [[1e9,'B'],[1e6,'M'],[1e3,'K']]) {
    if (n>=base) return (n/base).toFixed(1)+suffix
  }
  return String(n)
}
function formatDuration(sec) {
  if (!Number.isFinite(sec)) return '—'
  const h=Math.floor(sec/3600), m=Math.floor(sec/60)%60, s=Math.floor(sec%60)
  return [h && h+'h',m && m+'m',(s || !h && !m) && s+'s'].filter(Boolean).join(' ')
}
function dailyChart(buckets) {
  if (!Array.isArray(buckets)) return ''
  const days = buckets.filter(d=>/^\d{4}-\d\d-\d\d/.test(d?.startDate) && Number.isFinite(d.tokens))
    .sort((a,b)=>a.startDate.localeCompare(b.startDate)).slice(-14)
  if (!days.length) return ''
  const max = Math.max(1,...days.map(d=>d.tokens)), step = 280/days.length, width = Math.min(22,step*.7)
  const bars = days.map((d,i)=>{
    const height = Math.max(2,60*d.tokens/max)
    return `<rect x="${step*(i+.5)-width/2}" y="${62-height}" width="${width}" height="${height}" rx="3"><title>${esc(d.startDate.slice(0,10))} · ${tokens(d.tokens)} tokens</title></rect>`
  }).join('')
  return `<svg class="daily-chart" viewBox="0 0 280 64" role="img" aria-label="最近 ${days.length} 天 Token 用量">${bars}</svg>
    <div class="line sub"><span>${esc(days[0].startDate.slice(0,10))}</span>
    ${days.length>1?'<span>'+esc(days.at(-1).startDate.slice(0,10))+'</span>':''}</div>`
}
function usagePanel(usage) {
  if (!usage?.summary && !usage?.dailyUsageBuckets?.length) return ''
  const info = usage.summary || {}
  const lifetime = tokens(info.lifetimeTokens)
  const streak = info.currentStreakDays
  return `<details class="usage-panel"><summary>用量统计${lifetime!=='—'?' · 累计 '+lifetime+' tokens':''}
    ${Number.isFinite(streak)?'<span>连续 '+streak+' 天</span>':''}</summary>
    <div class="usage-grid">
      <div>累计 Token<b>${lifetime}</b></div><div>单日峰值<b>${tokens(info.peakDailyTokens)}</b></div>
      <div>最长单轮<b>${formatDuration(info.longestRunningTurnSec)}</b></div>
      <div>连续天数 · 当前 / 最长<b>${esc(streak??'—')} / ${esc(info.longestStreakDays??'—')}</b></div>
    </div>${dailyChart(usage.dailyUsageBuckets)}</details>`
}
function duplicateBadge(s) {
  if (!s.duplicatePeers?.length) return ''
  if (!s.disabled && s.duplicateEnabledPeers?.length) {
    return `<span class="badge amber" title="多个启用槽位登录了同一 ChatGPT 账号，共享同一份 5h/周额度；建议禁用冗余槽位或切换为其他账号">与 ${esc(s.duplicateEnabledPeers.join('、'))} 同账号</span>`
  }
  if (s.disabled && s.duplicateEnabledPeers?.length) {
    return `<span class="badge neutral">与 ${esc(s.duplicatePeers.join('、'))} 同账号（本槽位已禁用）</span>`
  }
  return `<span class="badge neutral">与已禁用的 ${esc(s.duplicatePeers.join('、'))} 同账号</span>`
}
function card(s,index,state) {
  const [status,tone] = health(s)
  const q = s.config.quick
  const plan = s.account?.planType || s.rateLimits?.planType
  const pin = state.preferred===s.slot
  const primary = s.slot==='acc1'
  const alias = s.symlink || (!primary && (s.protected || s.canonical==='acc1'))
  const locked = primary || alias
  const lockTitle = primary ? '默认目录 ~/.codex 受保护，禁止重命名或删除' : '目录别名受保护，请使用真实槽位'
  const auth = s.loggedIn ? '登出' : '登录'
  const fixed = !!state.overrides.CODEX_PRIORITY || pin
  const home = displayHome(s), workspace = displayWorkspace(s)
  const email = displayEmail(s) || s.account?.type || (s.loggedIn?'已登录':s.loggedIn===false?'尚未登录':'无法确认登录状态')
  return `<article class="surface card ${s.disabled?'disabled':''}" data-slot="${esc(s.slot)}" draggable="${!fixed}">
    <div class="card-head">
      <div class="line"><span class="rank" title="拖动调整优先级">${icon('grip')}#${index+1}</span>
        <h3>${esc(s.slot)}</h3>${plan?`<span class="badge purple plan">${esc(plan)}</span>`:''}
        <span class="badge dot health ${tone}">${status}</span>
      </div>
      <div class="flags">
        ${primary?`<span title="~/.codex 为 Codex 默认目录，禁止重命名或删除；可正常登录、登出或切换账号">${icon('lock')}默认主目录</span>`:''}
        ${alias?`<span>${icon('lock')}目录别名</span>`:''}
        ${pin?`<span class="purple">${icon('pin')}首选</span>`:''}
        ${duplicateBadge(s)}
        ${status!=='额度耗尽' && exhausted(s.rateLimits)?'<span class="badge rose">额度耗尽</span>':''}
        ${q.service_tier==='priority'?`<span class="amber">${icon('bolt')}Priority</span>`:''}
        ${locked?'':btn('activate-default','swap','切到 App',s.loggedIn===false?'请先登录该槽位':'切到 App','soft',s.loggedIn===false)}
      </div>
      <div class="identity">${icon('user')}<div>${esc(email)}${workspace?'<small>'+esc(workspace)+'</small>':''}</div></div>
      <div class="path" title="${esc(home)}">${icon('terminal')}<code>${esc(home)}</code>${btn('copy','copy','',privacy?'复制 CODEX_HOME 命令':'复制 '+s.command,'ghost')}</div>
    </div>
    ${s.cooldown?.until>Date.now()/1000?`<aside>冷却剩余 <time data-until="${s.cooldown.until}"></time>${btn('cooldown/clear',null,'清除冷却','清除冷却','ghost')}</aside>`:''}
    ${quota(s)}
    ${usagePanel(s.usage)}
    <div class="meta">
      <div class="line"><span>${icon('layers')}${esc(q.model || '默认模型')} <b>${esc(q.model_reasoning_effort || '默认')}</b></span>
      <details class="lease"><summary class="${s.activeLeaseCount?'purple':''}">${icon('pulse')}租约 ${s.activeLeaseCount}</summary>
      <div class="surface pop">${s.leases.map(l=>`<div>PID ${l.pid} · UID ${esc(l.uid)}<br>${esc(privacy?maskText(l.command):l.command)}<br>${esc(l.startedAt)}<br>${esc(l.file)}</div>`).join('') || '暂无活跃租约'}</div></details></div>
      <small>Provider　${esc(q.model_provider || '默认')}${s.config.error?' · 配置异常':''}</small>
    </div>
    <div class="controls">
      <div class="line">
        <div>${btn('up','up','','上移','ghost',fixed||index===0||state.slots[index-1]?.slot===state.preferred)}
        ${btn('down','down','','下移','ghost',fixed||index===state.slots.length-1||state.slots[index+1]?.slot===state.preferred)}</div>
        ${btn('pin','pin',pin?'取消首选':'设为首选',pin?'取消首选，保留冷却':'设为首选',pin?'soft':'ghost',s.disabled)}
        ${btn(s.disabled?'enable':'disable','power',s.disabled?'启用':'禁用',s.disabled?'启用':'禁用','ghost')}
        ${btn('rename',locked?'lock':'rename','重命名',locked?lockTitle:'重命名','ghost',locked)}
      </div>
      <div class="buttons">${btn('config','tune','配置')}${btn('refresh','refresh','刷新')}
      ${btn(s.loggedIn?'logout':'login',s.loggedIn?'logout':'login',auth,alias?'请使用真实槽位，主账号请使用 acc1':auth,s.loggedIn?'':'soft',alias)}
      ${btn('delete',locked?'lock':'trash','删除',locked?lockTitle:'删除','remove',locked)}</div>
    </div></article>`
}
function fleetTools({slots,duplicateGroups=[],autoBalance={}}) {
  const conflicts = duplicateGroups.filter(g=>g.activeConflict)
  const banner = $('#dup-banner')
  banner.hidden = !conflicts.length
  banner.innerHTML = conflicts.length ? `<span><b>同账号冲突：</b>${conflicts.map(g=>
    esc(g.enabledSlots.join(' 与 '))+' 登录了同一账号，共享额度池').join('；')}</span>
    ${btn('disable-duplicates','power','禁用冗余槽位')}` : ''
  const button = $('#auto-balance')
  const {enabled,intervalSec,mode,lastRunAt} = autoBalance
  const strategy = {fiveHour:'5 小时剩余优先',weekly:'每周剩余优先',combined:'综合剩余',weeklyReset:'周重置优先'}[mode]
  const interval = intervalSec%60 ? intervalSec+'s' : intervalSec/60+'m'
  button.disabled = false
  button.className = enabled ? 'green dot' : ''
  button.innerHTML = enabled ? '自动均衡 · '+esc(interval) : icon('clock')+'自动均衡'
  button.title = (strategy || '自动额度均衡')+' · 上次运行 '+(lastRunAt?localDate(lastRunAt):'尚未运行')
  $('#batch-config').disabled = !slots.length
}
export function render(state) {
  metrics(state)
  fleetTools(state)
  const reason = state.overrides.CODEX_PRIORITY ? 'CODEX_PRIORITY 已覆盖优先级' :
    state.slots.length<2 ? '至少需要两个槽位' : ''
  $('#quota-sort').disabled = !!reason
  $('#quota-sort').title = reason || '按全部槽位的剩余额度重排优先级，首选保持置顶'
  const query = $('#search').value.toLowerCase().trim()
  const filter = $('#filter').value
  const categories = {'额度耗尽':'额度受限','额度未知':'状态未知','离线快照':'状态未知','数据过期':'状态未知'}
  const shown = state.slots.filter(s=>{
    const [status]=health(s)
    return (!filter || status===filter || categories[status]===filter) &&
      [s.slot,s.account?.email,s.account?.workspaceName].join(' ').toLowerCase().includes(query)
  })
  $('#count').textContent = shown.length
  $('#cards').innerHTML = shown.map(s=>card(s,state.slots.indexOf(s),state)).join('') ||
    `<div class="empty surface">${state.slots.length?'没有符合条件的槽位': '还没有账号槽位'+btn('new','plus','新建槽位','新建槽位','primary')}</div>`
  tick()
}
