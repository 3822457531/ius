import { httpGet, httpPost } from '@/utils/http'

export const fetchAllianceMe = () => httpGet('/api/alliance/me')
export const fetchAllianceListings = (zone) => httpGet('/api/alliance/listings', { zone })
export const createAllianceListing = (body) => httpPost('/api/alliance/listings', body)
// 下架 / 重新上架：只改卖家自己的商品状态，重新上架会重新核销分区名额。
export const offlineAllianceListing = (id) => httpPost('/api/alliance/listings/offline', { id: String(id) })
export const onlineAllianceListing = (id) => httpPost('/api/alliance/listings/online', { id: String(id) })
export const confirmAllianceExchange = (body) => httpPost('/api/alliance/exchange', body)
export const fetchPrivateDeals = () => httpGet('/api/alliance/private-deals')
export const confirmPrivateDeal = (id) => httpPost(`/api/alliance/private-deals/${id}/confirm`, {})
export const cancelPrivateDeal = (id) => httpPost(`/api/alliance/private-deals/${id}/cancel`, {})
export const fetchConversations = (listingId) => httpGet('/api/alliance/private-deals', listingId ? { action: 'conversations', listingId } : { action: 'conversations' })
export const fetchMessages = (listingId, peerId) => httpGet('/api/alliance/private-deals', { action: 'messages', listingId, peerId })
export const sendMessage = (body) => httpPost('/api/alliance/private-deals', body)
export const calcExchangeFee = (power) => Math.round(Number(power) * .01 * 1e6) / 1e6
// 后台：联盟档位配额，默认值由后端下发，可整体覆盖保存。
export const fetchAllianceTiers = () => httpPost('/api/admin/alliance/tiers', {})
export const saveAllianceTiers = (tiers) => httpPost('/api/admin/alliance/tiers/save', { tiers })
