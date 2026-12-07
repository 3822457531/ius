<template>
  <div class="container alliance-admin">
    <el-tabs v-model="tab" @tab-change="onTabChange">
      <el-tab-pane :label="t('allianceAdmin.tabListings')" name="listings">
        <div class="handle-box">
          <el-input v-model="listingQuery.keyword" :placeholder="t('allianceAdmin.listingKeywordPlaceholder')" class="handle-input" clearable @keyup.enter="searchListings"/>
          <el-select v-model="listingQuery.zone" :placeholder="t('allianceAdmin.zonePlaceholder')" style="width: 120px">
            <el-option :label="t('allianceAdmin.allZones')" value=""/>
            <el-option v-for="z in zones" :key="z.value" :label="z.label" :value="z.value"/>
          </el-select>
          <el-select v-model="listingQuery.status" :placeholder="t('allianceAdmin.statusPlaceholder')" style="width: 120px">
            <el-option :label="t('allianceAdmin.allStatus')" :value="-1"/>
            <el-option :label="t('allianceAdmin.activeStatus')" :value="1"/>
            <el-option :label="t('allianceAdmin.offlineStatus')" :value="0"/>
          </el-select>
          <el-input v-model="listingQuery.owner_id" :placeholder="t('allianceAdmin.ownerPlaceholder')" class="handle-input sm" clearable @keyup.enter="searchListings"/>
          <el-button type="primary" :icon="Search" @click="searchListings">{{ t('allianceAdmin.search') }}</el-button>
          <el-tag type="success" effect="plain">{{ t('allianceAdmin.statActive', { n: listingStat.active }) }}</el-tag>
          <el-tag type="info" effect="plain">{{ t('allianceAdmin.statOffline', { n: listingStat.offline }) }}</el-tag>
        </div>

        <el-table v-if="listings.length" :data="listings" :row-key="row => row.id" border table-layout="auto" v-loading="loading">
          <el-table-column prop="id" label="ID" width="70"/>
          <el-table-column :label="t('allianceAdmin.colMerchant')" min-width="120">
            <template #default="scope">
              <span>{{ scope.row.ownerName || '-' }}</span>
              <em class="uid">#{{ scope.row.ownerId }}</em>
            </template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colZone')" width="90">
            <template #default="scope">
              <el-tag size="small" effect="plain">{{ zoneText(scope.row.zone) }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column prop="name" :label="t('allianceAdmin.colName')" min-width="160"/>
          <el-table-column :label="t('allianceAdmin.colPayPower')" width="110">
            <template #default="scope">{{ power(scope.row.payPower) }}</template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colProductAmount')" width="100">
            <template #default="scope">{{ power(scope.row.productAmount) }}</template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colProfitPower')" width="100">
            <template #default="scope">{{ power(scope.row.profitPower) }}</template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colStatus')" width="90">
            <template #default="scope">
              <el-tag size="small" :type="Number(scope.row.status) === 1 ? 'success' : 'info'">{{ Number(scope.row.status) === 1 ? t('allianceAdmin.activeStatus') : t('allianceAdmin.offlineStatus') }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colCreatedAt')" width="160">
            <template #default="scope">{{ dateFormat(scope.row.createdAt) }}</template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colActions')" width="110" fixed="right">
            <template #default="scope">
              <el-button v-if="Number(scope.row.status) === 1" type="danger" link @click="setStatus(scope.row, 0)">{{ t('allianceAdmin.forceOffline') }}</el-button>
              <el-button v-else type="primary" link @click="setStatus(scope.row, 1)">{{ t('allianceAdmin.restoreOnline') }}</el-button>
            </template>
          </el-table-column>
        </el-table>
        <el-empty v-else :image-size="100" v-loading="loading"/>

        <div class="pagination">
          <el-pagination v-if="listingPage.total > 0" background layout="total,prev,pager,next" :hide-on-single-page="true"
                         v-model:current-page="listingPage.page" v-model:page-size="listingPage.pageSize"
                         @current-change="fetchListings" :total="listingPage.total"/>
        </div>
      </el-tab-pane>

      <el-tab-pane :label="t('allianceAdmin.tabDeals')" name="deals">
        <div class="handle-box">
          <el-input v-model="dealQuery.keyword" :placeholder="t('allianceAdmin.dealKeywordPlaceholder')" class="handle-input" clearable @keyup.enter="searchDeals"/>
          <el-select v-model="dealQuery.zone" :placeholder="t('allianceAdmin.zonePlaceholder')" style="width: 120px">
            <el-option :label="t('allianceAdmin.allZones')" value=""/>
            <el-option v-for="z in zones" :key="z.value" :label="z.label" :value="z.value"/>
          </el-select>
          <el-select v-model="dealQuery.status" :placeholder="t('allianceAdmin.statusPlaceholder')" style="width: 140px">
            <el-option :label="t('allianceAdmin.allStatus')" value=""/>
            <el-option v-for="s in dealStatuses" :key="s.value" :label="s.label" :value="s.value"/>
          </el-select>
          <el-button type="primary" :icon="Search" @click="searchDeals">{{ t('allianceAdmin.search') }}</el-button>
          <el-tag type="warning" effect="plain">{{ t('allianceAdmin.statPayPower', { n: power(dealStat.payPower) }) }}</el-tag>
          <el-tag effect="plain">{{ t('allianceAdmin.statFeePower', { n: power(dealStat.feePower) }) }}</el-tag>
        </div>

        <el-table v-if="deals.length" :data="deals" :row-key="row => row.id" border table-layout="auto" v-loading="loading">
          <el-table-column prop="id" label="ID" width="70"/>
          <el-table-column :label="t('allianceAdmin.colZone')" width="90">
            <template #default="scope">
              <el-tag size="small" effect="plain">{{ zoneText(scope.row.zone) }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colBuyer')" min-width="110">
            <template #default="scope">{{ scope.row.buyerName || '-' }} <em class="uid">#{{ scope.row.buyerId }}</em></template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colSeller')" min-width="110">
            <template #default="scope">{{ scope.row.sellerName || '-' }} <em class="uid">#{{ scope.row.sellerId }}</em></template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colStatus')" width="110">
            <template #default="scope">
              <el-tag size="small" :type="scope.row.status === 'done' ? 'success' : scope.row.status === 'cancelled' ? 'info' : 'warning'">{{ dealStatusText(scope.row.status) }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colPayPower')" width="110">
            <template #default="scope">{{ power(scope.row.payPower) }}</template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colFeePower')" width="90">
            <template #default="scope">{{ power(scope.row.feePower) }}</template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colPending')" width="170">
            <template #default="scope">{{ power(scope.row.customerPending) }} / {{ power(scope.row.merchantPending) }}</template>
          </el-table-column>
          <el-table-column prop="remark" :label="t('allianceAdmin.colRemark')" min-width="180"/>
          <el-table-column :label="t('allianceAdmin.colDealCreatedAt')" width="160">
            <template #default="scope">{{ dateFormat(scope.row.createdAt) }}</template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colActions')" width="110" fixed="right">
            <template #default="scope">
              <el-button v-if="scope.row.status === 'pending_seller'" type="danger" link @click="cancelDeal(scope.row)">{{ t('allianceAdmin.cancelDeal') }}</el-button>
            </template>
          </el-table-column>
        </el-table>
        <el-empty v-else :image-size="100" v-loading="loading"/>

        <div class="pagination">
          <el-pagination v-if="dealPage.total > 0" background layout="total,prev,pager,next" :hide-on-single-page="true"
                         v-model:current-page="dealPage.page" v-model:page-size="dealPage.pageSize"
                         @current-change="fetchDeals" :total="dealPage.total"/>
        </div>
      </el-tab-pane>

      <el-tab-pane :label="t('allianceAdmin.tabTiers')" name="tiers">
 
        <div class="handle-box">
          <el-tag v-if="tiersIsDefault" type="warning" effect="plain">{{ t('allianceAdmin.tierDefault') }}</el-tag>
          <el-tag v-else type="success" effect="plain">{{ t('allianceAdmin.tierCustom') }}</el-tag>
          <el-button text type="primary" @click="resetTiers">{{ t('allianceAdmin.tierReset') }}</el-button>
          <el-button type="primary" :loading="tierSaving" @click="saveTiers">{{ t('allianceAdmin.tierSave') }}</el-button>
        </div>

        <el-table :data="tierRows" border table-layout="auto" v-loading="tierLoading">
          <el-table-column :label="t('allianceAdmin.colTierKey')" width="130">
            <template #default="scope">
              <el-input v-model="scope.row.key" :placeholder="t('allianceAdmin.tierKeyPlaceholder')" size="small"/>
            </template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colTierLabel')" width="150">
            <template #default="scope">
              <el-input v-model="scope.row.label" :placeholder="t('allianceAdmin.tierLabelPlaceholder')" size="small"/>
            </template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colTierMin')" width="190">
            <template #default="scope">
              <el-input-number v-model="scope.row.minInvest" :min="0" :step="1000" controls-position="right" size="small" style="width: 100%"/>
            </template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colTierPrivate')" width="150">
            <template #default="scope">
              <el-input-number v-model="scope.row.private" :min="0" :max="1000" controls-position="right" size="small" style="width: 100%"/>
            </template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colTierExchange')" width="150">
            <template #default="scope">
              <el-input-number v-model="scope.row.exchange" :min="0" :max="1000" controls-position="right" size="small" style="width: 100%"/>
            </template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colTierProfit')" width="150">
            <template #default="scope">
              <el-input-number v-model="scope.row.profit" :min="0" :max="1000" controls-position="right" size="small" style="width: 100%"/>
            </template>
          </el-table-column>
          <el-table-column :label="t('allianceAdmin.colActions')" width="90" fixed="right">
            <template #default="scope">
              <el-button type="danger" link @click="tierRows.splice(scope.$index, 1)">{{ t('allianceAdmin.tierDelete') }}</el-button>
            </template>
          </el-table-column>
        </el-table>

        <div class="tier-actions">
          <el-button :disabled="tierRows.length >= 10" @click="addTier">{{ t('allianceAdmin.tierAdd') }}</el-button>
          <span class="tier-hint">{{ t('allianceAdmin.tierHint') }}</span>
        </div>
      </el-tab-pane>
    </el-tabs>
  </div>
</template>

<script setup>
/* global defineOptions */
import { computed, onMounted, reactive, ref } from "vue";
import { useI18n } from "vue-i18n";
import { httpPost } from "@/utils/http";
import { ElMessage, ElMessageBox } from "element-plus";
import { dateFormat } from "@/utils/libs";
import { pagedEnvelope } from "@/utils/allianceUi.mjs";
import { Search } from "@element-plus/icons-vue";

defineOptions({ name: 'AdminAlliance' })

const { t } = useI18n()

// 分区/状态的展示映射集中在一处，表格里只做查表。
// 必须是 computed：切语言后表头与标签要立刻跟着换，常量数组会把首帧文案冻结。
const zones = computed(() => [
  { value: 'exchange', label: t('allianceAdmin.zoneExchange') },
  { value: 'profit', label: t('allianceAdmin.zoneProfit') },
  { value: 'private', label: t('allianceAdmin.zonePrivate') },
])
const dealStatuses = computed(() => [
  { value: 'pending_seller', label: t('allianceAdmin.dealStatusPendingSeller') },
  { value: 'pending_buyer', label: t('allianceAdmin.dealStatusPendingBuyer') },
  { value: 'done', label: t('allianceAdmin.dealStatusDone') },
  { value: 'cancelled', label: t('allianceAdmin.dealStatusCancelled') },
])

const tab = ref('listings')
const loading = ref(false)
const zoneText = (zone) => zones.value.find(z => z.value === zone)?.label || zone || '-'
const dealStatusText = (status) => dealStatuses.value.find(s => s.value === status)?.label || status || '-'
const power = (value) => Number(value || 0).toLocaleString('en-US', { maximumFractionDigits: 6 })

const listings = ref([])
const listingStat = reactive({ active: 0, offline: 0 })
const listingPage = reactive({ total: 0, page: 1, pageSize: 20 })
const listingQuery = reactive({ keyword: '', zone: '', status: -1, owner_id: '' })

const deals = ref([])
const dealStat = reactive({ payPower: 0, feePower: 0 })
const dealPage = reactive({ total: 0, page: 1, pageSize: 20 })
const dealQuery = reactive({ keyword: '', zone: '', status: '' })

// 档位配额：这里改的是联盟唯一的业务规则，权限门槛与名额都影响用户端能否上架。
const tierRows = ref([])
const tiersIsDefault = ref(true)
const tierLoading = ref(false)
const tierSaving = ref(false)

// 响应结构是 {code, data}：res 已经是 bizVo，业务载荷在 res.data，别再往下钻一层。
function applyTiers(res) {
  const data = res.data || {}
  tierRows.value = (data.tiers || []).map(t => ({
    key: t.key || '',
    label: t.label || '',
    minInvest: Number(t.minInvest) || 0,
    private: Number(t.private) || 0,
    exchange: Number(t.exchange) || 0,
    profit: Number(t.profit) || 0,
  }))
  tiersIsDefault.value = !!data.isDefault
}

// 新增行的 label 只是给管理员的默认填充值，用户可改；不引入后端默认，避免两处口径。
function addTier() {
  const last = tierRows.value[tierRows.value.length - 1]
  tierRows.value.push({
    key: 'tier' + (tierRows.value.length + 1),
    label: t('allianceAdmin.tierNewLabel'),
    minInvest: last ? last.minInvest + 10000 : 0,
    private: 0,
    exchange: 0,
    profit: 0,
  })
}

function fetchTiers() {
  tierLoading.value = true
  httpPost('/api/admin/alliance/tiers', {}).then(applyTiers).catch(e => {
    ElMessage.error(t('allianceAdmin.msgTierLoadFailed', { msg: e.message || e.msg || '' }))
  }).finally(() => {
    tierLoading.value = false
  })
}

// 恢复出厂默认：传空数组让后端清除自定义并回落到默认档位，
// 前端不保存一份默认规则，否则两边迟早不一致。
function resetTiers() {
  ElMessageBox.confirm(t('allianceAdmin.msgTierResetConfirm'), t('allianceAdmin.msgTierResetTitle'), {
    type: 'warning', confirmButtonText: t('allianceAdmin.tierReset'), cancelButtonText: t('allianceAdmin.confirmCancel')
  }).then(() => {
    httpPost('/api/admin/alliance/tiers/save', { tiers: [] }).then(res => {
      applyTiers(res)
      ElMessage.success(t('allianceAdmin.msgTierResetOk'))
    }).catch(e => ElMessage.error(e.message || e.msg || t('allianceAdmin.msgTierResetFailed')))
  }).catch(() => {})
}

function saveTiers() {
  if (tierSaving.value) return
  tierSaving.value = true
  httpPost('/api/admin/alliance/tiers/save', { tiers: tierRows.value }).then(res => {
    applyTiers(res)
    ElMessage.success(t('allianceAdmin.msgTierSaved'))
  }).catch(e => {
    ElMessage.error(e.message || e.msg || t('allianceAdmin.msgTierSaveFailed'))
  }).finally(() => {
    tierSaving.value = false
  })
}

onMounted(fetchListings)

function onTabChange(name) {
  if (name === 'deals' && !deals.value.length) fetchDeals()
  if (name === 'tiers' && !tierRows.value.length) fetchTiers()
}

function searchListings() {
  listingPage.page = 1
  fetchListings()
}

function searchDeals() {
  dealPage.page = 1
  fetchDeals()
}

function fetchListings() {
  loading.value = true
  httpPost('/api/admin/alliance/listings', {
    zone: listingQuery.zone,
    // -1 表示不过滤，交给后端判断；其余按 status 精确匹配
    status: listingQuery.status === -1 ? null : listingQuery.status,
    keyword: listingQuery.keyword,
    owner_id: listingQuery.owner_id,
    page: listingPage.page,
    page_size: listingPage.pageSize
  }).then(res => {
    // 列表接口比其它接口多包一层：分页对象在 payload.data 里，stat 在 payload.stat 里。
    const { items, total, page, pageSize, stat } = pagedEnvelope(res)
    listings.value = items
    listingPage.total = total
    listingPage.page = page
    listingPage.pageSize = pageSize
    Object.assign(listingStat, stat)
  }).catch(e => {
    ElMessage.error(t('allianceAdmin.msgListingLoadFailed', { msg: e.message || e.msg || '' }))
  }).finally(() => {
    loading.value = false
  })
}

function fetchDeals() {
  loading.value = true
  httpPost('/api/admin/alliance/deals', {
    zone: dealQuery.zone,
    status: dealQuery.status,
    keyword: dealQuery.keyword,
    page: dealPage.page,
    page_size: dealPage.pageSize
  }).then(res => {
    const { items, total, page, pageSize, stat } = pagedEnvelope(res)
    deals.value = items
    dealPage.total = total
    dealPage.page = page
    dealPage.pageSize = pageSize
    Object.assign(dealStat, stat)
  }).catch(e => {
    ElMessage.error(t('allianceAdmin.msgDealLoadFailed', { msg: e.message || e.msg || '' }))
  }).finally(() => {
    loading.value = false
  })
}

function cancelDeal(row) {
  ElMessageBox.confirm(
    t('allianceAdmin.msgDealCancelConfirm', { id: row.id, pay: power(row.payPower), fee: power(row.feePower) }),
    t('allianceAdmin.msgDealCancelTitle'),
    { type: 'warning', confirmButtonText: t('allianceAdmin.confirmOk'), cancelButtonText: t('allianceAdmin.confirmCancel') }
  ).then(() => httpPost('/api/admin/alliance/deal/cancel', { id: String(row.id) }))
    .then(res => {
      ElMessage.success(res.data?.message || t('allianceAdmin.msgDealCancelled'))
      fetchDeals()
    })
    .catch(e => {
      if (e === 'cancel' || e === 'close') return
      ElMessage.error(t('allianceAdmin.msgDealCancelFailed', { msg: e.message || e.msg || '' }))
    })
}

function setStatus(row, status) {
  const name = row.name || ('#' + row.id)
  ElMessageBox.confirm(
    status === 0
      ? t('allianceAdmin.msgConfirmOffline', { name })
      : t('allianceAdmin.msgConfirmOnline', { name }),
    status === 0 ? t('allianceAdmin.confirmOfflineTitle') : t('allianceAdmin.confirmOnlineTitle'),
    { type: 'warning', confirmButtonText: t('allianceAdmin.confirmOk'), cancelButtonText: t('allianceAdmin.confirmCancel') }
  ).then(() => httpPost('/api/admin/alliance/listing/setStatus', { id: String(row.id), status }))
    .then(res => {
      const pending = Number(res.data?.pendingDeals || 0)
      ElMessage.success(status === 0
        ? (pending > 0 ? t('allianceAdmin.msgOfflinePending', { n: pending }) : t('allianceAdmin.msgOfflineDone'))
        : t('allianceAdmin.msgOnlineDone'))
      fetchListings()
    })
    .catch(e => {
      if (e === 'cancel' || e === 'close') return
      ElMessage.error(e.message || e.msg || t('allianceAdmin.msgActionFailed'))
    })
}
</script>

<style lang="stylus" scoped>
.alliance-admin {
  .handle-box {
    display flex
    flex-wrap wrap
    align-items center
    gap 10px
    margin-bottom 14px

    .handle-input {
      width 200px

      &.sm {
        width 130px
      }
    }
  }

  .uid {
    color #909399
    font-size 12px
    font-style normal
    margin-left 4px
  }

  .pagination {
    margin-top 14px
    display flex
    justify-content flex-end
  }

  .tier-tip {
    margin-bottom 14px
  }

  .tier-actions {
    display flex
    align-items center
    gap 12px
    margin-top 14px

    .tier-hint {
      color #909399
      font-size 12px
    }
  }
}
</style>