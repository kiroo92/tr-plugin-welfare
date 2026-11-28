<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { TrButton, TrCard, TrDialog, TrEmpty, TrInput, TrSkeleton, useHost, useMessages } from '@tokenflux/tokenrouter-plugin-sdk'
import AnimatedNumber from '../components/AnimatedNumber.vue'
import WelfareIcon from '../components/WelfareIcon.vue'
import { messages } from '../messages'
import { errorCode, remember, restore, storageKey, terminalFailure } from '../api'
import { decimal, money, units } from '../money'
import { bestPrize, chanceRemainder, prizeSummary, progress } from '../presentation'
import { useWelfareMotion } from '../useWelfareMotion'
import type { Action, Event, HistoryPage, PendingRequest, Prize, RankPage, WelfareStatus } from '../api'

const host = useHost()
const t = useMessages(messages)
const root = ref<HTMLElement | null>(null)
const motion = useWelfareMotion(root)
const controller = new AbortController()
const key = storageKey(host.pluginId, host.user.value?.id || 0)
const restored = restore(key)
const pending = ref<PendingRequest | null>(restored?.action === 'grant' ? null : restored)
const status = ref<WelfareStatus | null>(null)
const loading = ref(true)
const busy = ref(false)
const activeAction = ref<Action | null>(null)
const failure = ref('')
const readFailure = ref('')
const refreshFailed = ref(false)
const drawMode = ref(1)
const rulesOpen = ref(false)
const exchangeOpen = ref(false)
const recordsOpen = ref(false)
const resultsOpen = ref(false)
const lastResult = ref<Event | null>(null)
const singleResult = ref<Event | null>(null)
const exchangeInput = ref('')
const walletBalance = ref<string | null>(null)
const walletLoading = ref(false)
const walletFailure = ref('')
const records = ref<Event[]>([])
const recordBefore = ref(0)
const recordTotal = ref(0)
const recordFilter = ref('all')
const recordsLoading = ref(false)
const recordsFailure = ref('')
let recordRequest: AbortController | null = null
let recentRequest: AbortController | null = null
const recent = ref<Prize[]>([])
const recentLoading = ref(false)
const recentFailure = ref(false)
const recentBefore = ref(0)
let recentSequence = -1
const welfareScope = ref('month')
const luckyScope = ref('today')
const welfareBoard = ref<RankPage | null>(null)
const luckyBoard = ref<RankPage | null>(null)
const boardFailure = ref('')
const litSlot = ref<number | null>(null)
const dayNumbers = Array.from({ length: 30 }, (_, index) => index + 1)

const done = computed(() => {
 const value = status.value
 if (!value?.streak) return 0
 return value.checked_in ? (value.streak - 1) % 30 + 1 : value.streak % 30
})
const todaySlot = computed(() => status.value?.checked_in ? done.value : done.value + 1)
const round = computed(() => Math.floor(Math.max(0, (status.value?.streak || 0) - (status.value?.checked_in ? 1 : 0)) / 30) + 1)
const broken = computed(() => !!status.value?.last_checkin && !status.value.streak && status.value.last_checkin < status.value.day)
const checkinMeters = computed(() => {
 const value = status.value
 if (!value) return []
 return [
  { label: 'balanceSpent', spent: value.spent, threshold: value.rules.threshold, enabled: value.rules.checkin_balance_enabled },
  { label: 'subscriptionSpent', spent: value.subscription_spent, threshold: value.rules.subscription_threshold, enabled: value.rules.checkin_subscription_enabled },
 ].filter(channel => channel.enabled).map(channel => {
  const difference = units(channel.threshold) - units(channel.spent)
  return {
   ...channel, met: difference <= 0n, progress: progress(channel.spent, channel.threshold),
   remaining: decimal(difference > 0n ? difference : 0n),
  }
 })
})
const checkinOpen = computed(() => !!status.value?.rules.enabled && status.value.rules.checkin_enabled && checkinMeters.value.length > 0)
const checkinHint = computed(() => {
 if (!checkinOpen.value) return t('checkinPaused')
 return t(checkinMeters.value.length > 1 ? 'checkinEither' : 'checkinOne')
})
const capped = computed(() => !!status.value?.rules.cap_enabled && status.value.earned_today >= status.value.rules.cap)
const chanceProgress = computed(() => status.value ? capped.value ? 100 : progress(decimal(units(status.value.spent) % units(status.value.rules.chance_step)), status.value.rules.chance_step) : 0)
const nextChance = computed(() => status.value ? chanceRemainder(status.value.spent, status.value.rules.chance_step) : '0')
const nextBonus = computed(() => [7, 15, 30].find(day => day > done.value && units(bonus(day)) > 0n))
const milestoneDays = computed(() => [7, 15, 30].filter(day => units(bonus(day)) > 0n).join(' / '))
const streakHint = computed(() => broken.value ? t('brokenShort') : done.value === 30 ? t('roundComplete') : nextBonus.value ? t('nextBonus', { days: nextBonus.value - done.value, amount: money(bonus(nextBonus.value)) }) : t('cycleNote'))
const earnedText = computed(() => !status.value ? '' : status.value.rules.cap_enabled ? t('earnedCapped', { count: status.value.earned_today, cap: status.value.rules.cap }) : t('earned', { count: status.value.earned_today }) + ' · ' + t('unlimited'))
const topPrize = computed(() => bestPrize(status.value?.rules.prizes || []))
const resultBest = computed(() => bestPrize(lastResult.value?.results || []))
const resultCount = computed(() => lastResult.value?.results?.length || 1)
const checkinNote = computed(() => {
 const value = status.value
 if (!value) return ''
 if (value.checked_in) {
  const reward = value.last_reward
  return reward ? t('todayReward', { base: money(reward.base || decimal(units(reward.amount) - units(reward.bonus || '0'))), bonus: units(reward.bonus || '0') > 0n ? ' + ' + t('streakReward', { amount: money(reward.bonus!) }) : '', first: reward.first ? t('firstRewardTag') : '' }) : t('tomorrowCheckin')
 }
 const base = value.first_eligible ? t('firstRewardLabel', { amount: money(value.rules.first_reward) }) : t('randomRewardLabel', { min: money(value.rules.random_min), max: money(value.rules.random_max) })
 return t('todayAvailable', { base, bonus: units(bonus(todaySlot.value)) > 0n ? ' + ' + t('streakReward', { amount: money(bonus(todaySlot.value)) }) : '' })
})
const checkinLabel = computed(() => {
 if (status.value?.checked_in) return t('checked')
 if (!checkinOpen.value) return t('checkinPaused')
 if (!status.value?.checkin_qualified) return t('spendToCheckin')
 const reward = bonus(todaySlot.value)
 return units(reward) > 0n ? t('claimWithBonus', { amount: money(reward) }) : t('claim')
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
const boards = computed(() => [
 { kind: 'welfare', icon: 'trophy', title: 'welfareRank', hint: 'rankWelfareHint', page: welfareBoard.value, scope: welfareScope.value, options: ['month', 'all'], mine: welfareScope.value === 'month' ? status.value?.month_welfare : status.value?.total_welfare },
 { kind: 'lucky', icon: 'dice', title: 'luckyRank', hint: 'rankLuckyHint', page: luckyBoard.value, scope: luckyScope.value, options: ['today', 'month'], mine: luckyScope.value === 'today' ? status.value?.day_win : status.value?.month_win },
])

function bonus(day: number): string {
 const rules = status.value?.rules
 return rules ? ({ 7: rules.bonus7, 15: rules.bonus15, 30: rules.bonus30 }[day] || '0') : '0'
}
function localizedError(error: unknown): string {
 const code = errorCode(error)
 const translated = t('error_' + code)
 return translated === 'error_' + code ? t('actionFailed', { code }) : translated
}
function formatDate(value: string): string {
 return new Date(value).toLocaleString(host.locale.value, { timeZone: 'Asia/Shanghai', hour12: false })
}
function recordIcon(type: string): string { return ({ checkin: 'calendar-check', draw: 'ticket', exchange: 'exchange', chance: 'plus', grant: 'gift' }[type] || 'list') }
function recordTitle(row: Event): string {
 if (row.type === 'draw') return row.results?.length === 1 ? t('single') + ' · ' + row.results[0]!.name : t('batchResult', { count: row.results?.length || 0 })
 return t('type_' + row.type) + (row.first ? ' · ' + t('firstRewardTag') : '')
}
function prizeNode(slot: number): HTMLElement | null { return root.value?.querySelector<HTMLElement>('[data-prize-slot="' + slot + '"]') || null }
async function marquee(target: Prize | null, quick: boolean): Promise<void> {
 const slots = status.value?.rules.prizes.map(prize => prize.slot) || []
 if (!target || !slots.includes(target.slot)) { litSlot.value = null; return }
 if (motion.reduced.value) { litSlot.value = target.slot; return }
 const start = Math.max(0, (slots.indexOf(litSlot.value ?? -1) + 1) % slots.length)
 const steps = (quick ? 1 : 2) * slots.length + (slots.indexOf(target.slot) - start + slots.length) % slots.length
 for (let step = 0; step <= steps; step++) {
  if (controller.signal.aborted) return
  litSlot.value = slots[(start + step) % slots.length]!
  if (step < steps) await motion.wait(60 + (step / steps) ** 3 * (quick ? 200 : 340))
 }
}
async function loadStatus(): Promise<void> {
 readFailure.value = ''
 try {
  const value = await host.request<WelfareStatus>('GET', '/status', { signal: controller.signal })
  if (controller.signal.aborted) return
  status.value = value
  if (value.chances < drawMode.value) drawMode.value = [10, 5, 1].find(count => count <= value.chances) || 1
 } catch { if (!controller.signal.aborted) readFailure.value = t('failed') }
 finally { loading.value = false }
}
async function loadBoards(): Promise<void> {
 boardFailure.value = ''
 const welfare = welfareScope.value
 const lucky = luckyScope.value
 try {
  const [first, second] = await Promise.all([
   host.request<RankPage>('GET', '/leaderboard', { query: { board: 'welfare', scope: welfare }, signal: controller.signal }),
   host.request<RankPage>('GET', '/leaderboard', { query: { board: 'lucky', scope: lucky }, signal: controller.signal }),
  ])
  if (controller.signal.aborted) return
  if (welfareScope.value === welfare) welfareBoard.value = first
  if (luckyScope.value === lucky) luckyBoard.value = second
 } catch { if (!controller.signal.aborted) boardFailure.value = t('failed') }
}
async function loadRecent(more = false): Promise<void> {
 const sequence = status.value?.next_sequence || 0
 if (!more && recentSequence === sequence && !recentFailure.value) return
 more = more && recentSequence === sequence
 recentRequest?.abort()
 const request = new AbortController()
 recentRequest = request
 recentLoading.value = true
 recentFailure.value = false
 try {
  const page = await host.request<HistoryPage>('GET', '/records', { query: { filter: 'draw', limit: '10', ...(more && recentBefore.value ? { before: String(recentBefore.value) } : {}) }, signal: request.signal })
  if (request.signal.aborted) return
  const outcomes = page.rows.flatMap(row => [...(row.results || [])].reverse())
  recent.value = (more ? [...recent.value, ...outcomes] : outcomes).slice(0, 10)
  recentBefore.value = recent.value.length < 10 ? page.next_before : 0
  recentSequence = sequence
 } catch { if (!request.signal.aborted) recentFailure.value = true }
 finally { if (!request.signal.aborted) recentLoading.value = false }
}
async function chooseBoard(kind: string, scope: string): Promise<void> {
 if (kind === 'welfare') welfareScope.value = scope
 else luckyScope.value = scope
 await loadBoards()
}
async function refresh(): Promise<void> {
 await loadStatus()
 if (!controller.signal.aborted) await Promise.all([loadBoards(), loadRecent()])
}
async function run(action?: Action): Promise<void> {
 if (busy.value || !status.value) return
 if (!pending.value) {
  if (!action || action === 'grant') return
  const body: PendingRequest['body'] = { sequence: status.value.next_sequence, request_id: crypto.randomUUID() }
  if (action === 'checkin') body.day = status.value.day
  if (action === 'draw') body.count = drawMode.value
  if (action === 'exchange') { if (!exchangeValid.value) return; body.amount = exchangeInput.value }
  pending.value = { action, body }
  remember(key, pending.value)
 }
 const request = pending.value
 busy.value = true
 activeAction.value = request.action
 failure.value = ''
 if (request.action === 'draw') { singleResult.value = null; resultsOpen.value = false }
 let event: Event
 try {
  const response = await host.request<{ operation: Event }>('POST', '/' + request.action, { body: request.body, signal: controller.signal })
  if (controller.signal.aborted) return
  event = response.operation
  pending.value = null
  remember(key, null)
 } catch (error) {
  if (controller.signal.aborted) return
  failure.value = localizedError(error)
  if (terminalFailure(error)) { pending.value = null; remember(key, null); await loadStatus() }
  busy.value = false
  activeAction.value = null
  return
 }
 try {
  if (event.type === 'draw') await marquee(bestPrize(event.results || []), (event.results?.length || 0) > 1)
  if (controller.signal.aborted) return
  if (status.value) {
   status.value.balance = event.balance_after
   status.value.chances = event.chances_after
   status.value.next_sequence = event.sequence + 1
   if (event.type === 'checkin') {
    status.value.streak++
    status.value.checked_in = true
    status.value.last_checkin = event.day
    status.value.last_reward = event
   }
  }
  await nextTick()
  if (event.type === 'checkin') {
   motion.pop(root.value?.querySelector<HTMLElement>('.wf-day.is-today') || null)
   motion.celebrate(root.value?.querySelector<HTMLElement>('[data-checkin-action]') || null, '+' + money(event.amount), true)
   host.toast.success(t('checkinSuccess', { amount: money(event.amount), base: money(event.base || '0'), bonus: money(event.bonus || '0') }))
  }
  if (event.type === 'draw') {
   lastResult.value = event
   const best = bestPrize(event.results || [])
   motion.pop(best ? prizeNode(best.slot) : null)
   if (event.results?.length === 1) {
    singleResult.value = event
    if (units(event.amount) > 0n) motion.celebrate(best ? prizeNode(best.slot) : null, '+' + money(event.amount), units(event.amount) >= units('5'))
   } else resultsOpen.value = true
  }
  if (event.type === 'exchange') {
   exchangeOpen.value = false
   if (event.status === 'completed') {
    host.toast.success(t('exchangeSuccess', { amount: money(event.amount).replace('-', '') }))
    await refreshAccount()
   }
  }
  await refresh()
 } catch {
  if (!controller.signal.aborted) { failure.value = t('displayFailure'); await refresh() }
 } finally { busy.value = false; activeAction.value = null }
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
async function openRecords(): Promise<void> { recordsOpen.value = true; await chooseRecordFilter('all') }
async function chooseRecordFilter(filter: string): Promise<void> {
 recordRequest?.abort()
 recordFilter.value = filter
 records.value = []
 recordBefore.value = 0
 recordsLoading.value = false
 await loadRecords()
}
async function loadRecords(): Promise<void> {
 if (recordsLoading.value) return
 const request = new AbortController()
 recordRequest = request
 recordsLoading.value = true
 recordsFailure.value = ''
 try {
  const page = await host.request<HistoryPage>('GET', '/records', { query: { filter: recordFilter.value, ...(recordBefore.value ? { before: String(recordBefore.value) } : {}) }, signal: request.signal })
  if (request.signal.aborted) return
  records.value.push(...page.rows)
  recordBefore.value = page.next_before
  recordTotal.value = page.total
 } catch { if (!request.signal.aborted) recordsFailure.value = t('failed') }
 finally { if (!request.signal.aborted) recordsLoading.value = false }
}
function drawAgain(): void {
 if (busy.value || pending.value || !status.value || status.value.chances < resultCount.value) return
 drawMode.value = resultCount.value
 void run('draw')
}
function onVisible(): void { if (document.visibilityState === 'visible' && !busy.value) void refresh() }
onMounted(() => { void refresh(); document.addEventListener('visibilitychange', onVisible) })
onBeforeUnmount(() => { controller.abort(); recordRequest?.abort(); recentRequest?.abort(); document.removeEventListener('visibilitychange', onVisible) })
</script>

<template>
 <section ref="root" class="wf welfare-page welfare-home">
  <header class="wf-hero">
   <div class="wf-hero-top">
    <div><h1>{{ t('title') }}</h1><p class="wf-hero-desc">{{ t('subtitle') }}</p><div class="wf-chips"><span class="wf-chip"><WelfareIcon name="clock" />{{ t('dayNote') }}</span><span class="wf-chip"><WelfareIcon name="gift" />{{ status?.first_eligible ? t('firstRewardLabel', { amount: money(status.rules.first_reward) }) : milestoneDays ? t('milestoneChip', { days: milestoneDays }) : t('cycleNote') }}</span></div></div>
    <div class="wf-hero-actions"><TrButton variant="secondary" @click="rulesOpen = true"><WelfareIcon name="info" />{{ t('rules') }}</TrButton><TrButton variant="secondary" @click="openRecords"><WelfareIcon name="list" />{{ t('records') }}</TrButton><TrButton variant="ghost" :disabled="busy" @click="refresh">{{ t('refresh') }}</TrButton></div>
   </div>
   <div v-if="status" class="wf-stats">
    <TrCard class="wf-stat"><div class="wf-stat-label"><span class="wf-stat-icon tone-brand"><WelfareIcon name="wallet" /></span>{{ t('balance') }}</div><div class="wf-stat-row"><strong class="wf-stat-value"><AnimatedNumber :value="status.balance" amount /></strong><TrButton size="sm" :disabled="busy || !!pending || !!status.pending_exchange || !status.rules.enabled || !status.rules.exchange_enabled || units(status.balance) <= 0n" @click="openExchange"><WelfareIcon name="exchange" />{{ t('exchange') }}</TrButton></div><p class="wf-stat-sub">{{ t('balanceHint') }}</p></TrCard>
    <TrCard class="wf-stat"><div class="wf-stat-label"><span class="wf-stat-icon tone-warning"><WelfareIcon name="ticket" /></span>{{ t('chances') }}</div><div class="wf-stat-row"><strong class="wf-stat-value"><AnimatedNumber :value="String(status.chances)" /><small>{{ t('count') }}</small></strong><TrButton variant="ghost" size="sm" @click="motion.jump('lottery')">{{ t('goDraw') }}</TrButton></div><p class="wf-stat-sub">{{ t('earned', { count: status.earned_today }) }} · {{ t('carryShort') }}</p></TrCard>
    <TrCard class="wf-stat"><div class="wf-stat-label"><span class="wf-stat-icon tone-success"><WelfareIcon name="flame" /></span>{{ t('streak') }}</div><div class="wf-stat-row"><strong class="wf-stat-value">{{ status.streak }}<small>{{ t('days') }}</small></strong><TrButton variant="ghost" size="sm" @click="motion.jump('checkin')">{{ t('goCheckin') }}</TrButton></div><p class="wf-stat-sub">{{ streakHint }}</p></TrCard>
   </div>
  </header>
  <TrSkeleton v-if="loading" />
  <div v-if="readFailure" class="welfare-alert" role="alert">{{ readFailure }} <TrButton variant="secondary" @click="refresh">{{ t('retry') }}</TrButton></div>
  <div v-if="failure" class="welfare-alert" role="alert">{{ failure }}</div>
  <div v-if="pending" class="welfare-notice" role="status"><p>{{ t('pendingAction') }}</p><TrButton :loading="busy" @click="run()">{{ t('retryAction') }}</TrButton></div>
  <div v-if="refreshFailed" class="welfare-notice"><p>{{ t('accountRefreshFailed') }}</p><TrButton variant="secondary" @click="refreshAccount">{{ t('refreshAccount') }}</TrButton></div>
  <template v-if="status">
   <p v-if="status.rules.notice" class="welfare-notice">{{ status.rules.notice }}</p>
   <p v-if="!status.rules.enabled" class="welfare-notice">{{ t('disabled') }}</p>
   <div v-if="status.pending_exchange" class="welfare-notice" role="status"><p>{{ t('pendingExchange', { amount: money(status.pending_exchange.amount) }) }}</p><p v-if="status.pending_exchange.error === 'WALLET_LIMIT_EXCEEDED'">{{ t('walletLimit') }}</p></div>
   <div class="wf-main">
    <TrCard class="wf-card" data-section="checkin">
     <header class="wf-card-head"><div><h2><WelfareIcon name="calendar" />{{ t('checkin') }}</h2><p>{{ checkinHint }}</p></div><span class="welfare-pill">{{ t('round', { round, done }) }}</span></header>
     <div class="wf-callout" :class="{ 'is-used': !status.first_eligible }"><WelfareIcon :name="status.first_eligible ? 'gift' : 'sparkles'" /><span>{{ status.first_eligible ? t('firstHint', { amount: money(status.rules.first_reward) }) : t('laterHint', { min: money(status.rules.random_min), max: money(status.rules.random_max) }) }}</span></div>
     <p v-if="broken || (!status.checked_in && status.streak > 0)" class="wf-tip" :data-tone="broken ? 'warning' : 'info'"><WelfareIcon :name="broken ? 'alert' : 'flame'" />{{ broken ? t('brokenDetail', { date: status.last_checkin }) : t('keepStreak', { count: status.streak }) }}</p>
     <div v-for="meter in checkinMeters" :key="meter.label" class="wf-meter">
      <div class="wf-meter-top"><span>{{ t(meter.label) }}</span><span><strong>{{ money(meter.spent) }}</strong> / {{ money(meter.threshold) }}</span></div>
      <div class="wf-progress" :class="{ 'is-full': meter.met }" role="progressbar" :aria-label="t(meter.label)" :aria-valuenow="meter.progress" aria-valuemin="0" aria-valuemax="100"><span :style="{ width: meter.progress + '%' }" /></div>
      <p class="wf-meter-hint" :class="{ 'is-ok': meter.met }"><WelfareIcon v-if="meter.met" name="check-circle" />{{ meter.met ? t('qualified') : t('remainingDetail', { amount: money(meter.remaining) }) }}</p>
     </div>
     <div class="wf-cal-head"><strong>{{ t('calendar') }}</strong><div class="wf-legend"><span><i class="lg-done" />{{ t('signed') }}</span><span><i class="lg-today" />{{ t('today') }}</span><span><i class="lg-bonus" />{{ t('bonusLegend') }}</span></div></div>
     <ol class="wf-cal"><li v-for="day in dayNumbers" :key="day" class="wf-day" :class="{ 'is-done': day <= done, 'is-today': day === todaySlot, 'is-bonus': units(bonus(day)) > 0n }" :aria-label="t('calendarDay', { day }) + (day <= done ? ' · ' + t('signed') : '') + (day === todaySlot ? ' · ' + t('today') : '') + (units(bonus(day)) > 0n ? ' · +' + money(bonus(day)) : '')"><span class="wf-day-num">{{ day }}</span><span v-if="units(bonus(day)) > 0n" class="wf-day-tag"><WelfareIcon :name="day <= done ? 'check' : 'gift'" />+{{ money(bonus(day)) }}</span><WelfareIcon v-else-if="day <= done" class="wf-day-check" name="check" /><span v-else-if="day === todaySlot" class="wf-day-today">{{ t('today') }}</span></li></ol>
     <div class="wf-action"><TrButton class="wf-btn-lg" data-checkin-action :variant="status.checked_in ? 'secondary' : 'primary'" :loading="busy && activeAction === 'checkin'" :disabled="busy || !!pending || status.checked_in || !status.checkin_qualified || !checkinOpen" @click="run('checkin')"><WelfareIcon v-if="!busy" :name="status.checked_in ? 'check' : 'calendar-check'" />{{ busy && activeAction === 'checkin' ? t('checkingIn') : checkinLabel }}</TrButton><p v-if="checkinOpen || status.checked_in" class="wf-action-note" aria-live="polite">{{ checkinNote }}</p></div>
    </TrCard>
    <TrCard class="wf-card" data-section="lottery">
     <header class="wf-card-head"><div><h2><WelfareIcon name="ticket" />{{ t('lottery') }}</h2><p>{{ t('chanceHint', { amount: money(status.rules.chance_step) }) }}</p></div><span class="wf-chances">{{ t('remainingLabel') }} <strong><AnimatedNumber :value="String(status.chances)" /></strong>{{ t('count') }}</span></header>
     <div class="wf-meter"><div class="wf-meter-top"><span>{{ t('balanceSpent') }} <strong>{{ money(status.spent) }}</strong></span><span>{{ earnedText }}</span></div><div class="wf-progress" :class="{ 'is-full': capped }" role="progressbar" :aria-label="t('chances')" :aria-valuenow="chanceProgress" aria-valuemin="0" aria-valuemax="100"><span :style="{ width: chanceProgress + '%' }" /></div><p class="wf-meter-hint">{{ capped ? t('capReached') : t('nextChance', { amount: money(nextChance) }) }}</p></div>
     <div class="wf-pool-head"><strong>{{ t('pool') }}</strong><span v-if="topPrize">{{ t('poolHint', { amount: money(topPrize.amount) }) }}</span></div>
     <div class="wf-pool" :aria-busy="busy && activeAction === 'draw'"><div v-for="prize in status.rules.prizes" :key="prize.slot" :data-prize-slot="prize.slot" class="wf-prize" :class="{ 'is-jackpot': prize.slot === topPrize?.slot && units(prize.amount) > 0n, 'is-lit': litSlot === prize.slot, 'is-none': units(prize.amount) === 0n }"><WelfareIcon v-if="prize.slot === topPrize?.slot" class="wf-prize-mark" name="sparkles" /><strong class="wf-prize-amount">{{ units(prize.amount) > 0n ? money(prize.amount) : t('noWin') }}</strong><span class="wf-prize-name">{{ units(prize.amount) > 0n ? prize.name : t('tryAgain') }}</span></div></div>
     <div class="wf-recent"><span class="wf-recent-label">{{ t('recentDraws') }}</span><div class="wf-recent-list"><span v-if="recentLoading">{{ t('loading') }}</span><TrButton v-else-if="recentFailure" variant="ghost" size="sm" @click="loadRecent(recentBefore > 0)">{{ t('retry') }}</TrButton><span v-else-if="!recent.length && !recentBefore">{{ t('recentEmpty') }}</span><span v-for="(prize, index) in recent" :key="index" class="wf-recent-chip" :class="{ 'is-win': units(prize.amount) > 0n, 'is-jackpot': prize.slot === topPrize?.slot && units(prize.amount) > 0n }">{{ units(prize.amount) > 0n ? money(prize.amount) : t('noWin') }}</span><TrButton v-if="recentBefore && !recentLoading && !recentFailure" variant="ghost" size="sm" @click="loadRecent(true)">{{ t('earlierDraws') }}</TrButton></div></div>
     <div class="wf-action"><div class="wf-draw"><div class="welfare-segments" role="group" :aria-label="t('lottery')"><button v-for="[count, label] in [[1, 'single'], [5, 'five'], [10, 'ten']] as const" :key="count" type="button" :aria-pressed="drawMode === count" :class="{ active: drawMode === count }" :disabled="busy || !!pending" @click="drawMode = count">{{ t(label) }}</button></div><TrButton class="wf-btn-lg" :loading="busy && activeAction === 'draw'" :disabled="busy || !!pending || status.chances < drawMode || !status.rules.enabled || !status.rules.draw_enabled" @click="run('draw')"><WelfareIcon v-if="!busy" name="sparkles" />{{ busy && activeAction === 'draw' ? t('drawing') : status.chances === 0 ? t('noChances') : status.chances < drawMode ? t('insufficientChances') : t('draw', { count: drawMode }) }}</TrButton></div><p class="wf-result" :class="{ 'is-win': singleResult && units(singleResult.amount) > 0n }" role="status">{{ singleResult ? units(singleResult.amount) > 0n ? t('singleWon', { name: singleResult.results?.[0]?.name || '', amount: money(singleResult.amount) }) : t('singleLost') : '' }}</p><p class="wf-action-note">{{ t('carry') }}</p></div>
    </TrCard>
   </div>
   <p v-if="boardFailure" class="welfare-alert" role="alert">{{ boardFailure }} <TrButton variant="secondary" @click="loadBoards">{{ t('retry') }}</TrButton></p>
   <div class="wf-boards"><TrCard v-for="board in boards" :key="board.kind" class="wf-card">
    <header class="wf-card-head"><div><h2><WelfareIcon :name="board.icon" />{{ t(board.title) }}</h2><p>{{ t(board.hint) }}</p></div><div class="welfare-segments"><button v-for="scope in board.options" :key="scope" type="button" :aria-pressed="board.scope === scope" :class="{ active: board.scope === scope }" @click="chooseBoard(board.kind, scope)">{{ t(scope) }}</button></div></header>
    <ol v-if="board.page?.rows.length" class="wf-rank-list"><li v-for="row in board.page.rows" :key="row.rank" class="wf-rank" :class="['r' + row.rank, { 'is-me': row.is_me }]"><span class="wf-rank-no">{{ row.rank }}</span><span class="wf-rank-name"><span :title="row.name">{{ row.name }}</span><small v-if="row.is_me" class="welfare-pill">{{ t('me') }}</small></span><strong class="wf-rank-amt">{{ money(row.amount) }}</strong></li></ol><TrEmpty v-else :title="t('noRank')" />
    <div class="wf-board-me"><span>{{ t(board.kind === 'welfare' ? board.scope === 'month' ? 'myMonthWelfare' : 'myTotalWelfare' : board.scope === 'today' ? 'myDayWin' : 'myMonthWin') }}</span><span><strong>{{ money(board.mine || '0') }}</strong><template v-if="board.page"> · {{ board.page.rows.find(row => row.is_me) ? t('myRank', { rank: board.page.rows.find(row => row.is_me)!.rank }) : t('notTopTen') }}</template></span></div><p v-if="board.page" class="wf-updated">{{ t('updated', { time: formatDate(board.page.updated_at) }) }}</p>
   </TrCard></div>
   <p class="wf-page-foot">{{ t('finalRule') }}</p>
  </template>

  <TrDialog v-model:open="rulesOpen" :title="t('rules')" width="md">
   <div class="wf-dialog"><ol v-if="status" class="wf-rules">
    <li>{{ checkinHint }}<template v-if="checkinOpen"><br />{{ checkinMeters.map(meter => t('checkinTarget', { label: t(meter.label), amount: money(meter.threshold) })).join(' · ') }}<br />{{ t('ruleCheckin', { first: money(status.rules.first_reward), min: money(status.rules.random_min), max: money(status.rules.random_max) }) }}</template></li>
    <li>{{ t('ruleBonus', { day7: money(status.rules.bonus7), day15: money(status.rules.bonus15), day30: money(status.rules.bonus30) }) }}</li>
    <li>{{ t('ruleDraw', { step: money(status.rules.chance_step), cap: status.rules.cap_enabled ? t('cap', { count: status.rules.cap }) : t('unlimited') }) }}</li>
    <li>{{ t('ruleConsumption') }}</li><li>{{ t('ruleExchange') }}</li><li>{{ t('finalRule') }}</li>
   </ol></div>
   <template #footer><div class="wf-dialog-actions"><TrButton @click="rulesOpen = false">{{ t('gotIt') }}</TrButton></div></template>
  </TrDialog>
  <TrDialog v-model:open="exchangeOpen" :title="t('exchangeTitle')" width="sm"><div v-if="status" class="wf-dialog"><div class="wf-ex-avail"><span>{{ t('balance') }}</span><strong>{{ money(status.balance) }}</strong></div><label class="wf-field"><span class="wf-field-label">{{ t('amount') }}</span><span class="wf-input-wrap"><span class="wf-input-prefix" aria-hidden="true">$</span><TrInput v-model="exchangeInput" placeholder="0.00" :disabled="busy || !!pending" /><TrButton variant="ghost" size="sm" :disabled="busy || !!pending" @click="exchangeInput = status.balance">{{ t('allBalance') }}</TrButton></span></label><div class="wf-quick"><TrButton v-for="amount in ['1', '5', '10']" :key="amount" variant="secondary" size="sm" :disabled="busy || !!pending || units(amount) > units(status.balance)" @click="exchangeInput = amount">{{ money(amount) }}</TrButton></div><p class="wf-field-error" role="alert">{{ exchangeError }}</p><div class="wf-ex-preview"><div><span>{{ t('balance') }}</span><span>{{ money(status.balance) }} → {{ money(decimal(units(status.balance) - exchangeAmount)) }}</span></div><div><span>{{ t('accountBalance') }}</span><span v-if="walletBalance !== null">{{ money(walletBalance) }} → {{ money(decimal(units(walletBalance) + exchangeAmount)) }}</span><span v-else>{{ walletLoading ? t('loading') : '—' }}</span></div></div><p v-if="walletFailure" class="wf-field-error" role="status">{{ walletFailure }} <TrButton variant="ghost" size="sm" :disabled="walletLoading" @click="loadWallet">{{ t('retry') }}</TrButton></p><p class="wf-dialog-note">{{ t('exchangeMinimum', { min: money(status.rules.exchange_min), max: units(status.rules.exchange_max) ? money(status.rules.exchange_max) : t('noLimit'), daily: units(status.rules.exchange_daily_limit) ? money(status.rules.exchange_daily_limit) : t('noLimit') }) }}</p><p class="wf-dialog-note">{{ t('exchangeHint') }}</p></div><template #footer><div class="wf-dialog-actions"><TrButton variant="secondary" :disabled="busy" @click="exchangeOpen = false">{{ t('cancel') }}</TrButton><TrButton :loading="busy && activeAction === 'exchange'" :disabled="!exchangeValid || busy || !!pending" @click="run('exchange')">{{ exchangeValid ? t('confirmAmount', { amount: money(exchangeInput) }) : t('confirmExchange') }}</TrButton></div></template></TrDialog>
  <TrDialog v-model:open="resultsOpen" :title="t('batchResult', { count: resultCount })" width="md"><div v-if="lastResult" class="wf-dialog"><div class="wf-res-summary"><div><span>{{ t('totalWon') }}</span><strong>{{ money(lastResult.amount) }}</strong></div><div><span>{{ t('highestReward') }}</span><strong>{{ resultBest && units(resultBest.amount) > 0n ? money(resultBest.amount) : '—' }}</strong></div></div><ol class="wf-res-grid"><li v-for="(prize, index) in lastResult.results" :key="index" class="wf-res" :class="{ 'is-none': units(prize.amount) === 0n, 'is-jackpot': prize.slot === topPrize?.slot && units(prize.amount) > 0n, 'is-best': units(prize.amount) > 0n && prize.amount === resultBest?.amount }" :style="{ animationDelay: motion.reduced.value ? '0ms' : index * 70 + 'ms' }"><strong>{{ units(prize.amount) > 0n ? money(prize.amount) : t('noWin') }}</strong><span>{{ units(prize.amount) > 0n ? prize.name : t('tryAgain') }}</span></li></ol></div><template #footer><div class="wf-dialog-actions"><TrButton variant="secondary" :disabled="busy || !!pending || !status || status.chances < resultCount || !status.rules.enabled || !status.rules.draw_enabled" @click="drawAgain">{{ t('drawAgain', { count: resultCount }) }}</TrButton><TrButton @click="resultsOpen = false">{{ t('collect') }}</TrButton></div></template></TrDialog>
  <TrDialog v-model:open="recordsOpen" :title="t('records')" width="lg"><div class="wf-dialog"><div class="wf-rec-toolbar"><div class="welfare-segments" :aria-label="t('recordFilter')"><button v-for="[filter, label] in [['all', 'allRecords'], ['money', 'welfareMoney'], ['chances', 'chances']]" :key="filter" type="button" :aria-pressed="recordFilter === filter" :class="{ active: recordFilter === filter }" @click="chooseRecordFilter(filter!)">{{ t(label!) }}</button></div><span class="wf-rec-count">{{ recordFilter === 'all' ? t('historyCount', { count: recordTotal }) : t('filteredCount', { count: records.length, total: recordTotal }) }}</span></div><TrSkeleton v-if="recordsLoading && !records.length" /><TrEmpty v-if="!records.length && !recordsLoading && !recordsFailure && !recordBefore" :title="t('recordsEmpty')" /><ol class="wf-rec-list"><li v-for="row in records" :key="row.sequence" class="wf-rec"><span class="wf-rec-icon" :class="row.type === 'draw' ? 'tone-warning' : row.type === 'exchange' || row.type === 'chance' ? 'tone-neutral' : 'tone-brand'"><WelfareIcon :name="recordIcon(row.type)" /></span><div class="wf-rec-main"><p class="wf-rec-title">{{ recordTitle(row) }}</p><div class="wf-rec-sub"><span class="welfare-pill">{{ t('type_' + row.type) }}</span><span>{{ formatDate(row.at) }}</span><span v-if="row.status !== 'completed'">{{ t('pending') }}</span><span v-if="row.results">{{ prizeSummary(row.results, t('noWin')) }}</span><span v-if="row.bonus && units(row.bonus) > 0n">{{ t('streakReward', { amount: money(row.bonus) }) }}</span><span v-if="row.note">{{ row.note }}</span></div></div><div class="wf-rec-amt"><strong v-if="units(row.amount) !== 0n" :class="{ 'is-pos': units(row.amount) > 0n }">{{ units(row.amount) > 0n ? '+' : '' }}{{ money(row.amount) }}</strong><span v-if="row.chances">{{ row.chances > 0 ? '+' : '' }}{{ row.chances }} {{ t('count') }}</span></div></li></ol><p v-if="recordsFailure" class="welfare-alert" role="alert">{{ recordsFailure }}</p><TrButton v-if="recordBefore || recordsFailure" variant="secondary" :loading="recordsLoading" @click="loadRecords">{{ recordsFailure ? t('retry') : t('more') }}</TrButton></div><template #footer><div class="wf-dialog-actions"><TrButton variant="secondary" @click="recordsOpen = false">{{ t('close') }}</TrButton></div></template></TrDialog>
 </section>
</template>
