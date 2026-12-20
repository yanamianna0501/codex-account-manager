import { api, esc, localDate } from './ui.js'

const ranges={'24h':24,'7d':168,'30d':720}
export const trendBody = `<div class="tabs" aria-label="历史范围">${Object.keys(ranges).map(key=>
  `<button type="button" data-range="${esc(key)}">${esc(key)}</button>`).join('')}</div>
  <div class="trend-legend"><span class="dot purple">5 小时剩余</span><span class="dot amber">每周剩余</span></div>
  <div id="trend-content" role="status"></div>`

export function quotaChart(samples,range,now=Math.floor(Date.now()/1000)) {
  const span=ranges[range]*3600, start=now-span
  const rows=samples.filter(q=>Number.isFinite(q.at) && q.at>=start && q.at<=now)
  function series(field,color,label) {
    const points=[], dots=[]
    for (const row of rows) {
      const used=row[field]
      if (!Number.isFinite(used) || used<0 || used>100) continue
      const x=(46+420*(row.at-start)/span).toFixed(2), y=(15+1.8*used).toFixed(2)
      const title=localDate(row.at)+' · '+label+'剩余 '+Number((100-used).toFixed(2))+'%'
      points.push(x+','+y)
      dots.push(`<circle cx="${x}" cy="${y}" r="2.5"><title>${esc(title)}</title></circle>`)
    }
    return points.length?`<g class="${color}"><polyline points="${points.join(' ')}"/>${dots.join('')}</g>`:''
  }
  const curves=series('fiveUsed','purple','5 小时')+series('weekUsed','amber','每周')
  if (!curves) return '<p>此范围暂无额度记录。刷新已登录的槽位后可查看趋势。</p>'
  const grid=[0,25,50,75,100].map(n=>{
    const y=195-1.8*n
    return `<line x1="46" x2="466" y1="${y}" y2="${y}"/><text x="39" y="${y+4}" text-anchor="end">${n}%</text>`
  }).join('')
  return `<svg class="quota-chart" viewBox="0 0 480 230" role="img" aria-label="额度剩余百分比趋势">
    ${grid}${curves}<text x="46" y="220">${esc(localDate(start))}</text>
    <text x="466" y="220" text-anchor="end">${esc(localDate(now))}</text></svg>`
}

export function mountTrend(modal,slot) {
  const content=modal.querySelector('#trend-content')
  const buttons=modal.querySelectorAll('[data-range]')
  let request=0
  async function load(key) {
    const current=++request
    buttons.forEach(b=>{
      b.className=b.dataset.range===key?'selected':'ghost'
      b.setAttribute('aria-pressed',String(b.dataset.range===key))
    })
    content.textContent='正在读取额度历史…'
    try {
      const data=await api('slots/'+encodeURIComponent(slot)+'/quota-history?range='+key)
      if (current!==request) return
      content.innerHTML=(data.quotaHistoryWarning?`<aside>${esc(data.quotaHistoryWarning)}</aside>`:'')+
        quotaChart(data.samples,key)
    } catch (error) {
      if (current===request) content.textContent=error.message
    }
  }
  buttons.forEach(b=>b.onclick=()=>load(b.dataset.range))
  return load('7d')
}
