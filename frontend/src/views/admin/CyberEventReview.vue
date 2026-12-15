<template>
  <BaseDialog :show="true" width="extra-wide" :title="`安全事件 CY-${id}`" :show-close-button="!busy" :close-on-escape="!busy" @close="emit('close')">
    <div class="space-y-4 break-words text-sm text-ink">
      <p v-if="notice" role="status" class="font-semibold text-primary-600">{{ notice }}</p>
      <p v-if="error" role="alert" class="text-danger-600">{{ error }}</p>
      <p v-if="!detail && !error">读取事件中…</p>
      <template v-if="detail && event">
        <header class="space-y-1 rounded-lg bg-gray-50 p-4 dark:bg-dark-700">
          <p class="font-semibold">{{ event.email }} #{{ event.user_id }} · 余额 {{ event.balance ?? '不可用' }} Credit</p>
          <p>{{ date(event.created_at) }} · {{ event.metadata.key_name }} {{ event.metadata.key_mask }} #{{ event.key_id }} · {{ restriction(event) }}</p>
          <p>{{ states[event.status] }} <span v-if="event.amount">{{ event.amount }} Credit</span>
            <span v-if="event.exemption"> · {{ exemptions[event.exemption] }}</span>
            <span v-if="event.handled_at"> · 管理员 #{{ event.handled_by }} · {{ date(event.handled_at) }}</span>
          </p>
        </header>
        <nav class="flex flex-wrap gap-2" aria-label="详情页签">
          <button v-for="label in tabs" :key="label" class="btn btn-sm" :class="tab === label ? 'btn-primary' : 'btn-secondary'" @click="tab = label">{{ label }}</button>
        </nav>
        <section class="max-h-[42vh] space-y-3 overflow-y-auto">
          <template v-if="tab === '会话内容'">
            <p>{{ !detail.evidence && event.evidence_state !== 'cleared' ? '取证失败' : proofs[event.evidence_state] }} · 仅显示可核实的上下文。最新输入不代表命中原因。</p>
            <template v-if="detail.evidence">
              <input v-model.trim="search" class="input" aria-label="搜索消息" placeholder="搜索脱敏消息" />
              <template v-for="(message, i) in detail.evidence.messages" :key="i">
                <details v-if="message.text.toLowerCase().includes(search.toLowerCase())" :open="i === detail.evidence.latest || message.text.length < 800 || !!search" class="rounded-lg border p-3" :class="i === detail.evidence.latest ? 'border-amber-500' : 'border-gray-200 dark:border-dark-600'">
                  <summary class="cursor-pointer font-medium">{{ i+1 }} · {{ message.role }} {{ i === detail.evidence.latest ? ' · 最新用户输入' : '' }}</summary>
                  <pre class="mt-2 whitespace-pre-wrap break-words font-mono text-xs">{{ message.text }}</pre>
                </details>
              </template>
            </template>
          </template>
          <template v-else-if="tab === '请求信息'">
            <p>{{ event.metadata.endpoint }} · {{ event.metadata.model }} · HTTP {{ event.metadata.http_status }}</p>
            <p>渠道 #{{ event.metadata.channel }} · 分组 #{{ event.metadata.group }} · 上游账号 #{{ event.metadata.account }}</p>
            <p>请求：{{ event.metadata.request }} · 上游请求：{{ event.metadata.upstream || '未提供' }}</p>
            <p>会话摘要：{{ event.metadata.session || '未提供' }}</p>
            <pre class="whitespace-pre-wrap">{{ detail.evidence?.error }}</pre>
          </template>
          <template v-else-if="tab === '历史事件'">
            <p>近 24 小时 {{ detail.history.day }} 次 · 近 7 天 {{ detail.history.week }} 次 · 近 30 天 {{ detail.history.month }} 次</p>
            <p v-for="r in detail.history.recent" :key="r.id">CY-{{ r.id }} · {{ date(r.created_at) }} · {{ states[r.status] }} {{ r.amount }}</p>
          </template>
          <template v-else>
            <p v-if="!detail.actions.length">暂无处置记录</p>
            <article v-for="a in detail.actions" :key="a.id">
              <p>{{ date(a.created_at) }} · 管理员 #{{ a.actor_id }} · {{ a.action === 'view' ? '查看证据' : decisions[a.action] }}</p>
              <p v-if="a.ledger_id">流水 #{{ a.ledger_id }} · 变动 {{ a.change }} Credit · 余额 {{ a.balance_after }}</p>
              <p>{{ a.reason }}</p>
            </article>
          </template>
        </section>
        <div v-if="!action" class="flex flex-wrap gap-2">
          <button v-for="choice in options" :key="choice" class="btn btn-secondary" :class="{ 'text-danger-600': choice === 'charge' }" @click="action = choice">{{ decisions[choice] }}</button>
        </div>
        <section v-else class="space-y-3 border-t pt-3">
          <h4 class="font-semibold">{{ decisions[action] }} · CY-{{ id }} · 用户 #{{ event.user_id }}</h4>
          <fieldset class="space-y-3" :disabled="busy || reviewing">
            <input v-if="action === 'charge'" v-model.trim="amount" class="input" inputmode="decimal" aria-label="扣除金额" placeholder="手填扣除金额 · Credit，最多 8 位小数" />
            <textarea v-model.trim="reason" class="input" aria-label="处置原因" placeholder="填写处置原因（仅管理员可见）" />
            <label v-if="money" class="flex gap-2"><input v-model="checked" type="checkbox" />已核实{{ action === 'charge' ? '会话证据' : '误判及原扣款流水' }}并确认本次处置</label>
          </fieldset>
          <p v-if="money" class="font-medium">当前 {{ event.balance }} · {{ action === 'charge' ? '扣除' : '原额退回' }} {{ delta || '—' }} · 预计余额 {{ preview ?? '—' }} Credit</p>
          <p v-if="action === 'charge' && amount && !preview" class="text-danger-600">金额格式错误或余额不足</p>
          <p v-if="reviewing" class="font-semibold text-amber-700">请再次核对事件编号、用户和金额，提交后立即记账。</p>
          <div class="flex gap-2">
            <button class="btn btn-secondary" :disabled="busy" @click="reset">取消</button>
            <button class="btn btn-primary" :disabled="busy || !reason || (money && (!checked || !preview))" @click="submit">{{ busy ? '提交中…' : money && !reviewing ? '下一步：核对金额' : `确认${decisions[action]}` }}</button>
          </div>
        </section>
      </template>
    </div>
  </BaseDialog>
</template>
<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { cyberAPI, states, decisions, proofs, type CyberDetail, type CyberEvent, type Decision } from '@/api/admin/cyberEvents'
const props = defineProps<{id: number; restriction: (e: CyberEvent) => string}>()
const emit = defineEmits<{ close: []; changed: [] }>()
const tabs = ['会话内容', '请求信息', '历史事件', '处置记录']
const exemptions = { general: '通用白名单', cyber: 'Cyber 白名单', both: '通用及 Cyber 白名单' }
const tab = ref(tabs[0])
const detail = ref<CyberDetail>()
const event = computed(() => detail.value?.event)
const search = ref('')
const action = ref<Decision>()
const amount = ref('')
const reason = ref('')
const checked = ref(false)
const reviewing = ref(false)
const busy = ref(false)
const notice = ref('')
const error = ref('')
const date = (value: string) => new Date(value).toLocaleString()
const options = computed(() => {
  const e = event.value
  const choices: Decision[] = []
  if (!e || e.status === 'record') return choices
  if (e.restriction === 'active' && e.suspended_until && Date.parse(e.suspended_until) > Date.now()) choices.push('release')
  if (e.status === 'pending') {
    choices.push('mistake', 'close')
    if (detail.value?.evidence && e.balance !== null) choices.push('charge')
  }
  if (e.status === 'charged') choices.push('refund')
  return choices
})
const money = computed(() => action.value === 'charge' || action.value === 'refund')
const delta = computed(() => action.value === 'refund' ? event.value?.amount : amount.value)
// Match the wallet's numeric(20,8); do not round money with JS floats.
function units(value: string) {
  const [whole, fraction = ''] = value.split('.')
  return BigInt(whole + fraction.padEnd(8, '0'))
}
const preview = computed(() => {
  const balance = event.value?.balance
  const value = delta.value
  if (!balance || !value || !/^(0|[1-9]\d{0,11})(\.\d{1,8})?$/.test(value)) return
  const change = units(value)
  const after = units(balance) + (action.value === 'refund' ? change : -change)
  if (change === 0n || (action.value === 'charge' && after < 0n)) return
  const digits = (after < 0n ? -after : after).toString().padStart(9,'0')
  return `${after < 0n ? '-' : ''}${digits.slice(0,-8)}.${digits.slice(-8)}`
})
function reset() {
  action.value = undefined
  reason.value = amount.value = ''
  checked.value = reviewing.value = false
  error.value = ''
}
async function refresh() {
  detail.value = undefined
  try {
    detail.value = await cyberAPI.detail(props.id)
  } catch (e) {
    error.value = `读取最新详情失败：${(e as Error).message}`
  }
}
async function submit() {
  if (busy.value || !action.value) return
  if (money.value && !reviewing.value) {
    reviewing.value = true
    return
  }
  busy.value = true
  notice.value = error.value = ''
  try {
    await cyberAPI.decide(props.id, { action: action.value, reason: reason.value, amount: amount.value, confirmed: reviewing.value && checked.value })
    notice.value = '处置已保存'
  } catch (e) {
    const failure = e as { status: number; message: string }
    if (failure.status !== 409) {
      error.value = failure.message
      reviewing.value = false
      busy.value = false
      return
    }
    notice.value = '处置未执行，事件状态已变化。以下为最新记录。'
  }
  reset()
  emit('changed')
  await refresh()
  busy.value = false
}
onMounted(refresh)
</script>
