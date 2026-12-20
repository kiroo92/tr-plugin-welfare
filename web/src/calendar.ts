import type { CheckinDay, Event, WelfareStatus } from './api'
import { decimal, units } from './money.ts'

// Keep the saved receipt visible even if the subsequent status read fails.
// Restored operations may already be included in a newer status response.
export function applyReceipt(status: WelfareStatus, event: Event): void {
 if (event.sequence !== status.next_sequence) return
 status.balance = event.balance_after
 status.next_sequence = event.sequence + 1
 if (event.type !== 'checkin' && event.type !== 'claim') return
 status.total_welfare = decimal(units(status.total_welfare) + units(event.amount))
 const { calendar, rules } = status
 if (calendar.month !== event.day.slice(0, 7)) return
 calendar.reward = decimal(units(calendar.reward) + units(event.amount))
 if (event.type === 'claim') {
  calendar.claimed_bonus = decimal(units(calendar.claimed_bonus) + units(event.amount))
  const tier = rules.milestones.find(item => item.days === event.milestone_days)
  if (tier) {
   tier.amount = event.amount
   tier.state = 'claimed'
  }
  return
 }
 if (event.day === status.day) {
  status.checked_in = true
  status.eligibility = 'signed'
  status.last_reward = event
 }
 calendar.days.push({ day: event.day, amount: event.amount, bonus: event.bonus || '0', monthly_day: event.monthly_day })
 if (event.monthly_day) calendar.monthly_days = event.monthly_day
 const tier = rules.milestones.find(item => item.days === event.monthly_day)
 if (tier && event.unlocked_bonus) {
  tier.amount = event.unlocked_bonus
  tier.state = 'claimable'
 }
}

export function shiftMonth(month: string, offset: number): string {
 const date = new Date(month + '-01T00:00:00Z')
 date.setUTCMonth(date.getUTCMonth() + offset)
 return date.toISOString().slice(0, 7)
}

export function calendarCells(month: string, today: string, days: CheckinDay[]) {
 const first = new Date(month + '-01T00:00:00Z')
 const last = new Date(first)
 last.setUTCMonth(last.getUTCMonth() + 1, 0)
 const offset = (first.getUTCDay() + 6) % 7
 const rewards = new Map(days.map(day => [day.day, day]))
 const slots = Math.ceil((offset + last.getUTCDate()) / 7) * 7
 return Array.from({ length: slots }, (_, index) => {
  const day = index - offset + 1
  if (day < 1 || day > last.getUTCDate()) return null
  const date = month + '-' + String(day).padStart(2, '0')
  return { day, date, today: date === today, future: date > today, reward: rewards.get(date) }
 })
}
