<!-- eslint-disable vue/multi-word-component-names -->
<template>
  <div class="alliance custom-scroll">

    <div class="navigation-wrap"><nav class="zone-nav" :aria-label="t('alliance.zoneNavLabel')"><button v-for="z in zones" :key="z.key" type="button" :class="{ selected: active === z.key }" :aria-pressed="active === z.key" @click="changeZone(z.key)"><van-icon :name="z.icon" />{{ z.label }}</button></nav></div>
    <main>
      <div v-if="loadError" class="error-panel" role="alert"><van-icon name="warning-o" /><span>{{ loadError }}</span><button type="button" @click="load">{{ t('alliance.reload') }}</button></div>
      <div class="workspace-tabs" :aria-label="t('alliance.contentSwitch')"><button type="button" :class="{ active: workspace === 'market' }" @click="workspace = 'market'">{{ active === 'private' ? t('alliance.tabMyListings') : t('alliance.tabMerchants') }}</button><button type="button" :class="{ active: workspace === 'orders' }" @click="workspace = 'orders'">{{ active === 'private' ? t('alliance.tabReports') : t('alliance.tabOrders') }}</button><span v-if="pendingOrders">{{ pendingOrders }}</span><button type="button" class="messages-link" :class="{ 'has-unread': totalUnread }" @click="openInbox"><van-icon name="chat-o" /> {{ t('alliance.messages') }}<span v-if="totalUnread" class="chat-unread">{{ unreadLabel(totalUnread) }}</span></button></div>
      <section v-if="workspace === 'market'">
        <div class="section-heading"><div><h2>{{ zone.label }}</h2><p>{{ zone.description }}</p></div><button class="button button-primary button-small" type="button" :disabled="!canCreate || loading" @click="edit()"><van-icon name="plus" /> {{ t('alliance.listNow') }}</button></div>
        <div v-if="limit" class="quota-line"><span><van-icon name="shop-o" /> {{ t('alliance.quota', { listed, limit }) }}</span><span>{{ active === 'private' ? t('alliance.privateOnly') : t('alliance.escrowHint') }}</span></div>
        <div v-if="loading && !currentListings.length" class="state-panel"><van-loading size="24">{{ t('alliance.loadingListings') }}</van-loading></div>
        <div v-else-if="!currentListings.length && !loadError" class="state-panel"><span class="state-icon"><van-icon name="shop-o" /></span><h3>{{ active === 'private' ? t('alliance.emptyPrivateTitle') : t('alliance.emptyPublicTitle') }}</h3><p>{{ active === 'private' ? t('alliance.emptyPrivateDesc') : t('alliance.emptyPublicDesc') }}</p><button v-if="canCreate" type="button" class="button button-primary" @click="edit()">{{ t('alliance.publishFirst') }}</button></div>
        <div class="merchant-grid">
          <article v-for="item in currentListings" :key="item.id" class="merchant-card" :class="{ 'is-offline': isOffline(item) }">
            <div class="merchant-heading"><button class="merchant-image" type="button" :aria-label="t('alliance.openProduct', { name: item.name })" @click="openTarget(item)"><img v-if="item.image && !failedImages.has(item.image)" :src="item.image" :alt="item.name" @error="imageFailed(item.image)" /><van-icon v-else name="shop-o" /></button><div class="merchant-identity"><div class="merchant-label">{{ active === 'private' ? t('alliance.badgePrivateProduct') : t('alliance.badgeMerchant') }}<span v-if="mine(item)">{{ t('alliance.badgeMine') }}</span><span v-if="isOffline(item)" class="offline-badge">{{ t('alliance.badgeOffline') }}</span></div><h3>{{ item.name }}</h3><a v-if="item.phone" :href="'tel:' + item.phone"><van-icon name="phone-o" /> {{ item.phone }}</a><span v-else class="muted">{{ active === 'private' ? t('alliance.privateMerchantHint') : t('alliance.publicMerchantHint') }}</span></div><button v-if="mine(item)" type="button" class="icon-button edit-trigger" :aria-label="t('alliance.editProduct')" @click="edit(item)"><van-icon name="edit" /></button></div>
            <div v-if="active !== 'private'" class="c2c-terms"><div class="c2c-rate-row"><span class="c2c-key">{{ t('alliance.ratioLabel') }}</span><strong>{{ t('alliance.ratioValue', { pay: formatPower(item.payPower), amount: formatPower(item.productAmount) }) }}</strong></div><div class="c2c-rate-row"><span class="c2c-key">{{ t('alliance.limitLabel') }}</span><strong v-if="item.limitReady">{{ t('alliance.limitValue', { min: formatPower(item.minPower), max: formatPower(item.maxPower) }) }}</strong><strong v-else class="c2c-missing">{{ t('alliance.limitMissing') }}</strong></div></div>
            <div v-else class="private-price"><span>{{ t('alliance.priceLabel') }}</span><strong><small>¥</small>{{ formatPower(item.price) }}</strong><span class="private-badge"><van-icon name="eye-o" /> {{ t('alliance.privateOnly') }}</span></div>
            <div v-if="active === 'profit'" class="profit-panel"><div><span>{{ t('alliance.profitMerchant') }}</span><strong>{{ formatPower(item.profitPower) }}</strong></div><div><span>{{ t('alliance.profitBuyerPending') }}</span><strong>{{ formatPower(item.profitPower * 5) }}</strong></div><div><span>{{ t('alliance.profitMerchantPending') }}</span><strong>{{ formatPower(item.profitPower) }}</strong></div></div>
            <div class="merchant-note"><van-icon :name="active === 'private' ? 'info-o' : 'shield-o'" /><span>{{ active === 'private' ? t('alliance.notePrivate') : t('alliance.notePublic') }}</span></div>
            <div class="merchant-actions"><button v-if="active !== 'private'" type="button" class="text-button support-button" @click="appeal()">{{ t('alliance.appeal') }}</button><button v-if="!mine(item)" type="button" class="button button-secondary chat-entry" :class="{ 'has-unread': unreadOf(item.id) }" @click="openChat(item.id, item.ownerId)"><van-icon name="chat-o" /> {{ t('alliance.chatButton') }}<span v-if="unreadOf(item.id)" class="chat-unread">{{ unreadLabel(unreadOf(item.id)) }}</span></button><button v-if="mine(item) && active !== 'private'" type="button" class="button button-secondary chat-entry" :class="{ 'has-unread': unreadOf(item.id) }" @click="openInquiries(item)"><van-icon name="chat-o" /> {{ t('alliance.chatButton') }}<template v-if="inquiryCount(item)"> · {{ inquiryCount(item) }}</template><span v-if="unreadOf(item.id)" class="chat-unread">{{ unreadLabel(unreadOf(item.id)) }}</span></button><button v-if="!mine(item)" type="button" class="button button-primary" :disabled="!!busy || !item.limitReady" @click="openExchange(item)">{{ item.limitReady ? t('alliance.exchangeNow') : t('alliance.exchangeBlocked') }}</button><button v-if="mine(item)" type="button" class="button button-secondary" @click="edit(item)">{{ t('alliance.editProduct') }}</button><button v-if="mine(item) && !isOffline(item)" type="button" class="button button-secondary" :disabled="!!busy" @click="toggleOffline(item)">{{ busy === 'status:' + item.id ? t('alliance.processing') : t('alliance.offline') }}</button><button v-if="mine(item) && isOffline(item)" type="button" class="button button-primary" :disabled="!!busy" @click="toggleOffline(item)">{{ busy === 'status:' + item.id ? t('alliance.processing') : t('alliance.online') }}</button><button v-if="active === 'private' && !isOffline(item)" type="button" class="button button-primary" @click="report(item)">{{ t('alliance.report') }}</button></div>
        </article>
          </div>
        <p v-if="currentListings.length" class="list-end"><van-icon name="shield-o" /> {{ active === 'private' ? t('alliance.listEndPrivate') : t('alliance.listEndPublic') }}</p>
      </section>
      <section v-else>
        <div class="section-heading"><div><h2>{{ active === 'private' ? t('alliance.reportsTitle') : t('alliance.ordersTitle') }}</h2><p>{{ active === 'private' ? t('alliance.reportsDesc') : t('alliance.ordersDesc') }}</p></div><button type="button" class="icon-button" :aria-label="t('alliance.refreshOrders')" @click="active === 'private' ? loadGifts() : load()"><van-icon name="replay" /></button></div>
        <div v-if="active !== 'private'" class="order-filters"><button v-for="f in orderFilters" :key="f.key" type="button" :class="{ selected: orderFilter === f.key }" @click="orderFilter = f.key">{{ f.label }}</button></div>
        <div v-if="active !== 'private' && !visibleOrders.length" class="state-panel"><span class="state-icon"><van-icon name="orders-o" /></span><h3>{{ t('alliance.noOrdersTitle') }}</h3><p>{{ t('alliance.noOrdersDesc') }}</p><button type="button" class="button button-secondary" @click="workspace = 'market'">{{ t('alliance.browseListings') }}</button></div>
        <article v-for="order in active === 'private' ? [] : visibleOrders" :key="order.id" class="order-card"><div class="order-top"><span>{{ String(order.sellerId) === String(me.userId) ? t('alliance.orderSell') : t('alliance.orderBuy') }} · #{{ order.id }}</span><span class="status-badge" :class="order.status">{{ statusText(order.status) }}</span></div><h3>{{ order.remark || listingName(order.listingId) }}</h3><div class="order-amounts"><span>{{ order.status === 'done' ? t('alliance.settledPower') : order.status === 'cancelled' ? t('alliance.refundedPower') : t('alliance.escrowedPower') }}<strong>{{ formatPower(order.payPower) }}</strong></span><span>{{ t('alliance.buyerFee') }}<strong>{{ formatPower(order.feePower) }}</strong></span></div><div class="order-progress"><span class="done">{{ t('alliance.stepPaid') }}</span><i :class="{ done: order.sellerConfirmed }" /><span :class="{ done: order.sellerConfirmed }">{{ t('alliance.stepSent') }}</span><i :class="{ done: order.status === 'done' }" /><span :class="{ done: order.status === 'done' }">{{ t('alliance.stepReceived') }}</span></div><p v-if="order.zone === 'profit'" class="pending-note">{{ t('alliance.pendingLine', { label: order.status === 'done' ? t('alliance.pendingGenerated') : t('alliance.pendingAfterDone'), buyer: formatPower(order.customerPending), seller: formatPower(order.merchantPending) }) }}</p><div class="merchant-actions"><button type="button" class="text-button support-button" @click="appeal(order)">{{ t('alliance.appeal') }}</button><button type="button" class="button button-secondary" @click="openChat(order.listingId, String(order.sellerId) === String(me.userId) ? order.buyerId : order.sellerId)">{{ t('alliance.contactPeer') }}</button><button v-if="canCancelOrder(order, me.userId)" type="button" class="button button-secondary" :disabled="!!busy" @click="cancelOrder(order)">{{ busy === 'cancel:' + order.id ? t('alliance.processing') : t('alliance.cancelOrder') }}</button><button v-if="orderAction(order, me.userId)" type="button" class="button button-primary" :disabled="!!busy" @click="confirmOrder(order)">{{ busy === 'order:' + order.id ? t('alliance.processing') : t('alliance.action.' + orderAction(order, me.userId)) }}</button></div></article>
        <template v-if="active === 'private'"><div v-if="giftLoading" class="state-panel"><van-loading size="24">{{ t('alliance.giftsLoading') }}</van-loading></div><div v-else-if="giftLoadError" class="error-panel"><span>{{ giftLoadError }}</span><button type="button" @click="loadGifts">{{ t('alliance.retry') }}</button></div><div v-else-if="!gifts.length" class="state-panel"><span class="state-icon"><van-icon name="gift-o" /></span><h3>{{ t('alliance.giftsEmptyTitle') }}</h3><p>{{ t('alliance.giftsEmptyDesc') }}</p></div><article v-for="g in gifts" :key="g.id" class="gift-record"><span class="gift-icon"><van-icon name="gift-o" /></span><div><h3>{{ g.model }}</h3><p>{{ g.remark }}</p></div><strong>{{ formatPower(g.amount) }}<small>{{ t('alliance.powerUnit') }}</small></strong></article></template>
      </section>
    </main>
    <van-popup v-model:show="showEdit" class="alliance-sheet" :z-index="6001" position="bottom" round teleport="body" :close-on-click-overlay="!saving && !uploading">
      <div class="sheet-body"><div class="sheet-handle" /><div class="sheet-heading"><div><span class="eyebrow">MERCHANT WORKSPACE</span><h2>{{ form.id ? t('alliance.editTitle') : t('alliance.createTitle') }}</h2><p>{{ t('alliance.editSubtitle', { zone: zone.label }) }}</p></div><button type="button" class="icon-button" :aria-label="t('alliance.closeEditor')" :disabled="saving || uploading" @click="showEdit = false"><van-icon name="cross" /></button></div><div class="sheet-scroll"><div class="cover-editor"><van-image v-if="form.image" :src="form.image" width="80" height="80" fit="cover" radius="14" /><span v-else class="cover-placeholder"><van-icon name="photo-o" /></span><div><h3>{{ t('alliance.coverTitle') }}</h3><p>{{ t('alliance.coverHint') }}</p><van-uploader :after-read="uploadImage" :disabled="uploading" accept="image/*"><button type="button" class="text-button">{{ uploading ? t('alliance.uploading') : t('alliance.uploadImage') }}</button></van-uploader></div></div><div class="field-group"><h3>{{ t('alliance.basicInfo') }}</h3><van-field v-model="form.name" :label="t('alliance.fieldName')" :placeholder="t('alliance.namePlaceholder')" maxlength="128" /><van-field v-model="form.phone" :label="t('alliance.fieldPhone')" :placeholder="t('alliance.phonePlaceholder')" type="tel" /><van-field v-model="form.image" :label="t('alliance.fieldImage')" :placeholder="t('alliance.imagePlaceholder')" /><van-field v-if="active !== 'private'" v-model="form.url" :label="t('alliance.fieldUrl')" placeholder="https://" /><van-field v-else v-model="form.price" :label="t('alliance.fieldPrice')" type="number" :placeholder="t('alliance.pricePlaceholder')" /></div><div v-if="active !== 'private'" class="field-group"><h3>{{ t('alliance.exchangeSettings') }}</h3><van-field v-model="form.payPower" :label="t('alliance.payPowerLabel')" type="number" :placeholder="t('alliance.payPowerPlaceholder')" /><van-field v-model="form.productAmount" :label="t('alliance.productAmountLabel')" type="number" :placeholder="t('alliance.productAmountPlaceholder')" /><div class="rate-preview"><van-icon name="exchange" /><span>{{ ratioPreview || t('alliance.ratioValue', { pay: formatPower(form.payPower), amount: formatPower(form.productAmount) }) }}</span></div><van-field v-model="form.minPower" :label="t('alliance.minPowerLabel')" type="number" :placeholder="t('alliance.minPowerPlaceholder')" /><van-field v-model="form.maxPower" :label="t('alliance.maxPowerLabel')" type="number" :placeholder="t('alliance.maxPowerPlaceholder')" /><van-field v-if="active === 'profit'" v-model="form.profitPower" :label="t('alliance.profitPowerLabel')" type="number" :placeholder="t('alliance.profitPowerPlaceholder')" /><div class="form-note"><van-icon name="info-o" /><span>{{ active === 'profit' ? t('alliance.noteProfit') : t('alliance.noteExchange') }}</span></div></div><p v-if="formError" class="form-error" role="alert">{{ errorText(t, formError) }}</p></div><div class="sheet-footer"><button type="button" class="button button-secondary" :disabled="saving || uploading" @click="showEdit = false">{{ t('alliance.cancel') }}</button><button type="button" class="button button-primary" :disabled="saving || uploading" @click="saveListing">{{ saving ? t('alliance.saving') : (form.id ? t('alliance.saveEdit') : t('alliance.confirmPublish')) }}</button></div></div>
    </van-popup>
    <van-popup v-model:show="showGift" class="alliance-sheet" :z-index="6001" position="bottom" round teleport="body" :close-on-click-overlay="!gifting"><div class="sheet-body"><div class="sheet-handle" /><div class="sheet-heading"><div><span class="eyebrow">PRIVATE COMMERCE</span><h2>{{ t('alliance.giftTitle') }}</h2><p>{{ giftProduct?.name }}</p></div><button class="icon-button" type="button" :aria-label="t('alliance.closeGift')" :disabled="gifting" @click="closeGift"><van-icon name="cross" /></button></div><div class="sheet-scroll"><div class="form-note"><van-icon name="info-o" /><span>{{ t('alliance.giftNote') }}</span></div><div class="field-group"><van-field v-model="gift.code" :label="t('alliance.giftCodeLabel')" :placeholder="t('alliance.giftCodePlaceholder')" /><van-field v-model="gift.power" :label="t('alliance.giftPowerLabel')" type="number" :placeholder="t('alliance.giftPowerPlaceholder')" /><van-field v-model="gift.password" :label="t('alliance.giftPasswordLabel')" type="password" autocomplete="off" :placeholder="t('alliance.giftPasswordPlaceholder')" /></div><div class="gift-summary"><span>{{ t('alliance.giftPowerSummary') }}<strong>{{ formatPower(gift.power) }}</strong></span><span>{{ t('alliance.feeLabel') }}<strong>{{ formatPower(calcExchangeFee(gift.power || 0)) }}</strong></span><span>{{ t('alliance.giftTotalLabel') }}<strong>{{ t('alliance.powerAmount', { n: formatPower(Number(gift.power || 0) + calcExchangeFee(gift.power || 0)) }) }}</strong></span></div><p v-if="giftFormError" class="form-error" role="alert">{{ errorText(t, giftFormError) }}</p></div><div class="sheet-footer"><button type="button" class="button button-secondary" :disabled="gifting" @click="closeGift">{{ t('alliance.cancel') }}</button><button type="button" class="button button-primary" :disabled="gifting" @click="submitGift">{{ gifting ? t('alliance.gifting') : t('alliance.confirmGift') }}</button></div></div></van-popup>
    <van-dialog v-model:show="showLink" :z-index="6005" :title="linkTarget?.name" show-cancel-button :confirm-button-text="t('alliance.copyLink')" :cancel-button-text="t('alliance.close')" @confirm="copyLink"><p class="link-description">{{ t('alliance.linkDesc') }}</p><p class="link-value">{{ linkTarget?.url || t('alliance.noLink') }}</p></van-dialog>
    <van-popup v-model:show="showExchange" class="exchange-popup" :z-index="6002" round position="center" teleport="body" :close-on-click-overlay="!busy">
      <div v-if="exchangeTarget" class="exchange-body">
        <h2>{{ t('alliance.exchangeTitle') }}</h2>
        <p class="exchange-product">{{ exchangeTarget.name }}</p>
        <div class="exchange-input"><span>{{ t('alliance.exchangePowerLabel') }}</span><input v-model="exchangePower" type="number" inputmode="decimal" :placeholder="t('alliance.exchangePowerPlaceholder')" :disabled="!!busy" /><small>{{ t('alliance.exchangeRange', { min: formatPower(exchangeLimitOf.min), max: formatPower(exchangeLimitOf.max) }) }}</small></div>
        <p class="exchange-hint">{{ t('alliance.exchangeRateLine', { pay: formatPower(exchangeTarget.payPower), amount: formatPower(exchangeTarget.productAmount) }) }}</p>
        <div class="exchange-lines"><span>{{ t('alliance.payable') }}<strong>{{ t('alliance.powerAmount', { n: formatPower(exchangeQuoteOf.total) }) }}</strong></span><span>{{ t('alliance.feeLabel') }}<strong>{{ t('alliance.powerAmount', { n: formatPower(exchangeQuoteOf.fee) }) }}</strong></span><span>{{ t('alliance.receivablePoints') }}<strong>{{ formatPower(exchangeQuoteOf.amount) }}</strong></span></div>
        <p v-if="exchangeQuoteOf.error" class="exchange-error">{{ errorText(t, exchangeQuoteOf.error) }}</p>
        <div class="exchange-actions"><button type="button" class="exchange-cancel" :disabled="!!busy" @click="showExchange = false">{{ t('alliance.cancel') }}</button><button type="button" class="exchange-confirm" :disabled="!!busy || !!exchangeQuoteOf.error" @click="submitExchange">{{ busy ? t('alliance.submitting') : t('alliance.confirmPay') }}</button></div>
      </div>
    </van-popup>
    <AllianceChat v-model:show="showChat" :listing-id="chat.listingId" :peer-id="chat.peerId" :user-id="me.userId" :listings="listings" @updated="refreshConversations" @appeal="appeal()" />
  </div>
</template>

<script setup>
/* global defineOptions */
/* eslint-disable vue/multi-word-component-names */
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showConfirmDialog, showToast, showImagePreview } from 'vant'
import AllianceChat from '@/components/AllianceChat.vue'
import { httpPost } from '@/utils/http'
import { calcExchangeFee, cancelPrivateDeal, confirmAllianceExchange, confirmPrivateDeal, createAllianceListing, fetchAllianceListings, fetchAllianceMe, fetchConversations, fetchPrivateDeals, offlineAllianceListing, onlineAllianceListing } from '@/utils/allianceApi'
import { canCancelOrder, errorText, exchangeLimit, exchangeQuote, formatPower, giftError, listingError, orderAction, unreadCount, zoneLimit } from '@/utils/allianceUi.mjs'

defineOptions({ name: 'Alliance' })
const router = useRouter()
const { t } = useI18n()
// 分区与筛选器都是 computed：语言切换后 label/description 必须立刻跟着换，
// 写成常量数组会把首帧文案冻结在当时的语言上。
const zones = computed(() => [
  { key: 'exchange', icon: 'exchange', label: t('alliance.zoneExchange'), description: t('alliance.zoneExchangeDesc') },
  { key: 'profit', icon: 'gift-o', label: t('alliance.zoneProfit'), description: t('alliance.zoneProfitDesc') },
  { key: 'private', icon: 'shop-o', label: t('alliance.zonePrivate'), description: t('alliance.zonePrivateDesc') },
])
const orderFilters = computed(() => [
  { key: 'all', label: t('alliance.filterAll') },
  { key: 'pending', label: t('alliance.filterPending') },
  { key: 'done', label: t('alliance.filterDone') },
])
const active = ref('exchange'), workspace = ref('market'), orderFilter = ref('all')
const zone = computed(() => zones.value.find(z => z.key === active.value))
const me = ref({ userId: '', exchangeLimit: 0, profitLimit: 0, privateLimit: 0 })
const listings = ref([]), orders = ref([]), conversations = ref([]), gifts = ref([])
const loading = ref(false), busy = ref(''), loadError = ref(''), giftLoading = ref(false), giftLoadError = ref('')
const currentListings = computed(() => listings.value.filter(l => l.zone === active.value))
const currentOrders = computed(() => orders.value.filter(o => o.zone === active.value))
const visibleOrders = computed(() => currentOrders.value.filter(o => orderFilter.value === 'all' || (orderFilter.value === 'done' ? o.status === 'done' : ['pending_seller', 'pending_buyer'].includes(o.status))))
const pendingOrders = computed(() => active.value === 'private' ? 0 : currentOrders.value.filter(o => ['pending_seller', 'pending_buyer'].includes(o.status)).length)
const listed = computed(() => Number(me.value[active.value + 'Listed']) || 0)
const limit = computed(() => zoneLimit(me.value, active.value))
const canCreate = computed(() => listed.value < limit.value)
const mine = item => String(item.ownerId) === String(me.value.userId)
// status 由后端返回；老数据或本地 mock 缺失 status 时按在售处理。
const isOffline = item => Number(item.status) === 0
const listingName = id => listings.value.find(l => String(l.id) === String(id))?.name || t('alliance.listingFallback', { id })
const statusText = s => {
  const key = { pending_seller: 'alliance.statusPendingSeller', pending_buyer: 'alliance.statusPendingBuyer', done: 'alliance.statusDone', cancelled: 'alliance.statusCancelled' }[s]
  // 未知状态原样透出，比误报成「已取消」安全。
  return key ? t(key) : s
}
const unwrap = res => { if (res?.code !== 0) throw new Error(res?.message || t('alliance.toastActionFailed')); return res.data }
const fail = e => showToast(e?.message || t('alliance.toastActionFailed'))
function changeZone(key) { active.value = key; workspace.value = 'market'; orderFilter.value = 'all' }
const failedImages = reactive(new Set())
function imageFailed(url) { failedImages.add(url) }
const showLink = ref(false), linkTarget = ref(null)
// 封面/图标直接跳商家填的平台链接：买家点图就该到目的地，不再弹「复制链接」多一步。
// 私域没有外链，退化成看大图。noopener 防止目标页拿到本页 window 引用。
function openTarget(item) {
  if (item.zone === 'private') { if (item.image) showImagePreview([item.image]); return }
  const url = String(item.url || '').trim()
  if (!url) { showToast(t('alliance.toastNoLink')); return }
  window.open(url, '_blank', 'noopener,noreferrer')
}
async function copyLink() { if (!linkTarget.value?.url) return; try { await navigator.clipboard.writeText(linkTarget.value.url); showToast(t('alliance.copied')) } catch { showToast(t('alliance.toastCopyFailed')) } }
async function loadGifts() {
  if (giftLoading.value) return
  giftLoading.value = true; giftLoadError.value = ''
  // '赠送激活:' 是后端 powerLog 的 model 过滤值（数据协议），不是 UI 文案，不能翻译。
  try { const data = unwrap(await httpPost('/api/powerLog/list', { model: '赠送激活:', page: 1, page_size: 100 })); gifts.value = data?.items || [] } catch (e) { giftLoadError.value = e?.message || t('alliance.toastRecordsFailed') } finally { giftLoading.value = false }
}
async function refreshConversations() { try { conversations.value = unwrap(await fetchConversations()) || [] } catch { /* Chat owns its error state. */ } }
async function load() {
  if (loading.value) return
  loading.value = true; loadError.value = ''
  try { const results = await Promise.all([fetchAllianceMe(), fetchAllianceListings(), fetchPrivateDeals()]); const [m, l, o] = results.map(unwrap); me.value = m; listings.value = l || []; orders.value = o || []; await refreshConversations() } catch (e) { loadError.value = e?.message || t('alliance.toastLoadFailed') } finally { loading.value = false }
}
onMounted(() => { load(); loadGifts(); startNoticePolling() })
// 兑换走「先报价、再确认」两步：弹层里输入算力，实时算出积分与服务费，
// 超限时按钮直接禁用，用户不用先提交再被拒。
const showExchange = ref(false), exchangeTarget = ref(null), exchangePower = ref('')
const exchangeLimitOf = computed(() => exchangeLimit(exchangeTarget.value))
const exchangeQuoteOf = computed(() => exchangeQuote(exchangeTarget.value, exchangePower.value))
function openExchange(item) {
  if (busy.value) return
  exchangeTarget.value = item
  // 默认填最低限额，用户一进来就看到一个合法报价，不用猜该输多少。
  exchangePower.value = String(exchangeLimit(item).min || '')
  showExchange.value = true
}
async function submitExchange() {
  const item = exchangeTarget.value
  if (busy.value || !item || exchangeQuoteOf.value.error) return
  busy.value = 'purchase:' + item.id
  try {
    const data = unwrap(await confirmAllianceExchange({ listingId: item.id, zone: item.zone, power: Number(exchangePower.value) }))
    showExchange.value = false
    showToast(data.message)
    workspace.value = 'orders'
    await load()
  } catch (e) {
    // 服务端可能刚被商家改了限额，用它返回的原因覆盖本地报价提示。
    fail(e)
  } finally {
    busy.value = ''
  }
}
async function toggleOffline(item) {
  if (busy.value) return
  const offline = !isOffline(item)
  busy.value = 'status:' + item.id
  try {
    await showConfirmDialog({ zIndex: 6005, title: offline ? t('alliance.confirmOfflineTitle') : t('alliance.confirmOnlineTitle'), message: offline ? t('alliance.confirmOfflineBody') : t('alliance.confirmOnlineBody'), confirmButtonText: offline ? t('alliance.offline') : t('alliance.online'), confirmButtonColor: '#2456a6' })
    const data = unwrap(await (offline ? offlineAllianceListing(item.id) : onlineAllianceListing(item.id)))
    await load()
    if (offline) showToast(data.pendingDeals ? t('alliance.toastOfflinePending', { n: data.pendingDeals }) : t('alliance.toastOfflineDone'))
    else showToast(t('alliance.toastOnlineDone'))
  } catch (e) {
    if (e !== 'cancel' && e !== 'close') fail(e)
  } finally {
    busy.value = ''
  }
}
async function cancelOrder(order) {
  if (busy.value) return
  busy.value = 'cancel:' + order.id
  try {
    await showConfirmDialog({ zIndex: 6005, title: t('alliance.confirmCancelTitle'), message: t('alliance.confirmCancelBody'), confirmButtonColor: '#2456a6' })
    const data = unwrap(await cancelPrivateDeal(order.id))
    showToast(data.message)
    await load()
  } catch (e) {
    if (e !== 'cancel' && e !== 'close') fail(e)
  } finally {
    busy.value = ''
  }
}
async function confirmOrder(order) {
  if (busy.value) return
  busy.value = 'order:' + order.id
  const seller = String(order.sellerId) === String(me.value.userId)
  try { await showConfirmDialog({ zIndex: 6005, title: seller ? t('alliance.confirmSendTitle') : t('alliance.confirmReceiveTitle'), message: seller ? t('alliance.confirmSendBody') : t('alliance.confirmReceiveBody'), confirmButtonColor: '#2456a6' }); const data = unwrap(await confirmPrivateDeal(order.id)); showToast(data.message); await load() } catch (e) { if (e !== 'cancel' && e !== 'close') fail(e) } finally { busy.value = '' }
}
async function appeal(order) { try { const content = order ? t('alliance.appealOrder', { id: order.id, remark: order.remark || '' }) : t('alliance.appealGeneral'); unwrap(await httpPost('/api/cs/send', { content, msg_type: 'text' })); showChat.value = false; router.push('/mobile/contact') } catch (e) { fail(e) } }
const showEdit = ref(false), uploading = ref(false), saving = ref(false), formError = ref(null)
const form = reactive({})
// 商家输入「支付算力 / 兑换积分」时实时换算成单价，让他一眼看到买家会看到什么比例。
const ratioPreview = computed(() => {
  const pay = Number(form.payPower)
  const amount = Number(form.productAmount)
  if (!(pay > 0) || !(amount > 0)) return ''
  return t('alliance.ratePreview', { pay: formatPower(pay), amount: formatPower(amount), ratio: Math.round((amount / pay) * 1e6) / 1e6 })
})
function edit(item) { Object.assign(form, { id: '', name: '', url: '', phone: '', image: '', price: 0, payPower: 10000, productAmount: 700, minPower: 1000, maxPower: 100000, profitPower: 0 }, item || {}); formError.value = null; showEdit.value = true }
async function uploadImage(file) {
  if (!file.file?.type?.startsWith('image/')) return showToast(t('alliance.toastImageType'))
  if (file.file.size > 8 * 1024 * 1024) return showToast(t('alliance.toastImageSize'))
  uploading.value = true
  try { const data = new FormData(); data.append('file', file.file); const result = unwrap(await httpPost('/api/upload', data)); if (!result?.url) throw new Error(t('alliance.toastUploadFailed')); form.image = result.url } catch (e) { fail(e) } finally { uploading.value = false }
}
async function saveListing() {
  if (uploading.value || saving.value) return
  const body = { ...form, name: String(form.name || '').trim(), zone: active.value, price: Number(form.price), payPower: Number(form.payPower), productAmount: Number(form.productAmount), minPower: Number(form.minPower), maxPower: Number(form.maxPower), profitPower: Number(form.profitPower) }
  formError.value = listingError(body); if (formError.value) return
  saving.value = true
  try { unwrap(await createAllianceListing(body)); showEdit.value = false; await load(); showToast(t('alliance.toastSaved')) } catch (e) { formError.value = e?.message ? { message: e.message } : { code: 'amountInvalid' } } finally { saving.value = false }
}
const showGift = ref(false), giftProduct = ref(null), gifting = ref(false), giftFormError = ref(null)
const gift = reactive({ code: '', power: '', password: '' })
function report(item) { giftProduct.value = item; Object.assign(gift, { code: '', power: '', password: '' }); giftFormError.value = null; showGift.value = true }
function closeGift() { showGift.value = false; gift.password = '' }
watch(showGift, visible => { if (!visible) gift.password = '' })
async function submitGift() {
  if (gifting.value) return
  giftFormError.value = giftError(gift); if (giftFormError.value) return
  gifting.value = true
  try { unwrap(await httpPost('/api/payment/confirmJihuoGift', { code: gift.code.trim(), power: Number(gift.power), password: gift.password })); closeGift(); showToast(t('alliance.toastGiftOk')); workspace.value = 'orders'; await loadGifts() } catch (e) { giftFormError.value = e?.message ? { message: e.message } : { code: 'powerInvalid' } } finally { gifting.value = false }
}
const showChat = ref(false), chat = reactive({ listingId: '', peerId: '' })
// 买家：对方唯一（商品商家），直接进会话。
function openChat(listingId, peerId) { Object.assign(chat, { listingId: String(listingId), peerId: String(peerId) }); showChat.value = true }
// 商家：同一商品下可能有多位买家咨询，进去是「这件商品的咨询列表」。
function openInquiries(item) { Object.assign(chat, { listingId: String(item.id), peerId: '' }); showChat.value = true }
// 商家卡片上显示该商品已有的咨询人数（会话键是「商品+对方」，按人去重）。
const inquiryCount = item => new Set(conversations.value.filter(c => String(c.listingId) === String(item.id)).map(c => String(c.peerId))).size
function openInbox() { Object.assign(chat, { listingId: '', peerId: '' }); showChat.value = true }

// 未读提醒：后端按 (商品, 对方) 下发 unread，前端只做聚合与展示，不自己维护已读状态。
const unreadOf = id => unreadCount(conversations.value, id)
const unreadLabel = n => (n > 99 ? '99+' : n)
const totalUnread = computed(() => unreadCount(conversations.value))

// 新消息靠轮询会话列表发现：页面不可见时跳过请求，聊天窗打开时也跳过
// （聊天窗自己有 3 秒拉取，且读取即已读，父层再刷会白跑一趟）。
let noticeTimer
function startNoticePolling() {
  noticeTimer = setInterval(() => {
    if (document.visibilityState !== 'visible' || showChat.value) return
    refreshConversations()
  }, 8000)
}
onUnmounted(() => clearInterval(noticeTimer))
</script>

<style scoped>
.alliance { --brand: #2456a6; --ink: #192b43; --muted: #78869a; --line: #e7ecf2; --van-primary-color: #2456a6; height: 100%; overflow-y: auto; background: #f4f6f9; color: var(--ink); font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', sans-serif; }
* { box-sizing: border-box; }button { font: inherit; cursor: pointer; -webkit-tap-highlight-color: transparent; }button:disabled { cursor: default; opacity: .5; }button:focus-visible { outline: 3px solid #8bb7ff; outline-offset: 3px; }button, a { touch-action: manipulation; }.alliance-header { background: #142d50; color: white; padding: 24px max(20px, calc((100% - 920px)/2)) 26px; }.header-top, .brand, .trust-line, .section-heading, .merchant-heading, .merchant-actions, .order-top, .sheet-heading { display: flex; align-items: center; }.header-top { justify-content: space-between; }.brand { gap: 10px; }.brand-mark { display: flex; align-items: center; justify-content: center; width: 40px; height: 40px; border: 1px solid #ffffff38; border-radius: 12px; font-size: 23px; }.eyebrow { display: block; color: #8fa8c9; font-size: 9px; letter-spacing: 1.7px; font-weight: 600; }h1 { font-size: 21px; margin: 3px 0 0; letter-spacing: 2px; }.icon-button { display: inline-flex; align-items: center; justify-content: center; width: 40px; height: 40px; flex-shrink: 0; padding: 0; border: 1px solid var(--line, #e7ecf2); border-radius: 12px; background: white; color: #536b8c; font-size: 20px; }.header-top > .icon-button { background: #ffffff10; border-color: #ffffff22; color: white; }.hero-copy { margin-top: 26px; }.hero-copy h2 { font-size: clamp(20px, 4vw, 27px); font-weight: 600; letter-spacing: .4px; margin: 0 0 10px; }.hero-copy p { font-size: 12px; color: #aebed2; margin: 0; line-height: 1.7; }.trust-line { gap: 22px; margin-top: 24px; color: #ccdaec; font-size: 11px; }.trust-line span { display: flex; gap: 5px; align-items: center; }.trust-line .van-icon { font-size: 14px; }
.navigation-wrap { position: sticky; top: 0; z-index: 6; padding: 8px 12px; background: #f4f6f9f5; backdrop-filter: blur(12px); }.zone-nav { max-width: 920px; margin: auto; display: grid; grid-template-columns: repeat(3, 1fr); gap: 4px; padding: 4px; border: 1px solid var(--line); border-radius: 12px; background: #fff; }.zone-nav button { display: flex; justify-content: center; align-items: center; gap: 6px; padding: 8px 2px; border: 0; border-radius: 9px; font-size: 13px; font-weight: 600; color: #78869a; background: transparent; }.zone-nav button.selected { color: white; background: var(--brand); box-shadow: 0 3px 8px #2456a61f; }.zone-nav .van-icon { font-size: 15px; }main { max-width: 952px; padding: 0 12px calc(76px + env(safe-area-inset-bottom, 0px)); margin: auto; }.workspace-tabs { display: flex; align-items: center; gap: 18px; border-bottom: 1px solid var(--line); margin-bottom: 10px; }.workspace-tabs > button { position: relative; border: 0; background: transparent; color: #8995a5; padding: 10px 0 10px; font-size: 13px; }.workspace-tabs > button.active { color: var(--ink); font-weight: 650; }.workspace-tabs > button.active::after { content: ''; position: absolute; bottom: -1px; left: 0; right: 0; height: 3px; border-radius: 3px; background: var(--brand); }.workspace-tabs > button > span { margin-left: 5px; background: #e5ecf7; color: var(--brand); padding: 1px 5px; border-radius: 6px; font-size: 10px; }.workspace-tabs > .messages-link { margin-left: auto; color: #55759d; }.section-heading { justify-content: space-between; gap: 10px; margin-bottom: 8px; }.section-heading h2 { margin: 0 0 2px; font-size: 17px; font-weight: 650; }.section-heading p { margin: 0; font-size: 11px; color: var(--muted); line-height: 1.4; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }.quota-line { display: flex; justify-content: space-between; gap: 10px; margin: 0 1px 8px; font-size: 10px; color: #8a98aa; }.button { min-height: 36px; display: inline-flex; align-items: center; justify-content: center; gap: 6px; border: 1px solid transparent; border-radius: 9px; padding: 8px 14px; font-size: 12px; font-weight: 600; white-space: nowrap; }.button-primary { background: #2456a6; color: #fff; }.button-secondary { background: #fff; color: #425d80; border-color: #dce4ef; }.button-small { min-height: 32px; padding: 6px 11px; }.text-button { border: 0; background: transparent; padding: 6px 0; color: #2456a6; font-size: 12px; }.muted { font-size: 10px; color: var(--muted); }
/* C2C 报价区：比例与限额两行等宽，和币安 C2C 的「价格 / 限额」同构，扫一眼就知道能换多少。 */
.c2c-terms { display: flex; flex-direction: column; gap: 6px; padding: 10px 11px; margin: 9px 0 7px; border: 1px solid #edf1f7; border-radius: 10px; background: #f8fafd; }
.c2c-rate-row { display: flex; align-items: baseline; gap: 8px; }
.c2c-key { flex-shrink: 0; width: 28px; color: #8a98aa; font-size: 10px; }
.c2c-rate-row strong { font-size: 13px; font-weight: 650; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.c2c-missing { color: #b0743f; font-weight: 500; font-size: 12px; }
.rate-preview { display: flex; align-items: center; gap: 6px; padding: 10px 13px; margin: 0; background: #f4f8fd; color: #3f6595; font-size: 12px; border-top: 1px solid #eaf0f7; }
.rate-preview .van-icon { font-size: 14px; }
/* 未读提醒：数字角标做呼吸 + 光圈，和微信/QQ 的未读红点同观感；
   只让角标动，按钮本身不闪，避免整块区域一晃一晃。 */
.chat-entry.has-unread, .messages-link.has-unread { border-color: #f6cfd1; background: #fff6f6; color: #c0392b; }
.chat-unread { display: inline-flex; align-items: center; justify-content: center; min-width: 16px; height: 16px; padding: 0 4px; margin-left: 4px; border-radius: 8px; background: #f5222d; color: #fff; font-size: 10px; font-weight: 700; line-height: 1; box-shadow: 0 0 0 2px #fff; animation: unread-breathe 1.2s ease-in-out infinite; }
@keyframes unread-breathe { 0%, 100% { transform: scale(1); box-shadow: 0 0 0 2px #fff, 0 0 0 0 #f5222d5c; } 50% { transform: scale(1.15); box-shadow: 0 0 0 2px #fff, 0 0 0 5px #f5222d00; } }
@media (prefers-reduced-motion: reduce) { .chat-unread { animation: none; } }
.merchant-grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: 10px; }.merchant-card, .order-card { border: 1px solid #e6ebf2; border-radius: 14px; padding: 13px; background: #fff; box-shadow: 0 2px 10px #192b4303; }.merchant-card.is-offline { background: #fbfcfe; border-style: dashed; }.merchant-card.is-offline .exchange-panel, .merchant-card.is-offline .private-price { opacity: .6; }.merchant-heading { gap: 10px; align-items: flex-start; }.merchant-image { display: flex; align-items: center; justify-content: center; width: 46px; height: 46px; flex-shrink: 0; padding: 0; overflow: hidden; border: 1px solid #e2e9f3; border-radius: 11px; color: #7797c0; background: #f0f4fa; font-size: 21px; }.merchant-image img { width: 100%; height: 100%; object-fit: cover; }.merchant-identity { flex: 1; min-width: 0; }.merchant-label { font-size: 9px; color: #8191a6; letter-spacing: .5px; }.merchant-label > span { display: inline-block; margin-left: 6px; color: #6485b4; background: #edf3fc; padding: 1px 5px; border-radius: 4px; letter-spacing: 0; }.merchant-label > .offline-badge { color: #9a7a52; background: #f6efe4; }.merchant-identity h3 { font-size: 14px; margin: 3px 0 4px; font-weight: 650; overflow-wrap: anywhere; }.merchant-identity a { font-size: 11px; color: #7a8a9f; text-decoration: none; }.edit-trigger { width: 28px; height: 28px; font-size: 15px; border: 0; background: #f6f8fb; }.exchange-panel { display: grid; grid-template-columns: minmax(0, 1fr) 18px minmax(0, 1fr); gap: 8px; align-items: center; padding: 9px 11px; border: 1px solid #edf1f7; border-radius: 10px; background: #f8fafd; margin: 9px 0 7px; }.exchange-panel > div:last-child { text-align: right; }.exchange-panel span { display: block; color: #8a98aa; font-size: 10px; margin-bottom: 3px; }.exchange-panel strong { display: block; font-size: clamp(15px, 3.6vw, 18px); font-weight: 650; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }.exchange-panel strong small { margin-left: 5px; color: #8b99ab; font-weight: 400; font-size: 10px; }.exchange-panel > .van-icon { color: #9aacc5; font-size: 16px; }.merchant-note { display: flex; gap: 5px; color: #94a0b0; font-size: 10px; line-height: 1.5; }.merchant-note > .van-icon { margin-top: 2px; flex-shrink: 0; }.merchant-note > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }.merchant-actions { justify-content: flex-end; gap: 6px; margin-top: 9px; padding-top: 9px; border-top: 1px solid #f0f3f7; }.support-button { margin-right: auto; color: #9aa5b4; font-size: 11px; }.profit-panel { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 6px; background: #faf7f0; border-radius: 9px; padding: 8px 10px; margin-bottom: 8px; }.profit-panel span { display: block; color: #a08b61; font-size: 9px; line-height: 1.5; }.profit-panel strong { display: block; margin-top: 3px; color: #896d34; font-size: 13px; overflow-wrap: anywhere; }.private-price { display: flex; align-items: baseline; gap: 8px; margin: 9px 0 7px; }.private-price > span:first-child { font-size: 11px; color: #8a98aa; }.private-price > strong { font-size: 20px; font-weight: 650; }.private-price small { font-size: 12px; margin-right: 3px; }.private-badge { margin-left: auto; font-size: 9px; color: #8d9bb0; }.list-end { text-align: center; color: #9aa7b7; font-size: 10px; padding: 8px 0; }.state-panel { display: flex; flex-direction: column; align-items: center; text-align: center; padding: 28px 16px; border: 1px solid var(--line); border-radius: 14px; background: white; }.state-icon { display: flex; align-items: center; justify-content: center; width: 50px; height: 50px; color: #a1b3ce; border-radius: 16px; background: #f2f5fa; font-size: 24px; }.state-panel h3 { font-size: 15px; font-weight: 600; margin: 12px 0 6px; }.state-panel p { color: #8c9aad; font-size: 12px; line-height: 1.6; margin: 0 0 14px; }.error-panel { display: flex; gap: 8px; align-items: center; color: #a46a56; padding: 11px 13px; margin-bottom: 9px; border-radius: 10px; background: #fff4ef; font-size: 12px; }.error-panel > span { flex: 1; }.error-panel button { border: 0; background: transparent; color: #a05b43; text-decoration: underline; }.order-filters { display: flex; gap: 6px; margin-bottom: 9px; }.order-filters button { padding: 6px 12px; border-radius: 7px; border: 1px solid #e6ebf2; background: transparent; color: #8a98aa; font-size: 11px; }.order-filters button.selected { color: #2456a6; border-color: #cbdaf0; background: #eaf0fa; }.order-card { margin-bottom: 9px; }.order-top { justify-content: space-between; gap: 10px; font-size: 10px; color: #8a98aa; }.status-badge { padding: 3px 7px; border-radius: 5px; background: #fbf4e7; color: #aa8340; }.status-badge.done { background: #eaf5f0; color: #4e8b70; }.status-badge.cancelled { background: #f4f6f8; color: #7b8794; }.order-card h3 { font-size: 13px; font-weight: 600; line-height: 1.5; margin: 9px 0; overflow-wrap: anywhere; }.order-amounts { display: flex; gap: 24px; }.order-amounts > span { color: #8a98aa; font-size: 10px; }.order-amounts strong { display: block; color: #314a6d; font-size: 16px; margin-top: 3px; font-weight: 600; }.order-progress { display: flex; gap: 8px; align-items: center; margin: 12px 0 2px; color: #a5afbc; font-size: 10px; }.order-progress i { height: 1px; flex: 1; background: #e7ecf2; }.order-progress .done { color: #537caa; }.order-progress i.done { background: #9bb6d7; }.pending-note { font-size: 10px; color: #ac925f; background: #faf7f0; border-radius: 8px; padding: 8px; line-height: 1.6; margin: 8px 0 0; }.gift-record { display: flex; gap: 10px; align-items: flex-start; background: white; padding: 12px 13px; border: 1px solid var(--line); border-radius: 12px; margin-bottom: 8px; }.gift-icon { padding: 8px; background: #f1f5fb; border-radius: 9px; color: #7c99c0; font-size: 17px; }.gift-record > div { flex: 1; min-width: 0; }.gift-record h3 { margin: 1px 0 5px; font-size: 12px; font-weight: 600; overflow-wrap: anywhere; }.gift-record p { margin: 0; color: #96a2b2; font-size: 10px; line-height: 1.6; overflow-wrap: anywhere; }.gift-record > strong { font-size: 14px; color: #4a6486; }.gift-record strong small { display: block; text-align: right; font-weight: 400; font-size: 9px; color: #9ba8b8; margin-top: 4px; }
.sheet-body { --line: #e7ecf2; display: flex; flex-direction: column; max-height: 88vh; max-height: 88dvh; font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', sans-serif; color: #192b43; }.sheet-handle { width: 34px; height: 4px; margin: 10px auto 0; border-radius: 4px; background: #dde3ec; flex-shrink: 0; }.sheet-heading { justify-content: space-between; align-items: flex-start; padding: 22px 22px 18px; flex-shrink: 0; border-bottom: 1px solid #eff2f6; }.sheet-heading h2 { margin: 6px 0 8px; font-size: 22px; font-weight: 600; }.sheet-heading p { font-size: 11px; color: #8a98aa; margin: 0; line-height: 1.8; }.sheet-scroll { min-height: 0; overflow-y: auto; padding: 20px; overscroll-behavior: contain; }.cover-editor { display: flex; gap: 16px; align-items: center; margin-bottom: 24px; }.cover-placeholder { display: flex; align-items: center; justify-content: center; width: 80px; height: 80px; flex-shrink: 0; border: 1px dashed #cbd7e7; border-radius: 14px; color: #91a6c4; background: #f7f9fc; font-size: 27px; }.cover-editor h3 { font-size: 13px; font-weight: 600; margin: 0 0 7px; }.cover-editor p { color: #95a1b2; font-size: 10px; margin: 0 0 4px; }.field-group { border: 1px solid #e7ecf2; border-radius: 12px; overflow: hidden; margin-bottom: 18px; }.field-group > h3 { font-size: 12px; font-weight: 600; margin: 0; padding: 14px 16px; background: #f7f9fc; border-bottom: 1px solid #edf1f5; }.field-group :deep(.van-field) { padding: 15px 13px; font-size: 12px; }.field-group :deep(.van-field__label) { width: 72px; color: #6f8096; }.field-group :deep(.van-field__control) { font-size: 13px; }.form-note { display: flex; gap: 7px; color: #8b9ab0; background: #f7f9fc; padding: 12px 14px; font-size: 10px; line-height: 1.8; }.form-note > .van-icon { font-size: 14px; margin-top: 2px; flex-shrink: 0; }.sheet-scroll > .form-note { border-radius: 10px; margin-bottom: 20px; }.form-error { padding: 12px; border-radius: 8px; color: #ad5f4d; background: #fff3ef; font-size: 12px; }.sheet-footer { display: flex; gap: 10px; padding: 15px 20px calc(15px + env(safe-area-inset-bottom, 0px)); border-top: 1px solid #e9eef5; background: white; flex-shrink: 0; }.sheet-footer > .button { flex: 1; min-height: 46px; }.sheet-footer > .button-primary { flex: 2; }.gift-summary { background: #f7f9fc; padding: 16px; border-radius: 12px; }.gift-summary > span { display: flex; justify-content: space-between; gap: 12px; font-size: 12px; color: #8998ac; margin-bottom: 14px; }.gift-summary > span:last-child { padding-top: 14px; margin-bottom: 0; border-top: 1px solid #e6ebf2; color: #485f7d; }.gift-summary strong { font-weight: 600; color: #36567f; }.link-description { color: #96a1b0; text-align: center; font-size: 11px; }.link-value { margin: 14px 20px 24px; padding: 16px; background: #f4f7fb; border-radius: 10px; font-size: 13px; color: #486c9c; overflow-wrap: anywhere; user-select: text; }
/* 兑换弹层：参考图二的结构——标题、大号输入、比例提示、汇总三行、取消/确认。
   刻意不做成底部抽屉，兑换是「一次性确认」，居中弹窗更符合预期。 */
.exchange-popup { width: min(88vw, 340px); overflow: hidden; }
.exchange-body { padding: 22px 20px 0; text-align: center; font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', sans-serif; color: #192b43; }
.exchange-body h2 { margin: 0 0 4px; font-size: 16px; font-weight: 650; }
.exchange-product { margin: 0 0 16px; color: #8a98aa; font-size: 11px; }
.exchange-input { display: flex; flex-direction: column; gap: 6px; padding: 12px 14px; border: 1px solid #dbe5f1; border-radius: 12px; background: #f7fafd; text-align: left; }
.exchange-input > span { color: #7d8ca0; font-size: 11px; }
.exchange-input > input { width: 100%; border: 0; background: transparent; font-size: 22px; font-weight: 650; color: #192b43; font-variant-numeric: tabular-nums; outline: none; }
.exchange-input > input::placeholder { color: #b9c4d2; font-size: 15px; font-weight: 400; }
.exchange-input > small { color: #9aa7b7; font-size: 10px; }
.exchange-hint { margin: 10px 0 0; color: #3f6595; font-size: 12px; font-weight: 600; }
.exchange-lines { display: flex; flex-direction: column; gap: 8px; margin: 16px 0 0; padding-top: 14px; border-top: 1px solid #eef2f7; }
.exchange-lines > span { display: flex; justify-content: space-between; align-items: baseline; gap: 12px; color: #8a98aa; font-size: 12px; }
.exchange-lines strong { color: #22385a; font-size: 13px; font-weight: 650; font-variant-numeric: tabular-nums; }
.exchange-error { margin: 12px 0 0; padding: 9px 11px; border-radius: 8px; background: #fff3ef; color: #ad5f4d; font-size: 11px; text-align: left; }
.exchange-actions { display: flex; margin: 18px -20px 0; border-top: 1px solid #eef2f7; }
.exchange-actions > button { flex: 1; min-height: 50px; border: 0; background: transparent; font-size: 15px; font-weight: 600; }
.exchange-cancel { color: #6b7a8f; border-right: 1px solid #eef2f7; }
.exchange-confirm { color: #2456a6; }
.exchange-actions > button:disabled { color: #b7c1ce; }
@media (min-width: 700px) { .merchant-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }.hero-copy { margin-top: 35px; }.alliance-header { padding-top: 30px; padding-bottom: 32px; } }
@media (max-width: 360px) { .merchant-card, .order-card { padding: 11px; }.button { padding: 7px 10px; }.workspace-tabs { gap: 14px; }.merchant-image { width: 42px; height: 42px; }.quota-line { font-size: 9px; } }
</style>
