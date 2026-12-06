<template>
  <div class="page network-page">
    <a-page-header title="网络设置" sub-title="配置模型市场、模型下载和运行组件下载使用的网络连接" />
    <a-card title="代理设置">
      <a-space direction="vertical" style="width:100%" size="middle">
        <a-alert type="info" show-icon message="保存后立即生效，不需要重启服务。" />
        <a-radio-group v-model:value="proxyMode">
          <a-radio value="system">使用系统代理</a-radio>
          <a-radio value="manual">手动代理</a-radio>
          <a-radio value="direct">直连</a-radio>
        </a-radio-group>
        <a-input v-if="proxyMode === 'manual'" v-model:value="proxyURL" placeholder="例如 http://127.0.0.1:7890" />
        <a-space wrap>
          <a-button type="primary" :loading="saving" @click="save">保存代理设置</a-button>
          <a-button :loading="testing" @click="test">测试 Hugging Face 连接</a-button>
          <a-tag v-if="proxyInfo" color="blue">当前生效：{{ proxyInfo.effective }}</a-tag>
        </a-space>
        <a-typography-text type="secondary">系统代理会读取 macOS 系统代理、Windows 用户代理和 HTTP(S)_PROXY 环境变量。手动代理填写 HTTP 或 HTTPS 地址。</a-typography-text>
      </a-space>
    </a-card>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { api } from '../../services/api'

const proxyMode = ref('system')
const proxyURL = ref('')
const proxyInfo = ref<{ mode: string; url: string; effective: string }>()
const saving = ref(false)
const testing = ref(false)

async function load() {
  const config = await api.proxy()
  proxyMode.value = config.mode
  proxyURL.value = config.url
  proxyInfo.value = config
}

async function save() {
  saving.value = true
  try {
    proxyInfo.value = await api.saveProxy({ mode: proxyMode.value, url: proxyURL.value })
    message.success('代理设置已保存')
  } catch (error) {
    message.error(error instanceof Error ? error.message : '保存代理设置失败')
  } finally {
    saving.value = false
  }
}

async function test() {
  testing.value = true
  try {
    const result = await api.testProxy()
    message.success(`${result.message}（${result.effective}）`)
  } catch (error) {
    message.error(error instanceof Error ? error.message : '代理连接失败')
  } finally {
    testing.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.network-page { max-width: 960px; }
</style>
