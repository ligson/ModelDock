<template>
  <div class="page api-page">
    <a-page-header title="本地 API" sub-title="llama-server 原生 OpenAI 兼容接口" />
    <RuntimeError v-if="startError" :error="startError" />
    <a-tabs v-model:active-key="activeTab" class="api-tabs"><a-tab-pane key="service" tab="服务设置"><a-card title="服务连接" style="margin-top:16px">
      <a-alert type="info" show-icon message="llama-server 原生 OpenAI API" description="ModelDock 负责管理模型和参数，外部客户端直接连接 llama-server。API Key 会随启动参数传入。" />
      <a-space wrap class="auth-controls">
        <a-input-password class="api-key-input" v-model:value="key" placeholder="API Key，留空表示保持当前密钥" />
        <a-button type="primary" :loading="saving" @click="save">保存 API Key</a-button>
        <a-tag :color="keyConfigured ? 'green' : 'default'">{{ keyConfigured ? '已配置密钥' : '未配置密钥' }}</a-tag>
      </a-space>
      <a-alert class="service-status-alert" type="info" show-icon :message="nativeRunning ? 'llama-server 正在提供服务' : '请选择模型并启动 llama-server'" :description="nativeRunning ? `Base URL：${nativeURL}` : '外部客户端统一连接 llama-server 原生地址。'" />
      <a-space wrap class="base-url-row">
        <a-form-item label="API 端口"><a-input-number v-model:value="apiPort" :min="1" :max="65535" /></a-form-item>
        <a-form-item label="Base URL" class="base-url-field"><a-input :value="displayBaseURL" readonly /></a-form-item>
        <a-button class="copy-url-button" @click="copyBaseURL">复制地址</a-button>
      </a-space>
      <a-space wrap class="native-controls">
        <a-select v-model:value="selectedModelId" style="min-width:320px" placeholder="选择要启动的 GGUF 模型" :options="localGGUFModels" />
        <a-button type="primary" :loading="nativeStarting" :disabled="!selectedModelId" @click="startNative">启动本地模型服务</a-button>
        <a-button danger :disabled="!nativeRunning" @click="stopNative">停止本地模型服务</a-button>
        <a-button @click="refreshNativeStatus">刷新状态</a-button>
        <a-tag :color="nativeRunning ? 'green' : 'default'">{{ nativeRunning ? '服务运行中' : '服务未启动' }}</a-tag>
      </a-space>
    </a-card></a-tab-pane><a-tab-pane key="parameters" tab="模型参数"><a-card title="模型服务参数" style="margin-top:16px">
      <a-alert type="info" show-icon :message="`当前平台推荐：上下文 ${engine?.recommendedContext || 4096} · GPU 层数 ${engine?.recommendedGpuLayers ?? 99}`" description="基础配置适合大多数用户。修改后重新启动 llama-server 才会生效。" />
      <a-space wrap class="parameter-row">
        <a-form-item label="上下文长度"><a-input-number v-model:value="contextSize" :min="512" :max="524288" :step="512" /></a-form-item>
        <a-form-item label="GPU 层数"><a-input-number v-model:value="gpuLayers" :min="0" :max="999" /></a-form-item>
        <a-form-item label="最大输出 token"><a-input-number v-model:value="maxTokens" :min="128" :max="32768" :step="128" /></a-form-item>
        <a-checkbox v-model:checked="flashAttention">启用 Flash Attention</a-checkbox>
      </a-space>
      <a-collapse ghost>
        <a-collapse-panel key="advanced" header="高级启动参数">
          <a-typography-text type="secondary">参数会直接传给 llama-server，并按 macOS、Windows、Linux 分开保存。</a-typography-text>
          <a-space wrap class="parameter-row">
            <a-form-item label="生成线程"><a-input-number v-model:value="threads" :min="0" :max="512" /></a-form-item>
            <a-form-item label="批处理线程"><a-input-number v-model:value="threadsBatch" :min="0" :max="512" /></a-form-item>
            <a-form-item label="逻辑批大小"><a-input-number v-model:value="batchSize" :min="128" :max="131072" :step="128" /></a-form-item>
            <a-form-item label="物理批大小"><a-input-number v-model:value="ubatchSize" :min="32" :max="32768" :step="32" /></a-form-item>
            <a-form-item label="并行会话数"><a-input-number v-model:value="parallel" :min="-1" :max="128" /></a-form-item>
            <a-checkbox v-model:checked="continuousBatching">连续批处理</a-checkbox>
            <a-checkbox v-model:checked="mmap">内存映射</a-checkbox>
            <a-checkbox v-model:checked="mlock">锁定模型内存</a-checkbox>
            <a-select v-model:value="numa" style="width:150px" :options="[{label:'NUMA 默认',value:'none'},{label:'NUMA isolate',value:'isolate'},{label:'NUMA numactl',value:'numactl'}]" />
          </a-space>
        </a-collapse-panel>
      </a-collapse>
      <a-button type="primary" :loading="runtimeSaving" @click="saveRuntime">保存模型服务参数</a-button>
    </a-card></a-tab-pane><a-tab-pane key="logs" tab="运行日志"><a-card title="运行日志" style="margin-top:16px"><a-button style="margin-bottom:12px" @click="refreshNativeStatus">刷新日志</a-button><pre class="runtime-log">{{ nativeLog || '服务尚未启动，暂无日志' }}</pre></a-card></a-tab-pane><a-tab-pane key="metrics" tab="Token 统计"><a-card title="Token 统计" style="margin-top:16px">
      <a-button style="margin-bottom:12px" @click="loadMetrics">刷新统计</a-button>
      <a-typography-text type="secondary">累计数据来自 SQLite，跨 llama-server 重启保留。实时速度和处理中请求来自当前服务采样。</a-typography-text>
      <a-row :gutter="12" class="summary-grid">
        <a-col :xs="12" :md="6"><a-statistic title="处理中请求" :value="metric('llamacpp:requests_processing')" /></a-col>
        <a-col :xs="12" :md="6"><a-statistic title="累计输入 token（未缓存）" :value="summary.promptTokens || 0" :formatter="formatMillions" /></a-col>
        <a-col :xs="12" :md="6"><a-statistic title="累计缓存复用 token" :value="summary.cachedTokens || 0" :formatter="formatMillions" /></a-col>
        <a-col :xs="12" :md="6"><a-statistic title="累计输出 token" :value="summary.predictedTokens || 0" :formatter="formatMillions" /></a-col>
        <a-col :xs="12" :md="6"><a-statistic title="实时生成速度" :value="realtimeSpeed" suffix=" token/s" :precision="1" /></a-col>
        <a-col :xs="12" :md="6"><a-statistic title="今日输入 token" :value="summary.todayPromptTokens || 0" :formatter="formatMillions" /></a-col>
        <a-col :xs="12" :md="6"><a-statistic title="今日输出 token" :value="summary.todayPredictedTokens || 0" :formatter="formatMillions" /></a-col>
        <a-col :xs="12" :md="6"><a-statistic title="今日总 token" :value="(summary.todayPromptTokens || 0) + (summary.todayPredictedTokens || 0)" :formatter="formatMillions" /></a-col>
      </a-row>
      <a-row :gutter="12" class="summary-grid call-summary-grid">
        <a-col :xs="12" :md="6"><a-statistic title="累计调用次数" :value="callSummary.totalCalls || 0" /></a-col>
        <a-col :xs="12" :md="6"><a-statistic title="今日调用次数" :value="callSummary.todayCalls || 0" /></a-col>
        <a-col :xs="12" :md="6"><a-statistic title="平均耗时" :value="callSummary.averageLatencyMs || 0" suffix=" ms" :precision="0" /></a-col>
        <a-col :xs="12" :md="6"><a-statistic title="今日平均耗时" :value="callSummary.todayAverageLatencyMs || 0" suffix=" ms" :precision="0" /></a-col>
      </a-row>
      <div class="trend-grid">
        <a-card title="最近 7 天 Token 使用量" class="trend-card">
          <div class="chart-legend"><span><i class="legend-dot input-dot" />输入</span><span><i class="legend-dot output-dot" />输出</span></div>
          <div class="bar-chart"><div v-for="day in callSummary.days" :key="day.date" class="bar-column" :title="`${day.date}：${formatMillions(day.totalTokens)} token`"><div class="bar-value">{{ formatMillions(day.totalTokens) }}</div><div class="bar-track"><div class="bar-stack"><span class="bar-segment input-segment" :style="{ height: `${tokenHeight(day.inputTokens)}%` }" /><span class="bar-segment output-segment" :style="{ height: `${tokenHeight(day.outputTokens)}%` }" /></div></div><span class="bar-label">{{ dayLabel(day.date) }}</span></div></div>
        </a-card>
        <a-card title="最近 7 天调用次数" class="trend-card">
          <div class="chart-legend"><span><i class="legend-dot call-dot" />请求次数</span></div>
          <div class="bar-chart"><div v-for="day in callSummary.days" :key="day.date" class="bar-column" :title="`${day.date}：${day.calls} 次调用`"><div class="bar-value">{{ day.calls }}</div><div class="bar-track"><span class="bar-single call-segment" :style="{ height: `${callHeight(day.calls)}%` }" /></div><span class="bar-label">{{ dayLabel(day.date) }}</span></div></div>
        </a-card>
      </div>
      <a-typography-text type="secondary" class="summary-note">调用次数、耗时和七日趋势来自 ModelDock 已记录的 OpenAI 兼容 API 请求，数据保存在 SQLite 中。</a-typography-text>
    </a-card></a-tab-pane></a-tabs>
  </div>
</template>
<script setup lang="ts">
import RuntimeError from '../../components/RuntimeError.vue'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { api } from '../../services/api'
const activeTab=ref('service')
const summary=ref<Record<string,number>>({}); const realtimeSpeed=ref(0); const previousTokens=ref(0); const previousAt=ref(0)
const callSummary=ref<{ totalCalls:number; todayCalls:number; totalTokens:number; todayTokens:number; averageLatencyMs:number; todayAverageLatencyMs:number; days:Array<{date:string;calls:number;inputTokens:number;outputTokens:number;totalTokens:number}> }>({ totalCalls:0, todayCalls:0, totalTokens:0, todayTokens:0, averageLatencyMs:0, todayAverageLatencyMs:0, days:[] })
const key=ref(''); const keyConfigured=ref(false); const saving=ref(false); const metrics=ref<Record<string,number>>({}); const models=ref<any[]>([]); const selectedModelId=ref(''); const nativeRunning=ref(false); const nativeURL=ref(''); const nativeLog=ref(''); const nativeStarting=ref(false); const runtimeSaving=ref(false); const engine=ref<any>(); const apiPort=ref(8686); const contextSize=ref(4096); const gpuLayers=ref(99); const maxTokens=ref(2048); const flashAttention=ref(true); const threads=ref(0); const threadsBatch=ref(0); const batchSize=ref(2048); const ubatchSize=ref(512); const parallel=ref(-1); const continuousBatching=ref(true); const mmap=ref(true); const mlock=ref(false); const numa=ref('none'); let logTimer:number|undefined
const localGGUFModels=computed(()=>models.value.filter(item=>item.managed&&item.available&&item.format==='gguf').map(item=>({label:item.alias||item.name,value:item.id})))
watch(nativeRunning, running => { if (running && localStorage.getItem('modeldock-llama-model')) selectedModelId.value=localStorage.getItem('modeldock-llama-model')||'' })
watch(selectedModelId, value => { if (value) localStorage.setItem('modeldock-llama-model', value) })
const displayBaseURL=computed(()=>nativeURL.value||`http://127.0.0.1:${apiPort.value}/v1`)
const speed = computed(()=>{ const seconds=metric('llamacpp:tokens_predicted_seconds_total'); return seconds>0?metric('llamacpp:tokens_predicted_total')/seconds:0 })
function metric(name:string){ return Math.round(metrics.value[name]||0) }
function formatMillions(value:any){const number=Number(value||0);return number>=1000000?`${(number/1000000).toFixed(2)} M` : number.toLocaleString()}
const maxDailyTokens=computed(()=>Math.max(1,...callSummary.value.days.map(day=>Math.max(day.inputTokens,day.outputTokens))))
const maxDailyCalls=computed(()=>Math.max(1,...callSummary.value.days.map(day=>day.calls)))
function tokenHeight(value:number){return Math.max(0,Math.min(100,Number(value||0)*100/maxDailyTokens.value))}
function callHeight(value:number){return Math.max(0,Math.min(100,Number(value||0)*100/maxDailyCalls.value))}
function dayLabel(value:string){return value.slice(5).replace('-','/')}
async function load(){const [config, modelList, status, runtimes]=await Promise.all([api.apiConfig(), api.models(), api.llamaStatus(), api.runtimeEngines()]);keyConfigured.value=config.keyConfigured;models.value=modelList;nativeRunning.value=status.running;nativeURL.value=status.openAIBaseURL;nativeLog.value=status.log||'';engine.value=runtimes.engines.find((item:any)=>item.name==='llama.cpp');if(engine.value){apiPort.value=engine.value.apiPort||8686;contextSize.value=engine.value.contextSize||engine.value.recommendedContext||4096;gpuLayers.value=engine.value.gpuLayers??engine.value.recommendedGpuLayers??99;maxTokens.value=engine.value.maxTokens||2048;flashAttention.value=engine.value.flashAttention??true;threads.value=engine.value.threads||0;threadsBatch.value=engine.value.threadsBatch||0;batchSize.value=engine.value.batchSize||2048;ubatchSize.value=engine.value.ubatchSize||512;parallel.value=engine.value.parallel??-1;continuousBatching.value=engine.value.continuousBatching??true;mmap.value=engine.value.mmap??true;mlock.value=engine.value.mlock??false;numa.value=engine.value.numa||'none'}await loadMetrics();syncLogPolling()}
async function loadMetrics(){try{const next=await api.llamaMetrics();const now=Date.now();const tokens=Number(next['llamacpp:tokens_predicted_total']||0);if(previousAt.value>0&&now>previousAt.value){realtimeSpeed.value=Math.max(0,(tokens-previousTokens.value)*1000/(now-previousAt.value))}previousTokens.value=tokens;previousAt.value=now;metrics.value=next;const [tokenSummary, requestSummary]=await Promise.all([api.llamaTokenSummary(),api.apiSummary()]);summary.value=tokenSummary;callSummary.value=requestSummary}catch{metrics.value={}}}
async function save(){saving.value=true;try{const result=await api.saveAPIConfig({enabled:true,key:key.value});keyConfigured.value=result.keyConfigured;key.value='';message.success('llama-server API 设置已保存')}catch(error){message.error(error instanceof Error?error.message:'保存 API 设置失败')}finally{saving.value=false}}
async function saveRuntime(){runtimeSaving.value=true;try{const result=await api.saveRuntimeEngine({path:engine.value?.path||'',mode:engine.value?.mode||'cuda',apiPort:apiPort.value,contextSize:contextSize.value,gpuLayers:gpuLayers.value,maxTokens:maxTokens.value,flashAttention:flashAttention.value,threads:threads.value,threadsBatch:threadsBatch.value,batchSize:batchSize.value,ubatchSize:ubatchSize.value,parallel:parallel.value,continuousBatching:continuousBatching.value,mmap:mmap.value,mlock:mlock.value,numa:numa.value,ropeScaling:engine.value?.ropeScaling||'none',ropeScale:engine.value?.ropeScale||'',ropeFreqBase:engine.value?.ropeFreqBase||'',ropeFreqScale:engine.value?.ropeFreqScale||'',cacheTypeK:engine.value?.cacheTypeK||'auto',cacheTypeV:engine.value?.cacheTypeV||'auto',seed:engine.value?.seed||'',threadsHttp:engine.value?.threadsHttp||0,keep:engine.value?.keep||0,noKvOffload:engine.value?.noKvOffload||false,splitMode:engine.value?.splitMode||'auto',tensorSplit:engine.value?.tensorSplit||'',mainGpu:engine.value?.mainGpu??-1});engine.value=result.engines.find((item:any)=>item.name==='llama.cpp');message.success('模型服务参数已保存，请重新启动模型服务')}catch(error){message.error(error instanceof Error?error.message:'保存模型服务参数失败')}finally{runtimeSaving.value=false}}
const startError = ref('')
async function startNative(){startError.value='';nativeStarting.value=true;try{const result=await api.startLlama(selectedModelId.value);nativeRunning.value=true;nativeURL.value=result.openAIBaseURL;syncLogPolling();message.success(`本地模型服务已启动：${result.openAIBaseURL}`)}catch(error){startError.value=error instanceof Error?error.message:'启动本地模型服务失败'}finally{nativeStarting.value=false}}
async function stopNative(){try{await api.stopLlama();nativeRunning.value=false;nativeURL.value='';nativeLog.value='';syncLogPolling();message.success('本地模型服务已停止')}catch(error){message.error(error instanceof Error?error.message:'停止本地模型服务失败')}}
async function refreshNativeStatus(){try{const status=await api.llamaStatus();nativeRunning.value=status.running;nativeURL.value=status.openAIBaseURL;nativeLog.value=status.log||'';await loadMetrics();syncLogPolling()}catch(error){message.error(error instanceof Error?error.message:'读取本地模型服务状态失败')}}
async function copyBaseURL(){try{await navigator.clipboard.writeText(displayBaseURL.value);message.success('Base URL 已复制')}catch{message.warning('复制失败，请手动选择地址')}}
function syncLogPolling(){if(logTimer)window.clearInterval(logTimer);if(nativeRunning.value)logTimer=window.setInterval(()=>{refreshNativeStatus()},2000)}
onMounted(()=>{ selectedModelId.value=localStorage.getItem('modeldock-llama-model')||''; load() })
onUnmounted(()=>{if(logTimer)window.clearInterval(logTimer)})
</script>
<style scoped>
.api-page{max-width:1280px}.summary-grid{row-gap:12px}.summary-grid :deep(.ant-statistic){padding:14px 16px;background:color-mix(in srgb,var(--theme-bg) 55%,var(--theme-surface));border:1px solid var(--theme-border);border-radius:10px}.summary-grid :deep(.ant-statistic-title),.summary-grid :deep(.ant-statistic-content){color:var(--theme-text)}.api-page :deep(.ant-table){background:var(--theme-surface);color:var(--theme-text)}.api-page :deep(.ant-table-container),.api-page :deep(.ant-table-thead > tr > th),.api-page :deep(.ant-table-tbody > tr > td){border-color:var(--theme-border)}.api-page :deep(.ant-table-thead > tr > th){background:color-mix(in srgb,var(--theme-bg) 75%,var(--theme-surface));color:var(--theme-text);white-space:nowrap}.api-page :deep(.ant-table-tbody > tr > td){background:var(--theme-surface);color:var(--theme-text)}.api-page :deep(.ant-table-tbody > tr:hover > td){background:color-mix(in srgb,var(--theme-accent) 10%,var(--theme-surface))}.api-page :deep(.ant-pagination-item a),.api-page :deep(.ant-pagination-prev button),.api-page :deep(.ant-pagination-next button){color:var(--theme-text)}
.auth-controls{display:flex;width:100%;margin:20px 0;gap:12px;row-gap:12px;align-items:center}.auth-controls .api-key-input{max-width:520px;min-width:280px;flex:1}.service-status-alert{margin-top:24px}.native-controls{display:flex;width:100%;margin-top:20px;margin-bottom:16px;gap:12px;row-gap:12px;align-items:center}.native-controls :deep(.ant-select){min-width:280px;max-width:100%;flex:1}.native-controls :deep(.ant-btn){min-width:140px}.native-log-panel{margin-bottom:12px}.runtime-log{max-height:360px;overflow:auto;margin-top:12px;padding:14px;background:color-mix(in srgb,var(--theme-bg) 78%,#000);color:var(--theme-text);white-space:pre-wrap;overflow-wrap:anywhere;border-radius:8px;font-size:12px;line-height:1.55}
.parameter-row{display:flex;width:100%;align-items:flex-end;row-gap:12px;margin:16px 0}.parameter-row :deep(.ant-form-item){margin-bottom:0}
.base-url-row{display:flex;width:100%;align-items:flex-end;row-gap:12px;margin-top:20px}.base-url-row :deep(.ant-form-item){margin-bottom:0}.base-url-field{min-width:360px;flex:1}.copy-url-button{margin-bottom:0}
.api-page :deep(.ant-collapse){background:transparent;border-color:var(--theme-border)}.api-page :deep(.ant-collapse-header),.api-page :deep(.ant-collapse-header-text){color:var(--theme-text)!important}.api-page :deep(.ant-collapse-expand-icon),.api-page :deep(.ant-collapse-arrow){color:var(--theme-muted)!important}.api-page :deep(.ant-collapse-content){background:transparent;color:var(--theme-text);border-top-color:var(--theme-border)}
.call-summary-grid{margin-top:12px}.trend-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px;margin-top:18px}.trend-card :deep(.ant-card-body){padding:16px}.chart-legend{display:flex;gap:18px;margin-bottom:12px;color:var(--theme-muted);font-size:12px}.legend-dot{display:inline-block;width:8px;height:8px;border-radius:50%;margin-right:6px}.input-dot,.input-segment{background:#6f9cff}.output-dot,.output-segment{background:#35c9a1}.call-dot,.call-segment{background:#f2a65a}.bar-chart{display:flex;align-items:flex-end;gap:8px;height:190px;padding-top:18px}.bar-column{display:flex;flex:1;min-width:0;height:100%;flex-direction:column;align-items:center;justify-content:flex-end;gap:6px}.bar-value{height:18px;color:var(--theme-muted);font-size:10px;white-space:nowrap;overflow:hidden;max-width:100%;text-overflow:ellipsis}.bar-track{display:flex;align-items:flex-end;justify-content:center;width:100%;height:140px;border-bottom:1px solid var(--theme-border);background:linear-gradient(to top,color-mix(in srgb,var(--theme-border) 35%,transparent) 1px,transparent 1px);background-size:100% 35px}.bar-stack{display:flex;align-items:flex-end;justify-content:center;width:min(30px,70%);height:100%;gap:2px}.bar-segment,.bar-single{display:block;width:100%;border-radius:4px 4px 0 0;transition:height .25s ease}.bar-label{color:var(--theme-muted);font-size:10px;white-space:nowrap}.summary-note{display:block;margin-top:16px}
@media (max-width:760px){.trend-grid{grid-template-columns:1fr}.bar-chart{gap:4px}}
</style>
