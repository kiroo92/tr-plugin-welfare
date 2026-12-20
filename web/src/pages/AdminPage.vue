<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { TrButton, TrCard, TrEmpty, TrInput, TrTable, useHost, useMessages } from '@tokenflux/tokenrouter-plugin-sdk'
import { messages } from '../messages'
import { errorCode } from '../api'
import { money as formatMoney, units } from '../money'
import type { Event, HistoryPage, PendingExchange } from '../api'

interface Account {
 user_id: number; name: string; user_found: boolean; balance: string; sequence: number;
 pending_exchange?: PendingExchange; total_exchanged: string
}
interface Settings {
 random_min: string; random_max: string; monthly_bonus7: string; monthly_bonus14: string; monthly_bonus30: string;
 exchange_min: string; exchange_max: string; exchange_daily_limit: string
}
interface Overview {
 users: number; welfare_liability: string; pending_exchanges: number; settings: Settings
}
const host = useHost()
const t = useMessages(messages)
const money = (value: string) => formatMoney(value, host.site.balanceUnitSymbol || '$')
const controller = new AbortController()
const overview = ref<Overview | null>(null)
const accounts = ref<Account[]>([])
const accountPageSize = 20
const accountPage = ref(0)
const accountCursors = ref([''])
const cursor = ref('')
const loading = ref(false)
const lookupLoading = ref(false)
const failure = ref('')
const userInput = ref('')
const selected = ref<{ account: Account; name: string; next_sequence: number } | null>(null)
const history = ref<Event[]>([])
const before = ref(0)
const historyTotal = ref(0)
const historyLoading = ref(false)

const accountColumns = computed(() => [
 { key: 'user_id', title: t('user') }, { key: 'name', title: t('accountName') },
 { key: 'balance', title: t('balance') },
 { key: 'pending', title: t('exchangeStatus') },
])
const accountRows = computed(() => accounts.value.map(row => ({
 ...row, name: row.name || t(row.user_found ? 'userNameMissing' : 'userUnavailable'), balance: money(row.balance), pending: row.pending_exchange ? t('pending') : t('noPendingExchange'),
})))
const historyColumns = computed(() => [
 { key: 'sequence', title: '#' }, { key: 'type', title: t('records') }, { key: 'at', title: t('date') },
 { key: 'amount', title: t('reward') },
 { key: 'status', title: t('status') }, { key: 'note', title: t('note') },
])
const historyRows = computed(() => history.value.map(row => ({
 ...row, type: t('type_' + row.type, { days: row.milestone_days ?? 0 }), amount: money(row.amount), status: t(row.status === 'completed' ? 'completed' : 'pending'),
 note: [row.note, row.results?.map(prize => money(prize.amount) + ' ' + prize.name).join(' · ')].filter(Boolean).join(' · '),
})))

function showError(error: unknown): void {
 const code = errorCode(error)
 failure.value = ['PERMISSION_NOT_GRANTED', 'USER_NOT_FOUND'].includes(code) ? t('error_' + code) : t('actionFailed', { code })
}
async function loadOverview(): Promise<void> {
 try {
  const value = await host.request<Overview>('GET', '/admin/overview', { signal: controller.signal })
  if (!controller.signal.aborted) overview.value = value
 } catch (error) { if (!controller.signal.aborted) showError(error) }
}
async function loadAccounts(pageIndex = 0): Promise<void> {
 const pageCursor = accountCursors.value[pageIndex]
 if (loading.value || pageCursor === undefined) return
 loading.value = true
 try {
  const page = await host.request<{ rows: Account[]; next_cursor: string }>('GET', '/admin/users', { query: { cursor: pageCursor, limit: String(accountPageSize) }, signal: controller.signal })
  if (controller.signal.aborted) return
  accounts.value = page.rows
  accountPage.value = pageIndex
  accountCursors.value = accountCursors.value.slice(0, pageIndex + 1)
  if (page.next_cursor) accountCursors.value.push(page.next_cursor)
  cursor.value = page.next_cursor
 } catch (error) { if (!controller.signal.aborted) showError(error) }
 finally { loading.value = false }
}
async function refresh(): Promise<void> { failure.value = ''; await Promise.all([loadOverview(), loadAccounts()]) }
async function lookup(): Promise<void> {
 const userID = Number(userInput.value)
 if (lookupLoading.value || !Number.isSafeInteger(userID) || userID <= 0) return
 lookupLoading.value = true
 failure.value = ''
 selected.value = null
 history.value = []; before.value = 0; historyTotal.value = 0
 try {
  const response = await host.request<{ account: Account; name: string; next_sequence: number }>('GET', '/admin/user', { query: { user_id: String(userID) }, signal: controller.signal })
  if (controller.signal.aborted || Number(userInput.value) !== userID) return
  selected.value = response
  history.value = []; before.value = 0
  await loadHistory()
 } catch (error) { if (!controller.signal.aborted) showError(error) }
 finally { lookupLoading.value = false }
}
async function loadHistory(): Promise<void> {
 if (!selected.value || historyLoading.value) return
 const userID = selected.value.account.user_id
 historyLoading.value = true
 try {
  const query = { user_id: String(userID), ...(before.value ? { before: String(before.value) } : {}) }
  const page = await host.request<HistoryPage>('GET', '/admin/records', { query, signal: controller.signal })
  if (controller.signal.aborted || selected.value?.account.user_id !== userID) return
  history.value.push(...page.rows); before.value = page.next_before; historyTotal.value = page.total
 } catch (error) { if (!controller.signal.aborted) showError(error) }
 finally { historyLoading.value = false }
}
onMounted(refresh)
onBeforeUnmount(() => controller.abort())
</script>

<template>
 <section class="welfare-page">
  <header class="welfare-hero"><div><h1>{{ t('adminTitle') }}</h1><p>{{ t('adminHint') }}</p></div><TrButton variant="secondary" :disabled="loading" @click="refresh">{{ t('refresh') }}</TrButton></header>
  <p v-if="failure" class="welfare-alert" role="alert">{{ failure }}</p>
  <div v-if="overview" class="welfare-stats welfare-admin-stats"><TrCard class="welfare-stat"><span>{{ t('users') }}</span><strong>{{ overview.users }}</strong></TrCard><TrCard class="welfare-stat"><span>{{ t('liability') }}</span><strong>{{ money(overview.welfare_liability) }}</strong></TrCard><TrCard class="welfare-stat"><span>{{ t('pendingCount') }}</span><strong>{{ overview.pending_exchanges }}</strong></TrCard></div>
  <TrCard class="welfare-card">
   <h2>{{ t('lookup') }}</h2>
   <form class="welfare-actions" @submit.prevent="lookup">
    <label class="welfare-field"><span>{{ t('user') }}</span><TrInput v-model="userInput" :disabled="lookupLoading" placeholder="7" /></label>
    <TrButton :loading="lookupLoading" :disabled="lookupLoading || !Number.isSafeInteger(Number(userInput)) || Number(userInput) <= 0" @click="lookup">{{ t('lookup') }}</TrButton>
   </form>
   <p v-if="selected" class="welfare-muted">#{{ selected.account.user_id }} · {{ selected.name || t('userNameMissing') }} · {{ t('balance') }} {{ money(selected.account.balance) }}</p>
  </TrCard>
  <TrCard v-if="selected" class="welfare-card"><header><h2>{{ t('userHistory') }} · #{{ selected.account.user_id }}</h2><span class="welfare-muted">{{ t('historyCount', { count: historyTotal }) }}</span></header><div class="welfare-table-scroll"><TrTable :columns="historyColumns" :rows="historyRows" :loading="historyLoading" /></div><TrEmpty v-if="!historyRows.length && !historyLoading" :title="t('recordsEmpty')" /><TrButton v-if="before" variant="secondary" :loading="historyLoading" @click="loadHistory">{{ t('more') }}</TrButton></TrCard>
  <TrCard class="welfare-card"><h2>{{ t('accountList') }}</h2><p class="welfare-muted">{{ t('accountListHint', { size: accountPageSize }) }}</p><div class="welfare-table-scroll"><TrTable :columns="accountColumns" :rows="accountRows" :loading="loading" /></div><TrEmpty v-if="!accountRows.length && !loading" :title="t('recordsEmpty')" /><nav class="welfare-actions" :aria-label="t('accountList')"><TrButton variant="secondary" :disabled="loading || accountPage === 0" @click="loadAccounts(accountPage - 1)">{{ t('previousPage') }}</TrButton><span class="welfare-muted" aria-live="polite">{{ t('accountPage', { page: accountPage + 1 }) }}</span><TrButton variant="secondary" :disabled="loading || !cursor" @click="loadAccounts(accountPage + 1)">{{ t('nextPage') }}</TrButton></nav></TrCard>
  <TrCard v-if="overview" class="welfare-card">
   <header><h2>{{ t('config') }}</h2><span class="welfare-muted">{{ t('configArchive') }}</span></header>
   <div class="welfare-config-grid">
    <p>{{ t('dailyRandomRange', { min: money(overview.settings.random_min), max: money(overview.settings.random_max) }) }}</p>
    <p>{{ t('monthlyRewards') }} · 7 / 14 / 30 · {{ money(overview.settings.monthly_bonus7) }} / {{ money(overview.settings.monthly_bonus14) }} / {{ money(overview.settings.monthly_bonus30) }}</p>
    <p class="welfare-muted">{{ t('milestoneRules') }}</p>
    <p>{{ t('exchangeMinimum', { min: money(overview.settings.exchange_min), max: units(overview.settings.exchange_max) === 0n ? t('noLimit') : money(overview.settings.exchange_max), daily: units(overview.settings.exchange_daily_limit) === 0n ? t('noLimit') : money(overview.settings.exchange_daily_limit) }) }}</p>
   </div>
  </TrCard>
  <TrCard class="welfare-card"><h2>{{ t('storage') }}</h2><p>{{ t('storageHint') }}</p><p class="welfare-muted">{{ t('walletAdmin') }}</p></TrCard>
 </section>
</template>
