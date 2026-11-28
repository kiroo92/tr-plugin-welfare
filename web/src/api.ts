import { HostRequestError } from '@tokenflux/tokenrouter-plugin-sdk'
export { units, money } from './money'

export interface Prize { slot: number; name: string; amount: string }
export interface Event {
 sequence: number; request_id: string; type: string; day: string; at: string; amount: string;
 base?: string; bonus?: string; first?: boolean; chances: number; results?: Prize[];
 status: string; note?: string; actor_id?: number; balance_after: string; chances_after: number
}
export interface PendingExchange { sequence: number; amount: string; error?: string }
export interface Rules {
 enabled: boolean; checkin_enabled: boolean; draw_enabled: boolean; exchange_enabled: boolean;
 checkin_balance_enabled: boolean; checkin_subscription_enabled: boolean; subscription_threshold: string;
 notice: string; threshold: string; first_reward: string; random_min: string; random_max: string;
 bonus7: string; bonus15: string; bonus30: string; chance_step: string; cap_enabled: boolean;
 cap: number; exchange_min: string; exchange_max: string; exchange_daily_limit: string; prizes: Prize[]
}
export interface WelfareStatus {
 last_checkin: string; day: string; timezone: string; balance: string; chances: number; next_sequence: number; spent: string;
 subscription_spent: string; checkin_qualified: boolean;
 earned_today: number; used_today: number; streak: number; checked_in: boolean; first_eligible: boolean;
 last_reward: Event | null; pending_exchange: PendingExchange | null; exchange_today: string;
 total_welfare: string; month_welfare: string; day_win: string; month_win: string; rules: Rules
}
export interface HistoryPage { rows: Event[]; next_before: number; total: number }
export interface RankRow { rank: number; name: string; amount: string; is_me: boolean }
export interface RankPage { rows: RankRow[]; updated_at: string }
export type Action = 'checkin' | 'draw' | 'exchange' | 'grant'
export interface OperationInput {
 sequence: number; request_id: string; day?: string; count?: number; amount?: string;
 user_id?: number; chances?: number; note?: string
}
export interface PendingRequest { action: Action; body: OperationInput }

export function storageKey(plugin: string, user: number, audience = 'user'): string {
 return plugin + ':' + user + ':' + audience + ':pending-operation'
}
export function remember(key: string, pending: PendingRequest | null): void {
 try {
  if (pending) sessionStorage.setItem(key, JSON.stringify(pending))
  else sessionStorage.removeItem(key)
 } catch {}
}
export function restore(key: string): PendingRequest | null {
 try {
  const pending = JSON.parse(sessionStorage.getItem(key) || 'null') as PendingRequest | null
  if (!pending || !['checkin', 'draw', 'exchange', 'grant'].includes(pending.action)) return null
  if (!Number.isSafeInteger(pending.body?.sequence) || pending.body.sequence < 1 || typeof pending.body.request_id !== 'string') return null
  return pending
 } catch { return null }
}
export function terminalFailure(error: unknown): boolean {
 return error instanceof HostRequestError && [
  'INVALID_OPERATION', 'STALE_OPERATION', 'DAY_CHANGED', 'ACTIVITY_DISABLED', 'ALREADY_CHECKED_IN',
  'CHECKIN_THRESHOLD_NOT_MET', 'NOT_ENOUGH_CHANCES', 'EXCHANGE_PENDING', 'EXCHANGE_BELOW_MINIMUM',
  'EXCHANGE_ABOVE_MAXIMUM', 'EXCHANGE_ABOVE_HOST_MAXIMUM', 'EXCHANGE_DAILY_LIMIT', 'INSUFFICIENT_WELFARE',
 ].includes(error.code)
}
export function errorCode(error: unknown): string {
 return error instanceof HostRequestError ? error.code : 'REQUEST_UNCERTAIN'
}
