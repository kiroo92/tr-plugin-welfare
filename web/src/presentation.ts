import { decimal, money, units } from './money.ts'
import type { Prize } from './api'

export function progress(amount: string, target: string): number {
 const maximum = units(target)
 if (maximum <= 0n) return 100
 const percentage = units(amount) * 10000n / maximum
 return Number(percentage < 0n ? 0n : percentage > 10000n ? 10000n : percentage) / 100
}

export function chanceRemainder(spent: string, step: string): string {
 return decimal(units(step) - units(spent) % units(step))
}

export function bestPrize(prizes: Prize[]): Prize | null {
 return prizes.reduce<Prize | null>((best, prize) => !best || units(prize.amount) > units(best.amount) ? prize : best, null)
}

export function prizeSummary(prizes: Prize[], noWin: string): string {
 const counts = new Map<string, number>()
 for (const prize of prizes) {
  const label = units(prize.amount) > 0n ? money(prize.amount) : noWin
  counts.set(label, (counts.get(label) || 0) + 1)
 }
 return Array.from(counts, ([label, count]) => count > 1 ? label + ' × ' + count : label).join(' · ')
}
