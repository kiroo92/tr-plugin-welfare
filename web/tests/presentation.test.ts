import assert from 'node:assert/strict'
import test from 'node:test'
import { decimal, money, units } from '../src/money.ts'
import { bestPrize, chanceRemainder, prizeSummary, progress } from '../src/presentation.ts'

test('amounts retain all eight decimals and large balances', () => {
 for (const value of ['0.00000001', '-0.00000001', '92233720368.54775807', '-92233720368.54775808']) assert.equal(decimal(units(value)), value)
 assert.equal(money('1.50000000'), '$1.50')
 assert.equal(money('-1234.00000001'), '-$1,234.00000001')
 for (const value of ['01', '1e2', '+1', '1.000000001', 'NaN', ' 1']) assert.throws(() => units(value))
})

test('spending progress clamps without losing money precision', () => {
 assert.equal(progress('5', '10'), 50)
 assert.equal(progress('30', '10'), 100)
 assert.equal(progress('-1', '10'), 0)
 assert.equal(progress('92233720368.54775807', '92233720368.54775807'), 100)
 assert.equal(progress('0', '0'), 100)
 assert.equal(chanceRemainder('0', '10'), '10.00000000')
 assert.equal(chanceRemainder('20', '10'), '10.00000000')
 assert.equal(chanceRemainder('19.99999999', '10'), '0.00000001')
})

test('configured slots may be sparse or unordered; summaries group equal amounts', () => {
 const prizes = [{slot: 5, amount: '0', name: 'No prize'}, {slot: 9, amount: '0.5', name: 'Small'}, {slot: 2, amount: '20', name: 'Big'}, {slot: 3, amount: '0.50000000', name: 'Small'}]
 assert.equal(bestPrize(prizes)?.slot, 2)
 assert.equal(bestPrize([]), null)
 assert.equal(prizeSummary(prizes, 'No prize'), 'No prize · $0.50 × 2 · $20.00')
})
