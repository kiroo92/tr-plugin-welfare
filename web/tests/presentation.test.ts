import assert from 'node:assert/strict'
import test from 'node:test'
import { decimal, money, units } from '../src/money.ts'
import { applyReceipt, calendarCells, shiftMonth } from '../src/calendar.ts'
import type { WelfareStatus, Event } from '../src/api'

test('amounts retain all eight decimals and large balances', () => {
 for (const value of ['0.00000001', '-0.00000001', '92233720368.54775807', '-92233720368.54775808']) assert.equal(decimal(units(value)), value)
 assert.equal(money('1.50000000'), '$1.50')
 assert.equal(money('-1234.00000001'), '-$1,234.00000001')
 for (const value of ['01', '1e2', '+1', '1.000000001', 'NaN', ' 1']) assert.throws(() => units(value))
})

test('calendar uses Beijing day strings and aligns weeks on Monday', () => {
 const paid = { day: '2026-12-14', amount: '3.98', bonus: '3.00', monthly_day: 14 }
 const cards = calendarCells('2026-12', '2026-12-19', [paid])
 assert.equal(cards.length, 35)
 assert.equal(cards[0], null)
 assert.equal(cards[1]?.date, '2026-12-01')
 assert.equal(cards.find(cell => cell?.day === 14)?.reward, paid)
 assert.equal(cards.find(cell => cell?.day === 19)?.today, true)
 assert.equal(cards.find(cell => cell?.day === 20)?.future, true)
 assert.equal(cards.at(-1), null)
 assert.equal(calendarCells('2028-02', '2028-03-01', []).filter(Boolean).length, 29)
 assert.equal(shiftMonth('2026-12', 1), '2027-01')
 assert.equal(shiftMonth('2026-01', -1), '2025-12')
 assert.equal(money('12.34000001', '¥'), '¥12.34000001')
})

test('check-in unlocks a tier and only the separate receipt pays it, even on refresh failure', () => {
 const status = {
  day: '2026-12-14', checked_in: false, balance: '2.00', total_welfare: '8.00', next_sequence: 20,
  calendar: { month: '2026-12', days: [], reward: '2.00', monthly_days: 13, claimed_bonus: '0.00' },
  rules: { milestones: [{ days: 14, amount: '3.00', state: 'locked' }] },
 } as unknown as WelfareStatus
 const signed = {
  type: 'checkin', sequence: 20, day: status.day, monthly_day: 14,
  amount: '0.10', unlocked_bonus: '3.00000001', balance_after: '2.10',
 } as Event
 applyReceipt(status, signed)
 assert.equal(status.checked_in, true)
 assert.equal(status.balance, '2.10')
 assert.equal(status.calendar.monthly_days, 14)
 assert.deepEqual(status.rules.milestones[0], { days: 14, amount: '3.00000001', state: 'claimable' })
 const claimed = {
  type: 'claim', sequence: 21, day: status.day, milestone_days: 14,
  amount: '3.00000001', balance_after: '5.10000001',
 } as Event
 applyReceipt(status, claimed)
 applyReceipt(status, claimed)
 applyReceipt(status, signed)
 assert.equal(status.balance, '5.10000001')
 assert.equal(status.total_welfare, '11.10000001')
 assert.equal(status.calendar.reward, '5.10000001')
 assert.equal(status.calendar.claimed_bonus, '3.00000001')
 assert.equal(status.rules.milestones[0]?.state, 'claimed')
 assert.equal(status.calendar.days.length, 1)
 assert.equal(status.last_reward, signed)
 assert.equal(status.next_sequence, 22)
})
