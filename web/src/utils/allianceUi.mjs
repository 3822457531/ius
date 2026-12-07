// Shared, dependency-free presentation rules used by the alliance UI and tests.
// 数字分组用 en-US：四个目标语言的千分位规则一致（1,234,567），不随界面语言抖动。
export function formatPower(value) {
  const number = Number(value)
  return Number.isFinite(number) ? number.toLocaleString('en-US', { maximumFractionDigits: 6 }) : '0'
}
// 公域两个区的兑换比例：1 算力换多少积分。商家填的「支付算力 / 兑换积分」就是基准，
// 成交时按这个比例换算，不再有「固定每笔价格」。
export function exchangeRatio(listing) {
  const pay = Number(listing?.payPower)
  const amount = Number(listing?.productAmount)
  if (!(pay > 0) || !(amount > 0)) return 0
  return amount / pay
}

// 单笔限额。ready=false 表示商家还没设过区间（加列前上架的老商品），此商品不可兑换。
export function exchangeLimit(listing) {
  const min = Number(listing?.minPower) || 0
  const max = Number(listing?.maxPower) || 0
  return { min, max, ready: min > 0 && max >= min }
}

// 错误一律返回描述符 { code, params }，文案放在 locales 的 alliance.err.<code>。
// 纯函数不持有任何语言假设：新增语言只改文案，不动这里的分支。
const fail = (code, params) => ({ code, params: params || {} })

// 报价：输入支付算力 → 本单积分 / 服务费 / 合计 / 校验错误。
// 与后端 allianceCheckPower + allianceRound 同一套口径，改口径要两边一起改。
export function exchangeQuote(listing, power) {
  const { min, max, ready } = exchangeLimit(listing)
  const reset = { amount: 0, fee: 0, total: 0 }
  if (!ready) return { ...reset, error: fail('limitMissing') }
  const value = Number(power)
  if (!Number.isFinite(value) || value <= 0) return { ...reset, error: fail('powerRequired') }
  if (value < min) return { ...reset, error: fail('belowMin', { min: formatPower(min) }) }
  if (value > max) return { ...reset, error: fail('aboveMax', { max: formatPower(max) }) }
  const ratio = exchangeRatio(listing)
  if (!(ratio > 0)) return { ...reset, error: fail('ratioMissing') }
  const amount = Math.round(value * ratio * 100) / 100
  const fee = Math.round(value * 0.01 * 1e6) / 1e6
  return { amount, fee, total: value + fee, error: null }
}

export function listingError(form) {
  if (!String(form.name || '').trim()) return fail('nameRequired')
  if ([...String(form.name)].length > 128) return fail('nameTooLong')
  for (const key of ['price', 'payPower', 'productAmount', 'minPower', 'maxPower', 'profitPower']) {
    const value = Number(form[key] ?? 0)
    if (!Number.isFinite(value) || value < 0 || value > 1e12) return fail('amountInvalid')
  }
  if (form.zone !== 'private') {
    try { const url = new URL(form.url); if (!['http:', 'https:'].includes(url.protocol)) return fail('urlInvalid') } catch { return fail('urlInvalid') }
    if (!(Number(form.payPower) > 0) || !(Number(form.productAmount) > 0)) return fail('ratioRequired')
    const min = Number(form.minPower ?? 0)
    const max = Number(form.maxPower ?? 0)
    if (!(min > 0)) return fail('minRequired')
    if (!(max >= min)) return fail('maxBelowMin')
  }
  return null
}
// 订单按钮：返回 code，文案在 alliance.action.<code>。
export function orderAction(order, userId) {
  if (String(order.sellerId) === String(userId) && order.status === 'pending_seller') return 'confirmSend'
  if (String(order.buyerId) === String(userId) && order.status === 'pending_buyer') return 'confirmReceive'
  return ''
}
// 只有买家、且商家还没发单时可以取消。商家侧不提供取消。
export function canCancelOrder(order, userId) {
  return String(order?.buyerId) === String(userId) && order?.status === 'pending_seller' && !order?.sellerConfirmed
}
export function contactThreads(threads, peerId, currentListing) {
  return [...new Set([String(currentListing || ''), ...threads.filter(t => String(t.peerId) === String(peerId)).map(t => String(t.listingId))].filter(Boolean))]
}
// 商品维度的咨询对象。会话的键是 (商品, 对方)：同一买家在两件商品下各算一条会话，
// 所以进入某件商品时要先按商品过滤，再按人去重（服务端已按时间倒序，保留最近一条）。
export function listingPartners(threads, listingId) {
  const seen = new Set()
  const out = []
  for (const thread of threads || []) {
    const peerId = String(thread.peerId ?? '')
    if (!peerId) continue
    if (listingId && String(thread.listingId) !== String(listingId)) continue
    if (seen.has(peerId)) continue
    seen.add(peerId)
    out.push({ ...thread, peerId, listingId: String(thread.listingId ?? '') })
  }
  return out
}
// 联盟上架配额：三个分区各自一条上限，由后端按「单笔最大在投算力」落档后下发。
// 后台可改档位，所以前端不写死任何数字，只做「当前区用哪一条」的映射。
export function zoneLimit(me, zone) {
  const key = { exchange: 'exchangeLimit', profit: 'profitLimit', private: 'privateLimit' }[zone]
  const n = Number(me?.[key])
  return Number.isFinite(n) && n > 0 ? n : 0
}
// 会话标题：对方 username + 商品名。两段都有才拼「·」。
// 只写商品名会认不出人，只写人名又不知道聊的是哪件商品，所以标题两段都带。
export function threadTitle(thread) {
  const person = String(thread?.peerName || '').trim()
  const product = String(thread?.listingName || '').trim()
  return [person, product].filter(Boolean).join(' · ')
}

// 未读聚合：传 listingId 时只算该商品，用于卡片上的「私聊 · N」角标；
// 不传就是全站未读，用于「消息」入口。后端按 (商品, 对方) 下发 unread。
export function unreadCount(threads, listingId) {
  return (threads || []).reduce((sum, t) => {
    if (listingId && String(t.listingId) !== String(listingId)) return sum
    return sum + (Number(t.unread) || 0)
  }, 0)
}

export function mergeHistory(batches) {
  const map = new Map()
  for (const batch of batches) for (const message of batch) map.set(message.key, message)
  return [...map.values()].sort((a, b) => Number(a.createdAt) - Number(b.createdAt) || String(a.id).length - String(b.id).length || String(a.id).localeCompare(String(b.id)))
}
// 错误描述符 → 文案。唯一的 i18n 边界：t 由调用方注入，本模块不认识 vue-i18n。
// 两种来源：{ code, params } 来自本模块规则；{ message } 来自后端（后端目前只有中文，
// 直接把服务端的真实原因透出去，比吞掉换成一句通用文案更有用）。
// 返回 '' 而不是 null，模板里可直接 {{ errorText(t, quote.error) }} 且 v-if 判空。
export function errorText(t, error) {
  if (!error) return ''
  if (error.code) return t(`alliance.err.${error.code}`, error.params || {})
  return error.message || ''
}
export function giftError(gift) {
  if (!String(gift.code || '').trim()) return fail('codeRequired')
  if (!Number.isFinite(Number(gift.power)) || !(Number(gift.power) > 0)) return fail('powerInvalid')
  if (!gift.password) return fail('passwordRequired')
  return null
}

// 后台列表接口的信封拆解。
// 后端 resp.SUCCESS 已经产出 {code, data}，而 /admin/alliance/listings 与 /deals 又把
// 分页对象和统计一起包进 payload，实际业务体是 { data: {items,total,...}, stat: {...} }。
// 组件如果直接读 res.data.items 会永远拿到 undefined（但 res.data.stat 有值），
// 表现就是「顶部统计正常、表格永远暂无数据」。
// 这里把嵌套层数收敛到一个地方：以后接口改形状只动这个函数。
export function pagedEnvelope(res) {
  const payload = res?.data || {}
  const page = payload.data || {}
  return {
    items: Array.isArray(page.items) ? page.items : [],
    total: Number(page.total) || 0,
    page: Number(page.page) || 1,
    pageSize: Number(page.page_size) || 20,
    stat: payload.stat || {},
  }
}
