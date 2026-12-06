<template><div class="page"><a-page-header title="本地模型" sub-title="数据库索引中的模型记录" extra=""><template #extra><a-button type="primary" :loading="scanning" @click="scan">扫描模型目录</a-button></template></a-page-header><div class="local-controls"><a-alert v-if="notice" :message="notice" type="info" show-icon closable @close="notice=''" /><a-alert v-if="ollamaModels.length" message="Ollama 模型也已纳入统一模型索引，可在模型交互中直接使用。" type="info" show-icon /><a-alert v-if="conversionHint" :message="conversionHint" type="info" show-icon /><a-space wrap class="capability-filter"><a-button v-for="item in capabilities" :key="item" :type="capability === item ? 'primary' : 'default'" @click="capability = item">{{ item }}</a-button></a-space></div><a-row :gutter="16" class="model-grid"><a-col :xs="24" :lg="8" v-for="model in filteredModels" :key="model.id"><ModelCard :model="model" @test="test" @convert="convert" @manage="manage" @unmanage="unmanage" @remove="remove" @alias="setAlias" /></a-col></a-row><a-empty v-if="!filteredModels.length" description="没有匹配的本地模型" /></div></template>
<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { message, Modal } from 'ant-design-vue'
import ModelCard from '../../components/ModelCard.vue'; import { api } from '../../services/api'; import type { ModelManifest } from '../../types/api'
const models=ref<ModelManifest[]>([]); const scanning=ref(false); const notice=ref(''); const conversionHint=ref(''); const capability=ref('全部'); const managedModels = computed(() => models.value.filter(item => item.source === 'local' || item.source === 'ollama' || (item.available && !!item.localPath))); const capabilities = ['全部','文本','图片','视频','声音','编程']; const filteredModels = computed(() => capability.value === '全部' ? managedModels.value : managedModels.value.filter(item => (item.task || []).some(task => task.includes(capability.value)))); const ollamaModels = computed(() => models.value.filter(item => item.source === 'ollama'))
async function load(){models.value=await api.models()}; async function scan(){scanning.value=true;try{await api.scan();await load();message.success('扫描完成')}finally{scanning.value=false}}
async function test(m:ModelManifest){const result=await api.testModel(m.id);message[result.status==='available'?'success':'error'](result.detail)}
async function convert(m:ModelManifest){try{const job=await api.convertModel(m.id);conversionHint.value=`${m.alias||m.name} 已加入转换队列。转换需要本机 Python、llama.cpp 官方 convert_hf_to_gguf.py 和 llama-quantize，完成后会自动出现一个可供 llama.cpp/Ollama 使用的 GGUF 模型。`;let checks=0;const timer=window.setInterval(async()=>{checks++;try{const state=await api.conversion(job.id);if(state.status==='completed'){window.clearInterval(timer);conversionHint.value=`${m.alias||m.name} 已转换完成，GGUF 模型已纳入管理。`;await load();message.success('SafeTensors 已转换为 GGUF')}else if(state.status==='failed'||checks>=180){window.clearInterval(timer);conversionHint.value=state.error||'转换失败，请检查运行时设置中的 llama.cpp 路径和转换脚本';message.error(state.error||'SafeTensors 转换失败')}}catch{if(checks>=180)window.clearInterval(timer)}},2000)}catch(error){message.error(error instanceof Error?error.message:'创建转换任务失败')}}
async function setAlias(m:ModelManifest, alias:string){try{await api.setModelAlias(m.id, alias);await load();message.success(alias?'模型别名已保存':'已清除模型别名')}catch(error){message.error(error instanceof Error?error.message:'保存模型别名失败')}}
async function manage(m:ModelManifest){await api.manage(m);await load();message.success('已纳入管理')}; async function unmanage(m:ModelManifest){await api.unmanage(m.id);await load();message.success('已取消管理')}
function remove(m:ModelManifest){Modal.confirm({title:'删除模型',content:m.managed?'是否同时删除磁盘文件？此操作无法撤销。':'只从索引中移除，保留磁盘文件。',okText:'继续',cancelText:'取消',async onOk(){await api.deleteModel(m.id,m.managed);await load();message.success('处理完成')}})}
onMounted(load)
</script>
<style scoped>
.page { max-width: 1280px; margin: 0 auto; min-width: 0; }
.local-controls { display: flex; flex-direction: column; gap: 24px; width: 100%; min-width: 0; margin-bottom: 28px; }
.capability-filter { display: flex; flex: none; position: relative; z-index: 1; margin: 0; padding: 0; }
.model-grid { margin-top: 0; row-gap: 16px; }
.page :deep(.ant-row) { align-items: stretch; }
.page :deep(.ant-col) { display: flex; min-width: 0; }
.page :deep(.local-model-card) { width: 100%; height: 100%; min-width: 0; }
.page :deep(.local-model-card .ant-card-head-title) { min-width: 0; overflow-wrap: anywhere; }
.page :deep(.local-model-card .ant-card-body) { min-width: 0; }
.page :deep(.local-model-card .path) { overflow-wrap: anywhere; word-break: break-word; }
.page :deep(.local-model-card .model-card-actions .ant-space) { width:100%; }
</style>
