import { degradationBadge } from './degradation.js'
import { $, accountDisplayName, accountLabels, ageDetail, ageLabel, btn, displayAccountName, displayEmail, displayWorkspace, esc, icon, localDate, localTime,
  maskText, privacy, tick } from './ui.js'

const remaining = window => Number.isFinite(window?.usedPercent) ? 100-window.usedPercent : null
const exhausted = limits => [limits?.fiveHour,limits?.weekly].some(w=>Number.isFinite(w?.usedPercent) && w.usedPercent>=100)
const offline = s => (s.quotaSource || s.source)==='rollout_cache'

const statuses={
  ready:['就绪','green'],cooling:['冷却中','amber'],exhausted:['额度耗尽','rose'],
  limited:['额度受限','rose'],logged_out:['未登录','neutral'],disabled:['已禁用','neutral'],
  unknown:['状态未知','amber'],missing:['槽位不存在','rose']
}
const cached=s=>s.stale || s.probeError!=null || !!(s.quotaSource || s.source) && !['rpc','live'].includes(s.quotaSource || s.source)
const hasQuota=s=>[s.rateLimits?.fiveHour,s.rateLimits?.weekly].some(w=>remaining(w)!=null)
export function availability(s) {
  if (s.disabled) return 'disabled'
  if (s.loggedIn===false) return 'logged_out'
  if (s.cooldown?.until>Date.now()/1000) return 'cooling'
  if (s.quotaExhausted || exhausted(s.rateLimits)) return 'exhausted'
  if (s.ordinaryUsageAllowed===false || s.rateLimits?.spendControlReached) return 'limited'
  if (s.availability) return s.availability
  return s.loggedIn===true && hasQuota(s) && !cached(s)?'ready':'unknown'
}
const tiers={ready:0,unknown:3,cooling:4,limited:4,exhausted:4,logged_out:5,disabled:6}
export function sortSlotsByQuota(slots, mode, preferred, {demoteDuplicates=false}={}) {
  const now = Date.now()/1000
  const ranked = slots.map((s,index)=>{
    const five = remaining(s.rateLimits?.fiveHour), week = remaining(s.rateLimits?.weekly)
    let score = mode==='weekly' ? week : five
    if (mode==='combined' || mode==='weeklyReset') score = five!=null && week!=null ? .65*five+.35*week : five??week
    const secondary = mode==='weekly' ? five : week
    const status=availability(s)
    let tier=tiers[status]
    if (status==='ready' && s.slot===preferred) tier=-1
    if (status==='unknown' && s.loggedIn && hasQuota(s) && cached(s)) tier=2
    score??=-Infinity
    const reset = s.rateLimits?.weekly?.resetsAt
    if (mode==='weeklyReset' && week>0 && Number.isFinite(reset) && reset>now &&
        (s.rateLimits.fiveHour==null || five>=20)) {
      return {s,index,tier,reset,score:week,secondary:five??-Infinity}
    }
    return {s,index,tier,reset:Infinity,score,secondary:secondary??-Infinity}
  }).sort((a,b)=>a.tier-b.tier || ((a.tier===0 || a.tier===2) && (a.reset-b.reset || b.score-a.score || b.secondary-a.secondary)) ||
    a.index-b.index)
  if (demoteDuplicates) {
    const seen = new Set()
    for (const item of ranked) {
      const key = item.s.accountGroupKey
      if (!key || item.tier>0) continue
      if (seen.has(key)) item.tier=1
      seen.add(key)
    }
    ranked.sort((a,b)=>a.tier-b.tier)
  }
  return ranked.map(item=>item.s)
}

const pct = n => Number(n.toFixed(2)) + '%'
function health(s) {
  const status=availability(s)
  if (status==='unknown' && s.loggedIn) {
    if (!hasQuota(s)) return ['额度未知','amber']
    if (offline(s)) return ['离线快照','amber']
    if (s.stale) return ['数据过期','amber']
  }
  return statuses[status]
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
export const pinned=(s,preferred)=>!!preferred && (s?.slot===preferred || s?.aliases?.includes(preferred))
export function canReset(state) {
  return !!state && (!!state.preferred || state.slots.some(s=>s.cooldown?.until>Date.now()/1000))
}
function metrics({slots,order,overrides,preferred,effectivePreferred,preferredUnavailableReason,
  version,switchWarning,ageWarning,nameWarning,metaWarning,indexWarning,quotaHistoryWarning,alerts,activeLeaseTotal,unknownLeaseTotal,autoBalance}) {
  $('#version').textContent = version
  const account=accountLabels(slots)
  const unavailable=preferred && !effectivePreferred
  const reason=statuses[preferredUnavailableReason]?.[0] || '状态未知'
  $('#routing').className='badge '+(unavailable?'amber':'purple')
  $('#routing').innerHTML=preferred ? icon('pin')+' 首选 '+esc(account(preferred))+(unavailable?' · 暂不可用：'+reason:'') : icon('route')+' 自动路由'
  const byName=new Map(slots.map(s=>[s.slot,s]))
  function chip(name) {
    const s=byName.get(name)
    if (!s) return '<b>'+esc(account(name))+'</b>'
    const [status,tone]=health(s)
    const effective=name===effectivePreferred, waiting=pinned(s,preferred) && !effective
    const label=waiting?'首选暂不可用：'+reason:effective?'当前生效的首选':status
    return `<b class="${effective?'effective':waiting?'waiting':tone==='green'?'':tone}" title="${label}">${effective || waiting?icon('pin'):''}${esc(account(name))}${tone==='green'?'':' · '+status}</b>`
  }
  const disabled=slots.filter(s=>s.disabled)
  const unknown=unknownLeaseTotal ?? slots.reduce((n,s)=>n+(s.unknownLeaseCount || 0),0)
  const env = Object.keys(overrides).length ? '环境变量生效　' + Object.keys(overrides).join('　') +
    '　环境优先级覆盖文件设置，环境禁用项需在启动环境中解除。' : ''
  const notices = [unknown && '租约未知 '+unknown+' 项，相关槽位的登录、登出、改名、删除和切换将被阻止，请核对进程和租约文件。',
    switchWarning,ageWarning,nameWarning,metaWarning,indexWarning,quotaHistoryWarning,alerts?.warning,env,autoBalance?.enabled && !overrides.CODEX_PRIORITY && '自动均衡已开启，下次均衡可能改变手动拖动后的顺序。'].filter(Boolean)
  $('#notice').hidden = !notices.length
  $('#notice').textContent = notices.join('　')
  const ready = slots.filter(s=>health(s)[0]==='就绪').length
  const cool = slots.filter(s=>s.cooldown?.until>Date.now()/1000).length
  const leases=activeLeaseTotal ?? slots.reduce((sum,s)=>sum+(s.activeLeaseCount || 0),0)
  const spent=slots.filter(s=>s.quotaExhausted || s.availability==='exhausted' || exhausted(s.rateLimits)).length
  $('#metrics').innerHTML = `
    <div class="metric"><div><small>总槽位</small><strong>${slots.length}<span class="green dot">${ready} 就绪</span></strong></div></div>
    <div class="metric chain" title="同等负载下的调度顺序，实际调度还会考虑冷却及租约"><div><small>槽位调度顺序</small>
      <div class="flow">${order.map(chip).join(icon('next')) || '暂无启用槽位'}</div>
      ${disabled.length?'<div class="flow">'+disabled.map(s=>chip(s.slot)).join('')+'</div>':''}</div></div>
    ${meter(slots,'fiveHour','5 小时','green')}${meter(slots,'weekly','每周','purple')}
    <div class="metric counts"><div><small>活跃租约</small><strong>${leases}</strong></div>
    <div class="exceptions">${[['耗尽',spent,'rose'],['冷却中',cool,'amber'],['禁用',disabled.length,'neutral'],['租约未知',unknown,'rose']]
      .filter(([,count])=>count).map(([label,count,tone])=>`<b class="${tone}">${label} ${count}</b>`).join('')}</div></div>`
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
function alertBadge(s) {
  const a=s.quotaAlerts
  if (!a || s.stale || s.loggedIn!==true || availability(s)==='cooling') return ''
  const risk=[['5 小时',a.fiveHourEta],['每周',a.weeklyEta]]
    .filter(([,eta])=>eta?.willExhaustBeforeReset && Number.isFinite(eta.etaSec))
    .sort(([,x],[,y])=>x.etaSec-y.etaSec)
  const level={crit:'严重',warn:'预警'}[a.level]
  if (!level && !risk.length) return ''
  const eta=risk.map(([name,v])=>name+'额度约 '+Math.ceil(v.etaSec/60)+' 分钟后耗尽')
  const title=[...(a.reasons||[]),...eta].join(' · ')
  return `<span class="badge quota-alert ${a.level==='crit'?'rose':'amber'}" title="${esc(privacy?maskText(title):title)}">${esc([level,eta[0]].filter(Boolean).join(' · '))}</span>`
}

function cooldownPanel(cd) {
  if (!(cd?.until>Date.now()/1000)) return ''
  const hint=[cd.reason || cd.category,cd.scope].filter(Boolean).join(' · ')
  return `<aside>冷却剩余 <time data-until="${esc(cd.until)}"></time>
    ${hint?`<small>${esc(privacy?maskText(hint):hint)}</small>`:''}
    ${cd.category?'':btn('cooldown/clear',null,'清除冷却','清除冷却','ghost')}</aside>`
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
    ${btn('trend','pulse','趋势','查看额度趋势','ghost')}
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
function ageBadge({accountAge:age,loggedIn}) {
  if (!age || loggedIn===false) return ''
  return btn('account-age','clock',ageLabel(age),ageDetail(age)+' · 点击校准起始日期','badge account-age',age.canEdit===false)
}
function duplicateBadge(s,account) {
  if (!s.duplicatePeers?.length) return ''
  if (!s.disabled && s.duplicateEnabledPeers?.length) {
    return `<span class="badge amber" title="多个启用槽位登录了同一 ChatGPT 账号，共享同一份 5h/周额度；建议禁用冗余槽位或切换为其他账号">与 ${esc(s.duplicateEnabledPeers.map(account).join('、'))} 同账号</span>`
  }
  if (s.disabled && s.duplicateEnabledPeers?.length) {
    return `<span class="badge neutral">与 ${esc(s.duplicatePeers.map(account).join('、'))} 同账号（本槽位已禁用）</span>`
  }
  return `<span class="badge neutral">与已禁用的 ${esc(s.duplicatePeers.map(account).join('、'))} 同账号</span>`
}
function accountLine(s,plan) {
  const name=displayAccountName(s)
  const title=name?'改账号名 · '+name:'为账号设置显示名'
  const label=s.accountRef && s.loggedIn ? `<button type="button" class="account-name ghost" data-action="account-name"
    title="${esc(title)}" aria-label="${esc(title)}">改账号名${icon('rename')}</button>` : ''
  const meta=s.accountMeta || {}, tags=(meta.tags || []).map(tag=>`<span class="tag-chip">${esc(privacy?maskText(tag):tag)}</span>`).join('')
  const indicator=meta.note?'<span class="badge" title="有备注">备注</span>':''
  const edit=s.accountRef && s.loggedIn ? btn('account-meta','tune','编辑标签与备注','编辑账号标签与备注','ghost') : ''
  return label || plan || tags || indicator || edit ? `<div class="line account-line">${label}${tags}${indicator}${edit}${plan?'<span class="badge purple plan">'+esc(plan)+'</span>':''}</div>`:''
}
function leasePanel(s) {
  const count=s.activeLeaseCount || 0
  const unknown=s.unknownLeaseCount || s.leaseDiagnostics?.unknown || (s.leaseStatus==='unknown'?1:0)
  const label=icon('pulse')+'租约 '+count
  if (!count && !unknown) return '<span>'+label+'</span>'
  const rows=(s.activeLeases || s.leases || []).map(l=>{
    const start=l.startedAtUnix?localDate(l.startedAtUnix):l.startedAt
    const info=['PID '+l.pid,l.uid!=null?'UID '+l.uid:'',l.mode,l.format].filter(Boolean).join(' · ')
    return '<div>'+[info,start,l.cwd && (privacy?'工作目录已隐藏':l.cwd),l.format==='v2'?l.file:'']
      .filter(Boolean).map(esc).join('<br>')+'</div>'
  }).join('')
  return `<details class="lease"><summary class="${unknown?'rose':'purple'}">${label}${unknown?' · 未知 '+unknown:''}</summary>
    <div class="surface pop">${unknown?'<b class="rose">租约未知，请核对进程后再操作。</b>':''}${rows}</div></details>`
}
function card(s,index,state,account) {
  if (!s.config) return `<article class="surface card" data-slot="${esc(s.slot)}"><div class="card-head">
    <span class="rank">#${index+1}</span><h3>${esc(accountDisplayName(s))}</h3>新发现的槽位，请刷新获取账号信息。${btn('refresh','refresh','刷新')}</div></article>`
  const [status,tone] = health(s)
  const q = s.config.quick
  const plan = s.account?.planType || s.rateLimits?.planType
  const pin=pinned(s,state.preferred)
  const waiting=pin && state.effectivePreferred!==s.slot
  const pinLabel=pin?'取消首选':availability(s)==='ready'?'设为首选':'设为首选（就绪后生效）'
  const primary = s.slot==='acc1'
  const alias = s.symlink || (!primary && (s.protected || s.canonical==='acc1'))
  const locked = primary || alias
  const lockTitle = primary ? '默认目录 ~/.codex 受保护，禁止重命名或删除' : '目录别名受保护，请使用真实槽位'
  const fixed = !!state.overrides.CODEX_PRIORITY || pin
  const workspace = displayWorkspace(s)
  const email = displayEmail(s) || s.account?.type || (s.loggedIn?'已登录':s.loggedIn===false?'尚未登录':'无法确认登录状态')
  const accountName=accountDisplayName(s)
  return `<article class="surface card ${s.disabled?'disabled':''}" data-slot="${esc(s.slot)}" draggable="${!fixed}">
    <div class="card-head">
      <div class="line"><span class="rank" title="拖动调整优先级">${icon('grip')}#${index+1}</span>
        <h3><bdi>${esc(accountName)}</bdi></h3>
        <span class="badge dot health ${tone}">${status}</span>
      </div>
      ${accountLine(s,plan)}
      <div class="flags">
        ${primary?`<span class="slot-name purple" title="默认槽位 ~/.codex 受保护，禁止重命名或删除">${icon('lock')}默认 · ~/.codex</span>`:''}
        ${ageBadge(s)}
        ${alertBadge(s)}
        ${degradationBadge(s.degradation)}
        ${btn('degradation',null,'检测降智','查看鹈鹕图、人工判定与手动检测','ghost canary-action')}
        ${alias?`<span>${icon('lock')}目录别名</span>`:''}
        ${pin?`<span class="${waiting?'amber':'purple'}">${icon('pin')}首选${waiting?' · 暂不可用':' · 生效中'}</span>`:''}
        ${duplicateBadge(s,account)}
        ${status!=='额度耗尽' && exhausted(s.rateLimits)?'<span class="badge rose">额度耗尽</span>':''}
        ${q.service_tier==='priority'?`<span class="amber">${icon('bolt')}Priority</span>`:''}
        ${locked?'':btn('activate-default','swap','切到 App',s.loggedIn===false?'请先登录该槽位':'切到 App','soft',s.loggedIn===false)}
      </div>
      <div class="identity">${icon('user')}<div>${esc(email)}${workspace?'<small>'+esc(workspace)+'</small>':''}</div></div>
      <div class="path">${icon('terminal')}<code>CODEX_HOME</code>${btn('copy','copy','','复制 CODEX_HOME 命令','ghost')}
        ${btn('sessions','layers','对话','查看此账号的对话','ghost')}</div>
    </div>
    ${cooldownPanel(s.cooldown)}
    ${quota(s)}
    ${usagePanel(s.usage)}
    <div class="meta">
      <div class="line"><span>${icon('layers')}${esc(q.model || '默认模型')} <b>${esc(q.model_reasoning_effort || '默认')}</b></span>
      ${leasePanel(s)}</div>
      <small>Provider　${esc(q.model_provider || '默认')}${s.config.error?' · 配置异常':''}</small>
    </div>
    <div class="controls">
      <div class="line">
        <div>${btn('up','up','','上移','ghost',fixed||index===0||pinned(state.slots[index-1],state.preferred))}
        ${btn('down','down','','下移','ghost',fixed||index===state.slots.length-1||pinned(state.slots[index+1],state.preferred))}</div>
        ${btn('pin','pin',pinLabel,s.disabled?'已禁用，请先启用':pin?'取消首选，保留冷却':pinLabel,pin?'soft':'ghost',s.disabled)}
        ${btn(s.disabled?'enable':'disable','power',s.disabled?'启用':'禁用',s.disabled?'启用':'禁用','ghost')}
        ${btn('rename',locked?'lock':'rename','高级：改目录名',locked?lockTitle:'移动 ~/.codex-* 目录，会影响外部调度和 CODEX_HOME 引用','ghost',locked)}
      </div>
      <div class="buttons">${btn('config','tune','配置')}${btn('refresh','refresh','刷新')}
      ${btn('login','login',s.loggedIn?'重新登录':'登录',alias?'请使用原目录对应的账号':(s.loggedIn?'重新登录将替换当前会话':'登录'),s.loggedIn?'':'soft',alias)}
      ${s.loggedIn?btn('logout','logout','登出',alias?'请使用原目录对应的账号':'登出','ghost',alias):''}
      ${btn('delete',locked?'lock':'trash','删除',locked?lockTitle:'删除','remove',locked)}</div>
    </div></article>`
}
let lastBanner
function fleetTools({slots,duplicateGroups=[],autoBalance={}}) {
  const account=accountLabels(slots)
  const conflicts = duplicateGroups.filter(g=>g.activeConflict)
  const banner = $('#dup-banner')
  banner.hidden = !conflicts.length
  const bannerHTML = conflicts.length ? `<span><b>同账号冲突：</b>${conflicts.map(g=>
    esc(g.enabledSlots.map(account).join(' 与 '))+' 登录了同一账号，共享额度池').join('；')}</span>
    ${btn('disable-duplicates','power','禁用冗余槽位')}` : ''
  if (bannerHTML!==lastBanner) {
    banner.innerHTML=bannerHTML
    lastBanner=bannerHTML
  }
  const button = $('#auto-balance')
  const {enabled,intervalSec,mode,lastRunAt} = autoBalance
  const strategy = {fiveHour:'5 小时剩余优先',weekly:'每周剩余优先',combined:'综合剩余',weeklyReset:'周重置优先'}[mode]
  const interval = intervalSec%60 ? intervalSec+'s' : intervalSec/60+'m'
  button.disabled = false
  button.className = enabled ? 'green dot' : ''
  button.innerHTML = enabled ? '自动均衡 · '+esc(interval) : icon('clock')+'自动均衡'
  button.title = (strategy || '自动额度均衡')+' · 上次运行 '+(lastRunAt?localDate(lastRunAt):'尚未运行')
  $('#batch-config').disabled = !slots.length || slots.some(s=>!s.config)
	$('#batch-detection').disabled = !slots.length
}
// Reuse unchanged cards on routing polls. Carry disclosure and keyboard
// state across a replacement when a lease, preference or rank changed.
let previous=new Map()
function updateCards(markup,empty,live) {
  const root=$('#cards')
  if (live && !markup.size && !previous.size && root.firstElementChild) return
  if (!live || !root.firstElementChild || !markup.size) {
    root.innerHTML=[...markup.values()].join('') || empty
  } else {
    const old=new Map([...root.children].map(el=>[el.dataset.slot,el]))
    const active=document.activeElement
    const slot=active?.closest('article')?.dataset.slot
    const action=active?.dataset.action
    const selector=action?'[data-action="'+action+'"]':'summary'
    const index=slot && old.has(slot)?[...old.get(slot).querySelectorAll(selector)].indexOf(active):-1
    for (const [name,el] of old) if (!markup.has(name)) el.remove()
    let i=0
    for (const [name,html] of markup) {
      let el=old.get(name)
      if (!el || previous.get(name)!==html) {
        const template=document.createElement('template')
        template.innerHTML=html
        const next=template.content.firstElementChild
        const details=next.querySelectorAll('details')
        el?.querySelectorAll('details').forEach((d,j)=>{if (details[j]) details[j].open=d.open})
        el?.replaceWith(next)
        el=next
      }
      if (el!==root.children[i]) root.insertBefore(el,root.children[i] || null)
      i++
    }
    if (index>=0 && active!==document.activeElement) {
      const target=[...root.children].find(el=>el.dataset.slot===slot)
      target?.querySelectorAll(selector)[index]?.focus({preventScroll:true})
    }
  }
  previous=markup
}
export function render(state,live=false) {
  metrics(state)
  fleetTools(state)
  const reason = state.overrides.CODEX_PRIORITY ? 'CODEX_PRIORITY 已覆盖优先级' :
    state.slots.length<2 ? '至少需要两个槽位' : ''
  $('#actions [data-action="auto"]').disabled=!canReset(state)
  $('#quota-sort-mode').disabled=$('#quota-sort').disabled=!!reason
  $('#quota-sort').title = reason || '按全部槽位的剩余额度重排优先级，仅就绪首选置顶'
  const query = $('#search').value.toLowerCase().trim()
  const filter = $('#filter').value
  const tagFilter=$('#tag-filter')
  const allTags=[...new Set(state.slots.flatMap(s=>s.accountMeta?.tags || []))].sort((a,b)=>a.localeCompare(b))
  const selectedTag=tagFilter.value
  tagFilter.innerHTML='<option value="">全部标签</option>'+allTags.map(tag=>`<option value="${esc(tag)}">${esc(privacy?maskText(tag):tag)}</option>`).join('')
  if (!allTags.includes(selectedTag)) tagFilter.value=''
  const categories = {'额度耗尽':'额度受限','额度未知':'状态未知','离线快照':'状态未知','数据过期':'状态未知'}
  const shown = state.slots.filter(s=>{
    const [status]=health(s)
    const logged=s.loggedIn===false ? '尚未登录' : s.loggedIn===true ? '已登录' : ''
    const tags=s.accountMeta?.tags || [], note=s.accountMeta?.note || ''
    return (!filter || status===filter || categories[status]===filter || filter==='degradation-'+(s.degradation?.status||'insufficient')) && (!selectedTag || tags.includes(selectedTag)) &&
      [s.slot,s.canonical,...(s.aliases || []),displayAccountName(s),displayEmail(s),displayWorkspace(s),status,s.availability,logged,s.account?.planType,...tags,note].map(v=>privacy?maskText(v):v).join(' ').toLowerCase().includes(query)
  })
  $('#count').textContent = shown.length
  const account=accountLabels(state.slots)
  const markup=new Map(shown.map(s=>[s.slot,card(s,state.slots.indexOf(s),state,account)]))
  updateCards(markup,`<div class="empty surface">${query || filter?'没有符合条件的槽位'+btn('clear-search',null,'清除搜索和筛选'): '还没有账号槽位'+btn('new','plus','新建槽位','新建槽位','primary')}</div>`,live)
  tick()
}
