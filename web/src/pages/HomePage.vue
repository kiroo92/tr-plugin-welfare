<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { TrButton, TrDialog, TrEmpty, TrInput, TrSkeleton, useHost, useMessages } from '@tokenflux/tokenrouter-plugin-sdk'
import AnimatedNumber from '../components/AnimatedNumber.vue'
import WelfareIcon from '../components/WelfareIcon.vue'
import { messages } from '../messages'
import { errorCode, remember, restore, storageKey, terminalFailure } from '../api'
import { applyReceipt, calendarCells, shiftMonth } from '../calendar'
import { decimal, money as formatMoney, units } from '../money'
import { useWelfareMotion } from '../useWelfareMotion'
import type { Action, CheckinCalendar, Event, HistoryPage, PendingRequest, WelfareStatus } from '../api'

const host = useHost()
const t = useMessages(messages)
const money = (value: string) => formatMoney(value, host.site.balanceUnitSymbol || '$')
const root = ref<HTMLElement | null>(null)
const motion = useWelfareMotion(root)
const controller = new AbortController()
const key = storageKey(host.pluginId, host.user.value?.id || 0)
const pending = ref(restore(key))
const status = ref<WelfareStatus | null>(null)
const loading = ref(true)
const busy = ref(false)
const activeAction = ref<Action | null>(null)
const failure = ref('')
const readFailure = ref(false)
const refreshFailed = ref(false)

const selectedMonth = ref('')
const pastCalendar = ref<CheckinCalendar | null>(null)
const calendarLoading = ref(false)
const calendarFailure = ref(false)
let statusRequest: AbortController | null = null
let calendarRequest: AbortController | null = null

const exchangeOpen = ref(false)
const exchangeInput = ref('')
const walletBalance = ref<string | null>(null)
const walletLoading = ref(false)
const walletFailure = ref('')
const recordsOpen = ref(false)
const records = ref<Event[]>([])
const recordBefore = ref(0)
const recordTotal = ref(0)
const recordsLoading = ref(false)
const recordsFailure = ref(false)

const currentMonth = computed(() => status.value?.day.slice(0, 7) || '')
const displayedMonth = computed(() => selectedMonth.value || currentMonth.value)
const calendar = computed(() => selectedMonth.value ? pastCalendar.value : status.value?.calendar)
const cells = computed(() => displayedMonth.value ? calendarCells(displayedMonth.value, status.value?.day || '', calendar.value?.days || []) : [])
const monthTitle = computed(() => displayedMonth.value ? new Intl.DateTimeFormat(host.locale.value, {
 year: 'numeric', month: 'long', timeZone: 'UTC',
}).format(new Date(displayedMonth.value + '-01T00:00:00Z')) : '')
const weekdays = computed(() => {
 const formatter = new Intl.DateTimeFormat(host.locale.value, { weekday: 'short', timeZone: 'UTC' })
 return Array.from({ length: 7 }, (_, index) => formatter.format(new Date(Date.UTC(2024, 0, index + 1))))
})
const milestones = computed(() => status.value?.rules.milestones || [])
const readyCount = computed(() => milestones.value.filter(tier => tier.state === 'claimable').length)
const claimingDays = ref<number | null>(null)
const milestoneTarget = computed(() => milestones.value.at(-1)?.days || 1)
const canExchange = computed(() => {
 const value = status.value
 return !!value && value.rules.enabled && value.rules.exchange_enabled && !value.pending_exchange && units(value.balance) > 0n
})
const canCheckin = computed(() => status.value?.eligibility === 'eligible')
const checkinHint = computed(() => {
 const value = status.value
 if (!value) return ''
 switch (value.eligibility) {
  case 'signed': return value.last_reward ? t('checkinReceived', { amount: money(value.last_reward.amount) }) : t('checked')
  case 'eligible': return t('dailyRandomRange', { min: money(value.rules.random_min), max: money(value.rules.random_max) })
  case 'recharge_required': return t('rechargeHint')
  case 'unavailable': return t('rechargeUnavailable')
  default: return t('checkinPaused')
 }
})
const exchangeError = computed(() => {
 const value = status.value
 if (!value || !exchangeInput.value.trim()) return ''
 let amount: bigint
 try { amount = units(exchangeInput.value) } catch { return t('amountFormat') }
 if (amount <= 0n) return t('amountPositive')
 if (amount > units(value.balance)) return t('amountBalance', { amount: money(value.balance) })
 if (amount > units('9999999.99999999')) return t('error_EXCHANGE_ABOVE_HOST_MAXIMUM')
 if (amount < units(value.rules.exchange_min)) return t('error_EXCHANGE_BELOW_MINIMUM')
 if (units(value.rules.exchange_max) > 0n && amount > units(value.rules.exchange_max)) return t('error_EXCHANGE_ABOVE_MAXIMUM')
 if (units(value.rules.exchange_daily_limit) > 0n && amount + units(value.exchange_today) > units(value.rules.exchange_daily_limit)) return t('error_EXCHANGE_DAILY_LIMIT')
 return ''
})
const exchangeValid = computed(() => !!status.value && !!exchangeInput.value.trim() && !exchangeError.value && !status.value.pending_exchange && status.value.rules.enabled && status.value.rules.exchange_enabled)
const exchangeAmount = computed(() => exchangeValid.value ? units(exchangeInput.value) : 0n)

function localizedError(error: unknown): string {
 const code = errorCode(error)
 const translated = t('error_' + code)
 return translated === 'error_' + code ? t('actionFailed', { code }) : translated
}

function formatDate(value: string): string {
 return new Date(value).toLocaleString(host.locale.value, { timeZone: 'Asia/Shanghai', hour12: false })
}

async function loadStatus(): Promise<void> {
 statusRequest?.abort()
 const request = new AbortController()
 statusRequest = request
 readFailure.value = false
 try {
  const value = await host.request<WelfareStatus>('GET', '/status', { signal: request.signal })
  if (!request.signal.aborted) status.value = value
 } catch {
  if (!request.signal.aborted) readFailure.value = true
 } finally {
  if (statusRequest === request) loading.value = false
 }
}

async function showMonth(month: string): Promise<void> {
 if (!month || month > currentMonth.value) return
 calendarRequest?.abort()
 selectedMonth.value = month === currentMonth.value ? '' : month
 pastCalendar.value = null
 calendarFailure.value = false
 calendarLoading.value = !!selectedMonth.value
 if (!selectedMonth.value) return
 const request = new AbortController()
 calendarRequest = request
 try {
  const value = await host.request<CheckinCalendar>('GET', '/calendar', { query: { month }, signal: request.signal })
  if (!request.signal.aborted) pastCalendar.value = value
 } catch {
  if (!request.signal.aborted) calendarFailure.value = true
 } finally {
  if (!request.signal.aborted) calendarLoading.value = false
 }
}

async function run(action?: Action, days?: number): Promise<void> {
 if (busy.value || !status.value || (pending.value && action)) return
 if (!pending.value) {
  if (!action || (action === 'checkin' && !canCheckin.value) || (action === 'exchange' && !exchangeValid.value)) return
  const body: PendingRequest['body'] = { sequence: status.value.next_sequence, request_id: crypto.randomUUID() }
  if (action === 'checkin') body.day = status.value.day
  else if (action === 'claim') {
   if (!milestones.value.some(tier => tier.days === days && tier.state === 'claimable')) return
   body.milestone_days = days
   body.month = status.value.calendar.month
  } else body.amount = exchangeInput.value
  pending.value = { action, body }
  remember(key, pending.value)
 }

 const request = pending.value
 statusRequest?.abort()
 busy.value = true
 activeAction.value = request.action
 claimingDays.value = request.body.milestone_days ?? null
 failure.value = ''
 try {
  const response = await host.request<{ operation: Event }>('POST', '/' + request.action, { body: request.body, signal: controller.signal })
  if (controller.signal.aborted) return
  const event = response.operation
  pending.value = null
  remember(key, null)
  applyReceipt(status.value, event)
  let animation: Promise<void> | undefined
  if (event.type === 'checkin') {
   await showMonth(currentMonth.value)
   await nextTick()
   if (!controller.signal.aborted) {
    if (units(event.amount) > 0n) {
     motion.pop(root.value?.querySelector<HTMLElement>('.wf-date.is-today') || null)
     animation = motion.celebrate(root.value?.querySelector<HTMLElement>('[data-checkin-action]') || null, '+' + money(event.amount), false)
    }
    const hint = event.unlocked_bonus ? ' ' + t('milestoneUnlocked', { days: event.monthly_day! }) : ''
    host.toast.success(t('checkinReceived', { amount: money(event.amount) }) + hint)
   }
  } else if (event.type === 'claim') {
   await nextTick()
   if (controller.signal.aborted) return
   const anchor = root.value?.querySelector<HTMLElement>(`[data-milestone="${event.milestone_days}"]`) || null
   animation = motion.celebrate(anchor, '+' + money(event.amount), true)
   host.toast.success(t('milestoneReceived', { days: event.milestone_days!, amount: money(event.amount) }))
  } else {
   exchangeOpen.value = false
   if (event.status === 'completed') {
    host.toast.success(t('exchangeSuccess', { amount: money(decimal(-units(event.amount))) }))
    await refreshAccount()
   }
  }
  if (!controller.signal.aborted) await Promise.all([loadStatus(), animation])
 } catch (error) {
  if (controller.signal.aborted) return
  if (!pending.value) {
   failure.value = t('displayFailure')
   await loadStatus()
  } else {
   failure.value = localizedError(error)
   if (terminalFailure(error)) { pending.value = null; remember(key, null); await loadStatus() }
  }
 } finally {
  busy.value = false
  activeAction.value = null
  claimingDays.value = null
 }
}

async function refreshAccount(): Promise<void> {
 try { await host.refreshAccount(); refreshFailed.value = false }
 catch { refreshFailed.value = true }
}
async function loadWallet(): Promise<void> {
 walletLoading.value = true
 walletFailure.value = ''
 walletBalance.value = null
 try {
  const value = await host.request<{ balance: string }>('GET', '/wallet', { signal: controller.signal })
  if (!controller.signal.aborted) { units(value.balance); walletBalance.value = value.balance }
 } catch { if (!controller.signal.aborted) walletFailure.value = t('walletReadFailed') }
 finally { walletLoading.value = false }
}
function openExchange(): void {
 if (!status.value) return
 exchangeInput.value = status.value.balance
 exchangeOpen.value = true
 void loadWallet()
}

async function openRecords(): Promise<void> {
 recordsOpen.value = true
 if (recordsLoading.value) return
 records.value = []
 recordBefore.value = 0
 recordTotal.value = 0
 await loadRecords()
}

async function loadRecords(): Promise<void> {
 if (recordsLoading.value) return
 recordsLoading.value = true
 recordsFailure.value = false
 try {
  const response = await host.request<HistoryPage>('GET', '/records', {
   query: recordBefore.value ? { before: String(recordBefore.value) } : {},
   signal: controller.signal,
  })
  if (controller.signal.aborted) return
  records.value.push(...response.rows)
  recordBefore.value = response.next_before
  recordTotal.value = response.total
 } catch {
  if (!controller.signal.aborted) recordsFailure.value = true
 } finally {
  recordsLoading.value = false
 }
}

function onVisible(): void {
 if (document.visibilityState === 'visible' && !busy.value) void loadStatus()
}
onMounted(() => { void loadStatus(); document.addEventListener('visibilitychange', onVisible) })
onBeforeUnmount(() => {
 controller.abort()
 statusRequest?.abort()
 calendarRequest?.abort()
 document.removeEventListener('visibilitychange', onVisible)
})
</script>

<template>
 <section ref="root" class="wf welfare-page welfare-home" :data-wf-theme="host.theme.value">
  <header class="wf-heading">
   <div><h1>{{ t('checkin') }}</h1><p>{{ t('dayNote') }}</p></div>
   <div class="wf-toolbar">
    <TrButton variant="secondary" size="sm" @click="openRecords"><WelfareIcon name="list" />{{ t('records') }}</TrButton>
    <TrButton variant="ghost" size="sm" :aria-label="t('refresh')" :title="t('refresh')" :disabled="busy" @click="loadStatus"><WelfareIcon name="refresh" /></TrButton>
   </div>
  </header>

  <TrSkeleton v-if="loading" />
  <div v-if="readFailure" class="welfare-alert" role="alert">{{ t('failed') }} <TrButton variant="secondary" size="sm" @click="loadStatus">{{ t('retry') }}</TrButton></div>
  <p v-if="failure" class="welfare-alert" role="alert">{{ failure }}</p>
  <div v-if="pending && !busy" class="welfare-notice" role="status"><p>{{ t('pendingAction') }}</p><TrButton @click="run()">{{ t('retryAction') }}</TrButton></div>
  <div v-if="refreshFailed" class="welfare-notice"><p>{{ t('accountRefreshFailed') }}</p><TrButton variant="secondary" @click="refreshAccount">{{ t('refreshAccount') }}</TrButton></div>

  <template v-if="status">
   <p v-if="status.rules.notice" class="welfare-notice">{{ status.rules.notice }}</p>
   <div v-if="status.pending_exchange" class="welfare-notice" role="status"><p>{{ t('pendingExchange', { amount: money(status.pending_exchange.amount) }) }}</p><p v-if="status.pending_exchange.error === 'WALLET_LIMIT_EXCEEDED'">{{ t('walletLimit') }}</p></div>

   <div class="wf-layout">
    <section class="wf-calendar" :aria-label="t('calendar')">
     <header class="wf-calendar-head">
      <h2 aria-live="polite">{{ monthTitle }}</h2>
      <nav class="wf-month-nav" :aria-label="t('calendar')">
       <TrButton variant="ghost" size="sm" :aria-label="t('previousMonth')" :disabled="displayedMonth <= '0001-01'" @click="showMonth(shiftMonth(displayedMonth, -1))"><WelfareIcon name="chevron-left" /></TrButton>
       <TrButton v-if="selectedMonth" variant="secondary" size="sm" @click="showMonth(currentMonth)">{{ t('currentMonth') }}</TrButton>
       <span v-else class="wf-month-current">{{ t('currentMonth') }}</span>
       <TrButton variant="ghost" size="sm" :aria-label="t('nextMonth')" :disabled="!selectedMonth" @click="showMonth(shiftMonth(displayedMonth, 1))"><WelfareIcon name="chevron-right" /></TrButton>
      </nav>
     </header>
     <div class="wf-week" aria-hidden="true"><span v-for="(weekday, index) in weekdays" :key="index">{{ weekday }}</span></div>
     <ol class="wf-month" :aria-busy="calendarLoading">
      <li v-for="(cell, index) in cells" :key="cell?.date || index" class="wf-date"
       :class="{ 'is-empty': !cell, 'is-today': cell?.today, 'is-future': cell?.future, 'is-signed': !!cell?.reward }"
       :aria-hidden="cell ? undefined : true" :aria-current="cell?.today ? 'date' : undefined">
       <template v-if="cell">
        <time :datetime="cell.date">{{ cell.day }}</time>
        <span v-if="cell.reward" class="wf-date-reward" :title="money(cell.reward.amount)"><WelfareIcon name="check" /><span>+{{ money(cell.reward.amount) }}</span></span>
       </template>
      </li>
     </ol>
     <p v-if="calendarLoading" class="welfare-muted" role="status">{{ t('loading') }}</p>
     <p v-if="calendarFailure" class="welfare-alert" role="alert">{{ t('failed') }} <TrButton variant="secondary" size="sm" @click="showMonth(displayedMonth)">{{ t('retry') }}</TrButton></p>
     <dl v-if="calendar" class="wf-month-summary">
      <div><dt>{{ t('monthSigned') }}</dt><dd>{{ t('daysCount', { count: calendar.days.length }) }}</dd></div>
      <div><dt>{{ t('monthEarned') }}</dt><dd>{{ money(calendar.reward) }}</dd><small v-if="units(calendar.claimed_bonus) > 0n">{{ t('milestoneTotal', { amount: money(calendar.claimed_bonus) }) }}</small></div>
      <div><dt>{{ t('lifetimeWelfare') }}</dt><dd>{{ money(status.total_welfare) }}</dd></div>
     </dl>
    </section>

    <aside class="wf-sidebar">
     <section class="wf-claim" :class="{ 'is-done': status.checked_in }" data-checkin-action>
      <div class="wf-claim-icon"><WelfareIcon :name="status.checked_in ? 'calendar-check' : 'calendar'" /></div>
      <div><h2>{{ status.checked_in ? t('checked') : t('todayCheckin') }}</h2><p aria-live="polite">{{ checkinHint }}</p></div>
      <a v-if="status.eligibility === 'recharge_required'" class="wf-purchase" href="/purchase">{{ t('rechargeAction') }}</a>
      <TrButton v-else-if="status.eligibility === 'unavailable'" variant="secondary" :disabled="busy" @click="loadStatus">{{ t('retry') }}</TrButton>
      <TrButton v-else-if="canCheckin" :disabled="busy || !!pending" :loading="busy && activeAction === 'checkin'" @click="run('checkin')">
       {{ t('claim') }}
      </TrButton>
     </section>
     <section v-if="milestones.length" class="wf-milestones" aria-labelledby="wf-milestone-heading">
      <header>
       <h2 id="wf-milestone-heading">{{ t('monthlyRewards') }}</h2>
       <span v-if="readyCount" class="wf-ready" role="status">{{ t('milestoneReady', { count: readyCount }) }}</span>
      </header>
      <div class="wf-progress-line">
       <progress :value="Math.min(status.calendar.monthly_days, milestoneTarget)" :max="milestoneTarget" :aria-label="t('monthlyRewards')" />
       <span>{{ t('milestoneProgress', { count: status.calendar.monthly_days }) }}</span>
      </div>
      <ul>
       <li v-for="tier in milestones" :key="tier.days" :data-milestone="tier.days" :data-state="tier.state">
        <span class="wf-tier-icon"><WelfareIcon :name="tier.state === 'claimed' ? 'check-circle' : tier.state === 'claimable' ? 'gift' : 'lock'" /></span>
        <div class="wf-tier-value">
         <span>{{ t('daysCount', { count: tier.days }) }}</span>
         <strong>+{{ money(tier.amount) }}</strong>
        </div>
        <TrButton v-if="tier.state === 'claimable'" class="wf-collect" size="sm"
         :aria-label="t('milestoneAction', { days: tier.days, amount: money(tier.amount) })"
         :disabled="busy || !!pending" :loading="busy && claimingDays === tier.days"
         @click="run('claim', tier.days)">{{ t('milestoneClaim') }}</TrButton>
        <span v-else class="wf-tier-state">{{ tier.state === 'claimed' ? t('milestonePaid') : tier.state === 'paused' ? t('milestonePaused') : t('daysRemaining', { count: tier.days - status.calendar.monthly_days }) }}</span>
       </li>
      </ul>
      <p class="wf-deadline"><WelfareIcon name="clock" />{{ t('milestoneDeadline') }}</p>
      <p v-if="status.calendar.monthly_days < status.calendar.days.length" class="welfare-muted">{{ t('legacyCalendarHint') }}</p>
     </section>
     <section class="wf-wallet">
      <div><h2><WelfareIcon name="wallet" />{{ t('balance') }}</h2><strong><AnimatedNumber :value="status.balance" :symbol="host.site.balanceUnitSymbol || '$'" amount /></strong></div>
      <TrButton variant="secondary" size="sm" :disabled="busy || !!pending || !canExchange" @click="openExchange">{{ t('exchange') }}</TrButton>
     </section>
    </aside>
   </div>
  </template>

  <TrDialog v-model:open="exchangeOpen" :title="t('exchangeTitle')" width="sm"><div v-if="status" class="wf-dialog"><div class="wf-ex-avail"><span>{{ t('balance') }}</span><strong><AnimatedNumber :value="status.balance" :symbol="host.site.balanceUnitSymbol || '$'" amount /></strong></div><label class="wf-field"><span class="wf-field-label">{{ t('amount') }}</span><span class="wf-input-wrap"><span class="wf-input-prefix" aria-hidden="true">{{ host.site.balanceUnitSymbol || '$' }}</span><TrInput v-model="exchangeInput" placeholder="0.00" :disabled="busy || !!pending" /><TrButton variant="ghost" size="sm" :disabled="busy || !!pending" @click="exchangeInput = status.balance">{{ t('allBalance') }}</TrButton></span></label><div class="wf-quick"><TrButton v-for="amount in ['1', '5', '10']" :key="amount" variant="secondary" size="sm" :disabled="busy || !!pending || units(amount) > units(status.balance)" @click="exchangeInput = amount">{{ money(amount) }}</TrButton></div><p class="wf-field-error" role="alert">{{ exchangeError }}</p><div class="wf-ex-preview"><div><span>{{ t('balance') }}</span><span>{{ money(status.balance) }} → {{ money(decimal(units(status.balance) - exchangeAmount)) }}</span></div><div><span>{{ t('accountBalance') }}</span><span v-if="walletBalance !== null">{{ money(walletBalance) }} → {{ money(decimal(units(walletBalance) + exchangeAmount)) }}</span><span v-else>{{ walletLoading ? t('loading') : '—' }}</span></div></div><p v-if="walletFailure" class="wf-field-error" role="status">{{ walletFailure }} <TrButton variant="ghost" size="sm" :disabled="walletLoading" @click="loadWallet">{{ t('retry') }}</TrButton></p><p class="wf-dialog-note">{{ t('exchangeMinimum', { min: money(status.rules.exchange_min), max: units(status.rules.exchange_max) ? money(status.rules.exchange_max) : t('noLimit'), daily: units(status.rules.exchange_daily_limit) ? money(status.rules.exchange_daily_limit) : t('noLimit') }) }}</p><p class="wf-dialog-note">{{ t('exchangeHint') }}</p></div><template #footer><div class="wf-dialog-actions"><TrButton variant="secondary" :disabled="busy" @click="exchangeOpen = false">{{ t('cancel') }}</TrButton><TrButton :loading="busy && activeAction === 'exchange'" :disabled="!exchangeValid || busy || !!pending" @click="run('exchange')">{{ exchangeValid ? t('confirmAmount', { amount: money(exchangeInput) }) : t('confirmExchange') }}</TrButton></div></template></TrDialog>
  <TrDialog v-model:open="recordsOpen" :title="t('records')" width="lg">
   <div class="wf-dialog">
    <p v-if="records.length" class="welfare-muted">{{ t('historyCount', { count: recordTotal }) }}</p>
    <TrSkeleton v-if="recordsLoading && !records.length" />
    <TrEmpty v-else-if="!records.length && !recordsFailure" :title="t('recordsEmpty')" />
    <ol class="wf-rec-list">
     <li v-for="row in records" :key="row.sequence" class="wf-rec">
      <div><strong>{{ t('type_' + row.type, { days: row.milestone_days ?? 0 }) }}</strong><p class="welfare-muted">{{ formatDate(row.at) }}<template v-if="row.status !== 'completed'"> · {{ t('pending') }}</template></p></div>
      <div class="wf-rec-amt"><strong :class="{ 'is-pos': units(row.amount) > 0n }">{{ units(row.amount) > 0n ? '+' : '' }}{{ money(row.amount) }}</strong></div>
     </li>
    </ol>
    <p v-if="recordsFailure" class="welfare-alert" role="alert">{{ t('failed') }}</p>
    <TrButton v-if="recordBefore || recordsFailure" variant="secondary" :loading="recordsLoading" @click="loadRecords">{{ recordsFailure ? t('retry') : t('more') }}</TrButton>
   </div>
   <template #footer><div class="wf-dialog-actions"><TrButton variant="secondary" @click="recordsOpen = false">{{ t('close') }}</TrButton></div></template>
  </TrDialog>
 </section>
</template>
