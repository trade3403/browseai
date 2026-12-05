<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import type RFB from '@novnc/novnc'

type ViewerState = 'idle' | 'connecting' | 'connected' | 'disconnecting' | 'closed' | 'failed'
const state = ref<ViewerState>('idle')
const screen = ref<HTMLElement>()
const secure = window.isSecureContext && window.location.protocol === 'https:' &&
  window.location.search === '' && window.location.hash === ''
let viewer: RFB | undefined
let generation = 0
let timer: ReturnType<typeof setTimeout> | undefined
const busy = computed(() => state.value === 'connecting' || state.value === 'connected' || state.value === 'disconnecting')
const labels: Record<ViewerState, string> = {
  idle: '尚未连接',
  connecting: '正在验证远程连接',
  connected: '已连接 · 只读',
  disconnecting: '正在断开',
  closed: '连接已断开',
  failed: '连接失败或授权失效',
}
function clearTimer() {
  if (timer !== undefined) clearTimeout(timer)
  timer = undefined
}
function clearScreen() {
  screen.value?.replaceChildren()
}
function finish(next: ViewerState) {
  ++generation
  clearTimer()
  viewer = undefined
  clearScreen()
  state.value = next
}
function closeView(next: 'closed' | 'failed' = 'closed') {
  clearTimer()
  clearScreen()
  const previous = viewer
  if (!previous) {
    finish(next)
    return
  }
  // The old generation cannot update state or reattach screen content.
  const id = ++generation
  state.value = 'disconnecting'
  previous.addEventListener('disconnect', () => {
    if (generation === id) finish(next)
  })
  try {
    previous.disconnect()
  } catch {
    // Do not permit another connection after uncertain teardown.
    state.value = 'disconnecting'
    return
  }
  if (generation === id) timer = setTimeout(() => {
    // Keep the viewer sealed until the page is reloaded if shutdown
    // could not be confirmed. Never create a second live connection.
    if (generation === id) {
      clearScreen()
      state.value = 'disconnecting'
    }
  }, 5000)
}
async function connect() {
  if (!secure || busy.value || !screen.value) return
  const id = ++generation
  state.value = 'connecting'
  clearScreen()
  timer = setTimeout(() => {
    if (generation === id) closeView('failed')
  }, 12000)
  try {
    const { default: RemoteFrame } = await import('@novnc/novnc')
    if (generation !== id || state.value !== 'connecting' || !screen.value) return
    // No remote address, session credential or mode from URL parameters,
    // local storage or client configuration. The server owns admission.
    const remote = new RemoteFrame(screen.value, 'wss://' + window.location.host + '/browser/view/ws', {
      shared: true,
      wsProtocols: ['binary'],
    })
    viewer = remote
    remote.viewOnly = true
    remote.resizeSession = false
    remote.scaleViewport = true
    remote.focusOnClick = false
    remote.addEventListener('connect', () => {
      if (generation !== id) return
      clearTimer()
      state.value = 'connected'
    })
    remote.addEventListener('disconnect', () => {
      if (generation === id) finish(state.value === 'connecting' ? 'failed' : 'closed')
    })
    remote.addEventListener('credentialsrequired', () => {
      if (generation === id) closeView('failed')
    })
    remote.addEventListener('securityfailure', () => {
      if (generation === id) closeView('failed')
    })
  } catch {
    if (generation === id) closeView('failed')
  }
}
function dispose() {
  ++generation
  clearTimer()
  const previous = viewer
  viewer = undefined
  try { previous?.disconnect() } catch { /* teardown only */ }
  clearScreen()
  state.value = 'closed'
}
onMounted(() => window.addEventListener('pagehide', dispose))
onBeforeUnmount(() => {
  window.removeEventListener('pagehide', dispose)
  dispose()
})
</script>

<template>
  <main class="remote-view">
    <header class="view-header">
      <div>
        <h1>远程浏览器 · noVNC</h1>
        <p>只读查看，人工接管尚未开放</p>
      </div>
      <span role="status" data-testid="viewer-state">{{ labels[state] }}</span>
    </header>
    <div class="view-controls">
      <button :disabled="!secure || busy" @click="connect">连接远程画面</button>
      <button :disabled="state !== 'connecting' && state !== 'connected'" @click="closeView()">断开连接</button>
      <button disabled>人工接管</button>
      <a href="/">返回模拟工作台</a>
    </div>
    <p v-if="!secure" role="alert">仅允许无查询参数的 HTTPS 同源页面，请使用已授权的远程查看入口。</p>
    <p v-else-if="state === 'idle'">连接需要服务端授权，不输入或保存账号凭据。</p>
    <p v-else-if="state === 'disconnecting'">等待连接关闭；未确认关闭前禁止重连。</p>
    <p v-else-if="state === 'failed'">请检查会话授权或连接配置。</p>
    <div ref="screen" class="view-screen" data-testid="remote-screen" aria-label="只读远程浏览器画面" />
    <p class="view-note">画面仅在内存中显示；不录屏、不保存聊天正文或键盘输入。</p>
  </main>
</template>

<style scoped>
.remote-view { min-height: 100vh; background: #101923; color: #e5edf5; padding: 24px; box-sizing: border-box; display: flex; flex-direction: column; gap: 16px; }
.view-header { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 12px; }
.view-header h1 { font-size: 22px; margin: 0 0 6px; }
.view-header p, .view-note { color: #a9bbca; margin: 0; }
.view-controls { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.view-controls button { background: #253a50; color: #eef5ff; border: 1px solid #537493; border-radius: 6px; padding: 9px 14px; cursor: pointer; }
.view-controls button:disabled { opacity: .5; cursor: not-allowed; }
.view-controls a { color: #9acbff; }
.view-screen { background: #080e15; border: 1px solid #33465b; border-radius: 8px; overflow: hidden; min-height: 240px; height: min(70vh, 864px); }
</style>
