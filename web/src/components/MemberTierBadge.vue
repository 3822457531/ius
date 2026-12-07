<template>
  <Teleport v-if="target" :to="target">
    <span class="member-tier-badge" @click.stop="showRights">{{ label }}</span>
  </Teleport>
</template>

<script setup>
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { showDialog } from 'vant'
import { fetchAllianceMe } from '@/utils/allianceApi'

// The account page owns the avatar layout. Teleport keeps the badge in its
// existing position while using the same membership source as listing quotas.
// 档位名称与门槛都由 /api/alliance/me 下发（后台可配），前端不再硬编码区间，
// 否则后台改了规则这里会显示错的等级。
const route = useRoute()
const target = ref(null)
const tier = ref({ key: '', label: '', minInvest: 0 })
const tiers = ref([])
const invest = ref(0)
const ready = ref(false)
let observer
let generation = 0
const label = computed(() => (ready.value ? tier.value.label || '未达档位' : '—'))
function locate() {
  const node = document.querySelector('.user-meta .meta-row-grid .meta-cell:first-child .meta-cell-value')
  if (node === target.value) return
  target.value?.classList.remove('has-member-tier')
  target.value = node
  node?.classList.add('has-member-tier')
  if (node) refresh()
}
async function refresh() {
  const current = ++generation
  ready.value = false
  try {
    const res = await fetchAllianceMe()
    if (current === generation && res.code === 0) {
      invest.value = Number(res.data.maxInvestOrder) || 0
      tier.value = res.data.tier || { key: '', label: '', minInvest: 0 }
      tiers.value = res.data.tiers || []
      ready.value = true
    }
  } catch { /* Leave the placeholder if the membership request fails. */ }
}
const formatPower = v => Number(v || 0).toLocaleString('zh-CN', { maximumFractionDigits: 2 })
// 权益文案直接由档位表拼出，后台改完立刻同步，不存在第二份规则说明。
function showRights() {
  const lines = tiers.value.map(t => {
    const parts = []
    if (t.private) parts.push(`私域 ${t.private} 款`)
    if (t.exchange) parts.push(`兑换区 ${t.exchange} 个`)
    if (t.profit) parts.push(`让利区 ${t.profit} 个`)
    return `${t.label}：${formatPower(t.minInvest)} 起，${parts.length ? parts.join('，') : '不可上架'}`
  })
  showDialog({
    title: label.value,
    message: `${lines.join('\n')}\n\n按单笔最大在投算力计算；边界值归入较高等级。`,
  })
}
watch(() => route.fullPath, () => { generation++; ready.value = false; locate(); if (target.value) refresh() })
onMounted(() => {
  observer = new MutationObserver(locate)
  observer.observe(document.body, { childList: true, subtree: true })
  locate()
})
onUnmounted(() => { observer?.disconnect(); target.value?.classList.remove('has-member-tier') })
</script>

<style>
.has-member-tier > .user-level-tag { display: none !important; }
.member-tier-badge { display: inline-block; padding: 3px 9px; border-radius: 12px; background: #e6efff; color: #2456b8; font-size: 12px; font-weight: 700; cursor: pointer; }
</style>