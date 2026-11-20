import { onBeforeUnmount, ref } from 'vue'
import type { Ref } from 'vue'

export function useWelfareMotion(root: Ref<HTMLElement | null>) {
 const media = matchMedia('(prefers-reduced-motion: reduce)')
 const reduced = ref(media.matches)
 const animations = new Set<Animation>()
 const waits = new Map<number, () => void>()
 let disposed = false
 function updatePreference(): void {
  reduced.value = media.matches
  if (reduced.value) {
   for (const animation of animations) animation.finish()
   for (const finish of waits.values()) finish()
  }
 }
 media.addEventListener('change', updatePreference)
 function wait(duration: number): Promise<void> {
  if (disposed || reduced.value) return Promise.resolve()
  return new Promise(resolve => {
   const timer = window.setTimeout(finish, duration)
   function finish(): void { clearTimeout(timer); waits.delete(timer); resolve() }
   waits.set(timer, finish)
  })
 }
 function animate(node: HTMLElement, frames: Keyframe[], duration: number, remove = false): void {
  if (disposed || reduced.value) { if (remove) node.remove(); return }
  const animation = node.animate(frames, { duration, easing: 'cubic-bezier(.2,.6,.3,1)' })
  animations.add(animation)
  function cleanup(): void { animations.delete(animation); if (remove) node.remove() }
  animation.onfinish = cleanup
  animation.oncancel = cleanup
 }
 function pop(node: HTMLElement | null): void {
  if (node) animate(node, [{ transform: 'scale(1)' }, { transform: 'scale(1.12)', offset: .4 }, { transform: 'scale(1)' }], 560)
 }
 function celebrate(anchor: HTMLElement | null, label: string, particles: boolean): void {
  if (!anchor || !root.value || reduced.value || disposed) return
  const box = anchor.getBoundingClientRect()
  const float = document.createElement('span')
  float.className = 'welfare-float'
  float.textContent = label
  float.setAttribute('aria-hidden', 'true')
  float.style.left = box.left + box.width / 2 + 'px'
  float.style.top = box.top - 8 + 'px'
  root.value.append(float)
  animate(float, [{ transform: 'translate(-50%, 0)', opacity: 0 }, { transform: 'translate(-50%, -16px)', opacity: 1, offset: .25 }, { transform: 'translate(-50%, -54px)', opacity: 0 }], 1300, true)
  if (!particles) return
  for (let index = 0; index < 18; index++) {
   const dot = document.createElement('span')
   dot.className = 'welfare-particle' + (index % 3 === 0 ? ' is-gold' : '')
   dot.setAttribute('aria-hidden', 'true')
   dot.style.left = box.left + box.width / 2 + 'px'
   dot.style.top = box.top + box.height / 2 + 'px'
   root.value.append(dot)
   const angle = Math.random() * Math.PI * 2
   const distance = 40 + Math.random() * 70
   animate(dot, [{ transform: 'translate(0,0) scale(1)', opacity: 1 }, { transform: 'translate(' + Math.cos(angle) * distance + 'px,' + (Math.sin(angle) * distance - 28) + 'px) scale(.4) rotate(150deg)', opacity: 0 }], 700 + Math.random() * 400, true)
  }
 }
 function jump(target: string): void {
  const node = root.value?.querySelector<HTMLElement>('[data-section="' + target + '"]')
  if (!node) return
  node.scrollIntoView({ behavior: reduced.value ? 'auto' : 'smooth', block: 'start' })
  animate(node, [{ boxShadow: '0 0 0 3px var(--tr-color-brand)' }, { boxShadow: '0 0 0 3px transparent' }], 1200)
 }
 onBeforeUnmount(() => {
  disposed = true
  media.removeEventListener('change', updatePreference)
  for (const finish of waits.values()) finish()
  for (const animation of animations) animation.cancel()
 })
 return { reduced, wait, pop, celebrate, jump }
}
