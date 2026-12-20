// RFC 4648. Keep only decoded bytes so the caller can overwrite the key.
export function decodeBase32(value) {
  const text=value.replace(/[\s-]/g,'').toUpperCase()
  const data=text.replace(/=+$/,'')
  if (!/^[A-Z2-7]+$/.test(data) || ![0,2,4,5,7].includes(data.length%8) ||
      (text!==data && text.length!==Math.ceil(data.length/8)*8)) return null
  const bytes=new Uint8Array(Math.floor(data.length*5/8))
  let bits=0, buffer=0, index=0
  for (const c of data) {
    buffer=(buffer<<5) | 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c)
    bits+=5
    if (bits>=8) {
      bits-=8
      bytes[index++]=buffer>>>bits
    }
  }
  if (buffer & ((1<<bits)-1)) {
    bytes.fill(0)
    return null
  }
  return bytes
}

export function parseTotp(value) {
  let secret=value.trim(), digits=6, period=30, algorithm='SHA1'
  if (/^otpauth:\/\/totp\//i.test(secret)) {
    const query=secret.indexOf('?')
    if (query<0) return null
    const params=new URLSearchParams(secret.slice(query+1).split('#')[0])
    secret=params.get('secret') || ''
    digits=Number(params.get('digits') ?? digits)
    period=Number(params.get('period') ?? period)
    algorithm=(params.get('algorithm') || algorithm).toUpperCase().replace('-','')
    if (!['SHA1','SHA256','SHA512'].includes(algorithm) ||
        !Number.isInteger(digits) || digits<6 || digits>8 ||
        !Number.isSafeInteger(period) || period<1) return null
  }
  const key=decodeBase32(secret)
  return key && {key,digits,period,algorithm}
}

const rotate=(x,n)=>(x<<n)|(x>>>(32-n))

// FIPS 180-4 SHA-1 for HOTP, including keys longer than one HMAC block.
function sha1(input) {
  const block=new Uint8Array(Math.ceil((input.length+9)/64)*64)
  block.set(input)
  block[input.length]=0x80
  const view=new DataView(block.buffer)
  view.setBigUint64(block.length-8,BigInt(input.length)*8n)
  const words=new Uint32Array(80)
  const hash=[0x67452301,0xefcdab89,0x98badcfe,0x10325476,0xc3d2e1f0]
  for (let offset=0; offset<block.length; offset+=64) {
    for (let i=0;i<16;i++) words[i]=view.getUint32(offset+i*4)
    for (let i=16;i<80;i++) words[i]=rotate(words[i-3]^words[i-8]^words[i-14]^words[i-16],1)
    let [a,b,c,d,e]=hash
    for (let i=0;i<80;i++) {
      const f=i<20 ? (b&c)|(~b&d) : i>=40 && i<60 ? (b&c)|(b&d)|(c&d) : b^c^d
      const k=i<20 ? 0x5a827999 : i<40 ? 0x6ed9eba1 : i<60 ? 0x8f1bbcdc : 0xca62c1d6
      const next=(rotate(a,5)+f+e+k+words[i])|0
      e=d
      d=c
      c=rotate(b,30)
      b=a
      a=next
    }
    hash[0]+=a
    hash[1]+=b
    hash[2]+=c
    hash[3]+=d
    hash[4]+=e
  }
  const digest=new DataView(new ArrayBuffer(20))
  hash.forEach((word,i)=>digest.setUint32(i*4,word))
  block.fill(0)
  words.fill(0)
  hash.fill(0)
  return digest
}

function hmacSha1(key,message) {
  const inner=new Uint8Array(64+message.length), outer=new Uint8Array(64+20)
  const bytes=key.length>64 ? new Uint8Array(sha1(key).buffer) : key
  for (let i=0;i<64;i++) {
    inner[i]=bytes[i]^0x36
    outer[i]=bytes[i]^0x5c
  }
  if (bytes!==key) bytes.fill(0)
  inner.set(message,64)
  outer.set(new Uint8Array(sha1(inner).buffer),64)
  const result=sha1(outer)
  inner.fill(0)
  outer.fill(0)
  return result
}

// RFC 6238 uses Unix seconds and a big-endian 64-bit moving factor.
export async function totp({key,digits,period,algorithm},seconds=Date.now()/1000) {
  const message=new Uint8Array(8)
  new DataView(message.buffer).setBigUint64(0,BigInt(Math.floor(seconds/period)))
  let mac
  if (algorithm==='SHA1') mac=hmacSha1(key,message)
  else {
    const subtle=globalThis.crypto?.subtle
    if (!subtle) throw new Error('浏览器不支持此验证算法')
    const signingKey=await subtle.importKey('raw',key,{name:'HMAC',hash:'SHA-'+algorithm.slice(3)},false,['sign'])
    mac=new DataView(await subtle.sign('HMAC',signingKey,message))
  }
  const offset=mac.getUint8(mac.byteLength-1)&15
  const code=(mac.getUint32(offset)&0x7fffffff)%10**digits
  new Uint8Array(mac.buffer).fill(0)
  return String(code).padStart(digits,'0')
}
