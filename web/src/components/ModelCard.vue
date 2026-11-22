<template>
  <a-card size="small" class="model-card local-model-card">
    <template #title><span>{{ model.name }}</span><a v-if="sourceURL(model.source, model.id)" class="model-source-link" :href="sourceURL(model.source, model.id)" target="_blank" rel="noreferrer" title="打开模型社区来源"><LinkOutlined /></a></template>
    <template #extra><a-tag :color="model.available ? 'green' : 'red'">{{ model.available ? '可用' : '不可用' }}</a-tag></template>
    <a-space wrap><a-tag v-for="capability in capabilities" :key="capability" color="blue">{{ capability }}</a-tag><a-tag>{{ model.format }}</a-tag><a-tag v-if="model.quantization">{{ model.quantization }}</a-tag><a-tag v-if="model.parameters">{{ model.parameters }}</a-tag></a-space>
    <p class="muted path">{{ model.localPath || '来源模型，尚未安装' }}</p>
    <a-typography-text type="secondary">{{ model.managed ? '已纳入管理' : '仅扫描记录' }}</a-typography-text>
    <template #actions><a-button size="small" @click="$emit('test', model)">测试</a-button><a-button v-if="model.managed" size="small" @click="$emit('unmanage', model)">取消管理</a-button><a-button v-else size="small" type="primary" @click="$emit('manage', model)">纳入管理</a-button><a-button size="small" danger @click="$emit('remove', model)">删除</a-button></template>
  </a-card>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import { LinkOutlined } from '@ant-design/icons-vue'
import type { ModelManifest } from '../types/api'
import { sourceURL } from '../utils/source'
const props = defineProps<{ model: ModelManifest }>()
const capabilities = computed(() => {
  const tasks = props.model.task || []
  if (tasks.length) return tasks
  const text = `${props.model.name} ${props.model.id}`.toLowerCase()
  if (/video|视频/.test(text)) return ['视频']
  if (/tts|voice|speech|audio|语音|声音/.test(text)) return ['声音']
  if (/image|diffusion|flux|图片/.test(text)) return ['图片']
  return ['文本']
})
defineEmits<{ test: [model: ModelManifest]; manage: [model: ModelManifest]; unmanage: [model: ModelManifest]; remove: [model: ModelManifest] }>()
</script>
