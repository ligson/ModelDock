<template>
  <div class="page runtime-page">
    <a-page-header title="运行时设置" sub-title="管理 ModelDock 使用的本地推理引擎" />
    <a-card class="app-update-card" title="ModelDock 更新" :loading="appUpdateLoading">
      <template #extra><a-tag :color="appUpdate?.updateAvailable ? 'blue' : 'green'">{{ appUpdate?.updateAvailable ? '有新版本' : '已是最新' }}</a-tag></template>
      <div class="app-update-summary"><span>当前版本 {{ appUpdate ? `v${appUpdate.current.replace(/^v/, '')}` : '检查中' }}</span><span v-if="appUpdate">最新版本 v{{ appUpdate.tagName.replace(/^v/, '') }}</span><span v-if="appUpdate">{{ appUpdate.platform }}</span></div>
      <a-typography-text type="secondary">ModelDock 会从 GitHub Release 检查当前平台的更新包。下载完成后请退出当前程序，再替换文件并重新启动。</a-typography-text>
      <a-space wrap class="app-update-actions"><a-button :loading="appUpdateLoading" @click="checkAppUpdate">检查更新</a-button><a-button v-if="appUpdate?.updateAvailable" type="primary" :loading="appUpdateDownloading" @click="downloadAppUpdate">下载更新包</a-button><a-button v-if="appUpdate?.htmlURL" type="link" :href="appUpdate.htmlURL" target="_blank">查看 Release</a-button></a-space>
      <a-alert v-if="downloadedUpdatePath" type="success" show-icon :message="`更新包已下载：${downloadedUpdatePath}`" description="关闭 ModelDock 后替换当前程序。" />
    </a-card>
    <a-tabs v-model:active-key="section" class="runtime-tabs"><a-tab-pane key="llama" tab="llama.cpp" /><a-tab-pane key="ollama" tab="Ollama" /><a-tab-pane key="comfy" tab="ComfyUI" /><a-tab-pane key="media" tab="媒体封装" /><a-tab-pane key="other" tab="其它运行时" /></a-tabs>
    <a-card v-if="section === 'llama'" title="llama.cpp" :loading="loading">
      <template #extra><a-button :loading="scanning" @click="scan"><ReloadOutlined />扫描 PATH</a-button></template>
      <a-alert v-if="engine && !engine.installed" type="warning" show-icon message="尚未发现 llama.cpp" description="请扫描 PATH，或填写 llama-server 可执行文件（也可填写包含它的目录）。" />
      <a-descriptions v-if="engine" bordered :column="1" size="small">
        <a-descriptions-item label="状态"><a-tag :color="engine.installed ? 'green' : 'default'">{{ engine.installed ? '可用' : '未发现' }}</a-tag></a-descriptions-item>
        <a-descriptions-item label="版本">{{ engine.version || '未读取' }}</a-descriptions-item>
        <a-descriptions-item label="路径"><span class="runtime-path">{{ engine.path || '未配置' }}</span></a-descriptions-item>
        <a-descriptions-item label="发现来源">{{ engine.source }}</a-descriptions-item>
      </a-descriptions>
      <a-divider />
      <a-form layout="vertical">
        <a-form-item label="llama.cpp 路径"><a-input v-model:value="path" placeholder="例如 C:\\tools\\llama.cpp\\llama-server.exe" /></a-form-item>
        <a-space wrap>
          <a-form-item label="运行模式"><a-segmented v-model:value="mode" :options="[{ label: 'CUDA/GPU', value: 'cuda' }, { label: 'CPU', value: 'cpu' }]" /></a-form-item>
        </a-space>
        <a-alert type="info" show-icon message="模型服务参数已移至“本地 API”" description="请在本地 API 页面配置上下文、GPU 层数、最大输出和高级启动参数。这里保留 llama.cpp 路径、模式和端口设置。" />
      </a-form>
      <a-space wrap class="runtime-actions"><a-button type="primary" :loading="saving" @click="save">保存并检查</a-button><a-button disabled>手动导入 ZIP</a-button><a-button :loading="updatingLlama" @click="updateLlama">更新到最新版</a-button></a-space>
        <!-- 模型服务参数统一在本地 API 页面配置 -->
        <template v-if="false">
        <a-divider orientation="left">推理参数</a-divider>
        <a-alert type="info" show-icon :message="`推荐配置：上下文 ${engine?.recommendedContext || 4096} · GPU 层数 ${engine?.recommendedGpuLayers ?? 99}`" description="推荐值根据当前机器内存和显卡估算，可以直接修改。上下文越大占用内存越多，GPU 层数设为 0 表示 CPU。" />
        <a-space wrap>
          <a-form-item label="上下文长度"><a-input-number v-model:value="contextSize" :min="512" :max="524288" :step="512" /></a-form-item>
          <a-form-item label="GPU 层数"><a-input-number v-model:value="gpuLayers" :min="0" :max="999" /></a-form-item>
          <a-form-item label="最大输出 token"><a-input-number v-model:value="maxTokens" :min="128" :max="32768" :step="128" /></a-form-item>
        </a-space>
        <a-checkbox v-model:checked="flashAttention">启用 Flash Attention（运行时支持时）</a-checkbox>
        <a-divider orientation="left">高级启动参数（按当前操作系统保存）</a-divider>
        <a-typography-text type="secondary">这些参数会直接传给 llama-server。0 或空值表示使用运行时默认值，配置会分别保存到 macOS、Windows 和 Linux。</a-typography-text>
        <a-space wrap class="advanced-params">
          <a-form-item label="生成线程"><a-input-number v-model:value="threads" :min="0" :max="512" /></a-form-item>
          <a-form-item label="批处理线程"><a-input-number v-model:value="threadsBatch" :min="0" :max="512" /></a-form-item>
          <a-form-item label="逻辑批大小"><a-input-number v-model:value="batchSize" :min="128" :max="131072" :step="128" /></a-form-item>
          <a-form-item label="物理批大小"><a-input-number v-model:value="ubatchSize" :min="32" :max="32768" :step="32" /></a-form-item>
          <a-form-item label="并行会话数"><a-input-number v-model:value="parallel" :min="-1" :max="128" /></a-form-item>
        </a-space>
        <a-space wrap class="advanced-switches">
          <a-checkbox v-model:checked="continuousBatching">连续批处理</a-checkbox>
          <a-checkbox v-model:checked="mmap">内存映射（mmap）</a-checkbox>
          <a-checkbox v-model:checked="mlock">锁定模型内存（mlock）</a-checkbox>
          <a-select v-model:value="numa" style="width:150px" :options="[{label:'NUMA 默认',value:'none'},{label:'NUMA isolate',value:'isolate'},{label:'NUMA numactl',value:'numactl'}]" />
        </a-space>
        <a-space wrap class="advanced-params">
          <a-form-item label="RoPE 缩放"><a-select v-model:value="ropeScaling" style="width:150px" :options="[{label:'模型默认',value:'none'},{label:'linear',value:'linear'},{label:'YaRN',value:'yarn'}]" /></a-form-item>
          <a-form-item label="RoPE scale"><a-input v-model:value="ropeScale" placeholder="可选" /></a-form-item>
          <a-form-item label="RoPE 频率基数"><a-input v-model:value="ropeFreqBase" placeholder="可选" /></a-form-item>
          <a-form-item label="RoPE 频率比例"><a-input v-model:value="ropeFreqScale" placeholder="可选" /></a-form-item>
          <a-form-item label="随机种子"><a-input v-model:value="seed" placeholder="-1 表示随机" /></a-form-item>
          <a-form-item label="HTTP 线程"><a-input-number v-model:value="threadsHttp" :min="0" :max="128" /></a-form-item>
          <a-form-item label="保留提示词 token"><a-input-number v-model:value="keep" :min="0" :max="32768" /></a-form-item>
        </a-space>
        <a-space wrap class="advanced-switches">
          <a-form-item label="KV Cache K"><a-select v-model:value="cacheTypeK" style="width:130px" :options="[{label:'auto',value:'auto'},{label:'f16',value:'f16'},{label:'q8_0',value:'q8_0'},{label:'q4_0',value:'q4_0'}]" /></a-form-item>
          <a-form-item label="KV Cache V"><a-select v-model:value="cacheTypeV" style="width:130px" :options="[{label:'auto',value:'auto'},{label:'f16',value:'f16'},{label:'q8_0',value:'q8_0'},{label:'q4_0',value:'q4_0'}]" /></a-form-item>
          <a-checkbox v-model:checked="noKvOffload">禁用 KV Cache GPU 卸载</a-checkbox>
          <a-form-item label="多 GPU 分割"><a-select v-model:value="splitMode" style="width:130px" :options="[{label:'自动',value:'auto'},{label:'按层',value:'layer'},{label:'按行',value:'row'},{label:'按张量',value:'tensor'},{label:'不分割',value:'none'}]" /></a-form-item>
          <a-form-item label="GPU 比例"><a-input v-model:value="tensorSplit" placeholder="例如 1,1" /></a-form-item>
          <a-form-item label="主 GPU"><a-input-number v-model:value="mainGpu" :min="-1" :max="32" /></a-form-item>
        </a-space>
        <a-space wrap class="runtime-actions">
          <a-button type="primary" :loading="saving" @click="save">保存并检查</a-button>
          <a-button disabled>手动导入 ZIP</a-button>
          <a-button disabled>更新到最新版</a-button>
        </a-space>
        <a-typography-text type="secondary">ModelDock 会优先使用这里保存的路径；未配置时自动检查 PATH 和运行时目录。MLX 仅支持 Apple Silicon macOS，Windows 和 Linux 会明确标记为不可用。导入 ZIP 与版本更新入口已预留，后续接入平台匹配的官方构建。</a-typography-text>
        </template>
    </a-card>
    <OllamaSettings v-if="section === 'ollama'" />
    <a-card v-if="section === 'comfy'" title="图像运行时（ComfyUI）" :loading="loading" style="margin-top: 16px">
      <template #extra><a-tag :color="comfyEngine?.healthy ? 'green' : comfyEngine?.installed ? 'orange' : 'default'">{{ comfyEngine?.healthy ? '服务已连接' : comfyEngine?.installed ? '已找到，服务未启动' : '未配置' }}</a-tag></template>
      <a-alert type="info" show-icon message="可使用已有 ComfyUI，也可以让 ModelDock 管理独立运行环境。" description="已有目录不会被自动覆盖；ModelDock 管理的目录与用户模型目录分开，便于更新和回滚。" />
      <a-alert v-if="comfyInstallError" type="error" show-icon closable :message="comfyInstallError" style="margin-top: 12px" />
      <a-descriptions v-if="comfyEngine" bordered :column="1" size="small" style="margin-top: 16px">
        <a-descriptions-item label="状态"><a-tag :color="comfyEngine.installed ? 'green' : 'default'">{{ comfyEngine.installed ? (comfyEngine.healthy ? '可用' : '已安装') : '未发现' }}</a-tag></a-descriptions-item>
        <a-descriptions-item label="目录或入口"><span class="runtime-path">{{ comfyEngine.path || '未配置' }}</span></a-descriptions-item>
        <a-descriptions-item label="说明">{{ comfyEngine.detail || comfyEngine.source }}</a-descriptions-item>
      </a-descriptions>
      <a-form layout="vertical" style="margin-top: 16px">
        <a-form-item label="ComfyUI 目录"><a-input v-model:value="comfyPath" placeholder="已有 ComfyUI 根目录，例如 D:\\ComfyUI" /></a-form-item>
        <a-space wrap>
          <a-form-item label="使用方式"><a-segmented v-model:value="comfyMode" :options="[{ label: '使用已有目录', value: 'external' }, { label: 'ModelDock 管理目录', value: 'managed' }]" @change="onComfyModeChange" /></a-form-item>
          <a-form-item label="API 端口"><a-input-number v-model:value="comfyPort" :min="1" :max="65535" /></a-form-item>
        </a-space>
        <a-checkbox v-model:checked="comfyAutoUpdate">检查并提示 ComfyUI 更新</a-checkbox>
        <div class="comfy-actions"><a-space wrap><a-button type="primary" :loading="saving" @click="saveComfy">保存并检查</a-button><a-button :loading="scanning" @click="scan">重新扫描</a-button><a-button v-if="comfyMode === 'managed'" :disabled="!comfyPath" :loading="installing" @click="installComfy">{{ comfyEngine?.installed ? '更新 ComfyUI' : '下载并安装 ComfyUI' }}</a-button><a-button v-if="comfyEngine?.installed && !comfyEngine?.healthy" type="primary" :loading="starting" @click="startComfy">启动并准备依赖</a-button><a-button @click="viewComfyLog">查看日志</a-button></a-space></div>
      </a-form>
      <a-typography-text type="secondary">保存后模型市场会根据 ComfyUI 是否可用判断图像模型；具体模型仍可能需要 ComfyUI-GGUF 节点、文本编码器、VAE 和对应工作流。</a-typography-text>
    </a-card>
    <a-modal v-model:open="logOpen" title="ComfyUI 运行日志" width="860px" :footer="null"><a-typography-text type="secondary">{{ logPath }}</a-typography-text><pre class="runtime-log">{{ logContent || '暂无日志内容' }}</pre></a-modal>
    <template v-if="section === 'media'">
    <a-card title="媒体封装（ffmpeg）" :loading="loading" style="margin-top: 16px"><template #extra><a-tag :color="ffmpegEngine?.installed ? 'green' : 'orange'">{{ ffmpegEngine?.installed ? '已找到' : '未找到' }}</a-tag></template><a-alert v-if="!ffmpegEngine?.installed" type="warning" show-icon message="视频导出需要 ffmpeg" description="可以由 ModelDock 调用系统包管理器安装，也可以填写已有的 ffmpeg 可执行文件路径。" /><a-descriptions v-if="ffmpegEngine" bordered :column="1" size="small" style="margin-top:16px"><a-descriptions-item label="路径"><span class="runtime-path">{{ ffmpegEngine.path || '未配置' }}</span></a-descriptions-item><a-descriptions-item label="版本">{{ ffmpegEngine.version || '未读取' }}</a-descriptions-item><a-descriptions-item label="发现来源">{{ ffmpegEngine.source }}</a-descriptions-item></a-descriptions><a-form layout="vertical" style="margin-top:16px"><a-form-item label="ffmpeg 可执行文件路径"><a-input v-model:value="ffmpegPath" placeholder="例如 /opt/homebrew/bin/ffmpeg 或 C:\\ffmpeg\\bin\\ffmpeg.exe" /></a-form-item><a-space wrap><a-button type="primary" :loading="saving" @click="save">保存并检查</a-button><a-button :loading="installingFFmpeg" @click="installFFmpeg">下载并安装</a-button><a-button @click="scan">重新扫描</a-button></a-space></a-form><a-typography-text type="secondary">默认检测 PATH 和常见系统目录；下载按钮只使用本机已有的软件包管理器，安装权限由系统控制。</a-typography-text></a-card>
    </template>
    <a-card v-if="section === 'other'" title="其它运行时" :loading="loading" style="margin-top: 16px">
      <a-list bordered size="small" :data-source="otherEngines">
        <template #renderItem="{ item }"><a-list-item><a-list-item-meta :title="item.name" :description="item.path || item.source" /><template #actions><a-tag :color="item.installed ? 'green' : 'default'">{{ item.installed ? '可用' : '未发现' }}</a-tag><span>{{ item.version || '系统探测' }}</span></template></a-list-item></template>
      </a-list>
    </a-card>
  </div>
</template>
<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { ReloadOutlined } from '@ant-design/icons-vue'
import { api } from '../../services/api'
import type { AppUpdateRelease, RuntimeEngine } from '../../types/api'
import OllamaSettings from '../ollama/index.vue'

const engine = ref<RuntimeEngine>()
const section = ref('llama')
const engines = ref<RuntimeEngine[]>([])
const otherEngines = computed(() => engines.value.filter(item => !['llama.cpp', 'ollama', 'comfyui', 'ffmpeg'].includes(item.name)))
const comfyEngine = computed(() => engines.value.find(item => item.name === 'comfyui'))
const ffmpegEngine = computed(() => engines.value.find(item => item.name === 'ffmpeg'))
const path = ref('')
const ffmpegPath = ref('')
const mode = ref('cuda')
const apiPort = ref(8686)
const contextSize = ref(4096)
const gpuLayers = ref(99)
const maxTokens = ref(2048)
const flashAttention = ref(true)
const threads = ref(0)
const threadsBatch = ref(0)
const batchSize = ref(2048)
const ubatchSize = ref(512)
const parallel = ref(-1)
const continuousBatching = ref(true)
const mmap = ref(true)
const mlock = ref(false)
const numa = ref('none')
const ropeScaling = ref('none')
const ropeScale = ref('')
const ropeFreqBase = ref('')
const ropeFreqScale = ref('')
const cacheTypeK = ref('auto')
const cacheTypeV = ref('auto')
const seed = ref('')
const threadsHttp = ref(0)
const keep = ref(0)
const noKvOffload = ref(false)
const splitMode = ref('auto')
const tensorSplit = ref('')
const mainGpu = ref(-1)
const loading = ref(false)
const saving = ref(false)
const scanning = ref(false)
const comfyPath = ref('')
const comfyMode = ref('external')
const comfyPort = ref(8188)
const comfyAutoUpdate = ref(false)
const installing = ref(false)
const installingFFmpeg = ref(false)
const starting = ref(false)
const updatingLlama = ref(false)
const comfyInstallError = ref('')
const logOpen = ref(false)
const logPath = ref('')
const logContent = ref('')
const appUpdate = ref<AppUpdateRelease>()
const appUpdateLoading = ref(false)
const appUpdateDownloading = ref(false)
const downloadedUpdatePath = ref('')

async function load() {
  loading.value = true
  try { const [result, runtimeDirectory] = await Promise.all([api.runtimeEngines(), api.runtime()]); engines.value = result.engines; engine.value = result.engines.find(item => item.name === 'llama.cpp'); ffmpegPath.value = result.engines.find(item => item.name === 'ffmpeg')?.path || ''; if (engine.value) { path.value = engine.value.path || ''; mode.value = engine.value.mode || 'cuda'; apiPort.value = engine.value.apiPort || 8686; contextSize.value = engine.value.contextSize || engine.value.recommendedContext || 4096; gpuLayers.value = engine.value.gpuLayers ?? engine.value.recommendedGpuLayers ?? 99; maxTokens.value = engine.value.maxTokens || 2048; flashAttention.value = engine.value.flashAttention ?? true; threads.value = engine.value.threads || 0; threadsBatch.value = engine.value.threadsBatch || 0; batchSize.value = engine.value.batchSize || 2048; ubatchSize.value = engine.value.ubatchSize || 512; parallel.value = engine.value.parallel ?? -1; continuousBatching.value = engine.value.continuousBatching ?? true; mmap.value = engine.value.mmap ?? true; mlock.value = engine.value.mlock ?? false; numa.value = engine.value.numa || 'none'; ropeScaling.value = engine.value.ropeScaling || 'none'; ropeScale.value = engine.value.ropeScale || ''; ropeFreqBase.value = engine.value.ropeFreqBase || ''; ropeFreqScale.value = engine.value.ropeFreqScale || ''; cacheTypeK.value = engine.value.cacheTypeK || 'auto'; cacheTypeV.value = engine.value.cacheTypeV || 'auto'; seed.value = engine.value.seed || ''; threadsHttp.value = engine.value.threadsHttp || 0; keep.value = engine.value.keep || 0; noKvOffload.value = engine.value.noKvOffload ?? false; splitMode.value = engine.value.splitMode || 'auto'; tensorSplit.value = engine.value.tensorSplit || ''; mainGpu.value = engine.value.mainGpu ?? -1 }; if (comfyEngine.value) { comfyPath.value = comfyEngine.value.path || ''; comfyMode.value = comfyEngine.value.mode || 'external'; comfyPort.value = comfyEngine.value.apiPort || 8188; comfyAutoUpdate.value = comfyEngine.value.autoUpdate || false; if (comfyMode.value === 'managed' && !comfyPath.value) comfyPath.value = `${runtimeDirectory.root}/comfyui` } }
  catch (error) { message.error(error instanceof Error ? error.message : '读取运行时配置失败') }
  finally { loading.value = false }
}
async function checkAppUpdate() {
  appUpdateLoading.value = true
  try { appUpdate.value = await api.appUpdateCheck() } catch (error) { message.warning(error instanceof Error ? error.message : '检查 ModelDock 更新失败') } finally { appUpdateLoading.value = false }
}
async function downloadAppUpdate() {
  appUpdateDownloading.value = true
  try { const result = await api.appUpdateDownload(); downloadedUpdatePath.value = result.path; message.success('ModelDock 更新包已下载') } catch (error) { message.error(error instanceof Error ? error.message : '下载 ModelDock 更新失败') } finally { appUpdateDownloading.value = false }
}
async function scan() { scanning.value = true; try { await load(); message.success('已重新扫描 PATH 和运行时目录') } finally { scanning.value = false } }
async function save() { saving.value = true; try { const result = await api.saveRuntimeEngine({ path: path.value, ffmpegPath: ffmpegPath.value, mode: mode.value, apiPort: apiPort.value, contextSize: contextSize.value, gpuLayers: gpuLayers.value, maxTokens: maxTokens.value, flashAttention: flashAttention.value, threads: threads.value, threadsBatch: threadsBatch.value, batchSize: batchSize.value, ubatchSize: ubatchSize.value, parallel: parallel.value, continuousBatching: continuousBatching.value, mmap: mmap.value, mlock: mlock.value, numa: numa.value, ropeScaling: ropeScaling.value, ropeScale: ropeScale.value, ropeFreqBase: ropeFreqBase.value, ropeFreqScale: ropeFreqScale.value, cacheTypeK: cacheTypeK.value, cacheTypeV: cacheTypeV.value, seed: seed.value, threadsHttp: threadsHttp.value, keep: keep.value, noKvOffload: noKvOffload.value, splitMode: splitMode.value, tensorSplit: tensorSplit.value, mainGpu: mainGpu.value, comfyPath: comfyPath.value, comfyMode: comfyMode.value, comfyPort: comfyPort.value, comfyAutoUpdate: comfyAutoUpdate.value }); engines.value = result.engines; engine.value = result.engines.find(item => item.name === 'llama.cpp'); message.success('运行时配置已保存') } catch (error) { message.error(error instanceof Error ? error.message : '保存运行时配置失败') } finally { saving.value = false } }
async function updateLlama() { updatingLlama.value = true; try { const result = await api.updateLlama(); message.success(result.message); await load() } catch (error) { message.error(error instanceof Error ? error.message : '更新 llama.cpp 失败') } finally { updatingLlama.value = false } }
async function saveComfy() { await save() }
async function installFFmpeg() {
  installingFFmpeg.value = true
  try {
    const result = await api.installFFmpeg()
    engines.value = engines.value.map(item => item.name === 'ffmpeg' ? result : item)
    ffmpegPath.value = result.path || ''
    message.success('ffmpeg 已安装并找到')
  } catch (error) { message.error(error instanceof Error ? error.message : 'ffmpeg 安装失败') }
  finally { installingFFmpeg.value = false }
}
function onComfyModeChange(value: string | number) { if (String(value) === 'managed' && !comfyPath.value) comfyPath.value = 'ModelDock/runtimes/comfyui' }
async function installComfy() {
  if (!comfyPath.value) { message.warning('请先填写 ModelDock 管理目录'); return }
  const action = comfyEngine.value?.installed ? 'update' : 'install'
  installing.value = true
  comfyInstallError.value = ''
  try {
    await save()
    await api.installComfy(comfyPath.value, action)
    await load()
    message.success(action === 'update' ? 'ComfyUI 已更新' : 'ComfyUI 源码已安装，请继续准备 Python 依赖')
  } catch (error) {
    comfyInstallError.value = error instanceof Error ? error.message : 'ComfyUI 安装失败'
    message.error(comfyInstallError.value)
  } finally { installing.value = false }
}
async function startComfy() {
  if (!comfyPath.value) { message.warning('请先填写 ComfyUI 目录'); return }
  starting.value = true
  comfyInstallError.value = ''
  try {
    await api.startComfy(comfyPath.value, comfyPort.value)
    await load()
    message.success('ComfyUI 已启动，依赖已自动准备')
  } catch (error) {
    comfyInstallError.value = error instanceof Error ? error.message : '启动 ComfyUI 失败'
    message.error(comfyInstallError.value)
  } finally { starting.value = false }
}
async function viewComfyLog() {
  try { const log = await api.comfyLog(); logPath.value = log.path; logContent.value = log.content; logOpen.value = true } catch (error) { message.error(error instanceof Error ? error.message : '读取 ComfyUI 日志失败') }
}
onMounted(() => { load(); checkAppUpdate() })
</script>
<style scoped>
.runtime-page { max-width: 960px; }
.app-update-card { margin-bottom: 16px; }
.app-update-summary { display: flex; flex-wrap: wrap; gap: 18px; margin-bottom: 10px; color: var(--theme-text); font-weight: 600; }
.app-update-actions { margin-top: 16px; }
.app-update-card :deep(.ant-alert) { margin-top: 16px; }
.runtime-path { word-break: break-all; }
.comfy-actions { margin-top: 20px; padding-top: 16px; border-top: 1px solid var(--theme-border); }
.comfy-actions :deep(.ant-btn) { margin-bottom: 4px; }
.runtime-page :deep(.ant-form-item) { margin-bottom: 16px; }
.runtime-page :deep(.ant-alert-description) { line-height: 1.7; }
.advanced-params, .advanced-switches { display: flex; width: 100%; margin-top: 16px; align-items: flex-end; row-gap: 12px; }
.advanced-params :deep(.ant-form-item), .advanced-switches :deep(.ant-form-item) { margin-bottom: 0; }
.runtime-actions { display: flex; width: 100%; clear: both; margin-top: 24px; padding-top: 20px; border-top: 1px solid var(--theme-border); row-gap: 12px; }
.runtime-actions :deep(.ant-btn) { min-width: 128px; }
.runtime-log { max-height: 520px; overflow: auto; margin-top: 12px; padding: 14px; background: #101318; color: #d6e2f0; white-space: pre-wrap; overflow-wrap: anywhere; border-radius: 6px; font-size: 12px; line-height: 1.55; }
</style>
