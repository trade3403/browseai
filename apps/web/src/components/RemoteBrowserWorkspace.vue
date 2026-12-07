<script setup lang="ts">
import { ref } from 'vue'
import RemoteBrowserView from './RemoteBrowserView.vue'

const split = ref(false)
const secondBusy = ref(false)
const secure = window.isSecureContext && window.location.protocol === 'https:' &&
  window.location.search === '' && window.location.hash === ''
function toggleSplit() {
  if (!secure || secondBusy.value) return
  split.value = !split.value
}
</script>

<template>
  <main class="browser-workspace">
    <div class="workspace-toolbar">
      <button :disabled="!secure || secondBusy" @click="toggleSplit">{{ split ? '关闭分屏' : '开启分屏' }}</button>
      <span v-if="split">第二窗口仅只读，仍由服务端授权；关闭分屏前请断开第二窗口。</span>
    </div>
    <div class="workspace-panes" :class="{split}" data-testid="workspace-panes">
      <RemoteBrowserView />
      <RemoteBrowserView v-if="split" read-only-pane @busy="secondBusy = $event" />
    </div>
  </main>
</template>

<style scoped>
.browser-workspace { min-height: 100vh; background: #101923; color: #e5edf5; }
.workspace-toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; padding: 12px 24px 0; }
.workspace-toolbar button { background: #253a50; color: #eef5ff; border: 1px solid #537493; border-radius: 6px; padding: 9px 14px; }
.workspace-toolbar button:disabled { opacity: .5; }
.workspace-panes { display: grid; grid-template-columns: minmax(0, 1fr); }
.workspace-panes.split { grid-template-columns: repeat(2, minmax(0, 1fr)); }
@media (max-width: 900px) { .workspace-panes.split { grid-template-columns: minmax(0, 1fr); } }
</style>
