import { HostRequestError } from '@tokenflux/tokenrouter-plugin-sdk'
export { units, money } from './money'

export interface Prize { slot: number; name: string; amount: string }
export interface Event {
 sequence: number; request_id: string; type: string; day: string; at: string; amount: string;
 base?: string; bonus?: string; first?: boolean; chances: number; results?: Prize[];
 monthly_day?: number; unlocked_bonus?: string; milestone_days?: number;
 status: string; note?: string; actor_id?: number; balance_after: string; chances_after: number
}
export interface PendingExchange { sequence: number; amount: string; error?: string }
export interface CheckinDay { day: string; amount: string; bonus: string; monthly_day?: number }
export interface CheckinCalendar { month: string; days: CheckinDay[]; monthly_days: number; reward: string; claimed_bonus: string }
export interface Milestone {
 days: number; amount: string; state: 'locked' | 'claimable' | 'claimed' | 'paused'
}
export interface Rules {
 enabled: boolean; checkin_enabled: boolean; exchange_enabled: boolean; notice: string;
 random_min: string; random_max: string; milestones: Milestone[];
 exchange_min: string; exchange_max: string; exchange_daily_limit: string
}
export interface WelfareStatus {
 day: string; timezone: string; balance: string; next_sequence: number; checked_in: boolean;
 eligibility: 'eligible' | 'recharge_required' | 'unavailable' | 'paused' | 'signed';
 calendar: CheckinCalendar; last_reward: Event | null; pending_exchange: PendingExchange | null;
 exchange_today: string; total_welfare: string; rules: Rules
}
export interface HistoryPage { rows: Event[]; next_before: number; total: number }
export type Action = 'checkin' | 'claim' | 'exchange'
export interface OperationInput {
 sequence: number; request_id: string; day?: string; amount?: string; month?: string; milestone_days?: number
}
export interface PendingRequest { action: Action; body: OperationInput }

export function storageKey(plugin: string, user: number): string {
 return plugin + ':' + user + ':user:pending-operation'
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
  if (!pending || !['checkin', 'claim', 'exchange'].includes(pending.action)) return null
  if (!Number.isSafeInteger(pending.body?.sequence) || pending.body.sequence < 1 || typeof pending.body.request_id !== 'string') return null
  if (pending.action === 'claim' && (!pending.body.month || ![7, 14, 30].includes(pending.body.milestone_days ?? 0))) return null
  return pending
 } catch { return null }
}
export function terminalFailure(error: unknown): boolean {
 return error instanceof HostRequestError && [
  'INVALID_OPERATION', 'STALE_OPERATION', 'DAY_CHANGED', 'ACTIVITY_DISABLED', 'ALREADY_CHECKED_IN',
  'MONTH_CHANGED', 'MILESTONE_NOT_REACHED', 'MILESTONE_ALREADY_CLAIMED',
  'RECHARGE_REQUIRED', 'PERMISSION_NOT_GRANTED', 'EXCHANGE_PENDING', 'EXCHANGE_BELOW_MINIMUM',
  'EXCHANGE_ABOVE_MAXIMUM', 'EXCHANGE_ABOVE_HOST_MAXIMUM', 'EXCHANGE_DAILY_LIMIT', 'INSUFFICIENT_WELFARE',
 ].includes(error.code)
}
export function errorCode(error: unknown): string {
 return error instanceof HostRequestError ? error.code : 'REQUEST_UNCERTAIN'
}
