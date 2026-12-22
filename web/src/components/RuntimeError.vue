<template>
  <a-alert type="error" show-icon :message="summary">
    <template #description v-if="details || isLlama">
      <a-button v-if="isLlama" size="small" @click="openRuntime">前往运行时设置</a-button>
      <a-collapse v-if="details" ghost>
        <a-collapse-panel key="log" header="查看详细日志"><pre>{{ details }}</pre></a-collapse-panel>
      </a-collapse>
    </template>
    <template #action><slot /></template>
  </a-alert>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { openRuntime } from '../utils/llama'
const props = defineProps<{ error: string }>()
const clean = computed(() => props.error.replace(/\x1b\[[0-?]*[ -/]*[@-~]/g, ''))
const isLlama = computed(() => /llama[.-](cpp|server)|pre-tokenizer/i.test(clean.value))
const summary = computed(() => clean.value.split('原始信息：')[0].trim())
const details = computed(() => clean.value.split('原始信息：').slice(1).join('原始信息：').trim())
</script>

<style scoped>
pre { max-height:240px; overflow:auto; white-space:pre-wrap; overflow-wrap:anywhere; font-size:12px }
</style>
