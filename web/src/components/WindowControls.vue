<template>
  <div class="window-controls">
    <a-button type="text" aria-label="最小化" @click="runtime.WindowMinimise()"><MinusOutlined /></a-button>
    <a-button type="text" :aria-label="maximised ? '还原' : '最大化'" @click="runtime.WindowToggleMaximise()">
      <CopyOutlined v-if="maximised" /><BorderOutlined v-else />
    </a-button>
    <a-button type="text" aria-label="关闭" class="window-close" @click="runtime.Quit()"><CloseOutlined /></a-button>
  </div>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { BorderOutlined, CloseOutlined, CopyOutlined, MinusOutlined } from '@ant-design/icons-vue'
import type { WindowRuntime } from '../services/desktop'

const props = defineProps<{ runtime: WindowRuntime }>()
const maximised = ref(false)
async function syncWindow() {
  maximised.value = await props.runtime.WindowIsMaximised()
}
onMounted(() => {
  syncWindow()
  window.addEventListener('resize', syncWindow)
})
onUnmounted(() => window.removeEventListener('resize', syncWindow))
</script>
