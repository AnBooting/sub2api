import { apiClient } from '../client'

export interface CyberSettings {
  enabled: boolean
  persistent_key: boolean
  cache_turns: boolean
  allowlist: number[]
}
export const states = { pending: '待审核', closed: '确认未扣款', mistake: '已判误判', charged: '已扣款', refunded: '已退款', record: '仅记录 · 白名单' }
export const restrictions = { active: '暂停中', released: '已提前解除', expired: '已到期', none: '未暂停' }
export const proofs = { context: '请求上下文', current: '仅本轮输入', partial: '部分上下文', failed: '取证失败', cleared: '已清除' }
export const decisions = { charge: '扣除用户余额', refund: '误判并全额退款', close: '不扣款结案', mistake: '标记误判', release: '提前解除本次暂停' }
export type Decision = keyof typeof decisions
export interface CyberEvent {
  id: number
  user_id: number
  email: string | null
  key_id: number
  created_at: string
  suspended_until: string | null
  status: keyof typeof states
  evidence_state: keyof typeof proofs
  restriction: keyof typeof restrictions
  exemption: '' | 'general' | 'cyber' | 'both'
  handled_by: number | null
  handled_at: string | null
  amount: string | null
  metadata: {
    key_name: string; key_mask: string; request: string; upstream: string; session: string
    model: string; endpoint: string; channel: number; group: number | null; account: number; http_status: number
  }
}
export interface CyberList {
  items: CyberEvent[]
  total: number
  stats: { hits: number; people: number; paused: number; pending: number; charged: number }
}
export interface CyberDetail {
  event: CyberEvent & { balance: string | null }
  evidence?: { messages: {role: string; text: string}[]; latest: number; error?: string; partial: boolean }
  history: { day: number; week: number; month: number; recent: Pick<CyberEvent, 'id' | 'created_at' | 'status' | 'amount'>[] }
  actions: { id: number; created_at: string; actor_id: number; action: Decision | 'view'; reason: string; change: string | null; balance_after: string | null; ledger_id: number | null }[]
}
const path = '/admin/cyber-events'
export const cyberAPI = {
  settings: async () => (await apiClient.get<CyberSettings>(`${path}/settings`)).data,
  save: async ({enabled, cache_turns, allowlist}: CyberSettings) =>
    (await apiClient.put<CyberSettings>(`${path}/settings`, {enabled, cache_turns, allowlist})).data,
  list: async (params: Record<string, unknown>) => (await apiClient.get<CyberList>(path, {params})).data,
  detail: async (id: number) => (await apiClient.get<CyberDetail>(`${path}/${id}`)).data,
  decide: (id: number, data: {action: Decision; reason: string; amount: string; confirmed: boolean}) =>
    apiClient.post(`${path}/${id}/decision`, data)
}
