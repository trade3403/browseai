<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type RFB from '@novnc/novnc'

const props = defineProps<{readOnlyPane?: boolean}>()
const emit = defineEmits<{busy: [value: boolean]}>()
const panel = ref<HTMLElement>()
const fullscreen = ref(false)
const fullscreenError = ref(false)
let refreshing = false
type ViewerState = 'idle' | 'connecting' | 'connected' | 'disconnecting' | 'closed' | 'failed'
type ViewerMode = 'view' | 'control'
const state = ref<ViewerState>('idle')
const mode = ref<ViewerMode>('view')
const confirming = ref(false)
// A manual attempt is single-use on this page. A fresh trusted admission
// is required after it ends; no automatic reconnect or mode downgrade.
const controlAttempted = ref(false)
const screen = ref<HTMLElement>()
const secure = window.isSecureContext && window.location.protocol === 'https:' &&
  window.location.search === '' && window.location.hash === ''
let viewer: RFB | undefined
let generation = 0
let timer: ReturnType<typeof setTimeout> | undefined
const busy = computed(() => state.value === 'connecting' || state.value === 'connected' || state.value === 'disconnecting')
watch(busy, value => emit('busy', value), {flush: 'sync'})
const canStart = computed(() => secure && !busy.value && !controlAttempted.value && !confirming.value)
const labels: Record<ViewerState, string> = {
  idle: '尚未连接',
  connecting: '正在验证远程连接',
  connected: '已连接 · 只读',
  disconnecting: '正在断开',
  closed: '连接已断开',
  failed: '连接失败或授权失效',
}
const statusLabel = computed(() => state.value === 'connected' && mode.value === 'control'
  ? '已连接 · 人工接管' : labels[state.value])
function clearTimer() {
  if (timer !== undefined) clearTimeout(timer)
  timer = undefined
}
function clearScreen() {
  screen.value?.replaceChildren()
}
function syncFullscreen() {
  fullscreen.value = document.fullscreenElement === panel.value
}
async function toggleFullscreen() {
  if (!panel.value || !document.fullscreenEnabled) return
  fullscreenError.value = false
  try {
    if (document.fullscreenElement === panel.value) await document.exitFullscreen()
    else if (!document.fullscreenElement) await panel.value.requestFullscreen()
  } catch {
    fullscreenError.value = true
  }
}
function refreshView() {
  if (state.value !== 'connected' || mode.value !== 'view' || controlAttempted.value) return
  refreshing = true
  closeView()
}
function finish(next: ViewerState) {
  ++generation
  clearTimer()
  viewer = undefined
  clearScreen()
  state.value = next
  const reconnect = refreshing && next === 'closed'
  refreshing = false
  if (reconnect) void connect('view')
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
    previous.viewOnly = true
    previous.focusOnClick = false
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
function requestControl() {
  if (!props.readOnlyPane && canStart.value) confirming.value = true
}
function approveControl() {
  if (props.readOnlyPane || !confirming.value || !secure || busy.value || controlAttempted.value) return
  confirming.value = false
  void connect('control')
}
async function connect(requested: ViewerMode = 'view') {
  if (!canStart.value || !screen.value || (requested === 'control' && props.readOnlyPane)) return
  mode.value = requested
  if (requested === 'control') controlAttempted.value = true
  const id = ++generation
  state.value = 'connecting'
  clearScreen()
  timer = setTimeout(() => {
    if (generation === id) closeView('failed')
  }, 12000)
  try {
    const { default: RemoteFrame } = await import('@novnc/novnc')
    if (generation !== id || state.value !== 'connecting' || !screen.value) return
    // Fixed same-origin endpoints only. Selecting the control endpoint
    // is a request, not a grant; the server must authorize the handshake.
    const path = requested === 'control' ? '/browser/control/ws' : '/browser/view/ws'
    const remote = new RemoteFrame(screen.value, 'wss://' + window.location.host + path, {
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
      // Input becomes possible only on the explicitly approved control
      // connection, after the server has completed RFB admission.
      if (requested === 'control') {
        remote.viewOnly = false
        remote.focusOnClick = true
      }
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
  refreshing = false
  ++generation
  clearTimer()
  const previous = viewer
  viewer = undefined
  confirming.value = false
  if (previous) {
    try {
      previous.viewOnly = true
      previous.focusOnClick = false
      previous.disconnect()
    } catch { /* teardown only */ }
  }
  clearScreen()
  state.value = 'closed'
}
onMounted(() => {
  window.addEventListener('pagehide', dispose)
  document.addEventListener('fullscreenchange', syncFullscreen)
})
onBeforeUnmount(() => {
  window.removeEventListener('pagehide', dispose)
  document.removeEventListener('fullscreenchange', syncFullscreen)
  dispose()
})
</script>

<template>
  <section ref="panel" class="remote-view" :class="{'readonly-pane': readOnlyPane}">
    <header class="view-header">
      <div>
        <h1>{{ readOnlyPane ? '第二只读窗口' : '远程浏览器 · noVNC' }}</h1>
        <p>默认只读查看；人工接管需明确确认和服务端授权</p>
      </div>
      <span role="status" data-testid="viewer-state">{{ statusLabel }}</span>
    </header>
    <div class="view-controls">
      <button :disabled="!canStart" @click="connect()">连接远程画面</button>
      <button :disabled="state !== 'connecting' && state !== 'connected'" @click="closeView()">{{ mode === 'control' && busy ? '结束接管' : '断开连接' }}</button>
      <button v-if="!readOnlyPane" :disabled="!canStart" @click="requestControl">人工接管</button>
      <button :disabled="state !== 'connected' || mode !== 'view'" @click="refreshView">刷新只读画面</button>
      <button v-if="secure" @click="toggleFullscreen">{{ fullscreen ? '退出全屏' : '全屏' }}</button>
      <a href="/">返回模拟工作台</a>
    </div>
    <p v-if="fullscreenError" role="alert">浏览器拒绝全屏请求。</p>
    <section v-if="confirming" class="control-confirm" role="group" aria-label="人工接管确认">
      <p>接管后键盘和鼠标将发送到远程浏览器。只允许人工操作，不自动发送消息；服务端仍须授权。</p>
      <button @click="approveControl">确认申请接管</button>
      <button @click="confirming = false">取消申请</button>
    </section>
    <p v-if="!secure" role="alert">仅允许无查询参数的 HTTPS 同源页面，请使用已授权的远程查看入口。</p>
    <p v-else-if="state === 'idle'">连接需要服务端授权，不输入或保存账号凭据。</p>
    <p v-else-if="state === 'disconnecting'">等待连接关闭；未确认关闭前禁止重连。</p>
    <p v-else-if="state === 'failed'">请检查会话授权或连接配置。</p>
    <p v-if="controlAttempted && !busy" role="status">本次接管已结束或未获授权。请从可信入口重新获得授权，不自动重连。</p>
    <div ref="screen" class="view-screen" data-testid="remote-screen" :aria-label="state === 'connected' && mode === 'control' ? '人工接管远程浏览器画面' : '只读远程浏览器画面'" />
    <p class="view-note">画面仅在内存中显示；不录屏、不保存聊天正文或键盘输入。</p>
  </section>
</template>

<style scoped>
.remote-view { min-height: 100vh; background: #101923; color: #e5edf5; padding: 24px; box-sizing: border-box; display: flex; flex-direction: column; gap: 16px; }
.remote-view { min-width: 0; }
.remote-view:fullscreen { width: 100%; height: 100%; overflow: auto; }
.remote-view:fullscreen .view-screen { flex: 1; height: auto; }
.view-header { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 12px; }
.view-header h1 { font-size: 22px; margin: 0 0 6px; }
.view-header p, .view-note { color: #a9bbca; margin: 0; }
.view-controls { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.view-controls button, .control-confirm button { background: #253a50; color: #eef5ff; border: 1px solid #537493; border-radius: 6px; padding: 9px 14px; cursor: pointer; }
.view-controls button:disabled { opacity: .5; cursor: not-allowed; }
.control-confirm { border: 1px solid #537493; border-radius: 6px; padding: 12px; }
.control-confirm p { margin: 0 0 12px; }
.control-confirm button { margin-right: 12px; }
.view-controls a { color: #9acbff; }
.view-screen { background: #080e15; border: 1px solid #33465b; border-radius: 8px; overflow: hidden; min-height: 240px; height: min(70vh, 864px); }
</style>
