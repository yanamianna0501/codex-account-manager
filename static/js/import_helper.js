import { parseTotp } from './totp.js'

const reserved=new Set(['acc1','auto','default'])
const email=/^[^\s@:,|]+@[^\s@:,|]+\.[a-z]{2,}$/i
const emailPrefix=/^[^\s@:,|]+@[^\s@:,|]+?\.[a-z]{2,}(?=----|[-\t|:,])/i
const header=/^(?:账号|帐号|账户|用户名|邮箱|account|user(?:name)?|e-?mail)\s*[-\t|:,]+\s*(?:密码|pass(?:word)?|pwd)(?:\s*[-\t|:,]+.*)?$/i

// Avoid retaining a slice of the whole pasted batch through a surviving field.
const detach=value=>value.split('').join('')

export function wipe(item) {
  item.password=''
  item.factor?.key?.fill(0)
  if (item.factor?.type==='raw') item.factor.value=''
  item.factor=null
  item.account=''
}

function delimiter(text) {
  const run=text.match(/-{4,}/) || text.match(/-{2,}/)
  if (run) return run[0].length>=4 ? '----' : run[0]
  return ['\t','|',':',',','-'].find(d=>text.includes(d))
}

function parseLine(line,mode) {
  // Protect the entire trailing URI, including its label and query separators.
  const uri=line.search(/(?:otpauth|https?):\/\//i)
  const prefix=uri<0 ? line : line.slice(0,uri)
  const leading=prefix.match(emailPrefix)?.[0]
  const rest=leading ? prefix.slice(leading.length) : prefix
  let sep=mode==='auto' ? (leading ? rest.match(/^-+|^[\t|:,]/)?.[0] : delimiter(rest)) : mode
  if (mode==='auto' && sep?.startsWith('-') && sep.length>=4) sep='----'
  if (!sep) return
  const first=leading && rest.startsWith(sep) ? leading.length : prefix.indexOf(sep)
  if (first<=0) return
  const account=line.slice(0,first).trim()
  if (!account) return
  const start=first+sep.length
  let end=prefix.lastIndexOf(sep)
  let second={type:'none'}
  if (end>=start) {
    const tail=line.slice(end+sep.length).trim()
    // Keep separators inside the password unless the suffix identifies a factor.
    const parsed=parseTotp(tail)
    if (parsed && (parsed.key.length>=5 || /^otpauth:/i.test(tail))) {
      second={type:'totp',...parsed}
    } else if (/^https?:\/\//i.test(tail) && URL.canParse(tail)) {
      second={type:'raw',value:detach(tail)}
    } else {
      parsed?.key.fill(0)
      if (tail || sep!=='----') end=-1
    }
  }
  const password=line.slice(start,end>=start ? end : undefined)
  return {account:detach(account),password:detach(password),factor:second}
}

// Parse one credential pasted into the single-slot login dialog. The caller
// keeps the returned fields in memory only and wipes them when the dialog ends.
export function parseSingleCredential(text,mode='auto') {
  const lines=String(text ?? '').split(/\r\n?|\n/).map(line=>line.trim()).filter(Boolean)
  if (!lines.length) return {item:null,notice:''}
  const notice=lines.length>1?'检测到多行内容，仅使用第一条。需要全部登录请使用“批量导入登录”。':''
  const line=lines[0]
  const parsed=parseAccounts(line,mode)[0]
  if (parsed) return {item:parsed,notice:notice+(parsed.password?'':'密码为空，请检查分隔符。')}
  const parsedFactor=parseTotp(line)
  if (parsedFactor) return {item:{account:'',password:'',factor:{type:'totp',...parsedFactor}},notice:'已识别为独立 2FA 密钥'}
  if (/^(?:otpauth|https?):\/\//i.test(line)) {
    return {item:{account:'',password:'',factor:{type:'raw',value:detach(line)}},notice:'无法识别该 2FA 链接，请检查 otpauth 参数'}
  }
  return {item:null,notice:(notice?' '+notice:'')+'未识别到账号、密码或有效 2FA，请检查分隔符。'}
}

export function parseAccounts(text,mode='auto',issues=[],previous=[]) {
  const items=[], prior=new Map()
  for (const item of previous) {
    if (!prior.has(item.account)) prior.set(item.account,[])
    prior.get(item.account).push(item)
  }
  for (const [index,raw] of text.split(/\r\n?|\n/).entries()) {
    const line=raw.trimStart(), number=index+1
    if (!line || /^(#|\/\/)/.test(line) || header.test(line)) continue
    const item=parseLine(line,mode)
    if (!item || /\s/.test(item.account) || (item.account.includes('@') && !email.test(item.account)) ||
        (mode==='auto' && !email.test(item.account) && !/----|[|,:\t]/.test(line))) {
      if (item) wipe(item)
      issues.push({line:number,error:'无法识别账号或分隔符'})
      continue
    }
    if (!item.password) issues.push({line:number,warning:'密码为空'})
    const old=prior.get(item.account)?.shift()
    item.line=number
    item.checked=old?.checked ?? true
    if (old?.manual) {
      item.manual=true
      item.slot=old.slot
    }
    items.push(item)
  }
  return items
}

export function assignSlots(items,slots,mode='sequence') {
  const used=new Set([...reserved,...slots.flatMap(s=>[s.slot,s.canonical,...(s.aliases || [])])])
  for (const item of items) if (item.manual) used.add(item.slot)
  let next=2
  for (const item of items) {
    if (item.manual) continue
    let name=''
    if (mode==='email' && email.test(item.account)) {
      const base=item.account.split('@')[0].toLowerCase().replace(/[^a-z0-9._-]+/g,'-')
        .replace(/^[^a-z0-9]+|\.+$/g,'').slice(0,230)
      if (base && !reserved.has(base)) {
        name=base
        let suffix=2
        while (used.has(name)) name=base+'-'+suffix++
      }
    }
    if (!name) {
      while (used.has('acc'+next)) next++
      name='acc'+next++
    }
    used.add(name)
    item.slot=name
  }
}

export function targetSlot(name,slots) {
  if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,247}$/.test(name)) return {error:'名称无效'}
  const slot=slots.find(s=>s.slot===name)
  if (slot) {
    if (slot.symlink || (slot.canonical && slot.canonical!==name) || slot.canLogin===false ||
        ((slot.protected || reserved.has(name)) && !slot.canLogin)) return {error:'受保护或别名'}
    if (slot.activeLeaseCount || slot.unknownLeaseCount || slot.leaseStatus==='unknown') return {error:'活跃或未知租约'}
    if (slot.loggedIn!==false) return {error:slot.loggedIn?'已登录':'登录状态未知'}
    return {reuse:true}
  }
  if (reserved.has(name) || slots.some(s=>s.canonical===name)) return {error:'名称已保留'}
  return {reuse:false}
}

export function loginWarning(item,overview) {
  const slot=overview.slots.find(s=>s.slot===item.slot)
  const actual=slot?.account?.email?.trim()
  const mismatch=email.test(item.account) && !!actual && actual.toLowerCase()!==item.account.toLowerCase()
  const group=overview.duplicateGroups?.find(g=>g.slots?.includes(item.slot))
  const peers=(group?.slots || slot?.duplicatePeers || []).filter(name=>name!==item.slot)
  const unknown=!slot?.loggedIn || !email.test(item.account) || !actual
  return {actual,mismatch,peers,unknown,needsConfirm:unknown || mismatch || peers.length>0}
}
