import { bindDegradationReport, degradationReport, openPelicans } from './degradation.js'
import { $, accountLabels, api, esc, localDate, privacy, maskText, toast } from './ui.js'

function dispatchReport(data,account) {
  const cell=value=>`<td>${esc(privacy?maskText(value??'—'):value??'—')}</td>`
  const table=(headers,rows)=>`<div class="dispatch-table"><table><thead><tr>${headers.map(h=>`<th>${esc(h)}</th>`).join('')}</tr></thead>
    <tbody>${rows.map(row=>`<tr>${row.map(cell).join('')}</tr>`).join('')}</tbody></table></div>`
  const cooldowns=(data.cooldowns||[]).map(c=>[account(c.slot),c.category,c.reason,c.scope,localDate(c.until)])
  const logs=(data.logs||[]).map(log=>{
    const stamp=typeof log.created_at==='number'?log.created_at:Date.parse(log.created_at)/1000
    const rows=(log.attempts||[]).map(a=>[account(a.slot),a.mode,a.classification,a.reason,a.scope,a.http_status,a.duration_sec])
    return `<details class="dispatch-log"><summary>${esc(Number.isFinite(stamp)?localDate(stamp):'时间未知')} · 退出码 ${esc(log.final_exit_code)} · ${rows.length} 次尝试</summary>
      ${table(['账号','模式','分类','原因','范围','HTTP','用时 (秒)'],rows)}</details>`
  })
  return `${data.warning?`<aside>${esc(data.warning)}</aside>`:''}<h3>当前冷却</h3>
    ${cooldowns.length?table(['账号','类别','原因','范围','截止时间'],cooldowns):'<p>暂无冷却</p>'}
    <h3>近期失败</h3>${logs.join('')||'<p>暂无失败记录</p>'}`
}


export async function openMaintenance(slots,reload) {
  let account=accountLabels(slots,true)
  const modal=$('#modal')
  modal.className='drawer'
  modal.innerHTML=`<form><div class="dialog-head"><h2 id="modal-title">维护与历史</h2><button type="button" data-close>×</button></div>
    <div class="body"><div class="tabs maintenance-tabs">${['未关联记录','切换记录','均衡日志','租约诊断','Dispatch 日志','降智诊断'].map((x,i)=>`<button type="button" data-tab="${i}" class="${i?'ghost':'selected'}">${x}</button>`).join('')}</div><section id="maintenance-content"><p>正在读取…</p></section></div><div class="dialog-toasts" role="status"></div></form>`
  modal.showModal()
  modal.querySelector('[data-close]').onclick=()=>modal.close()
  const content=modal.querySelector('#maintenance-content')
  let revision=0
  const load=async n=>{
    const current=++revision
    modal.querySelectorAll('[data-tab]').forEach((b,i)=>b.className=i===n?'selected':'ghost')
    content.textContent='正在读取…'
    try {
      const d=await api('maintenance/'+['orphans','switch-journal','auto-balance-history','leases','dispatch-logs','degradation'][n])
      if (revision!==current) return
      if(n===5) {
        content.innerHTML='<button type="button" data-pelicans>鹈鹕对比</button>'+degradationReport(d,account,slots)
        bindDegradationReport(content,d,slots,account,async()=>{
          const latest=await reload()
          if (latest?.slots) slots=latest.slots
          account=accountLabels(slots,true)
          if (current===revision && content.isConnected) await load(n)
        })
        content.querySelector('[data-pelicans]').onclick=()=>openPelicans(slots,reload)
      }
      else if(n===4) { content.innerHTML=dispatchReport(d,account) }
      else if(n===0){ const rows=d.entries||[]; content.innerHTML=`${d.warning?`<aside>${esc(d.warning)}</aside>`:''}<div class="line">${rows.length} 条历史记录 <button type="button" id="export-orphans">导出 JSON</button></div><div class="maintenance-list">${rows.map((r,i)=>`<label class="choice"><input type="checkbox" value="${esc(r.accountRef)}"> <span><b>${esc(r.accountRef)}</b> ${esc(privacy?maskText(r.name):r.name)}<small>${esc((r.sources||[]).join(' · '))}${r.note?' · 有备注':''}</small></span></label>`).join('')||'<p>没有未关联记录</p>'}</div><button type="button" id="delete-orphans" class="danger">删除选中记录</button>`
        modal.querySelector('#export-orphans').onclick=()=>{const blob=new Blob([JSON.stringify(rows,null,2)],{type:'application/json'});const a=document.createElement('a');a.href=URL.createObjectURL(blob);a.download='codex-account-orphans.json';a.click();URL.revokeObjectURL(a.href)}
        modal.querySelector('#delete-orphans').onclick=async()=>{const refs=[...modal.querySelectorAll('.maintenance-list input:checked')].map(x=>x.value);if(!refs.length)return toast('请先选择记录',true);if(!confirm('确认删除选中的历史记录？'))return;await api('maintenance/orphans/delete','POST',{accountRefs:refs});toast('历史记录已删除');load(0)}
      } else if(n===1){content.innerHTML=`<div class="maintenance-list">${(d.entries||[]).map(x=>`<article class="surface"><b>${esc(x.stage||'未知阶段')}</b><small>${esc(account(x.slot||'acc1'))} · ${esc(x.mode||'')} · ${x.updatedAt?localDate(x.updatedAt):''}</small>${x.error?`<p>${esc(x.error)}</p>`:''}</article>`).join('')||'<p>暂无切换记录</p>'}</div>`
      } else if(n===2){content.innerHTML=`<div class="maintenance-list">${(d.history||[]).map(x=>`<article class="surface"><b>${x.at?localDate(x.at):'—'} · ${esc(x.mode||'')}</b><small>${x.changed?'已调整':'未调整'} · ${esc((x.order||[]).map(account).join(' → '))}</small><p>${esc(x.error||x.reason||'')}</p></article>`).join('')||'<p>暂无均衡记录</p>'}</div>`
      } else {
        const leases=[['active','活跃'],['unknown','未知'],['expired','过期']]
        const rows=leases.flatMap(([key,status])=>(d[key]||[]).map(x=>`
          <article class="surface"><b>${esc(account(x.slot))}</b>
            <small>${esc(status)} ${x.pid?'PID '+esc(x.pid):''} ${esc(x.format)}</small>
            ${x.cwd?`<p>${esc(privacy?'工作目录已隐藏':x.cwd)}</p>`:''}</article>`))
        content.innerHTML=`<aside>${leases.map(([key,label])=>label+' '+esc(d.counts?.[key]||0)).join(' · ')}</aside>
          <div class="maintenance-list">${rows.join('')||'<p>暂无租约</p>'}</div>
          <button type="button" id="lease-dry">预览清理过期租约</button>
          <button type="button" id="lease-clean" class="danger">确认清理</button><p id="lease-result"></p>`
        const cleanup=async dryRun=>{
          if (!dryRun && !confirm('确认清理已确认过期租约？')) return
          try {
            const r=await api('maintenance/leases/cleanup','POST',{dryRun})
            if (revision!==current) return
            const message=(dryRun?'可清理 ':'已清理 ')+r.count+' 项，跳过 '+(r.skipped?.length||0)+' 项'
            if (dryRun) modal.querySelector('#lease-result').textContent=message
            else {toast(message); await load(3)}
          } catch(e) { toast(e.message,true) }
        }
        modal.querySelector('#lease-dry').onclick=()=>cleanup(true)
        modal.querySelector('#lease-clean').onclick=()=>cleanup(false)
      }
    } catch(e){if(revision===current) content.innerHTML=`<aside>${esc(e.message)}</aside>`}
  }
  modal.querySelectorAll('[data-tab]').forEach(b=>b.onclick=()=>load(Number(b.dataset.tab)))
  await load(0)
}
