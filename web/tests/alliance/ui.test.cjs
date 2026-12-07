const assert = require('node:assert/strict')
const test = require('node:test')
const fs = require('node:fs')
const path = require('node:path')
const { pathToFileURL } = require('node:url')
const root = path.resolve(__dirname, '../../..')
const { parse, compileScript, compileTemplate, compileStyle } = require(path.join(root, 'web/node_modules/@vue/compiler-sfc'))
const rules = import(pathToFileURL(path.join(root, 'web/src/utils/allianceUi.mjs')).href)

test('alliance and chat SFCs compile their script, template and scoped CSS', () => {
  for (const file of ['web/src/views/mobile/Alliance.vue', 'web/src/components/AllianceChat.vue']) {
    const source = fs.readFileSync(path.join(root, file), 'utf8')
    const { descriptor, errors } = parse(source, { filename: file })
    assert.deepEqual(errors, [], file)
    const script = compileScript(descriptor, { id: file })
    const template = compileTemplate({ source: descriptor.template.content, filename: file, id: file, compilerOptions: { bindingMetadata: script.bindings } })
    assert.deepEqual(template.errors, [], file)
    for (const style of descriptor.styles) {
      assert.deepEqual(compileStyle({ source: style.content, filename: file, id: file, scoped: style.scoped }).errors, [], file)
    }
  }
})
test('listing validation accepts a private product without an external URL', async () => {
  const { listingError } = await rules
  assert.equal(listingError({ name: '茶叶', zone: 'private', price: 100 }), null)
})
test('listing validation rejects empty names, invalid links, nonpositive quantities and invalid money', async () => {
  const { listingError } = await rules
  const valid = { name: '商城', zone: 'exchange', url: 'https://example.com', payPower: 10000, productAmount: 700, minPower: 1000, maxPower: 100000 }
  assert.equal(listingError(valid), null)
  for (const patch of [{ name: '' }, { name: 'a'.repeat(129) }, { url: 'javascript:alert(1)' }, { url: 'not-a-url' }, { payPower: 0 }, { productAmount: -1 }, { profitPower: Infinity }, { price: NaN }, { payPower: 1e13 }]) {
    assert.ok(listingError({ ...valid, ...patch }), JSON.stringify(patch))
  }
  // 公域必须有可交易区间：缺最低限额、最高低于最低，都不允许上架。
  // 返回的是 { code } 描述符而不是文案，文案由 alliance.err.<code> 提供，四语言共用一套分支。
  assert.equal(listingError({ ...valid, minPower: 0 }).code, 'minRequired')
  assert.equal(listingError({ ...valid, maxPower: 999 }).code, 'maxBelowMin')
  assert.equal(listingError({ ...valid, name: '' }).code, 'nameRequired')
  assert.equal(listingError({ ...valid, url: 'not-a-url' }).code, 'urlInvalid')
})
// 兑换报价：限额（含两端）内的任意算力都必须能成交，越界只给药不行、不建单。
// 口径与后端 allianceCheckPower + allianceRound 一致：积分按比例四舍五入到两位，服务费按 1% 不取整。
test('exchange quote converts within limits and rejects out-of-range input', async () => {
  const { exchangeQuote, exchangeLimit, exchangeRatio } = await rules
  const listing = { payPower: 1000, productAmount: 70, minPower: 100, maxPower: 100000 }
  assert.equal(exchangeRatio(listing), 0.07)
  assert.deepEqual(exchangeLimit(listing), { min: 100, max: 100000, ready: true })

  // 边界值本身合法：下限 100 → 7 积分；上限 100000 → 7000 积分
  const lower = exchangeQuote(listing, 100)
  assert.equal(lower.error, null)
  assert.equal(lower.amount, 7)
  assert.equal(lower.fee, 1)
  assert.equal(lower.total, 101)
  assert.equal(exchangeQuote(listing, 100000).amount, 7000)

  // 区间中段：123 → 8.61 积分（商家填 123 支付算力/5 积分时也是同一条折算式）
  assert.equal(exchangeQuote(listing, 123).amount, 8.61)

  // 越界 / 非法输入只返回错误描述符，金额全部归零，避免弹层里显示半截报价
  for (const [power, code] of [['99', 'belowMin'], [100001, 'aboveMax'], [0, 'powerRequired'], ['', 'powerRequired'], ['abc', 'powerRequired'], [-5, 'powerRequired']]) {
    const quote = exchangeQuote(listing, power)
    assert.equal(quote.error.code, code, String(power))
    assert.deepEqual([quote.amount, quote.fee, quote.total], [0, 0, 0])
  }

  // 老商品（加列前上架，min=max=0）比例还在也不能兑
  const legacy = { payPower: 1000, productAmount: 70 }
  assert.equal(exchangeLimit(legacy).ready, false)
  assert.equal(exchangeQuote(legacy, 5000).error.code, 'limitMissing')

  // 比例缺失同理，不能让 0/0 变成可用报价
  assert.equal(exchangeQuote({ ...listing, productAmount: 0 }, 5000).error.code, 'ratioMissing')
})
test('order actions follow role and state, including string and numeric IDs', async () => {
  const { orderAction } = await rules
  const order = { buyerId: '2', sellerId: '1', status: 'pending_seller' }
  // 返回 i18n key 而不是文案：按钮文字来自 alliance.action.<code>
  assert.equal(orderAction(order, 1), 'confirmSend')
  assert.equal(orderAction(order, 2), '')
  assert.equal(orderAction({ ...order, status: 'pending_buyer' }, 2), 'confirmReceive')
  assert.equal(orderAction({ ...order, status: 'pending_buyer' }, 1), '')
  for (const status of ['done', 'cancelled']) assert.equal(orderAction({ ...order, status }, 1), '')
  assert.equal(orderAction(order, 99), '')
})
test('chat combines only the selected peer threads without duplicated listings', async () => {
  const { contactThreads } = await rules
  assert.deepEqual(contactThreads([{ peerId: '2', listingId: '10' }, { peerId: 2, listingId: '11' }, { peerId: '3', listingId: '99' }], 2, '10'), ['10', '11'])
})
// 商家在一件商品下可能同时接待多位买家；买家在一件商品下只对应一个商家。
// 会话键是「商品+对方」，所以按商品过滤必须发生在按人去重之前。
test('listing partners are scoped to one listing and deduplicated by person', async () => {
  const { listingPartners } = await rules
  const threads = [
    { listingId: '10', peerId: '2', content: '最新' },
    { listingId: '11', peerId: '3', content: '另一件商品' },
    { listingId: '10', peerId: '3', content: '同一件商品另一位买家' },
    { listingId: '10', peerId: 2, content: '同一买家的旧会话' },
  ]
  const scoped = listingPartners(threads, '10')
  assert.deepEqual(scoped.map(t => t.peerId), ['2', '3'])
  assert.equal(scoped[0].content, '最新', '按人去重后应保留服务端最新那条')
  // 不带商品过滤时按人合并，跨商品的会话只保留最近一条
  assert.deepEqual(listingPartners(threads).map(t => t.peerId), ['2', '3'])
  assert.deepEqual(listingPartners([], '10'), [])
  assert.deepEqual(listingPartners(undefined, '10'), [])
  assert.deepEqual(listingPartners([{ listingId: '10' }, { peerId: '' }], '10'), [], '缺少对方的脏数据应丢弃')
})
// 三个分区的名额彼此独立：同一档位下兑换区与让利区可以不同，
// 前端只做「当前分区读哪一条」的映射，具体数字全部由后端下发。
test('zone quota picks the matching zone and treats missing values as zero', async () => {
  const { zoneLimit } = await rules
  const me = { exchangeLimit: 1, profitLimit: 2, privateLimit: 20 }
  assert.equal(zoneLimit(me, 'exchange'), 1)
  assert.equal(zoneLimit(me, 'profit'), 2)
  assert.equal(zoneLimit(me, 'private'), 20)
  // 未达档位时后端下发 0，前端不能因此变成 Infinity 或放行
  assert.equal(zoneLimit({ exchangeLimit: 0, profitLimit: 0, privateLimit: 0 }, 'exchange'), 0)
  // 缺字段 / 脏数据一律视为 0，避免 undefined 参与比较时误判
  assert.equal(zoneLimit({}, 'private'), 0)
  assert.equal(zoneLimit(null, 'exchange'), 0)
  assert.equal(zoneLimit({ privateLimit: 'abc' }, 'private'), 0)
  assert.equal(zoneLimit({ privateLimit: -3 }, 'private'), 0)
  assert.equal(zoneLimit({ privateLimit: '12' }, 'private'), 12)
})
test('chat history merges chronologically, deduplicates records and retains large string IDs', async () => {
  const { mergeHistory } = await rules
  const a = { id: '9007199254740993', key: '1:a', createdAt: 1, content: 'one' }
  const b = { id: '9007199254740994', key: '2:b', createdAt: 2, content: 'two' }
  assert.deepEqual(mergeHistory([[b], [a, a]]), [a, b])
  assert.deepEqual(mergeHistory([]), [])
})
// 未读提醒与标题：前端只做聚合与拼接，数字全部来自后端。
// 标题必须同时带人和商品，否则用户只看到「朋友的酒」不知道对面是谁。
test('thread title joins peer username and product name', async () => {
  const { threadTitle } = await rules
  assert.equal(threadTitle({ peerName: '破晓', listingName: '朋友的酒' }), '破晓 · 朋友的酒')
  assert.equal(threadTitle({ peerName: '破晓', listingName: '' }), '破晓')
  assert.equal(threadTitle({ peerName: '', listingName: '朋友的酒' }), '朋友的酒')
  assert.equal(threadTitle({ peerName: '  ', listingName: '  ' }), '')
  assert.equal(threadTitle(null), '')
})
test('unread count aggregates per listing and overall', async () => {
  const { unreadCount } = await rules
  const threads = [
    { listingId: '10', peerId: '2', unread: 2 },
    { listingId: '10', peerId: '3', unread: 1 },
    { listingId: '11', peerId: '4' },
  ]
  assert.equal(unreadCount(threads, '10'), 3)
  assert.equal(unreadCount(threads, 10), 3, '字符串与数字 id 必须视为同一个商品')
  assert.equal(unreadCount(threads, '11'), 0, '缺 unread 字段按 0 处理')
  assert.equal(unreadCount(threads), 3, '不传商品即全站未读')
  assert.equal(unreadCount(undefined), 0)
})
test('gift validation requires recipient, finite positive power and payment password', async () => {
  const { giftError } = await rules
  const valid = { code: 'recipient', power: 1000, password: 'example' }
  assert.equal(giftError(valid), null)
  for (const patch of [{ code: ' ' }, { power: 0 }, { power: -1 }, { power: Infinity }, { power: 'abc' }, { password: '' }]) assert.ok(giftError({ ...valid, ...patch }), JSON.stringify(patch))
  assert.equal(giftError({ ...valid, code: ' ' }).code, 'codeRequired')
  assert.equal(giftError({ ...valid, password: '' }).code, 'passwordRequired')
})
test('admin paged envelope unwraps the nested data layer', async () => {
  const { pagedEnvelope } = await rules
  // 真实响应形状：res 是 BizVo，payload 里再包一层 data 才是分页对象。
  // 回归点：早先组件读 res.data.items，永远 undefined，表格空但顶部统计正常。
  const res = {
    code: 0,
    data: {
      data: { items: [{ id: 1 }, { id: 2 }], total: 32, page: 1, page_size: 20, total_page: 2 },
      stat: { active: 32, offline: 0 },
    },
  }
  const out = pagedEnvelope(res)
  assert.deepEqual(out.items.map(row => row.id), [1, 2])
  assert.equal(out.total, 32)
  assert.equal(out.page, 1)
  assert.equal(out.pageSize, 20)
  assert.deepEqual(out.stat, { active: 32, offline: 0 })

  // 后端只给 stat、没有 items 时不能抛错，要退化成空列表（渲染空状态而不是白屏）
  assert.deepEqual(pagedEnvelope({ data: { stat: { active: 5 } } }).items, [])
  assert.equal(pagedEnvelope({ data: { stat: { active: 5 } } }).total, 0)
  assert.deepEqual(pagedEnvelope(undefined).items, [])
  assert.deepEqual(pagedEnvelope({ data: { data: { items: null } } }).items, [])
  // page_size 缺失时回落到 20，避免分页器算出 NaN 页数
  assert.equal(pagedEnvelope({ data: { data: { items: [] } } }).pageSize, 20)
})
test('error descriptors are rendered through the injected translator, server messages pass through', async () => {
  const { errorText } = await rules
  // 假 t：把 key 和参数原样拼出来，验证走的是 alliance.err.* 而不是内联文案
  const t = (key, params) => `${key}:${JSON.stringify(params || {})}`
  assert.equal(errorText(t, null), '')
  assert.equal(errorText(t, { code: 'belowMin', params: { min: '1,000' } }), 'alliance.err.belowMin:{"min":"1,000"}')
  // 后端只返回 message，没有 code：原样透出，不能吞成空字符串
  assert.equal(errorText(t, { message: '可用算力不足，需要 5000' }), '可用算力不足，需要 5000')
})
// 语言包一致性：任何新增文案都必须四个语言齐全，且英文包里不能混入中文。
// 这条直接对应「切成英文联盟还是中文」的问题，属于回归护栏而不是形式检查。
test('alliance locales share the same key tree and the English pack has no CJK', () => {
  const load = locale => {
    const source = fs.readFileSync(path.join(root, `web/src/locales/${locale}.js`), 'utf8')
    const mod = {}
    new Function('module', 'exports', source.replace(/^export default /, 'module.exports = '))(mod, {})
    return mod.exports.alliance
  }
  const flatten = (node, prefix = '') => Object.entries(node).flatMap(([key, value]) => {
    const next = prefix ? `${prefix}.${key}` : key
    return value && typeof value === 'object' ? flatten(value, next) : [[next, value]]
  })
  const base = flatten(load('zh-CN')).map(([key]) => key).sort()
  assert.ok(base.length > 150, `alliance 词条数量异常：${base.length}`)
  for (const locale of ['en-US', 'ja-JP', 'kr-KR']) {
    assert.deepEqual(flatten(load(locale)).map(([key]) => key).sort(), base, `${locale} 缺少或多出词条`)
  }
  const cjk = /[\u4e00-\u9fff]/
  const chinese = flatten(load('en-US')).filter(([, value]) => cjk.test(String(value)))
  assert.deepEqual(chinese.map(([key]) => key), [], '英文包里仍有中文文案')
})
test('power formatting handles fractional values and invalid numbers', async () => {
  const { formatPower } = await rules
  assert.equal(formatPower(10000), '10,000')
  assert.equal(formatPower(1.123456), '1.123456')
  assert.equal(formatPower(Infinity), '0')
})

// 后台联盟页曾经整页硬编码中文，切英文后只有这里还是中文。
// 这条护栏同时钉住三件事：SFC 三段可编译、可见文案零中文、引用的词条四语言齐全。
test('admin alliance page is fully localised in all four locales', () => {
  const file = path.join(root, 'web/src/views/admin/AllianceAdmin.vue')
  const source = fs.readFileSync(file, 'utf8')
  const { descriptor } = parse(source, { filename: file })
  compileScript(descriptor, { id: 'admin-alliance' })
  compileTemplate({ source: descriptor.template.content, filename: file, id: 'admin-alliance' })
  assert.ok(descriptor.styles.length, '样式块丢失')

  // 注释里的中文是工程说明，不算文案；其余任何中文都说明漏接了 t()
  const visible = source
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/^\s*\/\/.*$/gm, '')
  const leftovers = visible.split('\n').filter(line => /[\u4e00-\u9fff]/.test(line))
  assert.deepEqual(leftovers, [], '后台联盟页仍有硬编码中文')

  const loadAdmin = locale => {
    const src = fs.readFileSync(path.join(root, `web/src/locales/${locale}.js`), 'utf8')
    const mod = {}
    new Function('module', 'exports', src.replace(/^export default /, 'module.exports = '))(mod, {})
    return mod.exports.allianceAdmin || {}
  }
  const used = [...new Set([...source.matchAll(/t\('allianceAdmin\.([A-Za-z0-9_]+)'/g)].map(match => match[1]))]
  assert.ok(used.length > 40, `后台联盟页引用词条过少：${used.length}`)
  for (const locale of ['zh-CN', 'en-US', 'ja-JP', 'kr-KR']) {
    const messages = loadAdmin(locale)
    assert.deepEqual(used.filter(key => !(key in messages)), [], `${locale} 缺少 allianceAdmin 词条`)
  }
})

// 壳层回归：页面内文案已国际化，但侧边栏菜单、后台标签页、浏览器标题曾经是硬编码中文，
// 这就是「切成英文、联盟还是中文」的剩余部分。护栏钉住：数据只存 titleKey，四语言齐全，渲染时才翻译。
test('admin shell menu, tabs and route titles are driven by i18n keys', () => {
  const readLocale = locale => {
    const src = fs.readFileSync(path.join(root, `web/src/locales/${locale}.js`), 'utf8')
    const mod = {}
    new Function('module', 'exports', src.replace(/^export default /, 'module.exports = '))(mod, {})
    return mod.exports
  }
  const flatten = (node, prefix = '') => Object.entries(node).flatMap(([key, value]) => {
    const next = prefix ? `${prefix}.${key}` : key
    return value && typeof value === 'object' ? flatten(value, next) : [[next, value]]
  })

  const packs = Object.fromEntries(['zh-CN', 'en-US', 'ja-JP', 'kr-KR'].map(locale => [locale, flatten(readLocale(locale))]))
  const shellKeys = packs['zh-CN'].map(([key]) => key).filter(key => key.startsWith('adminShell.')).sort()
  assert.ok(shellKeys.length >= 24, `adminShell 词条数量异常：${shellKeys.length}`)
  for (const locale of ['en-US', 'ja-JP', 'kr-KR']) {
    const other = packs[locale].map(([key]) => key).filter(key => key.startsWith('adminShell.')).sort()
    assert.deepEqual(other, shellKeys, `${locale} 的 adminShell 词条与中文不一致`)
  }
  const cjk = /[\u4e00-\u9fff]/
  const englishCjk = packs['en-US'].filter(([, value]) => cjk.test(String(value)))
  assert.deepEqual(englishCjk.map(([key]) => key), [], '英文包里仍有中文文案')

  // 词条按 key 查值：命名空间必须存在，避免 titleKey 拼错后静默显示成原始 key。
  const allKeys = new Set(packs['zh-CN'].map(([key]) => key))
  const assertKeyExists = (key, where) => {
    assert.ok(key, `${where} 缺少 titleKey`)
    assert.ok(allKeys.has(key), `${where} 的 titleKey 不存在于 locale：${key}`)
  }

  // 侧边栏：每条菜单都必须有 titleKey，不能再靠 title 里写中文。
  const sidebarFile = path.join(root, 'web/src/components/admin/AdminSidebar.vue')
  const sidebar = fs.readFileSync(sidebarFile, 'utf8')
  const shellDescriptor = parse(sidebar, { filename: sidebarFile }).descriptor
  const shellScript = compileScript(shellDescriptor, { id: 'admin-sidebar' })
  assert.deepEqual(compileTemplate({
    source: shellDescriptor.template.content,
    filename: sidebarFile,
    id: 'admin-sidebar',
    compilerOptions: { bindingMetadata: shellScript.bindings },
  }).errors, [], '侧边栏模板无法编译')
  const menuEntries = [...sidebar.matchAll(/\{\s*icon:\s*'[^']*',\s*index:\s*'([^']+)',\s*titleKey:\s*'([^']+)',?\s*\}/g)]
  assert.ok(menuEntries.length >= 20, `侧边栏菜单解析数量异常：${menuEntries.length}`)
  for (const [, index, key] of menuEntries) assertKeyExists(key, `菜单 ${index}`)
  assert.deepEqual(sidebar.match(/^\s*title:\s*'[^']*[\u4e00-\u9fff]/gm) || [], [], '侧边栏仍有中文 title')

  // 路由：声明了 titleKey 的条目必须能在 locale 里查到。
  const router = fs.readFileSync(path.join(root, 'web/src/router.js'), 'utf8')
  const routeKeys = [...router.matchAll(/titleKey:\s*'([^']+)'/g)].map(match => match[1])
  assert.ok(routeKeys.length >= 2, `路由 titleKey 数量异常：${routeKeys.length}`)
  for (const key of routeKeys) assertKeyExists(key, '路由')

  // 标签页与侧边栏模板不能再直接读 item.title（那会把翻译结果冻结在打开标签的那一刻）。
  const tags = fs.readFileSync(path.join(root, 'web/src/components/admin/AdminTags.vue'), 'utf8')
  assert.ok(tags.includes('titleKey: route.meta.titleKey'), '标签页未记录 titleKey，切语言后不会更新')
  assert.ok(!/\{\{\s*item\.title\s*\}\}/.test(tags), '标签页仍在渲染原始 title')
})
