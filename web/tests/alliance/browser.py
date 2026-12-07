"""Alliance UI regression suite using Chrome and simulated API responses.
Run after npm run build: python tests/alliance/browser.py (from web/).
No requests reach a live API and no real orders or gifts are created.
Requires Python playwright and a local Chrome installation.
"""
import base64
import copy
import json
import re
from collections import Counter
from functools import partial
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Thread
from urllib.parse import parse_qs, urlparse

from playwright.sync_api import expect, sync_playwright

ROOT = Path(__file__).resolve().parents[3]
ARTIFACTS = ROOT / 'docs' / 'alliance-ui-artifacts'
IMAGE = base64.b64decode('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a8VQAAAAASUVORK5CYII=')

# 与后端 DefaultAllianceTiers 同构：等级名称和门槛都由服务端下发，前端不硬编码。
TIERS = [
    dict(key='normal', label='普通会员', minInvest=1000, private=1, exchange=0, profit=0),
    dict(key='vip', label='VIP会员', minInvest=4999, private=3, exchange=0, profit=0),
    dict(key='star1', label='1星创客', minInvest=10000, private=10, exchange=0, profit=0),
    dict(key='star2', label='2星创客', minInvest=50000, private=20, exchange=1, profit=1),
    dict(key='star3', label='3星创客', minInvest=100000, private=30, exchange=2, profit=2),
]

class Handler(SimpleHTTPRequestHandler):
    def do_GET(self):
        if '.' not in self.path.split('?')[0].rsplit('/', 1)[-1]:
            self.path = '/index.html'
        super().do_GET()
    def log_message(self, *_):
        pass

class World:
    def __init__(self):
        self.uid = '1'
        # 三个分区的名额彼此独立，与后端 /alliance/me 下发结构一致
        self.exchange_limit, self.profit_limit, self.private_limit = 3, 3, 30
        self.failures = {}
        self.requests = []
        # 公域两个区都有「比例 + 单笔限额」，与后端 VO 的 ratio / limitReady 同构。
        self.listings = [
            dict(id='10', ownerId='2', zone='exchange', name='精选生活商城', payPower=8000, productAmount=700, profitPower=0, phone='13800138000', image='', url='https://example.com', minPower=1000, maxPower=80000, ratio=.0875, limitReady=True),
            dict(id='11', ownerId='2', zone='profit', name='品质好物旗舰店', payPower=8000, productAmount=700, profitPower=2000, phone='', image='', url='https://example.com', minPower=1000, maxPower=80000, ratio=.0875, limitReady=True),
            dict(id='12', ownerId='1', zone='private', name='春山茶礼', payPower=0, productAmount=0, profitPower=0, price=288, phone='', image='', url='', minPower=0, maxPower=0, ratio=0, limitReady=False),
        ]
        self.orders = [dict(id='101', listingId='10', zone='exchange', buyerId='1', sellerId='2', status='pending_buyer', payPower=8000, feePower=80, sellerConfirmed=True, buyerConfirmed=False, remark='精选生活商城兑换订单')]
        # 会话的键是 (商品, 对方)，没有 role 字段：谁是我的对端由 senderId/receiverId 推出来，
        # 同一批消息在买家眼里是「一个商家」，在商家眼里是「多个买家」。
        self.messages = [
            dict(id='1', listingId='10', senderId='2', receiverId='1', content='您好，之前的交付信息在这里。', createdAt=1796120000000),
            dict(id='2', listingId='10', senderId='3', receiverId='2', content='商家你好，还有现货吗？', createdAt=1796120100000),
        ]
        self.names = {'1': '测试买家', '2': '精选商家', '3': '买家乙'}
        self.max_invest = 50000
        self.tier = dict(key='star2', label='2星创客', minInvest=50000)
        self.gifts = []

    def count(self, method, path):
        return sum(r['method'] == method and r['path'] == path for r in self.requests)

    # 同一条消息对不同角色有不同对端：商家看到买家，买家看到商家。
    def peer_of(self, message):
        return message['receiverId'] if message['senderId'] == self.uid else message['senderId']

    def api(self, route):
        req = route.request
        parsed = urlparse(req.url)
        path = parsed.path.split('/api/', 1)[-1]
        query = parse_qs(parsed.query)
        body = req.post_data_json if 'application/json' in req.headers.get('content-type', '') and req.post_data else None
        # Passwords never enter the report, request assertions or diagnostics.
        safe_body = {k: v for k, v in (body or {}).items() if k != 'password'}
        self.requests.append(dict(method=req.method, path=path, query=query, body=safe_body))
        key = path + ':' + query.get('action', [''])[0]
        failure = self.failures.get(key) or self.failures.get(path)
        if failure:
            route.fulfill(status=200, content_type='application/json', body=json.dumps(dict(code=1, message=failure)))
            return
        data = {}
        if path == 'alliance/me':
            counts = {z: sum(l['ownerId'] == self.uid and l['zone'] == z for l in self.listings) for z in ['exchange', 'profit', 'private']}
            data = dict(userId=self.uid, maxInvestOrder=self.max_invest, tier=self.tier, tiers=TIERS,
                        exchangeLimit=self.exchange_limit, profitLimit=self.profit_limit, privateLimit=self.private_limit,
                        **{z + 'Listed': n for z, n in counts.items()})
        elif path == 'alliance/listings':
            if req.method == 'POST':
                row = dict(body, ownerId=self.uid)
                if row.get('id'):
                    self.listings = [row if l['id'] == row['id'] else l for l in self.listings]
                else:
                    row['id'] = str(20 + len(self.listings)); self.listings.append(row)
                data = row
            else:
                data = [l for l in self.listings if l['zone'] != 'private' or l['ownerId'] == self.uid]
        elif path == 'alliance/exchange':
            # 买家自己输入支付算力：成交金额与积分都按输入值和商家比例算，不再取上架的固定价。
            l = next(l for l in self.listings if l['id'] == body['listingId'])
            power = body['power']
            ratio = l['productAmount'] / l['payPower']
            data = dict(id=str(200 + len(self.orders)), listingId=l['id'], zone=l['zone'], buyerId=self.uid, sellerId=l['ownerId'], status='pending_seller',
                        payPower=power, feePower=power * .01, productAmount=round(power * ratio, 2), buyerConfirmed=False, sellerConfirmed=False, remark=l['name'], message='支付成功，平台已托管')
            self.orders.append(data)
        elif path in ('alliance/listings/offline', 'alliance/listings/online'):
            row = next(l for l in self.listings if l['id'] == body['id'])
            row['status'] = 0 if path.endswith('offline') else 1
            data = dict(row, pendingDeals=0)
        elif path.startswith('alliance/private-deals/') and path.endswith('/confirm'):
            oid = path.split('/')[-2]
            order = next(o for o in self.orders if o['id'] == oid)
            if self.uid == order['sellerId']:
                order.update(status='pending_buyer', sellerConfirmed=True)
            else:
                order.update(status='done', buyerConfirmed=True)
            data = dict(deal=order, message='订单状态已更新')
        elif path == 'alliance/private-deals':
            action = query.get('action', [''])[0]
            if req.method == 'POST':
                self.messages.append(dict(id=str(len(self.messages) + 1), listingId=body['listingId'], senderId=self.uid, receiverId=body['peerId'], content=body['content'], createdAt=1796120600000 + len(self.messages)))
                data = None
            elif action == 'conversations':
                # listingId 可选：商家在某件商品下按商品过滤出自己的咨询列表。
                lid = (query.get('listingId') or [''])[0]
                seen, data = set(), []
                for m in reversed(self.messages):
                    if self.uid not in (m['senderId'], m['receiverId']):
                        continue
                    if lid and m['listingId'] != lid:
                        continue
                    peer = self.peer_of(m)
                    key = (m['listingId'], peer)
                    if key not in seen:
                        listing = next((l for l in self.listings if l['id'] == m['listingId']), {})
                        owner = listing.get('ownerId', '')
                        # unread 只算「对方发给我且还没读」的条数；打开会话即标已读。
                        unread = sum(1 for x in self.messages
                                     if x['listingId'] == m['listingId'] and x['senderId'] == peer
                                     and x['receiverId'] == self.uid and not x.get('read'))
                        data.append(dict(listingId=m['listingId'], listingName=listing.get('name', ''),
                                         ownerId=owner, ownerName=self.names.get(owner, ''),
                                         peerId=peer, peerName=self.names.get(peer, ''), content=m['content'], unread=unread))
                        seen.add(key)
            elif action == 'messages':
                lid, peer = query['listingId'][0], query['peerId'][0]
                if self.failures.get('history:' + lid):
                    route.fulfill(status=200, content_type='application/json', body=json.dumps(dict(code=1, message='该商品历史暂不可用')))
                    return
                data = [m for m in self.messages if m['listingId'] == lid and self.peer_of(m) == peer]
                # 读取即已读：只标「对方发给我」的，自己发的不算未读。
                for x in self.messages:
                    if x['listingId'] == lid and x['senderId'] == peer and x['receiverId'] == self.uid:
                        x['read'] = True
            else:
                data = [o for o in self.orders if self.uid in [o['buyerId'], o['sellerId']]]
        elif path == 'payment/confirmJihuoGift':
            self.gifts.insert(0, dict(id=str(len(self.gifts) + 1), model='赠送激活:受益人(客户)', amount=body['power'], remark='客户赠送报单'))
            data = dict(power=body['power'], fee=body['power'] * .01)
        elif path == 'powerLog/list':
            data = dict(items=self.gifts)
        elif path == 'upload':
            data = dict(url='https://assets.example.test/cover.png')
        elif path == 'user/session':
            data = dict(id=int(self.uid), username='ui-test')
        elif path == 'user/profile':
            data = dict(id=int(self.uid), username='ui-test', is_cs=False, power=100000, is_jh=1)
        elif path == 'cs/send':
            data = dict(admin_online=False)
        elif path == 'cs/history':
            data = dict(messages=[], admin_online=False)
        elif path == 'cs/unread':
            data = dict(unread=0)
        elif path == 'config/get':
            data = dict(enabled=True, site_name='联盟')
        route.fulfill(status=200, content_type='application/json', body=json.dumps(dict(code=0, data=data, message='ok'), ensure_ascii=False))


def fields(sheet):
    return sheet.locator('input:not([type=file])')

def enter_market(page, zone=0):
    page.locator('.zone-nav button').nth(zone).click()

def receipt(page):
    page.locator('.workspace-tabs > button').nth(1).click()

def open_chat(page):
    page.locator('.messages-link').click()
    expect(page.locator('.im-contact')).to_have_count(1)
    page.locator('.im-contact').click()
    expect(page.locator('.im-bubble').first).to_be_visible()

def layout(page, world):
    expect(page.locator('.merchant-card')).to_have_count(1)
    for width in [320, 390, 768, 1280]:
        page.set_viewport_size(dict(width=width, height=900))
        assert page.locator('.alliance').evaluate('(el) => el.scrollWidth <= el.clientWidth + 1'), f'overflow at {width}'
        page.screenshot(path=str(ARTIFACTS / f'market-{width}.png'), full_page=True)
    page.set_viewport_size(dict(width=390, height=844))
    enter_market(page, 1); expect(page.locator('.profit-panel')).to_contain_text('10,000')
    page.screenshot(path=str(ARTIFACTS / 'profit.png'))
    enter_market(page, 2); expect(page.locator('.private-price')).to_contain_text('288')

def publish_edit(page, world):
    enter_market(page, 2)
    page.locator('.section-heading .button-primary').click()
    sheet = page.locator('.alliance-sheet:visible')
    page.get_by_role('button', name='确认发布', exact=True).click()
    expect(sheet.locator('.form-error')).to_contain_text('商品名称')
    fields(sheet).nth(0).fill('新款茶礼')
    fields(sheet).nth(3).fill('399')
    page.get_by_role('button', name='确认发布', exact=True).click()
    expect(sheet).not_to_be_visible()
    expect(page.locator('.merchant-card')).to_have_count(2)
    assert world.count('POST', 'alliance/listings') == 1
    card = page.locator('.merchant-card').filter(has_text='新款茶礼')
    card.get_by_role('button', name='编辑商品', exact=True).first.click()
    fields(page.locator('.alliance-sheet:visible')).nth(3).fill('499')
    page.get_by_role('button', name='保存修改', exact=True).click()
    expect(card.locator('.private-price')).to_contain_text('499')
    assert world.count('POST', 'alliance/listings') == 2

def publish_failure(page, world):
    page.locator('.section-heading .button-primary').click()
    sheet = page.locator('.alliance-sheet:visible')
    fields(sheet).nth(0).fill('失败重试商品')
    fields(sheet).nth(3).fill('javascript:alert(1)')
    page.get_by_role('button', name='确认发布', exact=True).click()
    expect(sheet.locator('.form-error')).to_contain_text('链接')
    assert world.count('POST', 'alliance/listings') == 0
    fields(sheet).nth(3).fill('https://example.com/new')
    world.failures['alliance/listings'] = '保存暂时失败'
    page.get_by_role('button', name='确认发布', exact=True).click()
    expect(sheet.locator('.form-error')).to_contain_text('保存暂时失败')
    expect(fields(sheet).nth(0)).to_have_value('失败重试商品')
    del world.failures['alliance/listings']
    page.get_by_role('button', name='确认发布', exact=True).click()
    expect(sheet).not_to_be_visible()

def payment(page, world):
    card = page.locator('.merchant-card')
    # 参考币安 C2C 的报价卡：先看到「比例 / 限额」，再决定兑多少。
    expect(card.locator('.c2c-terms')).to_contain_text('8,000 算力 = 700 积分')
    expect(card.locator('.c2c-terms')).to_contain_text('1,000 ~ 80,000 算力')
    page.get_by_role('button', name='立即兑换', exact=True).click()
    popup = page.locator('.exchange-popup:visible')
    # 弹层默认填入最低限额，用户一进来就是合法报价
    expect(popup.locator('input')).to_have_value('1000')
    expect(popup.locator('.exchange-lines')).to_contain_text('1,010')
    assert popup.evaluate('(el) => Number(getComputedStyle(el).zIndex) > 5000')
    popup.get_by_role('button', name='取消', exact=True).click()
    expect(popup).not_to_be_visible()
    assert world.count('POST', 'alliance/exchange') == 0
    page.get_by_role('button', name='立即兑换', exact=True).click()
    popup.locator('input').fill('2000')
    # 2000 算力 × 0.0875 = 175 积分，服务费 20
    expect(popup.locator('.exchange-lines')).to_contain_text('175')
    expect(popup.locator('.exchange-lines')).to_contain_text('20')
    popup.get_by_role('button', name='确认支付', exact=True).click()
    expect(page.locator('.order-card')).to_have_count(2)
    assert world.count('POST', 'alliance/exchange') == 1
    assert [r for r in world.requests if r['path'] == 'alliance/exchange'][0]['body']['power'] == 2000
    page.locator('.order-filters button').nth(2).click(); expect(page.locator('.order-card')).to_have_count(0)
    page.locator('.order-filters button').nth(0).click()
    page.get_by_role('button', name='已收单', exact=True).click()
    page.locator('.van-dialog:visible').get_by_role('button', name='确认', exact=True).click()
    expect(page.locator('.status-badge.done')).to_have_count(1)
    assert world.count('POST', 'alliance/private-deals/101/confirm') == 1
    page.screenshot(path=str(ARTIFACTS / 'orders.png'))

def payment_failure(page, world):
    world.failures['alliance/exchange'] = '可用算力不足'
    page.get_by_role('button', name='立即兑换', exact=True).click()
    page.locator('.exchange-popup:visible').get_by_role('button', name='确认支付', exact=True).click()
    expect(page.locator('.van-toast')).to_contain_text('可用算力不足')
    expect(page.locator('.merchant-card')).to_have_count(1)
    assert len(world.orders) == 1

# 限额校验在弹层里就地完成：越界时给出原因并禁用确认，不用先提交再被服务端拒。
def quote_limits(page, world):
    page.get_by_role('button', name='立即兑换', exact=True).click()
    popup = page.locator('.exchange-popup:visible')
    popup.locator('input').fill('999')
    expect(popup.locator('.exchange-error')).to_contain_text('最低兑换 1,000 算力')
    expect(popup.get_by_role('button', name='确认支付', exact=True)).to_be_disabled()
    popup.locator('input').fill('80001')
    expect(popup.locator('.exchange-error')).to_contain_text('最高兑换 80,000 算力')
    expect(popup.get_by_role('button', name='确认支付', exact=True)).to_be_disabled()
    popup.locator('input').fill('4000')
    expect(popup.locator('.exchange-lines')).to_contain_text('350')
    expect(popup.locator('.exchange-error')).to_have_count(0)
    expect(popup.get_by_role('button', name='确认支付', exact=True)).to_be_enabled()
    page.screenshot(path=str(ARTIFACTS / 'exchange-popup.png'))
    popup.get_by_role('button', name='取消', exact=True).click()
    assert world.count('POST', 'alliance/exchange') == 0

# 商家侧：填「支付算力 / 兑换积分」得到比例，再填限额；点买家卡片图片直接外跳商家链接。
def merchant_rates(page, world):
    page.locator('.section-heading .button-primary').click()
    sheet = page.locator('.alliance-sheet:visible')
    fields(sheet).nth(0).fill('比例商品')
    fields(sheet).nth(3).fill('https://example.com/ratio')
    fields(sheet).nth(4).fill('123'); fields(sheet).nth(5).fill('5')
    expect(sheet.locator('.rate-preview')).to_contain_text('123 算力兑换 5 积分')
    expect(sheet.locator('.rate-preview')).to_contain_text('1 算力 = ')
    fields(sheet).nth(6).fill('0')
    page.get_by_role('button', name='确认发布', exact=True).click()
    expect(sheet.locator('.form-error')).to_contain_text('最低限额')
    fields(sheet).nth(6).fill('500'); fields(sheet).nth(7).fill('100')
    page.get_by_role('button', name='确认发布', exact=True).click()
    expect(sheet.locator('.form-error')).to_contain_text('最高限额')
    fields(sheet).nth(7).fill('5000')
    page.get_by_role('button', name='确认发布', exact=True).click()
    expect(sheet).not_to_be_visible()
    assert world.count('POST', 'alliance/listings') == 1
    body = next(r['body'] for r in world.requests if r['method'] == 'POST' and r['path'] == 'alliance/listings')
    assert (body['payPower'], body['productAmount'], body['minPower'], body['maxPower']) == (123, 5, 500, 5000)
    page.screenshot(path=str(ARTIFACTS / 'merchant-rates.png'))

# 封面即入口：点商品图直接打开商家填的平台链接，不再弹「复制链接」多一步。
def cover_link(page, world):
    with page.context.expect_page() as opened:
        page.locator('.merchant-card .merchant-image').click()
    target = opened.value
    target.wait_for_load_state()
    assert target.url == 'https://example.com/', target.url
    target.close()

def seller_ships(page, world):
    receipt(page)
    expect(page.get_by_role('button', name='已发单', exact=True)).to_be_visible()
    expect(page.get_by_role('button', name='已收单', exact=True)).to_have_count(0)
    page.get_by_role('button', name='已发单', exact=True).click()
    page.locator('.van-dialog:visible').get_by_role('button', name='确认', exact=True).click()
    expect(page.locator('.status-badge')).to_contain_text('待用户收单')
    expect(page.get_by_role('button', name='已发单', exact=True)).to_have_count(0)

def gift(page, world):
    enter_market(page, 2)
    page.get_by_role('button', name='为客户报单', exact=True).click()
    sheet = page.locator('.alliance-sheet:visible')
    page.get_by_role('button', name='确认报单', exact=True).click()
    expect(sheet.locator('.form-error')).to_contain_text('赠送码')
    fields(sheet).nth(0).fill('customer-code'); fields(sheet).nth(1).fill('1000'); fields(sheet).nth(2).fill('ui-only')
    expect(sheet.locator('.gift-summary')).to_contain_text('1,010')
    world.failures['payment/confirmJihuoGift'] = '密码输入错误'
    page.get_by_role('button', name='确认报单', exact=True).click()
    expect(sheet.locator('.form-error')).to_contain_text('密码输入错误')
    expect(fields(sheet).nth(0)).to_have_value('customer-code')
    del world.failures['payment/confirmJihuoGift']
    page.get_by_role('button', name='确认报单', exact=True).click()
    expect(page.locator('.gift-record')).to_have_count(1)
    assert world.requests[-1]['path'] == 'powerLog/list'
    enter_market(page, 2); page.get_by_role('button', name='为客户报单', exact=True).click()
    expect(fields(page.locator('.alliance-sheet:visible')).nth(2)).to_have_value('')
    page.screenshot(path=str(ARTIFACTS / 'gift.png'))

def load_recovery(page, world):
    receipt(page)
    world.failures['alliance/listings'] = '网络暂不可用'
    page.get_by_role('button', name='刷新订单', exact=True).click()
    expect(page.locator('.error-panel')).to_contain_text('网络暂不可用')
    del world.failures['alliance/listings']
    page.get_by_role('button', name='重新加载', exact=True).click()
    expect(page.locator('.error-panel')).to_have_count(0)
    expect(page.locator('.order-card')).to_have_count(1)

def upload(page, world):
    enter_market(page, 2); page.locator('.section-heading .button-primary').click()
    sheet = page.locator('.alliance-sheet:visible')
    sheet.locator('input[type=file]').set_input_files(dict(name='cover.png', mimeType='image/png', buffer=IMAGE))
    expect(sheet.locator('.cover-editor img')).to_be_visible()
    assert world.count('POST', 'upload') == 1
    page.screenshot(path=str(ARTIFACTS / 'listing-form.png'))

def history(page, world):
    open_chat(page)
    expect(page.locator('.im-bubble').first).to_contain_text('之前的交付信息')
    assert page.locator('.im-popup').evaluate('(el) => Number(getComputedStyle(el).zIndex) > 5000')
    page.get_by_placeholder('发送消息…').fill('测试历史消息与发送')
    page.get_by_role('button', name='发送', exact=True).click()
    expect(page.locator('.im-bubble').last).to_contain_text('测试历史消息与发送')
    expect(page.get_by_placeholder('发送消息…')).to_be_enabled()
    page.get_by_role('button', name='返回', exact=True).click(); page.locator('.im-contact').click()
    expect(page.locator('.im-bubble')).to_have_count(2)
    page.screenshot(path=str(ARTIFACTS / 'chat.png'))

def chat_failure(page, world):
    open_chat(page)
    world.failures['alliance/private-deals:'] = '发送暂时失败'
    page.get_by_placeholder('发送消息…').fill('保留我的草稿')
    page.get_by_role('button', name='发送', exact=True).click()
    expect(page.locator('.van-toast')).to_contain_text('发送暂时失败')
    expect(page.get_by_placeholder('发送消息…')).to_have_value('保留我的草稿')
    del world.failures['alliance/private-deals:']
    page.get_by_role('button', name='返回', exact=True).click(); page.locator('.im-contact').click()
    expect(page.get_by_placeholder('发送消息…')).to_have_value('保留我的草稿')
    expect(page.locator('.im-bubble')).to_have_count(1)

def partial_history(page, world):
    world.messages.append(dict(id='9', listingId='11', senderId='2', receiverId='1', content='另外一款商品的历史消息', createdAt=1796120300000))
    world.failures['history:11'] = True
    open_chat(page)
    expect(page.locator('.im-bubble')).to_contain_text('之前的交付信息')
    expect(page.locator('.im-sync')).to_be_visible()
    del world.failures['history:11']
    expect(page.locator('.im-bubble')).to_have_count(2, timeout=10000)
    expect(page.locator('.im-sync')).to_have_count(0)

def search(page, world):
    page.locator('.messages-link').click()
    expect(page.locator('.im-contact')).to_have_count(1)
    page.get_by_placeholder('搜索联系人或最近消息').fill('不存在的联系人')
    expect(page.locator('.im-contact')).to_have_count(0)
    page.get_by_placeholder('搜索联系人或最近消息').fill('交付信息')
    expect(page.locator('.im-contact')).to_have_count(1)

def appeal(page, world):
    receipt(page)
    page.get_by_role('button', name='申诉', exact=True).click()
    page.wait_for_url('**/mobile/contact')
    sent = next(r for r in world.requests if r['path'] == 'cs/send')
    assert '#101' in sent['body']['content']

def no_permission(page, world):
    expect(page.locator('.section-heading .button-primary')).to_be_disabled()
    enter_market(page, 2)
    expect(page.locator('.section-heading .button-primary')).to_be_disabled()

def offline_listing(page, world):
    enter_market(page, 2)
    card = page.locator('.merchant-card').filter(has_text='春山茶礼')
    card.get_by_role('button', name='下架', exact=True).click()
    page.locator('.van-dialog:visible').get_by_role('button', name='下架', exact=True).click()
    expect(card.locator('.offline-badge')).to_contain_text('已下架')
    assert world.count('POST', 'alliance/listings/offline') == 1
    # 下架后不再提供报单入口，但仍可编辑与重新上架
    expect(card.get_by_role('button', name='为客户报单', exact=True)).to_have_count(0)
    page.screenshot(path=str(ARTIFACTS / 'offline.png'))
    card.get_by_role('button', name='重新上架', exact=True).click()
    # 对话框标题独立取 confirmOnlineTitle，确认按钮复用卡片上的「重新上架」，
    # 两个词条不能混用（之前误用 alliance.online 当标题）。
    page.locator('.van-dialog:visible').get_by_role('button', name='重新上架', exact=True).click()
    expect(card.locator('.offline-badge')).to_have_count(0)
    assert world.count('POST', 'alliance/listings/online') == 1


def seller_inbox(page, world):
    # 商家视角：卡片上的「私聊」进入这件商品的咨询列表（同一商品的多个买家）。
    card = page.locator('.merchant-card').filter(has_text='精选生活商城')
    expect(card.get_by_role('button', name='私聊')).to_contain_text('2')
    # 未读角标：买家乙那条消息还没被读过，红点数字 + 呼吸动画。
    expect(card.locator('.chat-unread')).to_contain_text('1')
    expect(card.locator('.chat-entry')).to_have_class(re.compile(r'has-unread'))
    card.get_by_role('button', name='私聊').click()
    expect(page.locator('.im-scope')).to_contain_text('精选生活商城')
    expect(page.locator('.im-contact')).to_have_count(2)
    expect(page.locator('.im-contact').first).to_contain_text('买家乙')
    expect(page.locator('.im-contact.has-unread')).to_have_count(1)
    page.locator('.im-contact').first.click()
    # 标题是「对方username · 商品名」，两段都要在，不然只看到商品名不知道对面是谁。
    expect(page.locator('.im-heading strong')).to_have_text(re.compile(r'^买家乙 · 精选生活商城$'))
    expect(page.locator('.im-bubble').first).to_contain_text('还有现货吗')
    page.get_by_role('button', name='返回', exact=True).click()
    expect(page.locator('.im-contact')).to_have_count(2)
    # 读过的会话不再闪：未读在打开会话时清零。
    expect(page.locator('.im-contact.has-unread')).to_have_count(0)
    page.screenshot(path=str(ARTIFACTS / 'chat-seller-inbox.png'))


def buyer_chat_entry(page, world):
    # 买家视角：同一件商品的私聊只有一个对端（商家），直接进入会话。
    page.locator('.merchant-card').filter(has_text='精选生活商城').get_by_role('button', name='私聊').click()
    expect(page.locator('.im-contact')).to_have_count(0)
    # 标题同时带商家 username 和商品名，而不是只有一个商品名。
    expect(page.locator('.im-heading strong')).to_have_text(re.compile(r'^精选商家 · 精选生活商城$'))
    expect(page.locator('.im-bubble').first).to_contain_text('之前的交付信息')
    page.get_by_role('button', name='返回', exact=True).click()
    expect(page.locator('.im-contact')).to_have_count(1)


def tier_quota(page, world):
    # 普通会员 / VIP：私域可上架，公域两个区都不能上架。
    # 三个分区名额彼此独立，切换分区后按钮状态必须跟着变。
    # 名额为 0 时不渲染配额行（沿用既有设计），所以公域只断言按钮禁用。
    expect(page.locator('.section-heading .button-primary')).to_be_disabled()
    expect(page.locator('.quota-line')).to_have_count(0)
    enter_market(page, 1)
    expect(page.locator('.section-heading .button-primary')).to_be_disabled()
    expect(page.locator('.quota-line')).to_have_count(0)
    enter_market(page, 2)
    expect(page.locator('.section-heading .button-primary')).to_be_enabled()
    expect(page.locator('.quota-line')).to_contain_text('1 / 3')
    page.screenshot(path=str(ARTIFACTS / 'tier-quota.png'))


def broken_cover(page, world):
    expect(page.locator('.merchant-image img')).to_have_count(0)
    expect(page.locator('.merchant-image .van-icon')).to_be_visible()


# 切到英文后联盟板块不能残留任何中文：模板文案走 alliance.* 词条，
# Vant 组件自带文案（dialog 按钮）也要跟着 locale 换。
def english_ui(page, world):
    body = page.locator('.zone-nav')
    expect(body).to_contain_text('Exchange')
    expect(body).to_contain_text('Profit share')
    expect(page.locator('.workspace-tabs')).to_contain_text('Merchants')
    expect(page.locator('.section-heading h2')).to_have_text('Exchange')
    card = page.locator('.merchant-card')
    expect(card.locator('.c2c-terms')).to_contain_text('8,000 power = 700 points')
    expect(card.locator('.c2c-terms')).to_contain_text('1,000 ~ 80,000 power')
    expect(card.get_by_role('button', name='Exchange now', exact=True)).to_be_visible()
    # 私聊按钮的 accessible name 会带上未读角标数字（"Chat 1"），所以按类名 + 文本前缀断言。
    expect(card.locator('.chat-entry')).to_contain_text('Chat')
    # 兑换弹层：英文标题 + 英文限额提示 + 英文校验原因
    page.get_by_role('button', name='Exchange now', exact=True).click()
    popup = page.locator('.exchange-popup:visible')
    expect(popup.locator('h2')).to_have_text('Confirm exchange')
    expect(popup.locator('input')).to_have_value('1000')
    expect(popup.locator('.exchange-lines')).to_contain_text('Payable')
    expect(popup.locator('.exchange-lines')).to_contain_text('Points received')
    popup.locator('input').fill('999')
    expect(popup.locator('.exchange-error')).to_contain_text('The minimum exchange is 1,000 power')
    popup.get_by_role('button', name='Cancel', exact=True).click()
    # 中文一个都不该剩：整页文本里不能出现 CJK（商品名由后端下发，这里刻意用中文名，
    # 所以只扫「不含商品名的 chrome 区域」= 导航、标签、卡片报价与按钮）。
    scanned = page.locator('.zone-nav, .workspace-tabs, .c2c-terms, .merchant-actions').all_inner_texts()
    leftover = [text for text in scanned if re.search(r'[\u4e00-\u9fff]', text)]
    assert not leftover, leftover
    # 下架确认走 Vant Dialog：按钮必须是英文，说明组件库语言已跟随
    enter_market(page, 2)
    page.locator('.merchant-card').filter(has_text='春山茶礼').get_by_role('button', name='Delist', exact=True).click()
    dialog = page.locator('.van-dialog:visible')
    expect(dialog).to_contain_text('Delist offer')
    expect(dialog.get_by_role('button', name='Cancel', exact=True)).to_be_visible()
    expect(dialog.get_by_role('button', name='Delist', exact=True)).to_be_visible()
    page.screenshot(path=str(ARTIFACTS / 'english-ui.png'))
    dialog.get_by_role('button', name='Cancel', exact=True).click()

CASES = [layout, publish_edit, publish_failure, merchant_rates, quote_limits, cover_link, payment, payment_failure, seller_ships, gift, load_recovery, upload, history, chat_failure, partial_history, search, appeal, no_permission, tier_quota, offline_listing, buyer_chat_entry, seller_inbox, broken_cover, english_ui]
# 只有需要验证「非中文界面」的用例才切语言，其余保持 zh-CN 以免断言全改写。
ENGLISH_CASES = {english_ui}

def main():
    ARTIFACTS.mkdir(parents=True, exist_ok=True)
    if not (ROOT / 'web/dist/index.html').exists():
        raise SystemExit('Build web first: npm run build')
    server = ThreadingHTTPServer(('127.0.0.1', 0), partial(Handler, directory=str(ROOT / 'web/dist')))
    Thread(target=server.serve_forever, daemon=True).start()
    results = []
    try:
        with sync_playwright() as p:
            browser = p.chromium.launch(channel='chrome', headless=True)
            for case in CASES:
                world = World()
                if case == seller_ships:
                    world.uid = '2'; world.orders[0].update(status='pending_seller', sellerConfirmed=False)
                if case == seller_inbox:
                    world.uid = '2'
                if case == no_permission:
                    world.exchange_limit = world.profit_limit = world.private_limit = 0
                if case == tier_quota:
                    # 普通会员：私域 3 个名额，公域两个区都是 0
                    world.exchange_limit = world.profit_limit = 0; world.private_limit = 3
                    world.tier = dict(key='normal', label='普通会员', minInvest=1000)
                    world.max_invest = 2000
                if case == broken_cover:
                    world.listings[0]['image'] = 'https://assets.example.test/missing.png'
                context = browser.new_context(viewport=dict(width=390, height=844), device_scale_factor=1, user_agent='Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/130.0 Mobile Safari/537.36', is_mobile=True, has_touch=True)
                context.add_init_script("localStorage.setItem('locale','%s')" % ('en-US' if case in ENGLISH_CASES else 'zh-CN'))
                context.route('**/api/**', world.api)
                # 商家外链用假站点接住，避免回归脚本真的出网。
                context.route('https://example.com/**', lambda r: r.fulfill(status=200, content_type='text/html', body='<h1>merchant</h1>'))
                context.route('https://assets.example.test/**', lambda r: r.fulfill(status=404) if r.request.url.endswith('missing.png') else r.fulfill(content_type='image/png', body=IMAGE))
                page = context.new_page(); page.set_default_timeout(10000)
                errors = []; page.on('pageerror', lambda err: errors.append(str(err)))
                try:
                    # 每个用例都是新 context，bundle 没有缓存，冷启动偶尔超过默认 10s；
                    # 给首屏单独放宽，避免把「机器慢」误判成功能回归。
                    page.goto(f'http://127.0.0.1:{server.server_port}/mobile/alliance', wait_until='networkidle', timeout=45000)
                    expect(page.locator('.merchant-card')).to_have_count(1)
                    case(page, world)
                    assert not errors, errors
                    results.append(dict(case=case.__name__, status='PASS', api_requests=len(world.requests)))
                    print('PASS ' + case.__name__, flush=True)
                except Exception as error:
                    page.screenshot(path=str(ARTIFACTS / f'failure-{case.__name__}.png'), full_page=True)
                    results.append(dict(case=case.__name__, status='FAIL', error=str(error), page_errors=errors))
                    raise
                finally:
                    context.close()
            browser.close()
    finally:
        server.shutdown()
        (ARTIFACTS / 'browser-results.json').write_text(json.dumps(dict(results=results, passed=sum(r['status'] == 'PASS' for r in results), total=len(CASES)), ensure_ascii=False, indent=2), encoding='utf-8')

if __name__ == '__main__':
    main()
