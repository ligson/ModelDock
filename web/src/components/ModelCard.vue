<template>
  <a-card size="small" class="model-card local-model-card">
    <template #title><span>{{ model.alias || model.name }}</span><a v-if="sourceURL(model.source, model.id)" class="model-source-link" :href="sourceURL(model.source, model.id)" target="_blank" rel="noreferrer" title="打开模型社区来源"><LinkOutlined /></a><small v-if="model.alias" class="model-original-name">{{ model.name }}</small></template>
    <template #extra><a-tag :color="model.available ? 'green' : 'red'">{{ model.available ? '可用' : '不可用' }}</a-tag></template>
    <a-space wrap><a-tag v-for="capability in capabilities" :key="capability" color="blue">{{ capability }}</a-tag><a-tag>{{ model.format }}</a-tag><a-tag v-if="model.quantization">{{ model.quantization }}</a-tag><a-tag v-if="model.parameters">{{ model.parameters }}</a-tag></a-space>
    <p class="muted path">{{ model.localPath || '来源模型，尚未安装' }}</p>
    <a-typography-text type="secondary">{{ model.managed ? '已纳入管理' : '仅扫描记录' }}</a-typography-text>
    <a-input v-if="editing" v-model:value="aliasDraft" size="small" class="alias-input" placeholder="模型别名" @press-enter="saveAlias" />
    <div class="model-card-actions"><a-space wrap><a-button size="small" @click="$emit('test', model)">测试</a-button><a-button v-if="model.format.toLowerCase() === 'safetensors' && model.available" size="small" @click="$emit('convert', model)">转换为 GGUF</a-button><a-button v-if="model.managed" size="small" @click="editing ? saveAlias() : startAlias()">{{ editing ? '保存别名' : '设置别名' }}</a-button><a-button v-if="model.managed" size="small" @click="$emit('unmanage', model)">取消管理</a-button><a-button v-else size="small" type="primary" @click="$emit('manage', model)">纳入管理</a-button><a-button size="small" danger @click="$emit('remove', model)">删除</a-button></a-space></div>
  </a-card>
</template>
<script setup lang="ts">
import { computed, ref } from 'vue'
import { LinkOutlined } from '@ant-design/icons-vue'
import type { ModelManifest } from '../types/api'
import { sourceURL } from '../utils/source'
const props = defineProps<{ model: ModelManifest }>()
const emit = defineEmits<{ test: [model: ModelManifest]; convert: [model: ModelManifest]; manage: [model: ModelManifest]; unmanage: [model: ModelManifest]; remove: [model: ModelManifest]; alias: [model: ModelManifest, alias: string] }>()
const editing = ref(false)
const aliasDraft = ref(props.model.alias || '')
function startAlias(){ aliasDraft.value=props.model.alias||''; editing.value=true }
function saveAlias(){ emit('alias', props.model, aliasDraft.value.trim()); editing.value=false }
const capabilities = computed(() => {
  const tasks = props.model.task || []
  if (tasks.length) return tasks
  const text = `${props.model.name} ${props.model.id}`.toLowerCase()
  if (/video|视频/.test(text)) return ['视频']
  if (/tts|voice|speech|audio|语音|声音/.test(text)) return ['声音']
  if (/image|diffusion|flux|图片/.test(text)) return ['图片']
  return ['文本']
})
</script>
