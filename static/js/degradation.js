import { $, accountLabels, api, esc, localDate, toast } from './ui.js'

const statuses={
  normal:['正常','green'], suspect:['可疑','amber'],
  high_risk:['高风险','rose'], insufficient:['数据不足','neutral']
}
const tasks={pelican:'鹈鹕骑自行车 (SVG)',ciallo:'Ciallo 快筛 (颜文字)',candy:'糖果分配',constraint:'约束 JSON',code:'代码追踪'}
const outcomes={ok:'完成',failed:'失败',timeout:'超时',interrupted:'中断',cancelled:'已取消',error:'执行失败',skipped:'已跳过',completed:'已完成'}
const stamp=at=>at?localDate(at/1000):'—'
const percent=n=>Number.isFinite(n)?Math.round(n*100)+'%':'—'
const settings=[
  ['daily_budget','每日预算（次）',0,100],['max_concurrency','最大并发',1,3],
  ['per_slot_cooldown_sec','槽位冷却（秒）',0,86400],['timeout_sec','每槽超时（秒）',1,300],
  ['min_baseline_samples','最少基线样本',3,50],['reasoning_drop_ratio','推理量 / 基线阈值',0.01,0.9,0.01],
  ['suspect_streak','可疑连续次数',1,10],['high_risk_streak','高风险连续次数',2,20]
]

export function degradationBadge(summary) {
  const [label,tone]=statuses[summary?.status] || statuses.insufficient
  return `<span class="badge degradation-badge ${tone}" title="${esc(summary?.reason_summary || '暂无可验证样本')}">降智 · ${label}</span>`
}

function table(headers,rows,action) {
  if (!rows.length) return '<small>暂无记录</small>'
  return `<div class="dispatch-table"><table><thead><tr>${headers.map(h=>`<th>${h}</th>`).join('')}</tr></thead>
    <tbody>${rows.map((row,i)=>`<tr>${row.map(value=>`<td>${esc(value??'—')}</td>`).join('')}${action?`<td>${action(i)}</td>`:''}</tr>`).join('')}</tbody></table></div>`
}

function evidence(r) {
  const result=r.pass==null?outcomes[r.outcome] || (r.turn_completed===false?'中止':'')
    :r.task==='ciallo'?(r.pass?'颜文字命中':'未含颜文字')
    :(r.task==='pelican'?'结构':'')+(r.pass?'通过':'未通过')
  return [r.model_mismatch || r.requested_model && r.observed_model && r.requested_model!==r.observed_model?'模型不符':'',
    r.effort_mismatch?'强度不符':'',r.fallback_detected?'回退':'',r.http_status,r.retry_count?'重试 '+r.retry_count:'',
    r.classification,result].filter(Boolean).join(' · ') || '—'
}

function history(events,account) {
  return table(['时间',...(account?['账号']:[]),'来源','结果','模型 请求 → 观测','强度 请求 → 观测','推理 / 输出','耗时 / 首字 ms'],
    events.map(({slot,record:r})=>[stamp(r.at),...(account?[account(slot)]:[]),
      r.task?r.mode+' · '+tasks[r.task]:r.source,evidence(r),
      (r.requested_model||'—')+' → '+(r.observed_model||'—'),(r.requested_effort||'—')+' → '+(r.observed_effort||'—'),
      (r.reasoning_tokens??'—')+' / '+(r.output_tokens??'—'),(r.duration_ms??'—')+' / '+(r.ttft_ms??'—')]))
}

const abnormal=status=>status==='suspect' || status==='high_risk'
const findSlot=(slots,name)=>slots.find(s=>s.canonical===name || s.slot===name || s.aliases?.includes(name))
const canonical=s=>s.canonical || s.slot

function restButton(slots,name) {
  const s=findSlot(slots,name)
  return s?`<button type="button" class="soft" data-rest="${esc(canonical(s))}">${s.disabled?'已禁用 · 启用':'禁用静置'}</button>`:''
}

function enabledTargets(slots,names) {
  return [...new Set(names.map(name=>findSlot(slots,name)).filter(s=>s && !s.disabled))]
}

function bulkButton(slots,names,label='一键禁用异常') {
  const count=enabledTargets(slots,names).length
  return `<button type="button" data-rest-batch${count?'':' disabled'}>${label}（${count}）</button>`
}

export async function changeRest(targets,account,bulk,refresh) {
  if (!targets.length) return
  if (targets.length>100) return toast('一次最多禁用 100 个槽位，请先逐个处理部分槽位',true)
  try {
    const state=await api('routing/state')
    const live=targets.map(s=>findSlot(state.slots,canonical(s)))
    if (!state.routingVersion || live.some((s,i)=>!s || canonical(s)!==canonical(targets[i]) ||
        s.identity!==targets[i].identity || !!s.disabled!==!!targets[i].disabled)) {
      toast('槽位状态已变化，请刷新后重新确认',true)
    } else {
      const data={expectedRoutingVersion:state.routingVersion}
      if (bulk) {
        const names=live.map(s=>account(canonical(s))+(s.activeLeaseCount?'（有活跃租约）':s.unknownLeaseCount?'（租约未知）':''))
        if (!confirm(`确认禁用以下 ${names.length} 个槽位？\n${names.join('、')}`)) return
        const result=await api('degradation/disable-batch','POST',{...data,slots:live.map(canonical)})
        toast(`已禁用 ${result.disabled.length} 个槽位，跳过 ${result.skipped.length} 个`)
      } else {
        const [s]=live
        const result=await api('slots/'+encodeURIComponent(canonical(s))+(s.disabled?'/enable':'/disable'),'POST',data)
        toast(result.disabledByEnv?'文件禁用已清除，环境变量仍在生效':account(canonical(s))+(s.disabled?' 已启用':' 已禁用静置'))
      }
    }
  } catch(e) {
    toast(e.message,true)
    if (e.status!==409) return
  }
  await refresh()
}

function bindRest(root,slots,account,names,refresh) {
  const bind=(button,targets,bulk)=>button.onclick=async()=>{
    button.disabled=true
    try { await changeRest(targets,account,bulk,refresh) }
    finally { button.disabled=!targets.length }
  }
  root.querySelectorAll('[data-rest]').forEach(button=>{
    const s=findSlot(slots,button.dataset.rest)
    if (s) bind(button,[s],false)
  })
  const batch=names && root.querySelector('[data-rest-batch]')
  if (batch) bind(batch,enabledTargets(slots,names),true)
}

const anomalies=d=>(d.slots || d.ranking).filter(x=>abnormal(x.status)).map(x=>x.slot)

export function bindDegradationReport(root,d,slots,account,refresh) {
  bindRest(root,slots,account,anomalies(d),refresh)
}

export function degradationReport(d,account,slots=[]) {
  return `<div class="diagnosis">
    <div class="flags">${Object.entries(statuses).map(([key,[label,tone]])=>`<span class="badge ${tone}">${label} ${esc(d.counts[key])}</span>`).join('')}</div>
    <div class="line"><h4>异常排行</h4>${bulkButton(slots,anomalies(d))}</div>
    ${table(['账号','风险分','原因','调度'],d.ranking.map(x=>[account(x.slot),x.score,x.reason_summary]),i=>restButton(slots,d.ranking[i].slot))}
    <h4>最近记录</h4>${history(d.recent,account)}</div>`
}

const verdicts={normal:'正常',suspect:'疑似降智',high_risk:'高风险'}
const pelicanNote='结构通过仅表示 SVG 有效且至少含 6 个图元。请目视检查鹈鹕的姿态、车轮、传动和脚踏位置，再记录判断。'

function pelicanCard(r,account,slots=[]) {
  const label=esc(account(r.slot))
  const valid=r.svg_valid && /^[a-f0-9]{64}$/.test(r.svg_artifact_id)
  const image=valid?`<img src="/api/degradation/artifacts/${r.svg_artifact_id}" loading="lazy" alt="${label} 的鹈鹕骑自行车">`:
    `<small>${esc(outcomes[r.outcome] || '未完成')} · 无有效 SVG</small>`
  const value=n=>esc(n??'—')
  const model=(m,e)=>esc((m||'—')+' / '+(e||'—'))
  return `<article class="pelican-card">
    <div class="pelican-art">${image}</div>
    <div class="pelican-info">
      <div class="line"><strong>${label}</strong><span class="badge ${statuses[r.review_status]?.[1]||'neutral'}">${verdicts[r.review_status] || (valid?'待判定':'无图')}</span></div>
      <small>${stamp(r.at)} · ${r.pass==null?'未评分':r.pass?'结构通过':'结构未通过'}</small>
      <div class="pelican-stats"><span>推理<b>${value(r.reasoning_tokens)}</b></span><span>输出<b>${value(r.output_tokens)}</b></span><span>耗时 (ms)<b>${value(r.duration_ms)}</b></span></div>
      <small>图元 ${value(r.svg_primitives)} · 路径指令 ${value(r.svg_path_cmds)} · ${value(r.svg_bytes)} B</small>
      <small>请求　${model(r.requested_model,r.requested_effort)}<br>观测　${model(r.observed_model,r.observed_effort)}</small>
      ${valid?`<div class="pelican-review" role="group" aria-label="${label} 人工判定">
        ${Object.entries(verdicts).map(([key,text])=>`<button type="button" data-verdict="${key}" aria-pressed="${r.review_status===key}">${text}</button>`).join('')}
      </div>`:''}
      ${restButton(slots,r.slot)}
    </div>
  </article>`
}

function bindReviews(body,items,reload,refresh) {
  body.querySelectorAll('.pelican-card').forEach((card,i)=>{
    const r=items[i]
    const buttons=card.querySelectorAll('[data-verdict]')
    const img=card.querySelector('img')
    if (img) {
      img.onerror=()=>{
        img.replaceWith('图片已过期或不可用')
        buttons.forEach(b=>b.disabled=true)
      }
      if (img.complete && !img.naturalWidth) img.onerror()
    }
    buttons.forEach(button=>button.onclick=async()=>{
      buttons.forEach(b=>b.disabled=true)
      try {
        await api('slots/'+encodeURIComponent(r.slot)+'/degradation/review','POST',{id:r.id,verdict:button.dataset.verdict})
        reload()
        await refresh()
      } catch(e) {
        buttons.forEach(b=>b.disabled=false)
        toast(e.message,true)
      }
    })
  })
}

export async function openPelicans(slots,reload) {
  const modal=$('#modal')
  let account=accountLabels(slots)
  modal.className='pelican-dialog'
  modal.innerHTML=`<form><div class="dialog-head"><h2 id="modal-title">鹈鹕对比</h2>
    <span data-gallery-actions></span>
    <button type="button" class="soft" data-batch-pelican>批量检测</button>
    <button type="button" data-close aria-label="关闭">×</button></div>
    <div class="body"><small>每个槽位展示最近一次鹈鹕测试。 ${pelicanNote}</small>
    <section class="pelican-grid">正在加载…</section></div><div class="dialog-toasts" role="status"></div></form>`
  if (!modal.open) modal.showModal()
  modal.querySelector('[data-close]').onclick=()=>modal.close()
  modal.querySelector('[data-batch-pelican]').onclick=()=>openDegradation(slots,reload,undefined,'pelican')
  const grid=modal.querySelector('.pelican-grid')
  let revision=0
  const load=async()=>{
    const current=++revision
    try {
      const {items}=await api('degradation/pelican')
      if (current!==revision) return
      const names=items.filter(r=>abnormal(r.review_status)).map(r=>r.slot)
      modal.querySelector('[data-gallery-actions]').innerHTML=bulkButton(slots,names)
      grid.innerHTML=items.map(r=>pelicanCard(r,account,slots)).join('') || '<p>暂无鹈鹕测试记录。可从「批量检测」或槽位的「检测降智」开始。</p>'
      bindReviews(grid,items,reload,load)
      bindRest(modal,slots,account,names,async()=>{
        const latest=await reload()
        if (latest?.slots) slots=latest.slots
        account=accountLabels(slots)
        if (grid.isConnected) await load()
      })
    } catch(e) { if (current===revision) grid.textContent=e.message }
  }
  await load()
}

function details(d,account,slots) {
  const s=d.summary
  return `<section class="diagnosis">
    <div class="line">${degradationBadge(s)} <small>风险分 ${esc(s.score)} / 100 · 置信度 ${percent(s.confidence)}</small>${restButton(slots,d.slot)}</div>
    <ul>${d.reasons.map(x=>`<li>${esc(x)}</li>`).join('')}</ul>
    <small>${esc(s.sample_count)} 条样本 · 不匹配 ${esc(s.mismatch_count)} 次 · Canary 通过率 ${percent(s.canary_pass_rate)}<br>
      最近被动观测 ${stamp(s.last_passive_at)}　最近检测 ${stamp(s.last_probe_at)}</small>
    ${d.pelican?`<h4>最近一次鹈鹕测试</h4><small>${pelicanNote}</small>${pelicanCard({...d.pelican,slot:d.slot},account)}`:''}
    <h4>同配置推理量基线</h4>
    ${table(['模型 / 强度','提供方','来源','历史样本','中位数','最近值','比例'],d.baseline.map(b=>[
      (b.model||'—')+' / '+(b.effort||'—'),b.provider||'—',[b.version,b.mode,tasks[b.task]].filter(Boolean).join(' · '),b.sample_count,b.median,b.latest,b.median?percent(b.ratio):'—']))}
    <details><summary>历史记录（${d.recent.length}）</summary>${history(d.recent.map(record=>({record})))}</details>
  </section>`
}

function effortOptions(selected) {
  return ['','low','medium','high','xhigh','max'].map(value=>
    `<option value="${value}"${selected===value?' selected':''}>${value || '跟随槽位配置'}</option>`).join('')
}

function editor(cfg) {
  return `<details class="diagnosis"><summary>检测设置 · 全部槽位</summary>
    <div class="diagnostic-grid">${settings.map(([key,label,min,max,step=1])=>`<label>${label}
      <input type="number" name="${key}" required min="${min}" max="${max}" step="${step}" value="${esc(cfg[key])}"></label>`).join('')}
      <label>鹈鹕推理强度<select name="pelican_effort">${effortOptions(cfg.pelican_effort)}</select></label>
    </div>
    <button type="button" data-save>保存设置</button></details>`
}

let currentJob
function watch(job,slots,reload,panel,refreshDetail,refresh) {
  const banner=$('#canary-progress')
  const account=accountLabels(slots)
  currentJob=job.id
  const endpoint='degradation/jobs/'+job.id
  const cancel=async()=>{
    try { await api(endpoint+'/cancel','POST') } catch(e){ toast(e.message,true) }
  }
  async function poll() {
    try {
      job=await api(endpoint)
    } catch(e) {
      if (e.status===404) {currentJob=null;banner.hidden=true;return toast(e.message,true)}
      return setTimeout(poll,3000)
    }
    display()
  }
  function display() {
    const done=['completed','cancelled'].includes(job.status)
    const label=job.status==='cancelling'?'正在取消':outcomes[job.status] || '检测中'
    const text=`Canary · ${label}　${job.completed} / ${job.total}`
    banner.hidden=false
    banner.innerHTML=`<strong>${esc(text)}</strong><button type="button">${done?'收起':'取消检测'}</button>`
    banner.querySelector('button').onclick=done?()=>banner.hidden=true:cancel
    if (panel.isConnected) {
      const failed=job.results.filter(r=>r.records?.some(x=>x.pass===false && (!x.outcome || x.outcome==='failed'))).map(r=>r.slot)
      panel.innerHTML=`<div class="line"><b>${esc(text)}</b>${done?'':'<button type="button" data-cancel>取消检测</button>'}</div>
        <progress max="${job.total}" value="${job.completed}"></progress>
        ${table(['账号','结果'],job.results.map(r=>[account(r.slot),r.message || r.records?.map(x=>[tasks[x.task],x.requested_effort,evidence(x)].filter(Boolean).join(' ')).join(' · ') || outcomes[r.status]]))}
        ${done && refresh?bulkButton(slots,failed,'一键禁用未通过'):''}`
      if (!done) panel.querySelector('[data-cancel]').onclick=cancel
      else {
        if (refresh) bindRest(panel,slots,account,failed,refresh)
        const again=document.createElement('button')
        again.type='button'
        again.textContent='刷新诊断与检测选项'
        again.onclick=refreshDetail
        panel.append(again)
        if (job.task==='pelican') {
          const compare=document.createElement('button')
          compare.type='button'
          compare.className='primary'
          compare.textContent='鹈鹕对比'
          compare.onclick=()=>openPelicans(slots,reload)
          panel.append(compare)
        }
      }
    }
    if (!done) return setTimeout(poll,1200)
    currentJob=null
    reload()
  }
  display()
}

function batchStatus(summary) {
  const [label,tone]=statuses[summary?.status] || statuses.insufficient
  return `<span class="badge degradation-badge ${tone}">${label}</span>`
}

function batchHint(s,summary) {
  const hints=[]
  if (s.disabled) hints.push('已禁用')
  if (s.activeLeaseCount) hints.push('有活跃租约')
  if (s.unknownLeaseCount) hints.push('租约未知')
  if (s.loggedIn===false) hints.push('未登录')
  const next=Number(summary?.next_probe_at)
  if (next> Date.now()) hints.push('冷却至 '+stamp(next))
  return hints.join(' · ')
}

export async function openDegradation(slots,reload,slot,initialTask='pelican') {
  const modal=$('#modal')
  let account=accountLabels(slots)
  const refresh=async()=>{
    const latest=await reload()
    if (latest?.slots) slots=latest.slots
    account=accountLabels(slots)
    if (!body.isConnected) return
    if (!slot) return load()
    try {
      const d=await api(path)
      renderDetail(d)
    } catch(e) { toast(e.message,true) }
  }
  const path=slot?'slots/'+encodeURIComponent(slot)+'/degradation':'degradation'
  modal.className='drawer diagnostic-drawer'
  modal.innerHTML=`<form><div class="dialog-head"><h2 id="modal-title">${slot?'检测降智 · '+esc(account(slot)):'批量检测'}</h2>
    <button type="button" data-close aria-label="关闭">×</button></div><div class="body">正在读取诊断数据…</div><div class="dialog-toasts" role="status"></div></form>`
  modal.showModal()
  modal.querySelector('[data-close]').onclick=()=>modal.close()
  const body=modal.querySelector('.body')
  function renderDetail(d) {
    const summary=body.querySelector('[data-summary]')
    summary.innerHTML=details(d,account,slots)
    bindRest(summary,slots,account,null,refresh)
    if (d.pelican) bindReviews(summary,[{...d.pelican,slot:d.slot}],reload,load)
  }
  const load=async()=>{
    try {
      let d,cfg,maintenance
      if (slot) {
        d=await api(path)
        cfg=d.settings
      } else {
        ;[cfg,maintenance]=await Promise.all([api('degradation/settings'),api('maintenance/degradation')])
        d={...maintenance,settings:cfg,budget_remaining:maintenance.budget_remaining}
      }
      const blocked=d.summary?.active_lease_warning
      const cooling=d.next_probe_at>Date.now()
      body.innerHTML=`${slot?'<div data-summary></div>':''}
        <section class="diagnosis" data-probe>
          <h4>手动 Canary</h4>
          <small>检测会消耗账号额度，鹈鹕测试计 1 次，Ciallo 快筛计 1 次（约 10 秒，未命中建议用鹈鹕测试复核），传统三题合计 3 次。取消或超时仍计入预算。每日按 UTC 重置，仅用于诊断。</small>
          ${slot?`<b>今日剩余 ${esc(d.budget_remaining)} 次</b>${blocked?'<p>存在活跃或未知租约，暂不可检测。</p>':cooling?`<p>检测冷却至 ${stamp(d.next_probe_at)}</p>`:''}`:
            `<div class="batch-budget"><b>今日剩余 ${esc(d.budget_remaining ?? cfg.daily_budget)} 次</b>
              <div class="batch-quick" role="group" aria-label="快速选择">
                <button type="button" data-select="all">全选</button><button type="button" data-select="none">清空</button>
                <button type="button" data-select="untested">仅未测</button><button type="button" data-select="abnormal">仅异常</button>
              </div></div>
            <div class="canary-slots">${slots.map((s,i)=>{
              const summary=(maintenance?.slots||[]).find(x=>x.slot===s.canonical || x.slot===s.slot) || s.degradation || {}
              const hint=batchHint(s,summary)
              const disabled=!!hint
              return `<label class="toggle" data-status="${esc(summary.status||'insufficient')}" data-last-probe="${Number(summary.last_probe_at)||0}">
                <input type="checkbox" value="${i}" ${disabled?'disabled':'checked'}> <span class="batch-slot-name">${esc(account(s.slot))}</span> ${batchStatus(summary)} ${hint?`<small class="batch-slot-hint">${esc(hint)}</small>`:''}</label>`
            }).join('')}</div>`}
          <div class="diagnostic-grid">
            <label>执行方式<select name="mode"><option value="direct">直连 Codex</option><option value="dispatch">Dispatch · 固定槽位</option></select></label>
            <label>任务<select name="task">${Object.entries(tasks).map(([key,label])=>`<option value="${key}"${initialTask===key?' selected':''}>${label}</option>`).join('')}<option value="all">传统三题 · 糖果、约束、代码</option></select></label>
            <label>推理强度<select name="effort"><option value="default">跟随任务默认</option>${effortOptions()}</select></label>
          </div>
          <small data-cost></small>
          <button class="primary" type="button" data-run>开始检测</button>
        </section>${editor(cfg)}`
      if (slot) renderDetail(d)
      const panel=body.querySelector('[data-probe]')
      const run=body.querySelector('[data-run]')
      const task=body.querySelector('[name=task]')
      const effort=body.querySelector('[name=effort]')
      const estimate=()=>{
        body.querySelector('[name=effort] option[value=default]').textContent=task.value==='pelican'
          ?`跟随任务默认（${cfg.pelican_effort || '跟随槽位配置'}）`:'跟随任务默认'
        const count=slot?1:body.querySelectorAll('input:checked').length
        const cost=count*(task.value==='all'?3:1)
        const budget=d.budget_remaining??cfg.daily_budget
        const note=cost>budget?'，超出预算的槽位会跳过':''
        body.querySelector('[data-cost]').textContent=`已选 ${count} 个槽位，预计最多 ${cost} 次 · 每日上限 ${cfg.daily_budget} 次${note}`
        run.disabled=!!(currentJob || blocked || cooling || !count || !budget || slot && cost>budget)
        run.textContent=currentJob?'已有检测进行中':'开始检测'
      }
      panel.onchange=estimate
      if (!slot) body.querySelectorAll('[data-select]').forEach(button=>button.onclick=()=>{
        const mode=button.dataset.select
        body.querySelectorAll('.canary-slots input').forEach(input=>{
          const label=input.closest('label')
          const selected=mode==='all' || mode==='untested' && Number(label.dataset.lastProbe)===0 || mode==='abnormal' && ['suspect','high_risk'].includes(label.dataset.status)
          input.checked=!input.disabled && mode!=='none' && selected
        })
        estimate()
      })
      estimate()
      body.querySelector('[data-save]').onclick=async()=>{
        const data={pelican_effort:body.querySelector('[name=pelican_effort]').value}
        for (const [key] of settings) {
          const input=body.querySelector('[name="'+key+'"]')
          if (!input.reportValidity()) return
          data[key]=input.valueAsNumber
        }
        try { await api('degradation/settings','PUT',data);toast('已保存检测设置');await load();reload() }
        catch(e){toast(e.message,true)}
      }
      run.onclick=async e=>{
        if (currentJob) return
        const data={mode:body.querySelector('[name=mode]').value,task:task.value}
        if (effort.value!=='default') data.effort=effort.value
        if (!slot) {
          data.slots=[...body.querySelectorAll('input:checked')].map(x=>slots[x.value].canonical)
          if (!data.slots.length) return toast('请先选择槽位',true)
        }
        const button=e.currentTarget
        button.disabled=true
        currentJob='pending'
        try {
          const job=await api(path+(slot?'/probe':'/batch'),'POST',data)
          watch(job,slots,reload,panel,load,slot?null:refresh)
        } catch(err){currentJob=null;button.disabled=false;toast(err.message,true)}
      }
    } catch(e){body.textContent=e.message}
  }
  await load()
}
