<template>
  <a-layout class="app-shell">
    <a-layout-sider v-model:collapsed="collapsed" breakpoint="lg" collapsible theme="dark">
      <div class="brand"><span class="brand-mark">M</span><span v-if="!collapsed">ModelDock</span></div>
      <a-menu :selected-keys="[activeKey]" theme="dark" mode="inline" @click="select">
        <template v-for="group in groups" :key="group.key">
          <a-menu-item v-if="group.item" :key="group.item.key"><template #icon><component :is="group.item.icon" /></template>{{ group.item.label }}</a-menu-item>
          <a-menu-item-group v-else :key="group.key" :title="group.label">
            <a-menu-item v-for="item in group.children" :key="item.key"><template #icon><component :is="item.icon" /></template>{{ item.label }}</a-menu-item>
          </a-menu-item-group>
        </template>
      </a-menu>
    </a-layout-sider>
    <a-layout><a-layout-header class="topbar"><a-space><a-button type="text" class="topbar-toggle" @click="collapsed = !collapsed" aria-label="收缩或展开侧栏"><MenuOutlined /></a-button><span class="topbar-title">{{ title }}</span></a-space><a-tag color="green">本地服务</a-tag></a-layout-header><a-layout-content class="content"><slot /></a-layout-content></a-layout>
  </a-layout>
</template>
<script setup lang="ts">
import { computed, ref } from 'vue'
import { AppstoreOutlined, CloudDownloadOutlined, DatabaseOutlined, ExperimentOutlined, HomeOutlined, SettingOutlined, BgColorsOutlined, MenuOutlined, ToolOutlined, VideoCameraOutlined, ReadOutlined, GlobalOutlined, ApiOutlined, DashboardOutlined, CloudSyncOutlined } from '@ant-design/icons-vue'
const props = defineProps<{ activeKey: string }>()
const emit = defineEmits<{ navigate: [key: string] }>()
const collapsed = ref(false)
const home = { key: 'home', label: '首页', icon: HomeOutlined }
const groups = [{ key: 'home-group', item: home }, { key: 'models', label: '模型', children: [{ key: 'market', label: '模型市场', icon: AppstoreOutlined }, { key: 'local', label: '本地模型', icon: DatabaseOutlined }, { key: 'interaction', label: '模型交互', icon: ExperimentOutlined }] }, { key: 'creative', label: '创作工作台', children: [{ key: 'short-video', label: '短视频工作台', icon: VideoCameraOutlined }, { key: 'short-drama', label: '短剧工作台', icon: ReadOutlined }] }, { key: 'operations', label: '任务与监控', children: [{ key: 'tasks', label: '下载任务', icon: CloudDownloadOutlined }, { key: 'monitor', label: '硬件监控', icon: DashboardOutlined }] }, { key: 'services', label: '服务与接口', children: [{ key: 'api', label: '本地 API', icon: ApiOutlined }, { key: 'runtime', label: '运行时设置', icon: ToolOutlined }] }, { key: 'settings', label: '设置', children: [{ key: 'storage', label: '存储设置', icon: SettingOutlined }, { key: 'network', label: '网络设置', icon: GlobalOutlined }, { key: 'theme', label: '主题', icon: BgColorsOutlined }, { key: 'update', label: '应用更新', icon: CloudSyncOutlined }] }]
const allItems = [home, ...groups.flatMap(group => group.children || [])]
const title = computed(() => allItems.find(item => item.key === props.activeKey)?.label || 'ModelDock')
function select({ key }: { key: string }) { emit('navigate', key) }
</script>
