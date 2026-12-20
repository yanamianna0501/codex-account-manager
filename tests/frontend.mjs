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
assert.equal(get('#quota-sort-mode').disabled,true)
assert.match(html,/<h3>槽位 acc1<\/h3>/)
assert.doesNotMatch(html,/<summary[^>]*>.*租约 0/)
assert.match(html,/租约 0<\/span>/)
assert.match(get('#quota-sort').title,/CODEX_PRIORITY/)
const [primary,normal]=html.split('</article>')
for (const [action,label] of [['rename','改槽位名'],['delete','删除']]) {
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
assert.match(primary,/App · ~\/\.codex/)
assert.doesNotMatch(normal,/data-action="account-name"/)
assert.ok(primary.includes(icon('logout')+'登出'))
assert.ok(primary.includes(icon('login')+'重新登录'))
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
assert.match(get('#cards').innerHTML,/没有符合条件.*清除搜索和筛选/)
tick()
assert.match(countdown.textContent,/1 天 /)

// Exercise modal validation and the actual JSON payloads without a browser.
const modal=get('#modal'), button={}, attrs=new Set()
const form={
  setAttribute:name=>attrs.add(name), removeAttribute:name=>attrs.delete(name),
  hasAttribute:name=>attrs.has(name), querySelector:()=>null
}
const input={value:'',form,dataset:{},setCustomValidity(message){this.error=message}}
const lockedField={disabled:true},cancelButton={disabled:false}
form.elements=[button,input,lockedField,cancelButton]
button.form=form
Object.assign(modal,{
  close(){this.open=false}, showModal(){this.open=true},
  replaceChildren(){input.value='';button.disabled=false;this.innerHTML='';form.onchange=null},
  querySelector:key=>key==='form'?form:key==='[type=submit]'?button:input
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
const {activateDefault,renameSlot,deleteSlot,autoBalanceDialog,batchConfig,login,newSlot}=await import('../static/js/dialogs.js')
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
const pending=submit()
assert.ok(form.hasAttribute('aria-busy') && form.elements.every(el=>el.disabled))
modal.oncancel({preventDefault(){}})
modal.onclick({target:modal})
modal.onclick({target:{closest:()=>cancelButton}})
assert.ok(modal.open)
await submit()
await pending
assert.equal(form.hasAttribute('aria-busy'),false)
assert.ok(lockedField.disabled && !cancelButton.disabled && !input.disabled)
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
const version='f'.repeat(64)
const state={...data,overrides:{},preferred:null,slots:[base,alice],routingVersion:version}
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
for (const hidden of ['sample_member','Workspace','example.com']) {
  get('#search').value=hidden
  render(state)
  assert.equal(get('#count').textContent,0)
}
get('#search').value=''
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

const quota=(slot,five,week,extra={})=>({slot,loggedIn:true,rateLimits:{fiveHour:{usedPercent:five},weekly:{usedPercent:week}},...extra})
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
assert.deepEqual(ranked('fiveHour'),['c','tie','a','onlyFive','b','d','onlyWeek','unknown',...tail])
assert.deepEqual(ranked('weekly'),['b','d','onlyWeek','c','tie','a','onlyFive','unknown',...tail])
assert.deepEqual(ranked('combined'),['onlyFive','b','onlyWeek','c','tie','a','d','unknown',...tail])
assert.deepEqual(ranked('combined','a'),['a','onlyFive','b','onlyWeek','c','tie','d','unknown',...tail])
assert.deepEqual(slots,original)

const renderOne=s=>{
  render({...state,slots:[{...alice,...s}]})
  return get('#cards').innerHTML
}
const accountAge={startDate:'2024-01-02',days:12,source:'usage',estimated:true,manualStartDate:'',canEdit:true}
for (const [source,description,estimated] of [
  ['manual','手动设置',false],['login','管理器登录',false],['usage','最早用量估算',true],
  ['session','最早会话估算',true],['firstSeen','首次记录估算',true]
]) {
  const card=renderOne({accountAge:{...accountAge,source,estimated},stale:true})
  const header=card.split('class="flags"')[1].split('class="identity"')[0]
  assert.ok(header.includes('data-action="account-age"'))
  assert.ok(header.includes('title="2024-01-02 · '+description+' · 点击校准起始日期"'))
  assert.ok(header.includes(estimated?'已活 ≥12 天':'已活 12 天'))
}
assert.match(renderOne({accountAge:{...accountAge,days:0}}),/已活 &lt;1 天/)
assert.doesNotMatch(renderOne({loggedIn:false,accountAge}),/account-age|已活/)
assert.doesNotMatch(renderOne({}),/account-age|已活/)
for (const [five,week] of [[100,1],[10,100],[105,null]]) {
  const item=quota('empty',five,week)
  assert.match(renderOne(item),/health rose">额度耗尽/)
  assert.doesNotMatch(renderOne(item),/health green">就绪/)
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
  assert.doesNotMatch(renderOne({rateLimits:limits}),/health green">就绪|额度耗尽/)
}
assert.match(renderOne(quota('partial',null,0)),/health green">就绪/)
assert.match(renderOne({source:'rollout_cache'}),/离线快照/)
assert.doesNotMatch(renderOne({source:'rollout_cache'}),/health green">就绪/)
const staleCard=renderOne({stale:true,lastGoodAt:1800000000,lastAttemptAt:1800000300,probeError:'<offline>'})
assert.match(staleCard,/数据过期 · 上次成功 \d+/)
assert.match(staleCard,/<span>&lt;offline&gt;<\/span>/)
assert.doesNotMatch(staleCard,/实时 RPC|health green">就绪/)
render({...state,switchWarning:'账号切换已回滚'})
assert.equal(get('#notice').hidden,false)
assert.match(get('#notice').textContent,/已回滚/)
const keyring={config:{quick:{cli_auth_credentials_store:'keyring'}}}
activateDefault({...alice,...keyring},{slots:[{...base,...keyring}]},()=>{})
assert.match(modal.innerHTML,/来源槽位使用系统钥匙串（keyring）/)
assert.match(modal.innerHTML,/acc1 使用系统钥匙串（keyring）/)
assert.match(modal.innerHTML,/value="swap" disabled/)
assert.match(modal.innerHTML,/value="copy" disabled/)
assert.ok(button.disabled)
activateDefault(alice,{slots:[{...base,slot:'alias',protected:false},{...base,...keyring}]},()=>{})
assert.match(modal.innerHTML,/value="swap" disabled/)
assert.match(modal.innerHTML,/value="copy" checked/)
assert.equal(button.disabled,false)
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
  'invalid','missing','onlyWeek','onlyFive','low','dup','unknown','cool','zero','out','off'])
assert.equal(resetOrder('dup')[0],'dup')
assert.equal(resetOrder('dup').at(-6),'early')
Date.now=realNow

const shared={accountGroupKey:'pair'}
const paired=[quota('dup',10,50,shared),quota('unique',70,45),quota('best',5,50,shared),
  {slot:'empty'},...slots.slice(0,5)]
const demoted=preferred=>sortSlotsByQuota(paired,'fiveHour',preferred,{demoteDuplicates:true}).map(s=>s.slot)
assert.deepEqual(demoted(),['best','unique','dup','empty',...tail])
assert.deepEqual(demoted('dup'),['dup','unique','best','empty',...tail])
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
const run={form,setAttribute(){}}
controls.set('[data-action="balance-run"]',run)
globalThis.fetch=async (url,options)=>{
  requests.push([url,options.method,JSON.parse(options.body)])
  return {ok:true,json:async()=>({...autoBalance,lastReason:'当前顺序已最优'})}
}
let updates=0
autoBalanceDialog({...data,autoBalance},()=>updates++)
assert.match(modal.innerHTML,/CODEX_PRIORITY/)
assert.match(modal.innerHTML,/data-action="balance-run"[^>]*disabled/)
Object.assign(form,{...autoBalance})
autoBalanceDialog({...state,autoBalance},()=>updates++)
assert.match(modal.innerHTML,/自动额度均衡/)
assert.match(modal.innerHTML,/value="weeklyReset">周重置优先/)
assert.match(modal.innerHTML,/name="enabled" checked/)
assert.match(modal.innerHTML,/value="300" selected>5 分钟/)
assert.match(modal.innerHTML,/综合剩余（5h 65% \+ 周 35%）/)
assert.match(get('#balance-status').innerHTML,/acc1 → work/)
assert.match(get('#balance-status').innerHTML,/已更新优先级/)
await run.onclick()
assert.deepEqual(requests.pop(),['/api/auto-balance/run','POST',{expectedRoutingVersion:version}])
assert.match(get('#balance-status').innerHTML,/当前顺序已最优/)
assert.ok(modal.open)
Object.assign(form,{enabled:false,mode:'combined',intervalSec:'120',respectPreferred:false,demoteDuplicates:true})
form.onchange()
assert.match(run.innerHTML,/保存并立即均衡/)
await run.onclick()
assert.deepEqual(requests.pop(),['/api/auto-balance','PUT',{enabled:false,mode:'combined',intervalSec:120,
  respectPreferred:false,demoteDuplicates:true,runNow:true,expectedRoutingVersion:version}])
assert.equal(modal.open,false)

const boxes=[{value:'acc1',checked:true},{value:'work',checked:false}]
const modes=['model','model_reasoning_effort','service_tier','model_provider','cli_auth_credentials_store']
  .map(field=>({dataset:{field},value:'keep'}))
modal.querySelectorAll=key=>key==='[name=slots]'?boxes:key==='[data-field]'?modes:[]
for (const {dataset:{field}} of modes) controls.set('[name='+field+']',{value:''})
for (const mode of ['all','enabled','none']) controls.set('[data-action="select-'+mode+'"]',{})
const preview={},retry={},batchPanel=get('#batch-preview')
batchPanel.scrollIntoView=()=>{}
controls.set('[data-action="batch-preview"]',preview)
controls.set('[data-action="batch-retry"]',retry)
const previews=[
  {slot:'acc1',ok:true,status:'changed',revision:'a'.repeat(64),diffs:[
    {key:'model',before:'<before>',after:'new-model',action:'set'},
    {key:'service_tier',before:'priority',after:null,action:'delete'}]},
  {slot:'work',ok:true,status:'unchanged',revision:'b'.repeat(64),diffs:[]}]
globalThis.fetch=async (url,options)=>{
  const data=JSON.parse(options.body)
  requests.push([url,options.method,data])
  if (url.endsWith('/preview')) return {ok:true,json:async()=>({items:previews.filter(i=>data.slots.includes(i.slot))})}
  const items=data.slots.map(slot=>slot==='work'?{slot,ok:false,status:'failed',error:'配置异常'}:
    {slot,ok:true,status:'created',warning:'备份清理失败'})
  return {ok:items.length>1,status:items.length>1?200:400,json:async()=>({items,failed:items.filter(i=>!i.ok)})}
}
batchConfig({...state,slots:[base,{...alice,disabled:true,accountName:'pix4'}]},()=>updates++)
assert.equal(modal.className,'drawer')
assert.match(modal.innerHTML,/批量修改配置/)
assert.match(modal.innerHTML,/name="slots" value="acc1" checked/)
assert.match(modal.innerHTML,/name="slots" value="work">/)
assert.match(modal.innerHTML,/app-target.*\n.*App 主槽位/)
assert.match(modal.innerHTML,/槽位 work · 账号 pix4/)
assert.match(modal.innerHTML,/value="keep">保持原值.*value="set">设置.*value="delete">删除/)
assert.doesNotMatch(modal.innerHTML,/batch-note[^<]*acc1/)
assert.ok(button.disabled && preview.disabled)
for (const {dataset:{field}} of modes) assert.ok(controls.get('[name='+field+']').disabled)
modes[0].value='set'
modes[2].value='delete'
modes[0].onchange()
assert.ok(preview.disabled)
const model=controls.get('[name=model]')
model.value='new-model'
model.oninput()
controls.get('[name=model_provider]').value='untouched'
assert.ok(button.disabled && !preview.disabled)
controls.get('[data-action="select-none"]').onclick()
assert.ok(preview.disabled)
controls.get('[data-action="select-enabled"]').onclick()
assert.deepEqual(boxes.map(b=>b.checked),[true,false])
controls.get('[data-action="select-all"]').onclick()
const beforeApply=requests.length
await submit()
assert.equal(requests.length,beforeApply)
await preview.onclick()
const selection={slots:['acc1','work'],changes:{model:'new-model',service_tier:''}}
assert.deepEqual(requests.pop(),['/api/config/batch-quick/preview','POST',selection])
assert.match(batchPanel.innerHTML,/1 个槽位无变化/)
assert.match(batchPanel.innerHTML,/&lt;before&gt;.*→.*new-model/)
assert.match(batchPanel.innerHTML,/priority.*→.*删除/)
assert.match(batchPanel.innerHTML,/槽位 work · 账号 pix4/)
for (const invalidate of [model.oninput,modes[0].onchange,boxes[1].onchange]) {
  invalidate()
  assert.ok(button.disabled)
  assert.equal(batchPanel.innerHTML,'')
  await preview.onclick()
  requests.pop()
}
assert.equal(button.disabled,false)
await submit()
assert.deepEqual(requests.pop(),['/api/config/batch-quick','POST',
  {...selection,revisions:{acc1:'a'.repeat(64),work:'b'.repeat(64)}}])
assert.ok(modal.open && button.disabled)
assert.match(batchPanel.innerHTML,/created.*备份清理失败.*槽位 work · 账号 pix4.*failed.*配置异常.*仅重试失败项/s)
await retry.onclick()
assert.deepEqual(boxes.map(b=>b.checked),[false,true])
assert.deepEqual(requests.pop()[2],{...selection,slots:['work']})
await submit()
assert.deepEqual(requests.pop()[2].revisions,{work:'b'.repeat(64)})
assert.match(batchPanel.innerHTML,/failed.*配置异常.*仅重试失败项/s)
assert.ok(modal.open && button.disabled)
modal.oncancel({preventDefault(){}})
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
get('#actions').classList={add(){},remove(){},contains:()=>false}
const intervals=new Map()
globalThis.setInterval=(fn,ms)=>intervals.set(ms,fn)
globalThis.window={addEventListener:(event,fn)=>handlers[event]=fn,localStorage:{getItem:key=>storage.get(key),setItem:(key,value)=>storage.set(key,value)}}
let clipboard
Object.defineProperty(navigator,'clipboard',{value:{writeText:value=>{clipboard=value}}})
globalThis.fetch=async (url,options)=>{
  requests.push([url,options.method,options.body && JSON.parse(options.body)])
  return {ok:true,json:async()=>url.includes('overview') || url.endsWith('routing/state')?state:{daemonNote:'重启失败'}}
}
const {reload}=await import('../static/js/app.js')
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
alice.accountRef='0123456789abcdef'
alice.accountAge=accountAge
render(state)
masked(get('#cards').innerHTML)
assert.match(get('#cards').innerHTML,/已活 ≥12 天/)
assert.match(get('#cards').innerHTML,/data-action="account-name"[^>]+设置显示名/)
await click('account-age','work')
masked(modal.innerHTML)
assert.match(modal.innerHTML,/设置账号存活日期/)
assert.match(modal.innerHTML,/已活 ≥12 天/)
assert.match(modal.innerHTML,/2024-01-02 · 最早用量估算/)
assert.match(modal.innerHTML,/type="date" name="startDate" value="2024-01-02"/)
const local=new Date()
const isoDay=[local.getFullYear(),local.getMonth()+1,local.getDate()].map(n=>String(n).padStart(2,'0')).join('-')
assert.ok(modal.innerHTML.includes('min="2020-01-01" max="'+isoDay+'"'))
assert.doesNotMatch(modal.innerHTML,/恢复自动估算/)
form.startDate='2024-02-29'
await submit()
assert.deepEqual(requests.at(-2),['/api/slots/work/account-age','PUT',{startDate:'2024-02-29',expectedAccountRef:alice.accountRef}])
assert.equal(requests.at(-1)[0],'/api/overview?refresh=0')
assert.equal(modal.open,false)
assert.equal(messages.at(-1),'账号存活日期已保存')
alice.accountAge={...accountAge,startDate:form.startDate,manualStartDate:form.startDate,source:'manual',estimated:false}
const resetAge={form}
modal.querySelector=key=>key==='[data-action="secondary"]'?resetAge:originalQuery(key)
await click('account-age','work')
assert.match(modal.innerHTML,/恢复自动估算/)
assert.match(modal.innerHTML,/2024-02-29 · 手动设置/)
await resetAge.onclick()
modal.querySelector=originalQuery
assert.deepEqual(requests.at(-2),['/api/slots/work/account-age','PUT',{startDate:'',expectedAccountRef:alice.accountRef}])
assert.equal(requests.at(-1)[0],'/api/overview?refresh=0')
assert.equal(modal.open,false)
assert.equal(messages.at(-1),'已恢复自动估算')
delete alice.accountAge
// Physical slots lead, account labels follow the signed-in identity.
Object.assign(alice,{accountName:'月光 <工作>',accountRef:'0123456789abcdef'})
Object.assign(base,{accountName:'主账号',accountRef:'fedcba9876543210'})
get('#search').value='月光'
render(state)
assert.equal(get('#count').textContent,1)
assert.match(get('#cards').innerHTML,/data-slot="work"/)
assert.match(get('#cards').innerHTML,/<bdi>月光 &lt;工作&gt;<\/bdi>/)
assert.match(get('#cards').innerHTML,/<h3>槽位 work<\/h3>.*账号 <bdi>月光/s)
assert.doesNotMatch(get('#cards').innerHTML,/<工作>/)
get('#search').value=''
render(state)
await click('activate-default','work')
assert.match(modal.innerHTML,/槽位 work<\/strong><small>账号 月光 &lt;工作&gt;/)
assert.match(modal.innerHTML,/App · 槽位 acc1.*<small>账号 主账号/)
assert.match(modal.innerHTML,/原 App 账号「主账号」移到槽位 work/)
form.mode='swap'
await submit()
assert.deepEqual(requests.at(-2)[2],{mode:'swap',restartDaemon:form.restartDaemon,
  expectedAccountRef:alice.accountRef,expectedTargetAccountRef:base.accountRef})
await click('logout','work')
assert.match(modal.innerHTML,/登出 槽位 work · 账号 月光/)
await submit()
assert.deepEqual(requests.at(-2),['/api/slots/work/logout','POST',{expectedAccountRef:alice.accountRef}])
await click('delete','work')
type('work')
form.confirmSlot='work'
await submit()
assert.equal(requests.at(-2)[2].expectedAccountRef,alice.accountRef)
await click('account-name','work')
masked(modal.innerHTML)
assert.match(modal.innerHTML,/name="accountName" value="月光 &lt;工作&gt;"/)
form.accountName='   '
await submit()
assert.equal(get('#form-error').textContent,'请输入账号显示名')
form.accountName='  新名称  '
await submit()
assert.deepEqual(requests.at(-2),['/api/slots/work/account-name','PUT',{accountName:'新名称',accountRef:alice.accountRef}])
assert.equal(requests.at(-1)[0],'/api/overview?refresh=0')
assert.equal(modal.open,false)
alice.accountName=alice.account.email
render(state)
masked(get('#cards').innerHTML)
await click('account-name','work')
masked(modal.innerHTML)
assert.match(modal.innerHTML,/name="accountName" value=""/)
modal.oncancel({preventDefault(){}})
for (const s of [alice,base]) {
  delete s.accountName
  delete s.accountRef
}
await click('copy','work')
assert.equal(clipboard,alice.command)
get('#quota-sort-mode').value='fiveHour'
await click('quota-sort')
assert.deepEqual(requests.at(-2),['/api/priority','PUT',{slots:['work','acc1'],expectedRoutingVersion:version}])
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
assert.deepEqual(requests.slice(-6,-1).filter(r=>r[1]==='POST'),['work','second','third'].map(name=>['/api/slots/'+name+'/disable','POST',{expectedRoutingVersion:version}]))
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
// Poll the lightweight endpoint only. Writes bind to the snapshot reviewed.
const normalFetch=globalThis.fetch, newer='b'.repeat(64)
const snapshot={routingVersion:newer,preferred:'work',effectivePreferred:null,preferredUnavailableReason:'cooling',
  order:['work','acc1'],unknownLeaseTotal:2,activeLeaseTotal:1,autoBalance,disabled:[],overrides:{},
  slots:[{slot:'work',canonical:'work',disabled:false,cooldown:{until:Date.now()/1000+40},
    leaseStatus:'active',activeLeaseCount:1,unknownLeaseCount:0,activeLeases:[
      {pid:1234,mode:'review',format:'v2',cwd:'/private/project',startedAtUnix:1800000000}]},
    {slot:'acc1',canonical:'acc1',disabled:false,cooldown:null,leaseStatus:'unknown',unknownLeaseCount:2,
      activeLeaseCount:0,activeLeases:[],leaseDiagnostics:{active:0,expired:0,unknown:2}}]}
globalThis.fetch=async (url,options)=>{
  if (url!=='/api/routing/state') return normalFetch(url,options)
  requests.push([url,options.method])
  return {ok:true,json:async()=>snapshot}
}
const poll=intervals.get(5000)
const polls=requests.length
document.hidden=true
await poll()
document.hidden=false
form.setAttribute('aria-busy')
await poll()
form.removeAttribute('aria-busy')
const cardsNode=get('#cards')
cardsNode.querySelectorAll=()=>[]
const drag=()=>cardsNode.ondragstart({target:{closest:()=>({draggable:true,dataset:{slot:'work'},classList:{add(){}}})},
  dataTransfer:{setData(){}}})
drag()
await poll()
assert.equal(requests.length,polls)
handlers.blur()
await poll()
assert.deepEqual(requests.slice(polls),[['/api/routing/state','GET']])
assert.match(get('#routing').innerHTML,/首选 work · 暂不可用：冷却中/)
assert.match(get('#metrics').innerHTML,/waiting.*冷却中/s)
assert.match(get('#metrics').innerHTML,/租约未知 2/)
assert.match(get('#notice').textContent,/租约未知 2.*自动均衡已开启/)
assert.match(get('#cards').innerHTML,/PID 1234 · review · v2.*工作目录已隐藏/s)
assert.match(get('#cards').innerHTML,/租约未知，请核对/)
assert.doesNotMatch(get('#cards').innerHTML,/private\/project/)
assert.equal(get('#actions [data-action="auto"]').disabled,false)
snapshot.slots[0].cooldown={until:1}
await poll()
const beforeExpiry=requests.length
await intervals.get(1000)()
await intervals.get(1000)()
assert.deepEqual(requests.slice(beforeExpiry),[['/api/routing/state','GET']])
snapshot.slots[0].cooldown=null
snapshot.effectivePreferred='work'
snapshot.preferredUnavailableReason=null
await poll()
assert.match(get('#metrics').innerHTML,/class="effective"/)
assert.match(get('#cards').innerHTML,/首选 · 生效中/)
await click('pin','work')
assert.deepEqual(requests.at(-2),['/api/routing/auto','POST',{clearCooldowns:false,expectedRoutingVersion:newer}])
assert.ok(get('#actions [data-action="auto"]').disabled)
for (const action of ['pin','enable','disable','cooldown/clear']) {
  await click(action,'work')
  assert.deepEqual(requests.at(-2),['/api/slots/work/'+action,'POST',{expectedRoutingVersion:version}])
}
await poll()
await click('auto')
await submit()
assert.deepEqual(requests.at(-2),['/api/routing/auto','POST',{expectedRoutingVersion:newer}])
await reload()
const startRequests=requests.length
assert.deepEqual(await Promise.all([reload(),reload()]),[state,state])
assert.equal(requests.length,startRequests+1)
const failure=(status,details)=>async (url,options)=>{
  if (url.includes('overview')) return normalFetch(url,options)
  requests.push([url,options.method,JSON.parse(options.body)])
  return {ok:false,status,json:async()=>details}
}
globalThis.fetch=failure(409,{error:'调度版本已变化'})
await click('pin','work')
assert.match(messages.at(-1),/刷新后重新确认/)
assert.equal(requests.at(-1)[0],'/api/overview?refresh=0')
globalThis.fetch=failure(500,{error:'日志错误',committed:true,phase:'journal_finalize_failed'})
await click('activate-default','work')
await submit()
assert.ok(button.disabled && modal.open)
assert.match(get('#form-error').textContent,/文件已经切换.*切勿盲目重试互换/)
modal.oncancel({preventDefault(){}})
globalThis.fetch=failure(500,{error:'部分失败',stage:'metadata',rolledBack:true,cleanupPending:true})
await click('rename','work')
type('other')
await submit()
assert.match(get('#form-error').textContent,/元数据.*已回滚.*仍需清理/)
modal.oncancel({preventDefault(){}})
globalThis.fetch=normalFetch
const exhaustedPin=resetSlot('preferred',0,100,123)
const healthy=resetSlot('ok',10,20,456)
assert.deepEqual(sortSlotsByQuota([exhaustedPin,healthy],'fiveHour','preferred'),[healthy,exhaustedPin])
const cache={...healthy,slot:'cache',source:'rollout_cache'}
assert.deepEqual(sortSlotsByQuota([{slot:'unknown'},cache,healthy],'weekly','cache').map(s=>s.slot),['ok','cache','unknown'])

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
Date.now=()=>realNow()+86400000
const beforeMidnight=requests.length
intervals.get(1000)()
intervals.get(1000)()
assert.deepEqual(requests.slice(beforeMidnight),[['/api/overview?refresh=0','GET',undefined]])
Date.now=realNow

// RFC 6238 Appendix B, including an eight-digit result with a leading zero.
const {decodeBase32,parseTotp,totp}=await import('../static/js/totp.js')
const {parseAccounts,parseSingleCredential,assignSlots,targetSlot,loginWarning,wipe}=await import('../static/js/import_helper.js')
const seed='GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ'
const uri='otpauth://totp/Example-Co:person-1@example.org?secret='+seed+'&issuer=A-B'
const key=parseTotp(uri)
assert.deepEqual(key,{key:new TextEncoder().encode('12345678901234567890'),digits:6,period:30,algorithm:'SHA1'})
for (const [seconds,result] of [[59,'94287082'],[1111111109,'07081804'],[1111111111,'14050471'],
  [1234567890,'89005924'],[2000000000,'69279037'],[20000000000,'65353130']]) {
  assert.equal(await totp({...key,digits:8},seconds),result)
}
assert.equal(await totp(key,59),'287082')
assert.deepEqual(decodeBase32('mZxw-6Y tB oi======'),new TextEncoder().encode('foobar'))
assert.deepEqual(decodeBase32('MZXW6YTBOI'),decodeBase32('MZXW6YTBOI======'))
for (const bad of ['A','A0B1','==','A=B','MY===','MZ======','otpauth://hotp/?secret='+seed,
  'otpauth://totp/no-secret',uri+'&period=0',uri+'&digits=99',uri+'&algorithm=MD5']) assert.equal(parseTotp(bad),null)
const custom=parseTotp(uri+'&digits=8&period=45&algorithm=sha-256')
assert.deepEqual(custom,{...key,digits:8,period:45,algorithm:'SHA256'})
if (globalThis.crypto?.subtle) {
  for (const [algorithm,length,expected] of [['SHA256',32,'46119246'],['SHA512',64,'90693936']]) {
    const key=new TextEncoder().encode('1234567890'.repeat(7).slice(0,length))
    assert.equal(await totp({...custom,period:30,key,algorithm},59),expected)
  }
}
const loginEmail='first-last@my-org.example.com'
const lines=[
  [loginEmail+'----pass-word----'+seed,'pass-word','totp'],
  [loginEmail+'--two--'+seed,'two','totp'],
  [loginEmail+'-many-dashes-in-pass-'+seed,'many-dashes-in-pass','totp'],
  [loginEmail+'-single-with-hyphens','single-with-hyphens','none'],
  [loginEmail+'-pw-'+uri,'pw','totp'],
  [loginEmail+':p:a:ss:'+uri,'p:a:ss','totp'],
  [loginEmail+'|p|ass|'+seed,'p|ass','totp'],
  [loginEmail+'\tpa:ss\t'+seed,'pa:ss','totp'],
  [loginEmail+',p,a,s,s,'+seed,'p,a,s,s','totp'],
  [loginEmail+',pw','pw','none'],
  [loginEmail+'----pw----https://2fa.invalid/path-a:b','pw','raw'],
  [loginEmail+'|pw|手动验证','pw|手动验证','none'],
  [loginEmail+'----pw----','pw','none']
]
const parsed=parseAccounts(['','// comment',' # note','账号-密码-2fa','email,password,2fa',
  ...lines.map(([line])=>line)].join('\r\n'))
assert.equal(parsed.length,lines.length)
for (const [i,row] of parsed.entries()) {
  assert.deepEqual([row.account,row.password,row.factor.type],[loginEmail,...lines[i].slice(1)])
  if (row.factor.type==='totp') assert.deepEqual(row.factor.key,key.key)
}
assert.equal(parsed[10].factor.value,'https://2fa.invalid/path-a:b')
for (const sep of ['----','-',':','|','\t',',']) {
  const [row]=parseAccounts([loginEmail,'a:b-c',uri].join(sep),sep)
  assert.equal(row.account,loginEmail)
  assert.equal(row.password,'a:b-c')
  assert.deepEqual(row.factor.key,key.key)
}
const existing=[base,{slot:'acc3'},{slot:'alias',canonical:'acc4',symlink:true},{slot:'bob',loggedIn:false}]
const names=['Auto','Default','ACC1','...','Bob','Bob','X+Y','_Test.Name'].map(user=>({account:user+'@example.org'}))
assignSlots(names,existing)
assert.deepEqual(names.map(row=>row.slot),['acc2','acc5','acc6','acc7','acc8','acc9','acc10','acc11'])
assignSlots(names,existing,'email')
assert.deepEqual(names.map(row=>row.slot),['acc2','acc5','acc6','acc7','bob-2','bob-3','x-y','test.name'])
assert.ok(targetSlot('bob',existing).reuse)
for (const name of ['../bad','auto','default','alias','acc1','acc3','acc4','']) assert.ok(targetSlot(name,existing).error)
assert.ok(targetSlot('work',[alice]).error)
assert.ok(targetSlot('test',[{slot:'test',loggedIn:false,protected:true}]).error)
assert.ok(targetSlot('test',[{slot:'test',loggedIn:false,canLogin:false}]).error)
assert.equal(loginWarning({slot:'work',account:alice.account.email.toUpperCase()},state).mismatch,false)
assert.deepEqual(loginWarning({slot:'work',account:alice.account.email},twins).peers,['acc1'])

// Single-slot paste extraction stays in browser memory and gives explicit hints.
assert.equal(parseSingleCredential('a@b.com-----pw').item.password,'-pw')
assert.equal(parseSingleCredential('a@b.com|pw|https://example.org/2fa').item.factor.type,'raw')
assert.equal(parseSingleCredential('otpauth://totp/X?secret='+seed).item.factor.type,'totp')
assert.equal(parseSingleCredential(seed).item.factor.type,'totp')
assert.match(parseSingleCredential('not-a-credential').notice,/未识别/)
assert.match(parseSingleCredential('a@b.com----pw\nb@c.com----pw').notice,/批量导入登录/)

const issues=[]
const imported=parseAccounts('# header\ninvalid\na@b.com|\nbob|ab|cd\n|missing\nx@|pw','auto',issues)
assert.deepEqual(issues.map(i=>[i.line,!!i.error]),[[2,true],[3,false],[5,true],[6,true]])
assert.equal(imported[1].password,'ab|cd')
assert.match(parseSingleCredential('a@b.com|').notice,/密码为空/)
assert.equal(parseSingleCredential('a@b.com|ab|cd').item.password,'ab|cd')
assert.equal(parseSingleCredential('a@b.com----ab----cd').item.password,'ab----cd')
Object.assign(imported[1],{checked:false,manual:true,slot:'custom'})
const again=parseAccounts('bob|new\na@b.com|pass','auto',[],imported)
assignSlots(again,[])
assert.equal(again[0].slot,'custom')
assert.equal(again[0].checked,false)
const warning=loginWarning({slot:'work',account:'bob'},state)
assert.ok(warning.needsConfirm && warning.unknown)
const credential=parseSingleCredential('a@b.com|pw|'+seed).item
const bytes=credential.factor.key
wipe(credential)
assert.ok(bytes.every(b=>b===0))
assert.equal(credential.account+credential.password,'')
assert.equal(credential.factor,null)

// Single-slot paste, empty input, sign-in warning and teardown.
const singleText={value:''},singlePanel={replaceChildren(){this.innerHTML=''},insertAdjacentHTML(_,html){this.innerHTML+=html}}
const auth=get('#auth')
auth.querySelector=()=>({})
auth.insertAdjacentHTML=(_,html)=>{auth.innerHTML=html+auth.innerHTML}
const singles=new Map([['#single-import-text',singleText],['#single-delimiter',{value:'auto'}],
  ['#single-credentials',singlePanel],['#single-remaining',{}],['#single-progress',{}],['#single-factor',{}]])
modal.querySelector=k=>singles.get(k) || originalQuery(k)
const flush=()=>new Promise(resolve=>setImmediate(resolve))
globalThis.fetch=failure(409,{error:'槽位忙'})
login('work',()=>state,{...alice,accountName:'pix4'})
await flush()
assert.match(auth.textContent,/活跃或未知租约.*刷新后重新确认/)
modal.oncancel({preventDefault(){}})
globalThis.fetch=async (url,options)=>{
  requests.push([url,options.method,options.body && JSON.parse(options.body)])
  return {ok:true,json:async()=>url.endsWith('/start')?{sessionId:'test',authUrl:'https://example.invalid'}:
    {status:'completed',warning:'登录记录异常'}}
}
login('work',()=>state,{...alice,accountName:'pix4'})
await flush()
assert.equal(modal.className,'login-dialog')
assert.match(modal.innerHTML,/登录 槽位 work · 账号 pix4/)
assert.deepEqual(requests.at(-1),['/api/slots/work/login/start','POST',{mode:'chatgpt'}])
singleText.value='bob|pw|'+seed
singleText.oninput()
await flush()
assert.match(singlePanel.innerHTML,/single-copy-account.*single-copy-password.*single-copy-factor/s)
assert.match(singles.get('#single-factor').textContent,/^\d{6}$/)
singleText.value=''
singleText.oninput()
assert.equal(singlePanel.innerHTML,'')
singleText.value='bob|pw'
singleText.oninput()
await timers.findLast(t=>t.delay===800).fn()
assert.match(auth.innerHTML,/登录记录异常.*不是邮箱格式/s)
modal.oncancel({preventDefault(){}})
assert.equal(singleText.value+singlePanel.innerHTML,'')
modal.querySelector=originalQuery

// The creation API only accepts fast. Flex follows with a revision-bound edit.
globalThis.fetch=async (url,options)=>{
  requests.push([url,options.method,options.body && JSON.parse(options.body)])
  return {ok:true,json:async()=>({revision:'rev'})}
}
newSlot(state,()=>{})
assert.match(modal.innerHTML,/服务层级.*priority.*flex/s)
assert.doesNotMatch(modal.innerHTML,/启用 Priority 快速服务/)
Object.assign(form,{slot:'fresh',model:'m',effort:'high',service_tier:'flex',linkShared:true})
await submit()
assert.deepEqual(requests.slice(-3),[
  ['/api/slots','POST',{slot:'fresh',model:'m',effort:'high',fast:false,linkShared:true}],
  ['/api/slots/fresh/config','GET',undefined],
  ['/api/slots/fresh/config/quick','PUT',{changes:{service_tier:'flex'},revision:'rev'}]])
modal.oncancel({preventDefault(){}})

// A busy lease must not allow a later retry to replace a newly signed-in slot.
const {startQueue}=await import('../static/js/login_queue.js')
const queueNodes=new Map()
function queueElement(key) {
  if (!queueNodes.has(key)) queueNodes.set(key,{children:[],replaceChildren(){},insertAdjacentHTML(_,html){this.innerHTML+=html}})
  return queueNodes.get(key)
}
const queueModal={querySelector:queueElement}
const queueButton=name=>queueElement('[data-action="'+name+'"]')
const queueAuth=queueElement('#import-auth')
let rechecks=0
globalThis.fetch=failure(409,{error:'槽位忙'})
let stop=startQueue(queueModal,[{...imported[1],slot:'work',reuse:true}],{},'chatgpt',
  ()=>({slots:[{slot:'work',loggedIn:++rechecks>1}]}))
await flush()
assert.match(queueAuth.innerHTML,/活跃或未知租约/)
const beforeRetry=requests.length
await queueButton('retry').onclick()
assert.equal(rechecks,2)
assert.equal(requests.length,beforeRetry)
assert.match(queueAuth.innerHTML,/仍可复用/)
stop()
const queueFetch=async (url,options)=>{
  requests.push([url,options.method,options.body && JSON.parse(options.body)])
  const result=url.endsWith('/start')?{sessionId:'session',authUrl:'https://example.invalid'}:
    url.includes('login-sessions')?{status:'completed',warning:'登录记录异常'}:{}
  return {ok:true,json:async()=>result}
}
globalThis.fetch=queueFetch
const row=()=>({...parseAccounts('a@b.com|secret')[0],slot:'fresh'})
stop=startQueue(queueModal,[row()],{model:'m',service_tier:'priority'},'chatgpt',
  ()=>({slots:[{slot:'fresh',loggedIn:true,account:{email:'a@b.com'},accountRef:'1234567890abcdef'}]}))
await flush()
assert.deepEqual(requests.at(-2)[2],{slot:'fresh',model:'m',fast:true})
assert.deepEqual(requests.at(-1)[2],{mode:'chatgpt'})
await timers.findLast(t=>t.delay===1200).fn()
assert.match(queueAuth.innerHTML,/登录记录异常.*确认无误/s)
await queueButton('again').onclick()
assert.deepEqual(requests.at(-1),['/api/slots/fresh/logout','POST',{expectedAccountRef:'1234567890abcdef'}])
await queueButton('failed').onclick()
assert.match(queueElement('.body').innerHTML,/新建槽位.*仍保留在本机.*fresh/)
stop()
