<template>
  <div class="page update-page">
    <a-page-header title="应用更新" sub-title="检查版本、查看改动并下载当前平台安装包" />
    <a-card :loading="loading" title="ModelDock 版本">
      <template #extra><a-tag :color="release?.updateAvailable ? 'blue' : 'green'">{{ release?.updateAvailable ? '有新版本' : '已是最新' }}</a-tag></template>
      <div class="version-summary">
        <div><span class="version-label">当前版本</span><strong>{{ release ? `v${release.current.replace(/^v/, '')}` : '检查中' }}</strong></div>
        <div v-if="release"><span class="version-label">最新版本</span><strong>v{{ release.tagName.replace(/^v/, '') }}</strong></div>
        <div v-if="release"><span class="version-label">平台</span><strong>{{ release.platform }}</strong></div>
      </div>
      <a-space wrap class="update-actions">
        <a-button :loading="loading" @click="check">检查更新</a-button>
        <a-button v-if="release?.updateAvailable" type="primary" :loading="downloading" @click="download">下载更新包</a-button>
        <a-button v-if="release?.htmlURL" type="link" :href="release.htmlURL" target="_blank">打开 GitHub Release</a-button>
      </a-space>
      <a-alert v-if="downloadedPath" type="success" show-icon class="download-alert" message="更新包已下载">
        <template #description>
          <div class="download-result">
            <code>{{ downloadedPath }}</code>
            <a-button size="small" type="link" @click="revealDownloaded">打开所在位置</a-button>
          </div>
          <div class="download-note">请退出 ModelDock 后安装或替换当前版本。运行中的程序不能直接覆盖自身文件。</div>
        </template>
      </a-alert>
    </a-card>
    <a-card v-if="release" title="版本改动" class="release-notes-card">
      <template #extra><a-typography-text type="secondary">{{ release.publishedAt ? new Date(release.publishedAt).toLocaleDateString() : '' }}</a-typography-text></template>
      <MarkdownMessage v-if="release.body" :content="release.body" />
      <a-empty v-else description="该 Release 暂无说明，请打开 GitHub 查看完整内容" />
    </a-card>
    <a-alert type="info" show-icon message="macOS 首次打开提示" description="从浏览器下载的未公证应用可能被 macOS Gatekeeper 拦截。请在 Finder 中右键点击 ModelDock.app，选择“打开”，或按 README 中的说明移除隔离标记。" />
  </div>
</template>
<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { api } from '../../services/api'
import type { AppUpdateRelease } from '../../types/api'
import MarkdownMessage from '../../components/MarkdownMessage.vue'

const release = ref<AppUpdateRelease>()
const loading = ref(false)
const downloading = ref(false)
const downloadedPath = ref('')

async function check() {
  loading.value = true
  try { release.value = await api.appUpdateCheck() } catch (error) { message.warning(error instanceof Error ? error.message : '检查 ModelDock 更新失败') } finally { loading.value = false }
}
async function download() {
  downloading.value = true
  try { const result = await api.appUpdateDownload(); downloadedPath.value = result.path; message.success('更新包已下载') } catch (error) { message.error(error instanceof Error ? error.message : '下载更新包失败') } finally { downloading.value = false }
}
async function revealDownloaded() {
  if (!downloadedPath.value) return
  try { await api.revealFile(downloadedPath.value) } catch (error) { message.error(error instanceof Error ? error.message : '打开更新包位置失败') }
}
onMounted(check)
</script>
<style scoped>
.update-page { max-width: 1000px; }
.version-summary { display: flex; flex-wrap: wrap; gap: 28px; padding: 6px 0 18px; }
.version-summary > div { display: flex; flex-direction: column; gap: 5px; }
.version-label { color: var(--theme-muted); font-size: 12px; }
.version-summary strong { color: var(--theme-text); font-size: 20px; }
.update-actions { margin-bottom: 4px; }
.download-alert { margin-top: 18px; }
.download-alert :deep(.ant-alert-message), .download-alert :deep(.ant-alert-description) { color: var(--theme-text) !important; }
.download-alert :deep(.ant-alert-icon) { color: var(--theme-accent) !important; }
.download-result { display: flex; align-items: center; gap: 10px; min-width: 0; }
.download-result code { display: block; min-width: 0; padding: 7px 9px; border: 1px solid var(--theme-border); border-radius: 6px; background: color-mix(in srgb, var(--theme-bg) 75%, var(--theme-surface)); color: var(--theme-text); overflow-wrap: anywhere; font-size: 12px; }
.download-note { margin-top: 8px; color: var(--theme-muted); line-height: 1.6; }
.download-alert :deep(.ant-btn-link) { color: var(--theme-accent); }
.release-notes-card { margin-top: 16px; }
.update-page :deep(.markdown-message) { color: var(--theme-text); }
</style>
