// No browser or package dependency. Exercise the ES module renderers with
// synthetic slot data and inspect output at the DOM boundary.
import assert from 'node:assert/strict'
import {render,sortSlotsByQuota} from '../static/js/cards.js'
import {icon,maskEmail,maskPath,maskText,setPrivacy,tick} from '../static/js/ui.js'

const nodes = new Map()
const countdown = {dataset:{until:Math.floor(Date.now()/1000)+90000}}
globalThis.document = {
  querySelector(key) {
    if (!nodes.has(key)) nodes.set(key,{value:''})
    return nodes.get(key)
  },
  querySelectorAll() { return [countdown] }
}
const get = key => document.querySelector(key)
const base = {
  slot:'acc1', canonical:'acc1', home:'/tmp/demo/.codex', protected:true, loggedIn:true,
  account:{email:'user@example.invalid', planType:'business',workspaceName:'<b>Workspace</b>'},
  config:{quick:{model:'model',service_tier:'priority'}}, leases:[], activeLeaseCount:0,
  rateLimits:{limitId:'codex',fiveHour:{usedPercent:61},weekly:{usedPercent:85}},
  rateLimitsByLimitId:{extra:{otherWindows:[{windowDurationMins:1,usedPercent:12}]}},
  source:'rpc', ordinaryUsageAllowed:false
}
const data = {slots:[base,{...base,slot:'acc2',canonical:'acc2',account:null,
  protected:false,loggedIn:false,rateLimits:null,source:'rollout_cache',disabled:true}],
  version:'codex-cli 0.177.3',order:['acc1'],preferred:'acc1',overrides:{CODEX_PRIORITY:'acc1'}}
render(data)
const html=get('#cards').innerHTML
assert.ok(html.indexOf('acc1') < html.indexOf('acc2'))
assert.match(html,/data-action="logout"[^>]+>.*登出<\/button>/)
assert.doesNotMatch(html,/data-action="logout"[^>]+disabled/)
assert.equal(get('#quota-sort').disabled,true)
assert.match(get('#quota-sort').title,/CODEX_PRIORITY/)
const [primary,normal]=html.split('</article>')
for (const [action,label] of [['rename','重命名'],['delete','删除']]) {
  const tag=new RegExp('<button [^>]*data-action="'+action+'"[^>]*>.*?</button>')
  const locked=primary.match(tag)[0]
  const enabled=normal.match(tag)[0]
  assert.match(locked,/aria-label="默认目录 ~\/\.codex 受保护，禁止重命名或删除" title="默认目录 ~\/\.codex 受保护，禁止重命名或删除" disabled/)
  assert.ok(locked.includes(icon('lock')+label))
  assert.ok(enabled.includes(label+'</button>'))
  assert.doesNotMatch(enabled,/disabled|主账号受保护/)
}
assert.deepEqual([...normal.split('class="controls"')[1].matchAll(/data-action="([^"]+)"/g)].map(m=>m[1]),
  ['up','down','pin','enable','rename','config','refresh','login','delete'])
assert.match(primary,/默认主目录/)
assert.ok(primary.includes(icon('logout')+'登出'))
assert.doesNotMatch(primary,/切到 App/)
assert.match(normal,/data-action="activate-default"[^>]*请先登录该槽位[^>]*disabled>.*切到 App/)
assert.match(html,/已禁用/)
assert.match(html,/实时 RPC/)
assert.match(html,/离线快照/)
assert.match(html,/&lt;b&gt;Workspace&lt;\/b&gt;/)
assert.match(html,/其他额度池/)
assert.match(html,/quota amber/)
assert.match(html,/quota rose/)
assert.match(html,/<progress max="100" value="39" aria-label="5 小时额度剩余"><\/progress>/)
assert.match(html,/<progress max="100" value="15" aria-label="每周额度剩余"><\/progress>/)
assert.match(html,/<progress max="100" value="88" aria-label="1 分钟额度剩余"><\/progress>/)
assert.match(get('#metrics').innerHTML,/39%/)
assert.equal(get('#notice').hidden,false)
get('#search').value='example'
render(data)
assert.doesNotMatch(get('#cards').innerHTML,/acc2/)
get('#filter').value='已禁用'
render(data)
assert.match(get('#cards').innerHTML,/没有符合条件/)
tick()
assert.match(countdown.textContent,/1 天 /)

// Exercise modal validation and the actual JSON payloads without a browser.
const modal=get('#modal'), button={}, attrs=new Set()
const form={
  setAttribute:name=>attrs.add(name), removeAttribute:name=>attrs.delete(name),
  hasAttribute:name=>attrs.has(name), querySelector:()=>null
}
const input={value:'',form,dataset:{},setCustomValidity(message){this.error=message}}
Object.assign(modal,{
  close(){this.open=false}, showModal(){this.open=true},
  replaceChildren(){input.value='';button.disabled=false;this.innerHTML=''},
  querySelector:key=>key==='[type=submit]'?button:input
})
const messages=[], requests=[]
let reloads=0
document.createElement=()=>({remove(){}})
get('#toasts').append=el=>messages.push(el.textContent)
globalThis.setTimeout=fn=>fn()
globalThis.FormData=class {
  get(key){return form[key]}
  has(key){return !!form[key]}
}
globalThis.fetch=async (url,options)=>{
  requests.push([url,options.method,JSON.parse(options.body)])
  return {ok:true,json:async()=>({warnings:['环境变量仍引用旧名称']})}
}
function type(value) {
  input.value=value
  input.oninput()
}
const {activateDefault,renameSlot,deleteSlot,autoBalanceDialog,batchConfig}=await import('../static/js/dialogs.js')
const slot={...base,slot:'work',canonical:'work',protected:false,home:'/tmp/demo/.codex-work'}
const submit=()=>modal.onsubmit({preventDefault(){},target:form})
renameSlot(slot,data,()=>reloads++)
assert.match(modal.innerHTML,/\.codex-work/)
for (const name of ['', 'acc1', 'auto', 'default', 'work', 'acc2', '../tmp','a b']) {
  type(name)
  assert.ok(input.error && button.disabled)
}
type('Dev.2-x_y')
assert.equal(button.disabled,false)
assert.equal(get('#preview').textContent,'~/.codex-Dev.2-x_y')
form.newSlot=input.value
await submit()
assert.deepEqual(requests.pop(),['/api/slots/work/rename','POST',{newSlot:'Dev.2-x_y'}])
assert.equal(modal.open,false)
for (const [loggedIn,autoLogout,deleteBackups] of [[true,false,false],[false,true,false],[undefined,true,true]]) {
  deleteSlot({...slot,loggedIn},()=>reloads++)
  assert.ok(modal.innerHTML.includes(`name="autoLogout"${loggedIn!==false?' checked':''}>删除前自动通过 Codex 登出该槽位`))
  assert.ok(button.disabled)
  assert.equal(button.className,'danger')
  assert.match(modal.innerHTML,/user@example.invalid · business/)
  assert.match(modal.innerHTML,/name="deleteBackups">同时删除该槽位的配置历史备份/)
  for (const name of ['Work','work ','']) {
    type(name)
    assert.ok(button.disabled)
    await submit()
    assert.equal(requests.length,0)
  }
  type('work')
  assert.equal(button.disabled,false)
  form.confirmSlot=input.value
  form.autoLogout=autoLogout
  form.deleteBackups=deleteBackups
  await submit()
  assert.deepEqual(requests.pop(),['/api/slots/work','DELETE',{confirmSlot:'work',autoLogout,deleteBackups}])
}
assert.equal(reloads,4)
assert.equal(messages.filter(msg=>msg.includes('环境变量')).length,4)

get('#filter').value=get('#search').value=''
const alice={...slot,home:'/Users/alice/.codex-work',account:{...slot.account,email:'sample_member_9x@example.com'},
  command:'CODEX_HOME=/Users/alice/.codex-work codex',ordinaryUsageAllowed:true}
const state={...data,overrides:{},preferred:null,slots:[base,alice]}
render({...state,slots:[{...base,loggedIn:false}]})
assert.ok(get('#cards').innerHTML.includes(icon('login')+'登录'))
assert.doesNotMatch(get('#cards').innerHTML,/data-action="login"[^>]+disabled/)
assert.ok(get('#quota-sort').disabled)
render({...state,slots:[{...alice,slot:'alias',symlink:true}]})
assert.doesNotMatch(get('#cards').innerHTML,/切到 App/)
assert.match(get('#cards').innerHTML,/data-action="logout"[^>]*disabled/)
render(state)
assert.equal(get('#quota-sort').disabled,false)
assert.match(get('#cards').innerHTML,/data-action="activate-default"[^>]+>.*切到 App/)
assert.doesNotMatch(get('#cards').innerHTML,/data-action="activate-default"[^>]*disabled/)

assert.equal(maskEmail(alice.account.email),'sa***@ex***.com')
assert.equal(maskEmail('a@b.co'),'***@***.co')
assert.equal(maskPath(alice.home,'work'),'~/.codex-work')
assert.equal(maskPath('/Users/alice/.codex','acc1'),'~/.codex')
assert.equal(maskText(alice.account.email+' '+alice.home),'sa***@ex***.com ~/.codex-work')
setPrivacy(true)
render(state)
function masked(html) {
  assert.doesNotMatch(html,/sample_member|example\.com|user@example|Workspace|alice|tmp\/demo/)
  assert.match(html,/sa\*\*\*@ex\*\*\*\.com/)
  assert.match(html,/已隐藏工作区/)
}
masked(get('#cards').innerHTML)
assert.match(get('#cards').innerHTML,/~\/\.codex-work/)
assert.match(get('#cards').innerHTML,/~\/\.codex</)
deleteSlot(alice,()=>{})
masked(modal.innerHTML)
renameSlot(alice,state,()=>{})
assert.doesNotMatch(modal.innerHTML,/alice/)
const refreshed=[]
for (const [mode,restartDaemon] of [['swap',false],['copy',true]]) {
  activateDefault(alice,state,value=>refreshed.push(value))
  assert.ok(modal.open)
  masked(modal.innerHTML)
  assert.match(modal.innerHTML,/acc1 · ~\/\.codex/)
  assert.match(modal.innerHTML,/name="mode" value="swap" checked/)
  assert.match(modal.innerHTML,/name="mode" value="copy">/)
  assert.match(modal.innerHTML,/name="restartDaemon">/)
  assert.doesNotMatch(modal.innerHTML,/已登录同一账号/)
  Object.assign(form,{mode,restartDaemon})
  await submit()
  assert.deepEqual(requests.pop(),['/api/slots/work/activate-default','POST',{mode,restartDaemon}])
  assert.equal(modal.open,false)
}
assert.deepEqual(refreshed,[true,true])
activateDefault(slot,state,()=>{})
assert.match(modal.innerHTML,/当前主目录 acc1 与该槽位已登录同一账号/)
activateDefault({...alice,accountId:'same'},{slots:[{...base,accountId:'same'}]},()=>{})
assert.match(modal.innerHTML,/已登录同一账号/)
activateDefault({...slot,accountId:'other'},{slots:[{...base,accountId:'same'}]},()=>{})
assert.doesNotMatch(modal.innerHTML,/已登录同一账号/)
modal.oncancel({preventDefault(){}})
setPrivacy(false)

const quota=(slot,five,week,extra={})=>({slot,rateLimits:{fiveHour:{usedPercent:five},weekly:{usedPercent:week}},...extra})
const slots=[
  quota('disabled',0,0,{disabled:true,loggedIn:false}),quota('out',0,0,{loggedIn:false}),
  quota('cool',1,1,{cooldown:{until:Date.now()/1000+60}}),quota('limited',2,2,{ordinaryUsageAllowed:false}),
  {slot:'spent',rateLimits:{spendControlReached:true}},quota('unknown',NaN,null),
  quota('a',10,80),quota('b',30,10),quota('c',10,60),quota('d',90,10),
  quota('onlyWeek',null,25),quota('onlyFive',15),quota('tie',10,60,{cooldown:{until:1}})
]
const original=slots.slice()
const ranked=(mode,preferred)=>sortSlotsByQuota(slots,mode,preferred).map(s=>s.slot)
const tail=['cool','limited','spent','out','disabled']
assert.deepEqual(ranked('fiveHour'),['c','tie','a','onlyFive','b','d','unknown','onlyWeek',...tail])
assert.deepEqual(ranked('weekly'),['b','d','onlyWeek','c','tie','a','unknown','onlyFive',...tail])
assert.deepEqual(ranked('combined'),['onlyFive','b','onlyWeek','c','tie','a','d','unknown',...tail])
assert.deepEqual(ranked('combined','a'),['a','onlyFive','b','onlyWeek','c','tie','d','unknown',...tail])
assert.deepEqual(slots,original)

const renderOne=s=>{
  render({...state,slots:[{...alice,...s}]})
  return get('#cards').innerHTML
}
for (const [five,week] of [[100,1],[10,100],[105,null]]) {
  const item=quota('empty',five,week)
  assert.match(renderOne(item),/health rose">额度耗尽/)
  assert.doesNotMatch(renderOne(item),/就绪/)
  assert.match(renderOne(item),/剩余 0%/)
  get('#filter').value='额度受限'
  assert.match(renderOne(item),/额度耗尽/)
  get('#filter').value=''
  for (const mode of ['fiveHour','weekly','combined','weeklyReset']) {
    assert.deepEqual(sortSlotsByQuota([item,{slot:'unknown'},quota('ok',22,33)],mode).map(s=>s.slot),
      ['ok','unknown','empty'])
  }
}
for (const limits of [null,{}, {weekly:{usedPercent:null},fiveHour:null}]) {
  assert.match(renderOne({rateLimits:limits}),/额度未知/)
  assert.doesNotMatch(renderOne({rateLimits:limits}),/就绪|额度耗尽/)
}
assert.match(renderOne(quota('partial',null,0)),/就绪/)
assert.match(renderOne({source:'rollout_cache'}),/离线快照/)
assert.doesNotMatch(renderOne({source:'rollout_cache'}),/就绪/)
const staleCard=renderOne({stale:true,lastGoodAt:1800000000,lastAttemptAt:1800000300,probeError:'<offline>'})
assert.match(staleCard,/数据过期 · 上次成功 \d+/)
assert.match(staleCard,/<span>&lt;offline&gt;<\/span>/)
assert.doesNotMatch(staleCard,/实时 RPC|就绪/)
render({...state,switchWarning:'账号切换已回滚'})
assert.equal(get('#notice').hidden,false)
assert.match(get('#notice').textContent,/已回滚/)
const keyring={config:{quick:{cli_auth_credentials_store:'keyring'}}}
activateDefault({...alice,...keyring},{slots:[{...base,...keyring}]},()=>{})
assert.match(modal.innerHTML,/来源槽位使用系统钥匙串（keyring）/)
assert.match(modal.innerHTML,/acc1 使用系统钥匙串（keyring）/)
modal.oncancel({preventDefault(){}})

const realNow=Date.now
Date.now=()=>100000
const resetSlot=(slot,five,week,reset,extra={})=>({slot,loggedIn:true,rateLimits:{
  fiveHour:five==null?null:{usedPercent:100-five},weekly:week==null?null:{usedPercent:100-week,resetsAt:reset}},...extra})
const sameGroup={accountGroupKey:'same'}
const resetSlots=[
  resetSlot('off',100,100,101,{disabled:true}),resetSlot('low',19,100,101),
  resetSlot('expired',100,100,100),resetSlot('invalid',90,90,Infinity),resetSlot('missing',80,80),
  resetSlot('onlyFive',50),resetSlot('onlyWeek',null,50),resetSlot('late',100,100,103),
  resetSlot('smallWeek',100,5,102),resetSlot('threshold',20,6,102),resetSlot('largerFive',30,6,102),
  resetSlot('same',30,6,102),resetSlot('noFive',null,6,102),resetSlot('early',null,1,101,sameGroup),
  resetSlot('dup',80,99,102,sameGroup),resetSlot('cool',99,99,101,{cooldown:{until:110}}),
  resetSlot('zero',100,0,101),resetSlot('unknown'),{slot:'out',loggedIn:false}]
const resetOrder=preferred=>sortSlotsByQuota(resetSlots,'weeklyReset',preferred,{demoteDuplicates:true}).map(s=>s.slot)
assert.deepEqual(resetOrder(),['early','largerFive','same','threshold','noFive','smallWeek','late','expired',
  'invalid','missing','onlyWeek','onlyFive','low','unknown','dup','cool','zero','out','off'])
assert.equal(resetOrder('dup')[0],'dup')
assert.equal(resetOrder('dup').at(-5),'early')
Date.now=realNow

const shared={accountGroupKey:'pair'}
const paired=[quota('dup',10,50,shared),quota('unique',70,45),quota('best',5,50,shared),
  {slot:'empty'},...slots.slice(0,5)]
const demoted=preferred=>sortSlotsByQuota(paired,'fiveHour',preferred,{demoteDuplicates:true}).map(s=>s.slot)
assert.deepEqual(demoted(),['best','unique','empty','dup',...tail])
assert.deepEqual(demoted('dup'),['dup','unique','empty','best',...tail])
assert.deepEqual(sortSlotsByQuota(paired,'fiveHour',null,{demoteDuplicates:false}).slice(0,3).map(s=>s.slot),
  ['best','dup','unique'])

const autoBalance={enabled:true,mode:'fiveHour',intervalSec:300,respectPreferred:true,demoteDuplicates:true,
  lastRunAt:1800000000,lastOrder:['acc1','work'],lastReason:'已更新优先级',lastError:null}
const twins={...state,autoBalance,slots:[
  {...base,...shared,duplicatePeers:['work'],duplicateEnabledPeers:['work']},
  {...alice,...shared,duplicatePeers:['acc1'],duplicateEnabledPeers:['acc1']},
  {...alice,...quota('third',1,25),canonical:'third',source:'rollout_cache'}],
  duplicateGroups:[{groupId:'pair',slots:['acc1','work'],enabledSlots:['acc1','work'],activeConflict:true}]}
render(twins)
assert.match(get('#cards').innerHTML,/badge amber" title="多个启用槽位登录了同一 ChatGPT 账号.*与 work 同账号/)
assert.equal(get('#dup-banner').hidden,false)
assert.match(get('#dup-banner').innerHTML,/同账号冲突：.*acc1 与 work.*共享额度池/)
assert.match(get('#dup-banner').innerHTML,/禁用冗余槽位/)
assert.match(get('#metrics').innerHTML,/5 小时平均剩余<\/small><strong>69%/)
assert.match(get('#metrics').innerHTML,/每周平均剩余<\/small><strong>45%/)
assert.match(get('#metrics').innerHTML,/按独立账号去重统计已启用槽位，含离线快照/)
assert.match(get('#auto-balance').innerHTML,/自动均衡 · 5m/)
assert.match(get('#auto-balance').title,/5 小时剩余优先.*上次运行/)
render({...twins,slots:[{...twins.slots[0],duplicateEnabledPeers:[]},{...twins.slots[1],disabled:true}],
  duplicateGroups:[{...twins.duplicateGroups[0],activeConflict:false,enabledSlots:['acc1']}]})
assert.equal(get('#dup-banner').hidden,true)
assert.match(get('#cards').innerHTML,/badge neutral">与已禁用的 work 同账号/)
assert.match(get('#cards').innerHTML,/badge neutral">与 acc1 同账号（本槽位已禁用）/)

// Model the enabled controls sent by FormData for both new dialogs.
const controls=new Map(), originalQuery=modal.querySelector, originalFormData=globalThis.FormData
modal.querySelector=key=>controls.get(key) || originalQuery(key)
const run={}
controls.set('[data-action="balance-run"]',run)
globalThis.fetch=async (url,options)=>{
  requests.push([url,options.method,JSON.parse(options.body)])
  return {ok:true,json:async()=>url.includes('batch-quick')?
    {ok:false,updated:[{slot:'acc1',backup:'before.toml'}],failed:[{slot:'work',error:'配置异常'}]}:
    {...autoBalance,lastReason:'当前顺序已最优'}}
}
let updates=0
autoBalanceDialog({...data,autoBalance},()=>updates++)
assert.match(modal.innerHTML,/自动额度均衡/)
assert.match(modal.innerHTML,/value="weeklyReset">周重置优先/)
assert.match(modal.innerHTML,/CODEX_PRIORITY/)
assert.match(modal.innerHTML,/name="enabled" checked/)
assert.match(modal.innerHTML,/value="300" selected>5 分钟/)
assert.match(modal.innerHTML,/综合剩余（5h 65% \+ 周 35%）/)
assert.match(get('#balance-status').innerHTML,/acc1 → work/)
assert.match(get('#balance-status').innerHTML,/已更新优先级/)
await run.onclick()
assert.deepEqual(requests.pop(),['/api/auto-balance/run','POST',{}])
assert.match(get('#balance-status').innerHTML,/当前顺序已最优/)
assert.ok(modal.open)
Object.assign(form,{enabled:true,mode:'combined',intervalSec:'120',respectPreferred:false,demoteDuplicates:true})
await submit()
assert.deepEqual(requests.pop(),['/api/auto-balance','PUT',{enabled:true,mode:'combined',intervalSec:120,
  respectPreferred:false,demoteDuplicates:true,runNow:true}])
assert.equal(modal.open,false)

const boxes=[{value:'acc1',checked:true},{value:'work',checked:false}]
const checks=['model','model_reasoning_effort','service_tier','model_provider','cli_auth_credentials_store']
  .map(field=>({dataset:{field},checked:false}))
modal.querySelectorAll=key=>key==='[name=slots]'?boxes:checks
button.form=form
for (const {dataset:{field}} of checks) controls.set('[name='+field+']',{value:''})
for (const mode of ['all','enabled','none']) controls.set('[data-action="select-'+mode+'"]',{})
globalThis.FormData=class {
  getAll(key){assert.equal(key,'slots');return boxes.filter(b=>b.checked).map(b=>b.value)}
  has(key){return !controls.get('[name='+key+']').disabled}
  get(key){return controls.get('[name='+key+']').value}
}
batchConfig({...state,slots:[base,{...alice,disabled:true}]},()=>updates++)
assert.equal(modal.className,'drawer')
assert.match(modal.innerHTML,/批量修改配置/)
assert.match(modal.innerHTML,/name="slots" value="acc1" checked/)
assert.match(modal.innerHTML,/name="slots" value="work">/)
assert.match(modal.innerHTML,/保持原值不变/)
assert.match(modal.innerHTML,/plugins、mcp_servers 和 projects/)
assert.ok(button.disabled)
assert.equal(button.textContent,'应用到 1 个槽位')
for (const check of checks) {
  const key=check.dataset.field
  assert.ok(modal.innerHTML.includes('data-field="'+key+'"'))
  assert.ok(controls.get('[name='+key+']').disabled)
}
checks[0].checked=checks[2].checked=true
checks[0].onchange()
controls.get('[name=model]').value='new-model'
controls.get('[name=model_provider]').value='untouched'
assert.equal(button.disabled,false)
controls.get('[data-action="select-none"]').onclick()
assert.ok(button.disabled)
controls.get('[data-action="select-enabled"]').onclick()
assert.deepEqual(boxes.map(b=>b.checked),[true,false])
controls.get('[data-action="select-all"]').onclick()
assert.equal(button.textContent,'应用到 2 个槽位')
await submit()
assert.deepEqual(requests.pop(),['/api/config/batch-quick','POST',
  {slots:['acc1','work'],changes:{model:'new-model',service_tier:''}}])
assert.ok(messages.includes('已应用到 1 个槽位'))
assert.ok(messages.includes('work：配置异常'))
assert.equal(updates,3)
const preview={}
controls.set('[data-action="batch-preview"]',preview)
globalThis.fetch=async (url,options)=>{
  requests.push([url,options.method,JSON.parse(options.body)])
  const items=[{slot:'acc1',ok:true,changed:true,revision:'a'.repeat(64),diffs:[
    {key:'model',before:'<before>',after:'new-model',action:'set'},
    {key:'service_tier',before:'priority',after:null,action:'delete'}]},
    {slot:'work',ok:true,changed:false,revision:'b'.repeat(64),diffs:[]}]
  return {ok:true,json:async()=>url.endsWith('/preview')?{ok:true,items}:{updated:items,failed:[]}}
}
batchConfig(state,()=>updates++)
assert.match(modal.innerHTML,/预览变更/)
await preview.onclick()
const selection={slots:['acc1','work'],changes:{model:'new-model',service_tier:''}}
assert.deepEqual(requests.pop(),['/api/config/batch-quick/preview','POST',selection])
assert.match(get('#batch-preview').innerHTML,/1 个槽位无变化/)
assert.match(get('#batch-preview').innerHTML,/&lt;before&gt;.*→.*new-model/)
assert.match(get('#batch-preview').innerHTML,/priority.*→.*删除/)
controls.get('[name=model]').oninput()
assert.ok(button.disabled)
await preview.onclick()
assert.equal(button.disabled,false)
await submit()
assert.deepEqual(requests.pop(),['/api/config/batch-quick','POST',
  {...selection,revisions:{acc1:'a'.repeat(64),work:'b'.repeat(64)}}])
modal.querySelector=originalQuery
globalThis.FormData=originalFormData

const dailyUsageBuckets=Array.from({length:16},(_,i)=>({
  startDate:'2026-12-'+String(16-i).padStart(2,'0'),tokens:i===0?1200000:1000*i
}))
const summary={lifetimeTokens:75300000,peakDailyTokens:1250000,longestRunningTurnSec:1039,
  currentStreakDays:3,longestStreakDays:9}
const withUsage=usage=>{
  render({...state,slots:[{...base,usage}]})
  return get('#cards').innerHTML
}
const panel=withUsage({summary,dailyUsageBuckets})
assert.match(panel,/<details class="usage-panel"><summary>用量统计 · 累计 75\.3M tokens/)
assert.match(panel,/连续 3 天/)
assert.match(panel,/17m 19s/)
assert.match(panel,/3 \/ 9/)
assert.match(panel,/<svg class="daily-chart"/)
assert.equal(panel.match(/<rect /g).length,14)
assert.match(panel,/<title>2026-12-16 · 1\.2M tokens<\/title>/)
assert.match(panel,/<title>2026-12-03 · 13\.0K tokens<\/title>/)
assert.ok(panel.indexOf('2026-12-03')<panel.indexOf('2026-12-16'))
assert.doesNotMatch(panel,/2026-12-0[12]|NaN|Infinity/)
assert.equal(dailyUsageBuckets[0].startDate,'2026-12-16')
assert.doesNotMatch(withUsage({summary}),/daily-chart/)
assert.match(withUsage({summary:{lifetimeTokens:1e9,peakDailyTokens:99}}),/1\.0B tokens/)
assert.match(withUsage({dailyUsageBuckets:[{startDate:'2026-01-01',tokens:0}]}),/ · 0 tokens/)
assert.doesNotMatch(withUsage(null),/usage-panel/)

// Exercise the actual header shortcut, clipboard, toolbar and card event wiring.
const handlers={}, storage=new Map()
document.addEventListener=(name,handler)=>{handlers[name]=handler}
document.documentElement={dataset:{}}
get('#actions').classList={add(){},remove(){}}
const intervals=new Map()
globalThis.setInterval=(fn,ms)=>intervals.set(ms,fn)
globalThis.window={localStorage:{getItem:key=>storage.get(key),setItem:(key,value)=>storage.set(key,value)}}
let clipboard
Object.defineProperty(navigator,'clipboard',{value:{writeText:value=>{clipboard=value}}})
globalThis.fetch=async (url,options)=>{
  requests.push([url,options.method,options.body && JSON.parse(options.body)])
  return {ok:true,json:async()=>url.includes('overview')?state:{daemonNote:'重启失败'}}
}
await import('../static/js/app.js')
await new Promise(resolve=>setImmediate(resolve))
function click(action,slot) {
  const button={dataset:{action},closest:key=>key==='article' && slot?{dataset:{slot}}:null}
  return handlers.click({target:{closest:()=>button}})
}
get('#actions [data-action="privacy"]').click=()=>click('privacy')
handlers.keydown({key:'P',target:{matches:()=>false}})
assert.equal(storage.get('codex-privacy'),'1')
assert.match(get('#actions').innerHTML,/data-action="privacy"[^>]*soft[^>]*aria-pressed="true"/)
masked(get('#cards').innerHTML)
await click('copy','work')
assert.equal(clipboard,alice.command)
get('#quota-sort-mode').value='fiveHour'
await click('quota-sort')
assert.deepEqual(requests.at(-2),['/api/priority','PUT',{slots:['work','acc1']}])
assert.ok(messages.some(text=>text.includes('work → acc1')))
await click('activate-default','work')
masked(modal.innerHTML)
await submit()
assert.equal(requests.at(-1)[0],'/api/overview?refresh=1')
assert.ok(messages.includes('重启失败'))
state.duplicateGroups=[...twins.duplicateGroups,
  {activeConflict:true,enabledSlots:['first','second','third']},{activeConflict:false,enabledSlots:['only']}]
await click('disable-duplicates')
assert.match(modal.innerHTML,/保留优先级最高的 acc1、first/)
assert.match(modal.innerHTML,/将禁用 work、second、third/)
await submit()
assert.deepEqual(requests.slice(-4,-1),['work','second','third'].map(name=>['/api/slots/'+name+'/disable','POST',{}]))
assert.equal(requests.at(-1)[0],'/api/overview?refresh=0')
await click('disable-duplicates')
const beforeConfirm=requests.length
state.duplicateGroups=[]
await submit()
assert.ok(requests.slice(beforeConfirm).every(([,method])=>method==='GET'))
assert.match(messages.at(-1),/优先级已变化/)
get('#quota-sort-mode').value='weeklyReset'
await click('quota-sort')
assert.ok(messages.at(-1).includes('周重置优先'))
const timers=[]
globalThis.setTimeout=(fn,delay)=>timers.push({fn,delay})
const now=Math.ceil(realNow()/1000)+10
Date.now=()=>(now+1)*1000
state.slots=[['work',{}],['acc1',{}],['off',{disabled:true}],['out',{loggedIn:false}],
  ['unknown',{loggedIn:null}],['canceled',{}]].map(([name,extras])=>({...alice,slot:name,canonical:name,
    rateLimits:{fiveHour:{usedPercent:100,resetsAt:now},weekly:{usedPercent:55,resetsAt:now}},...extras}))
intervals.get(1000)()
intervals.get(1000)()
assert.equal(timers.length,3)
assert.ok(timers.every(t=>t.delay>=6000 && t.delay<=10000))
assert.notEqual(timers[0].delay,timers[1].delay)
state.slots.at(-1).disabled=true
requests.length=0
for (const timer of timers) await timer.fn()
assert.deepEqual(requests.map(r=>r[0]),['/api/slots/work/refresh','/api/overview?refresh=0',
  '/api/slots/acc1/refresh','/api/overview?refresh=0'])
assert.deepEqual(requests[0].slice(1),['POST',{automatic:true}])
intervals.get(1000)()
assert.equal(timers.length,3)
state.slots[0].rateLimits.weekly.resetsAt=now+5
Date.now=()=>(now+5)*1000
intervals.get(1000)()
assert.equal(timers.length,4)
await timers.at(-1).fn()
assert.equal(requests.at(-2)[0],'/api/slots/work/refresh')
Date.now=realNow
console.log('Frontend render, quota, privacy, usage and dialog checks passed')
