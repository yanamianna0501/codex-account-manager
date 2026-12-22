import { $, accountDisplayName, api, copy, esc, localDate, maskText, privacy, slotLabel, toast } from './ui.js'
import { open } from './dialogs.js'

const visible=value=>privacy?maskText(value).replace(/(?:~?\/|[A-Za-z]:\\)[^\s<>"']+/g,'[路径]'):String(value??'')
const title=row=>visible(row.name || row.title || row.preview || '未命名对话')
const stamp=value=>Number.isFinite(value)?localDate(value):'—'
const cwd=row=>privacy?'已隐藏工作目录':row.cwd || '未记录工作目录'
const action=(key,label,cls='ghost')=>
  `<button type="button" data-session="${esc(key)}" class="${esc(cls)}">${esc(label)}</button>`

function rowHTML(row,index,account) {
  return `<article class="surface session-row" data-index="${esc(index)}">
    <div class="line"><span class="badge purple">${esc(account(row))}</span>
      <small>更新于 ${esc(stamp(row.updatedAt))} ${row.degradation==='suspect'?'<span class="badge amber">模型或强度异常</span>':''}</small></div>
    <h3>${esc(title(row))}</h3>
    <small>${esc(visible(row.model || row.modelProvider || '未知模型'))} · ${esc(row.tokensUsed??'—')} tokens</small>
    <code>${esc(cwd(row))}</code>
    <div class="session-actions">
      ${action('detail','详情')}${action('rename','改名')}
      ${row.archived?action('unarchive','恢复'):action('archive','归档')}
      ${action('commands','复制命令')}${action('delete','删除','ghost rose')}
    </div>
    <div class="session-panel"></div>
  </article>`
}

function detailHTML(thread,load) {
  const messages=load?(thread.turns||[]).slice(-20).flatMap(t=>t.items||[]).slice(0,64):[]
  return `<small>创建于 ${esc(stamp(thread.createdAt))} · ${esc(thread.id)}</small>
    <p>${esc(visible(thread.preview || thread.name || thread.title || '暂无预览'))}</p>
    ${load?messages.map(m=>`<p><b>${m.type==='userMessage'?'用户':'助手'}</b>　${esc(visible(m.text).slice(0,1024))}</p>`).join('') ||
      '<small>没有可显示的消息</small>':action('messages','加载消息摘要','soft')}`
}

export async function openSessions(slots,initial) {
  const canonical=s=>s.canonical || s.slot
  const selected=slots.find(s=>s.slot===initial || canonical(s)===initial)
  const options=slots.map((s,i)=>`<option value="${esc(canonical(s))}" ${s===selected?'selected':''}>${esc(slotLabel(s,i))}</option>`)
  open('对话',`<div class="session-filters">
    <select id="session-account" aria-label="选择账号"><option value="">全部账号</option>${options.join('')}</select>
    <div class="tabs">${action('active','活跃','selected')}${action('archived','已归档')}</div>
    <input id="session-search" type="search" aria-label="搜索对话" placeholder="搜索对话标题">
    ${action('refresh','刷新','soft')}</div>
    <div id="session-notice" role="status"></div><section id="session-results"></section>
    <button type="button" id="session-more" hidden>加载更多</button>`,null,null,true)
  const modal=$('#modal')
  modal.className='drawer sessions-drawer'
  const find=key=>modal.querySelector(key)
  const selector=find('#session-account'), search=find('#session-search')
  const results=find('#session-results'), notice=find('#session-notice'), more=find('#session-more')
  const tabs=[find('[data-session="active"]'),find('[data-session="archived"]')]
  const accounts=new Map(slots.map(s=>[canonical(s),s]))
  const account=row=>{
    const s=accounts.get(row.slot)
    const label=s?accountDisplayName(s):visible(row.accountName || '账号')
    return label+' #'+row.rank
  }
  let archived=false, rows=[], cursor='', revision=0, writing=false, query=''
  async function load(append=false) {
    if (writing) return
    const current=++revision
    const slot=selector.value
    if (!append) {
      query=search.value.trim()
      cursor=''
      rows=[]
      results.innerHTML=''
    }
    more.hidden=true
    notice.textContent='正在读取对话…'
    tabs.forEach((b,i)=>{
      b.className=archived===!!i?'selected':'ghost'
      b.setAttribute('aria-pressed',String(archived===!!i))
    })
    const params=new URLSearchParams({slot,archived:archived?'1':'0',q:query,cursor,limit:'30'})
    try {
      const data=await api('sessions?'+params)
      if (current!==revision) return
      rows=rows.concat(data.items)
      cursor=slot && data.nextCursor || ''
      const failures=(data.errors||[]).map(e=>`<aside>${esc(account(e))} · ${esc(visible(e.error))}</aside>`)
      notice.innerHTML=failures.join('')+(rows.length?`<small>已显示 ${esc(rows.length)} 条对话</small>`:'<p>没有符合条件的对话</p>')
      results.innerHTML=rows.map((row,i)=>rowHTML(row,i,account)).join('')
    } catch(e) {
      if (current===revision) notice.textContent=visible(e.message)
    } finally {
      if (current===revision) more.hidden=!cursor
    }
  }
  selector.onchange=()=>load()
  tabs.forEach((b,i)=>b.onclick=()=>{archived=!!i; return load()})
  find('[data-session="refresh"]').onclick=()=>load()
  search.onkeydown=e=>{if (e.key==='Enter' && !e.isComposing) {e.preventDefault(); return load()}}
  search.onsearch=()=>{if (!search.value && query) return load()}
  more.onclick=()=>load(true)

  results.onclick=async e=>{
    const button=e.target.closest('[data-session]')
    if (!button || writing || button.disabled) return
    const article=button.closest('[data-index]')
    const row=rows[Number(article.dataset.index)]
    const panel=article.querySelector('.session-panel')
    const key=button.dataset.session
    const path='slots/'+encodeURIComponent(row.slot)+'/sessions/'+encodeURIComponent(row.id)
    const version=revision
    button.disabled=true
    try {
      if (['commands','cancel','rename','detail','messages'].includes(key)) panel.dataset.view=key
      if (key==='commands') {
        panel.innerHTML=action('resumeCmd','CLI 继续')+action('dispatchResumeCmd','Dispatch 继续')+action('dispatchForkCmd','Dispatch 分叉')
        return
      }
      if (['resumeCmd','dispatchResumeCmd','dispatchForkCmd'].includes(key)) {
        await copy(row[key])
        return
      }
      if (key==='cancel') { panel.innerHTML=''; return }
      if (key==='rename') {
        const name=row.name || row.title || ''
        panel.innerHTML=`<input aria-label="对话名称" maxlength="200" value="${esc(visible(name)===name?name:'')}" placeholder="输入新名称">
          ${action('save','保存','primary')}${action('cancel','取消')}`
        const input=panel.querySelector('input')
        input.onkeydown=e=>{
          if (e.key==='Enter' && !e.isComposing) {
            e.preventDefault()
            panel.querySelector('[data-session="save"]').click()
          }
        }
        input.focus()
        return
      }
      if (key==='detail' || key==='messages') {
        const loadTurns=key==='messages'
        panel.innerHTML='<small>正在读取…</small>'
        const data=await api(path+'?includeTurns='+(loadTurns?'1':'0'))
        if (version===revision && panel.dataset.view===key) panel.innerHTML=detailHTML(data.thread,loadTurns)
        return
      }
      if (!['save','archive','unarchive','delete'].includes(key)) return
      const name=key==='save'?panel.querySelector('input').value.trim():''
      if (key==='save' && !name) return toast('请输入新名称',true)
      if (key==='delete' && !confirm('确认永久删除 '+account(row)+' 的对话「'+title(row)+'」？此操作无法撤销。')) return
      writing=true
      const controls=[selector,search,more,...tabs,find('[data-session="refresh"]')]
      controls.forEach(b=>b.disabled=true)
      try {
        if (key==='save') await api(path+'/name','PUT',{name})
        else if (key==='delete') await api(path,'DELETE')
        else await api(path+'/'+key,'POST')
      } finally {
        controls.forEach(b=>b.disabled=false)
        writing=false
      }
      toast({save:'已改名',archive:'已归档',unarchive:'已恢复',delete:'已删除'}[key])
      if (modal.open && find('#session-results')===results) await load()
    } catch(err) {
      if (key==='detail' || key==='messages') {
        if (version!==revision || panel.dataset.view!==key) return
        panel.innerHTML=''
      }
      toast(visible(err.message),true)
    } finally { button.disabled=false }
  }
  await load()
}
