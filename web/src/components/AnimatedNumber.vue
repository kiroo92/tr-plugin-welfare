<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { decimal, money, units } from '../money'

const props = defineProps<{ value: string; amount?: boolean; symbol?: string }>()
const displayed = ref(props.amount ? units(props.value) : BigInt(props.value))
let frame = 0
const label = computed(() => {
 if (!props.amount) return displayed.value.toString()
 const precision = Math.max(2, (props.value.split('.')[1] || '').replace(/0+$/, '').length)
 const step = 10n ** BigInt(8 - precision)
 return money(decimal(displayed.value / step * step), props.symbol)
})
watch(() => props.value, value => {
 cancelAnimationFrame(frame)
 const target = props.amount ? units(value) : BigInt(value)
 const from = displayed.value
 if (matchMedia('(prefers-reduced-motion: reduce)').matches) { displayed.value = target; return }
 const start = performance.now()
 function tick(now: number): void {
  if (matchMedia('(prefers-reduced-motion: reduce)').matches) { displayed.value = target; return }
  const elapsed = Math.min(1, (now - start) / 650)
  const eased = BigInt(Math.round((1 - (1 - elapsed) ** 3) * 10000))
  displayed.value = from + (target - from) * eased / 10000n
  if (elapsed < 1) frame = requestAnimationFrame(tick)
  else displayed.value = target
 }
 frame = requestAnimationFrame(tick)
})
onBeforeUnmount(() => cancelAnimationFrame(frame))
</script>

<template><span :aria-label="amount ? money(value, symbol) : value"><span aria-hidden="true">{{ label }}</span></span></template>
