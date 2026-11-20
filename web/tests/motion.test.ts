import assert from 'node:assert/strict'
import test from 'node:test'
import { createRenderer, defineComponent, h, ref } from 'vue'
import { useWelfareMotion } from '../src/useWelfareMotion.ts'

test('reduced motion and unmount finish waits and release animations', async () => {
 const previousWindow = globalThis.window
 const previousMedia = globalThis.matchMedia
 let listener
 let finished = 0
 let cancelled = 0
 let removed = 0
 const media = { matches: false, addEventListener: (_, handler) => { listener = handler }, removeEventListener: () => { removed++ } }
 globalThis.window = { setTimeout }
 globalThis.matchMedia = () => media
 const renderer = createRenderer({
  createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
  insert() {}, remove() {}, setText() {}, setElementText() {}, patchProp() {},
  parentNode: () => null, nextSibling: () => null,
 })
 let motion
 const node = { animate: () => ({ finish() { finished++; this.onfinish?.() }, cancel() { cancelled++; this.oncancel?.() } }) }
 const app = renderer.createApp(defineComponent({ setup() { motion = useWelfareMotion(ref(null)); return () => h('div') } }))
 try {
  app.mount({})
  motion.pop(node)
  const preferenceWait = motion.wait(60000)
  media.matches = true
  listener()
  await preferenceWait
  assert.equal(motion.reduced.value, true)
  assert.equal(finished, 1)
  await motion.wait(60000)
  media.matches = false
  listener()
  motion.pop(node)
  const unmountWait = motion.wait(60000)
  app.unmount()
  await unmountWait
  assert.equal(cancelled, 1)
  assert.equal(removed, 1)
  motion.pop(node)
  await motion.wait(60000)
  assert.equal(cancelled, 1)
 } finally {
  app.unmount()
  if (previousWindow === undefined) delete globalThis.window
  else globalThis.window = previousWindow
  if (previousMedia === undefined) delete globalThis.matchMedia
  else globalThis.matchMedia = previousMedia
 }
})
