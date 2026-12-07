<template>
  <van-popup :show="show" teleport="body" position="right" class="im-popup" :style="{ width: '100%', height: '100%', zIndex: 6001 }" @update:show="$emit('update:show', $event)" @opened="scrollBottom">
    <div class="im">
      <header class="im-header">
        <button type="button" :aria-label="t('alliance.im.back')" @click="back"><van-icon name="arrow-left" /></button>
        <div class="im-heading"><strong>{{ inbox ? inboxTitle : headerTitle }}</strong><span>{{ inbox ? inboxHint : headerHint }}</span></div>
        <button v-if="!inbox" type="button" :aria-label="t('alliance.im.conversationList')" @click="openInbox()"><van-icon name="chat-o" /></button>
        <button v-else type="button" :aria-label="t('alliance.im.refresh')" @click="loadInbox"><van-icon name="replay" /></button>
      </header>
      <template v-if="inbox">
        <div class="im-search"><van-search v-model="search" :placeholder="t('alliance.im.searchPlaceholder')" background="transparent" /></div>
        <div v-if="inboxScope" class="im-scope"><van-icon name="goods-collect-o" /><span>{{ scopeName }}</span><button type="button" @click="openInbox('')">{{ t('alliance.im.viewAll') }}</button></div>
        <div class="im-inbox">
          <div v-if="inboxLoading" class="im-state"><van-loading size="22">{{ t('alliance.im.loadingConversations') }}</van-loading></div>
          <button v-if="inboxError" type="button" class="im-error" @click="loadInbox">{{ t('alliance.im.inboxFailed') }} · {{ t('alliance.im.retry') }}</button>
          <button v-for="c in filteredContacts" :key="c.peerId + ':' + c.listingId" type="button" class="im-contact" :class="{ 'has-unread': c.unread > 0 }" @click="selectContact(c)">
            <span class="im-avatar">{{ (c.peerName || t('alliance.im.userInitial')).slice(0, 1) }}<i v-if="c.unread > 0" class="im-dot" /></span>
            <span class="im-contact-main"><strong>{{ contactTitle(c) }}</strong><span>{{ c.content }}</span></span>
            <span v-if="c.unread > 0" class="im-unread">{{ c.unread > 99 ? '99+' : c.unread }}</span>
            <van-icon v-else name="arrow" />
          </button>
          <div v-if="!inboxLoading && !inboxError && !filteredContacts.length" class="im-state"><van-icon name="chat-o" size="42" /><p>{{ inboxEmptyText }}</p><small>{{ inboxEmptyHint }}</small></div>
        </div>
      </template>
      <template v-else>
        <div class="im-context"><van-icon name="goods-collect-o" /><span>{{ productName }}</span><button type="button" @click="$emit('appeal')">{{ t('alliance.im.contactService') }}</button></div>
        <div v-if="historyError" class="im-error"><span>{{ historyError }}</span><button type="button" @click="refreshHistory(true)">{{ t('alliance.im.retry') }}</button></div>
        <div v-else-if="syncError" class="im-sync">{{ t('alliance.im.partialSync') }}</div>
        <div ref="list" class="im-messages" @scroll="onScroll">
          <div v-if="historyLoading && !messages.length" class="im-state"><van-loading size="22">{{ t('alliance.im.loadingHistory') }}</van-loading></div>
          <p v-if="messages.length" class="im-history-note">{{ t('alliance.im.historyNote') }}</p>
          <div v-if="!historyLoading && !historyError && !messages.length" class="im-state"><van-icon name="chat-o" size="44" /><p>{{ t('alliance.im.greetingTitle') }}</p><small>{{ t('alliance.im.greetingHint') }}</small></div>
          <template v-for="(m, index) in messages" :key="m.key">
            <p v-if="showTime(index)" class="im-time">{{ formatTime(m.createdAt) }}</p>
            <div class="im-message" :class="{ 'is-self': isSelf(m) }">
              <span class="im-avatar" aria-hidden="true">{{ isSelf(m) ? t('alliance.im.selfAvatar') : peerName.slice(0, 1) }}</span>
              <div class="im-message-main"><div class="im-bubble">{{ m.content }}</div><span v-if="isSelf(m)" class="im-sent">{{ t('alliance.im.sent') }}</span></div>
            </div>
          </template>
        </div>
        <button v-if="newMessages" type="button" class="im-new" @click="scrollBottom"><van-icon name="arrow-down" /> {{ t('alliance.im.newMessages') }}</button>
        <form class="im-composer" @submit.prevent="send">
          <van-field v-model="draft" type="textarea" rows="1" :autosize="{ maxHeight: 100 }" maxlength="2000" :border="false" :placeholder="t('alliance.im.sendPlaceholder')" :disabled="sending" @keydown.enter.exact.prevent="sendOnEnter" />
          <button type="submit" class="im-send" :disabled="sending || !draft.trim() || historyLoading"><van-loading v-if="sending" size="18" color="#fff" /><span v-else>{{ t('alliance.im.send') }}</span></button>
        </form>
        <div class="im-safe-area" />
      </template>
    </div>
  </van-popup>
</template>

<script setup>
/* global defineProps, defineEmits */
import { computed, nextTick, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { fetchAllianceMe, fetchConversations, fetchMessages, sendMessage } from '@/utils/allianceApi'
import { contactThreads, listingPartners, mergeHistory, threadTitle } from '@/utils/allianceUi.mjs'

const props = defineProps({ show: Boolean, listingId: { type: [String, Number], default: '' }, peerId: { type: [String, Number], default: '' }, userId: { type: [String, Number], default: '' }, listings: { type: Array, default: () => [] } })
const emit = defineEmits(['update:show', 'updated', 'appeal'])
const { t, locale } = useI18n()
const inbox = ref(false), inboxScope = ref(''), search = ref(''), threads = ref([])
const peer = ref(''), listingId = ref(''), uid = ref('')
const messages = ref([]), draft = ref(''), list = ref(null)
const historyLoading = ref(false), historyError = ref(''), syncError = ref(false), sending = ref(false)
const inboxLoading = ref(false), inboxError = ref(''), newMessages = ref(false)
const drafts = new Map(), cache = new Map()
let timer, generation = 0, inboxGeneration = 0, disposed = false
const unwrap = r => { if (r?.code !== 0) throw new Error(r?.message || t('alliance.im.requestFailed')); return r.data }
const product = id => props.listings.find(l => String(l.id) === String(id))
const productName = computed(() => product(listingId.value)?.name || t('alliance.im.productFallback', { id: listingId.value }))
// 服务端下发的对端 username（不是昵称）。商家侧的对方是买家，只有这里能显示人名。
const peerNames = computed(() => {
  const map = {}
  for (const thread of threads.value) if (thread.peerName) map[String(thread.peerId)] = thread.peerName
  return map
})
// 当前会话在服务端的那一条：它带 peerName / listingName / ownerId / unread。
const activeThread = computed(() =>
  threads.value.find(thread => String(thread.listingId) === listingId.value && String(thread.peerId) === peer.value) || null)
// 标题固定为「对方username · 商品名」：认得出人，也认得出是哪件商品。
const headerTitle = computed(() => threadTitle(activeThread.value) || productName.value)
const iAmSeller = computed(() => !!activeThread.value?.ownerId && String(activeThread.value.ownerId) === uid.value)
const headerHint = computed(() => iAmSeller.value ? t('alliance.im.sellerHint') : t('alliance.im.buyerHint'))
const peerName = computed(() => peerNames.value[String(peer.value)] || t('alliance.im.userFallback', { id: peer.value }))
const scopeName = computed(() => product(inboxScope.value)?.name || t('alliance.im.scopeFallback'))
// 指定商品时是商家的咨询名单，商品名已在上方 scope 条里，行内只留人名避免重复。
const contactTitle = c => inboxScope.value ? (c.peerName || t('alliance.im.userFallback', { id: c.peerId })) : threadTitle(c)
const inboxTitle = computed(() => inboxScope.value ? scopeName.value : t('alliance.im.inboxTitle'))
const inboxHint = computed(() => inboxScope.value ? t('alliance.im.scopeInboxHint') : t('alliance.im.inboxHint'))
const inboxEmptyText = computed(() => search.value ? t('alliance.im.emptySearch') : inboxScope.value ? t('alliance.im.emptyScope') : t('alliance.im.emptyInbox'))
const inboxEmptyHint = computed(() => search.value ? t('alliance.im.emptySearchHint') : inboxScope.value ? t('alliance.im.emptyScopeHint') : t('alliance.im.emptyInboxHint'))
const contacts = computed(() => listingPartners(threads.value, inboxScope.value))
const filteredContacts = computed(() => contacts.value.filter(c => `${threadTitle(c)} ${c.content}`.toLowerCase().includes(search.value.trim().toLowerCase())))
const isSelf = m => String(m.senderId) === uid.value
const nearBottom = () => !list.value || list.value.scrollHeight - list.value.scrollTop - list.value.clientHeight < 90
function onScroll() { if (nearBottom()) newMessages.value = false }
async function scrollBottom() { await nextTick(); if (list.value) list.value.scrollTop = list.value.scrollHeight; newMessages.value = false }
function showTime(index) { return index === 0 || Number(messages.value[index].createdAt) - Number(messages.value[index - 1].createdAt) > 5 * 60 * 1000 }
function formatTime(value) {
  const d = new Date(Number(value)); if (Number.isNaN(d.getTime())) return ''
  const now = new Date(), yesterday = new Date(); yesterday.setDate(now.getDate() - 1)
  const day = d.toDateString() === now.toDateString() ? t('alliance.im.today') : d.toDateString() === yesterday.toDateString() ? t('alliance.im.yesterday') : d.toLocaleDateString(locale.value)
  return `${day} ${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
}
async function loadInbox() {
  const request = ++inboxGeneration
  inboxLoading.value = true; inboxError.value = ''
  try { const data = unwrap(await fetchConversations(inboxScope.value || undefined)); if (!disposed && request === inboxGeneration) threads.value = data || [] }
  catch (e) { if (!disposed && request === inboxGeneration) inboxError.value = e?.message || t('alliance.im.inboxFailed') }
  finally { if (!disposed && request === inboxGeneration) inboxLoading.value = false }
}
function saveDraft() { if (peer.value) drafts.set(`${uid.value}:${peer.value}`, draft.value) }
function stop() { clearTimeout(timer); generation++ }
async function openThread(lid, pid) {
  saveDraft(); stop(); inboxGeneration++
  listingId.value = String(lid); peer.value = String(pid); inbox.value = false
  messages.value = cache.get(`${uid.value}:${peer.value}`) || []; draft.value = drafts.get(`${uid.value}:${peer.value}`) || ''
  historyError.value = ''; syncError.value = false; newMessages.value = false
  await refreshHistory(true)
}
async function refreshHistory(initial = false) {
  clearTimeout(timer)
  const request = ++generation, currentPeer = peer.value, currentListing = listingId.value
  if (!props.show || inbox.value || !currentPeer) return
  if (initial) { historyLoading.value = true; historyError.value = '' }
  const shouldScroll = initial || nearBottom()
  try {
    if (!uid.value) uid.value = String(unwrap(await fetchAllianceMe()).userId)
    const allThreads = unwrap(await fetchConversations()) || []
    const ids = contactThreads(allThreads, currentPeer, currentListing)
    const results = await Promise.allSettled(ids.map(async id => {
      const rows = unwrap(await fetchMessages(id, currentPeer)) || []
      return rows.map(m => ({ ...m, key: `${id}:${m.id}` }))
    }))
    if (request !== generation || !props.show || inbox.value) return
    const batches = results.filter(result => result.status === 'fulfilled').map(result => result.value)
    if (!batches.length) throw new Error(t('alliance.im.historyFailed'))
    const partial = results.some(result => result.status === 'rejected')
    const data = mergeHistory(batches)
    // A single unavailable product must not hide the other conversation history.
    if (partial) {
      const found = new Set(data.map(message => message.key))
      data.push(...messages.value.filter(message => !found.has(message.key)))
      data.sort((a, b) => Number(a.createdAt) - Number(b.createdAt))
    }
    const changed = data[data.length - 1]?.key !== messages.value[messages.value.length - 1]?.key
    // 打开会话时后端已把这些消息标为已读，但本次 conversations 是在标已读之前取的，
    // 这里就地清零，否则角标要等下一轮轮询才消失。
    const hadUnread = allThreads.some(thread => String(thread.listingId) === currentListing && String(thread.peerId) === currentPeer && Number(thread.unread) > 0)
    threads.value = hadUnread
      ? allThreads.map(thread => (String(thread.listingId) === currentListing && String(thread.peerId) === currentPeer ? { ...thread, unread: 0 } : thread))
      : allThreads
    messages.value = data; cache.set(`${uid.value}:${currentPeer}`, data)
    if (hadUnread) emit('updated')
    historyError.value = ''; syncError.value = partial
    if (shouldScroll) await scrollBottom(); else if (changed) newMessages.value = true
  } catch (e) {
    if (request !== generation) return
    if (initial) historyError.value = e?.message || t('alliance.im.historyFailed')
    else syncError.value = true
  } finally {
    if (request === generation) {
      historyLoading.value = false
      if (props.show && !inbox.value && !disposed) timer = setTimeout(() => refreshHistory(), 3000)
    }
  }
}
// scope 非空 = 只看该商品的咨询（商家视角）；为空 = 全部会话。
function openInbox(scope = '') {
  if (sending.value) return
  saveDraft(); stop(); historyLoading.value = false
  inboxScope.value = String(scope || '')
  inbox.value = true; loadInbox(); emit('updated')
}
function selectContact(c) { if (sending.value) return; openThread(c.listingId, c.peerId) }
function back() { if (sending.value) return; if (!inbox.value) openInbox(inboxScope.value); else emit('update:show', false) }
function sendOnEnter(event) { if (!event.isComposing) send() }
async function send() {
  if (sending.value || !draft.value.trim() || historyLoading.value) return
  const content = draft.value.trim(), pid = peer.value, lid = listingId.value
  sending.value = true
  try {
    unwrap(await sendMessage({ listingId: lid, peerId: pid, content }))
    // A successful send remains visible even if the following history fetch fails.
    const message = { id: 'local-' + Date.now(), key: 'local-' + Date.now(), senderId: uid.value, content, createdAt: Date.now() }
    const key = `${uid.value}:${pid}`
    drafts.set(key, '')
    if (peer.value === pid && !inbox.value) { draft.value = ''; messages.value = [...messages.value, message]; cache.set(key, messages.value); await scrollBottom(); await refreshHistory() }
    emit('updated')
  } catch (e) { showToast(e?.message || t('alliance.im.sendFailed')) }
  finally { sending.value = false }
}
watch(() => [props.show, props.listingId, props.peerId, props.userId], () => {
  if (!props.show) { saveDraft(); stop(); inboxGeneration++; return }
  const nextUid = String(props.userId || '')
  if (uid.value && nextUid && uid.value !== nextUid) { cache.clear(); drafts.clear(); messages.value = []; threads.value = []; draft.value = ''; peer.value = '' }
  uid.value = nextUid
  if (props.peerId && props.listingId) openThread(props.listingId, props.peerId)
  else openInbox(props.listingId || '')
}, { immediate: true })
onUnmounted(() => { disposed = true; stop(); inboxGeneration++; cache.clear(); drafts.clear() })
</script>

<style scoped>
.im { height: 100%; height: 100dvh; display: flex; flex-direction: column; background: #f2f3f5; color: #202734; overflow: hidden; font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', sans-serif; }
button { font: inherit; cursor: pointer; -webkit-tap-highlight-color: transparent; }.im-header { flex-shrink: 0; display: flex; align-items: center; gap: 12px; padding: calc(10px + env(safe-area-inset-top, 0px)) 12px 10px; border-bottom: 1px solid #e8eaed; background: #fafbfc; }.im-header > button { width: 40px; height: 40px; background: transparent; border: 0; color: #293442; font-size: 23px; border-radius: 10px; }.im-heading { min-width: 0; flex: 1; display: flex; flex-direction: column; gap: 4px; }.im-heading strong { font-size: 17px; font-weight: 650; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }.im-heading > span { font-size: 11px; color: #929ba7; }.im-context { display: flex; align-items: center; gap: 8px; padding: 12px 18px; background: white; font-size: 12px; color: #7a8493; }.im-context > span { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }.im-context button { border: 0; background: none; color: #4f78af; font-size: 12px; }
.im-messages { flex: 1; min-height: 0; overflow-y: auto; overscroll-behavior: contain; -webkit-overflow-scrolling: touch; padding: 8px 16px 20px; }.im-history-note, .im-time { text-align: center; font-size: 11px; color: #a0a6af; line-height: 1.6; margin: 15px 0 20px; }.im-history-note { font-size: 10px; }.im-message { display: flex; gap: 10px; align-items: flex-start; margin-bottom: 20px; }.im-avatar { display: flex; align-items: center; justify-content: center; width: 38px; height: 38px; border-radius: 12px; background: #dbe5f0; color: #5d7798; font-size: 15px; flex-shrink: 0; }.im-message-main { min-width: 0; max-width: calc(100% - 96px); }.im-bubble { position: relative; padding: 11px 14px; border: 1px solid #e7e9ee; background: white; border-radius: 4px 14px 14px; font-size: 15px; line-height: 1.65; overflow-wrap: anywhere; white-space: pre-wrap; user-select: text; }.im-message.is-self { flex-direction: row-reverse; }.is-self .im-bubble { background: #dcebdc; border-color: #d4e5d4; border-radius: 14px 4px 14px 14px; color: #243e2c; }.is-self .im-avatar { color: #4c765c; background: #d5e2d7; }.im-sent { display: block; text-align: right; color: #9ba3ac; font-size: 10px; padding: 5px 2px 0; }
.im-composer { flex-shrink: 0; display: flex; gap: 10px; align-items: flex-end; padding: 12px; border-top: 1px solid #e3e6eb; background: #fafbfc; }.im-composer .van-field { flex: 1; min-width: 0; border-radius: 10px; background: #eff1f4; padding: 10px 12px; font-size: 15px; }.im-send { display: flex; align-items: center; justify-content: center; height: 42px; min-width: 64px; border: 0; border-radius: 9px; background: #497cf2; color: white; font-weight: 600; font-size: 14px; }.im-send:disabled { background: #dce2eb; color: #a4adba; cursor: default; }.im-safe-area { height: env(safe-area-inset-bottom, 0px); flex-shrink: 0; background: #fafbfc; }.im-new { align-self: center; margin: -48px 0 12px; z-index: 1; padding: 8px 14px; border: 1px solid #e2e8f1; border-radius: 20px; background: white; color: #4e79bc; box-shadow: 0 3px 14px #0000000c; font-size: 12px; }.im-error { display: flex; justify-content: center; gap: 12px; border: 0; background: #fff1ed; color: #b96551; font-size: 12px; padding: 12px; }.im-error button { border: 0; background: transparent; color: #a4503b; text-decoration: underline; }.im-sync { background: #fff6e7; color: #aa8a52; text-align: center; padding: 8px; font-size: 12px; }.im-state { text-align: center; color: #a2aab7; padding: 64px 12px; font-size: 14px; }.im-state p { margin-bottom: 8px; }.im-state small { font-size: 12px; }.im-inbox { flex: 1; min-height: 0; overflow-y: auto; background: white; }.im-search { padding: 3px 4px; }.im-contact { width: 100%; display: flex; align-items: center; gap: 12px; padding: 16px 18px; background: white; border: 0; border-bottom: 1px solid #f0f1f4; text-align: left; }.im-contact > .im-avatar { width: 46px; height: 46px; border-radius: 14px; }.im-contact-main { flex: 1; display: flex; flex-direction: column; gap: 7px; min-width: 0; }.im-contact-main strong { font-size: 15px; font-weight: 600; }.im-contact-main > span { font-size: 12px; color: #929ba7; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }.im-contact > .van-icon { color: #bdc4ce; }
@media (min-width: 768px) { .im { max-width: 720px; margin: auto; border-left: 1px solid #e4e8ee; border-right: 1px solid #e4e8ee; } }

/* Alliance commercial UI: shared navy palette, clear rhythm, restrained surfaces. */
.im { background: #f4f6f9; color: #192b43; }
.im-header { background: #fff; border-bottom-color: #e7ecf2; padding-bottom: 15px; padding-top: calc(15px + env(safe-area-inset-top, 0px)); gap: 10px; }
.im-header > button { border: 1px solid #e7ecf2; border-radius: 12px; color: #506b90; font-size: 20px; }
.im-heading strong { color: #203752; font-size: 16px; letter-spacing: .2px; }
.im-heading > span { color: #98a5b7; font-size: 10px; }
.im-context { margin: 14px 16px 0; padding: 13px 14px; border: 1px solid #e4eaf3; border-radius: 12px; background: #fff; color: #8494aa; font-size: 11px; }
.im-context > .van-icon { color: #6f90bc; font-size: 16px; }
.im-context button { color: #426da6; font-size: 11px; }
.im-messages { padding: 8px 18px 26px; }
.im-time { margin: 20px 0; font-size: 10px; color: #9aa7b7; }
.im-history-note { color: #a4aebc; font-size: 9px; }
.im-message { margin-bottom: 23px; gap: 11px; }
.im-avatar { background: #e3eaf4; color: #637fa5; border: 1px solid #dae3f0; border-radius: 12px; width: 36px; height: 36px; font-size: 13px; }
.im-bubble { padding: 12px 15px; font-size: 14px; line-height: 1.75; border-color: #e5eaf2; box-shadow: 0 2px 4px #1a325402; border-radius: 4px 14px 14px; }
.is-self .im-bubble { background: #2456a6; color: #fff; border-color: #2456a6; }
.is-self .im-avatar { background: #dce6f5; color: #496da0; border-color: #d6e1f1; }
.im-sent { color: #9aa9bd; font-size: 9px; padding-top: 6px; }
.im-composer { padding: 13px 16px; background: #fff; border-color: #e7ecf2; }
.im-composer .van-field { border: 1px solid #e4eaf2; background: #f6f8fb; font-size: 14px; border-radius: 12px; }
.im-send { background: #2456a6; border-radius: 11px; height: 43px; font-size: 13px; }
.im-safe-area { background: #fff; }
.im-search { background: #fff; padding: 7px 8px 14px; border-bottom: 1px solid #edf1f6; }
.im-search :deep(.van-search__content) { background: #f3f6fa; border-radius: 11px; }
.im-inbox { background: #f4f6f9; padding: 10px 14px; }
.im-scope { display: flex; align-items: center; gap: 7px; margin: 0 14px; padding: 9px 12px; border: 1px solid #dfe8f4; border-radius: 11px; background: #eef4fc; color: #4c6c96; font-size: 11px; }
.im-scope > span { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.im-scope button { border: 0; background: transparent; color: #33578a; font-size: 11px; padding: 0; text-decoration: underline; }
.im-contact { border: 1px solid #e7ecf2; margin-bottom: 9px; border-radius: 14px; padding: 18px 15px; gap: 13px; }
.im-contact > .im-avatar { width: 44px; height: 44px; border-radius: 13px; }
.im-contact-main strong { color: #2b4160; font-size: 14px; }
.im-contact-main > span { color: #8e9db1; font-size: 11px; }
.im-state { color: #96a7bc; padding-top: 76px; line-height: 1.8; }
.im-new { color: #2456a6; border-color: #dce6f5; font-size: 11px; }

/* 未读提醒：头像红点 + 行尾数字，数字用「呼吸 + 光圈外扩」循环闪，
   和微信/QQ 的未读红点同一个观感——只让角标动，不晃整行。 */
.im-contact.has-unread { background: #f7faff; }
.im-dot { position: absolute; top: -3px; right: -3px; width: 10px; height: 10px; border: 2px solid #fff; border-radius: 50%; background: #f5222d; animation: im-pulse 1.2s ease-in-out infinite; }
.im-contact > .im-avatar { position: relative; }
.im-unread { display: inline-flex; align-items: center; justify-content: center; min-width: 20px; height: 20px; padding: 0 5px; border-radius: 10px; background: #f5222d; color: #fff; font-size: 11px; font-weight: 700; line-height: 1; box-shadow: 0 0 0 2px #fff; animation: im-breathe 1.2s ease-in-out infinite; }
@keyframes im-breathe { 0%, 100% { transform: scale(1); box-shadow: 0 0 0 2px #fff, 0 0 0 0 #f5222d59; } 50% { transform: scale(1.12); box-shadow: 0 0 0 2px #fff, 0 0 0 5px #f5222d00; } }
@keyframes im-pulse { 0%, 100% { transform: scale(1); opacity: 1; } 50% { transform: scale(.82); opacity: .65; } }
@media (prefers-reduced-motion: reduce) { .im-dot, .im-unread { animation: none; } }
button:focus-visible { outline: 3px solid #8bb7ff; outline-offset: 2px; }

</style>
