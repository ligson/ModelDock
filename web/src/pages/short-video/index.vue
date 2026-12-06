<template>
  <div class="page media-workbench">
    <a-page-header title="短视频工作台" sub-title="快速完成一条可发布的视频" />
    <a-row :gutter="18"
      ><a-col :xs="24" :lg="16"
        ><a-card title="当前作品" class="project-card"
          ><a-space wrap class="project-toolbar"><a-select v-model:value="activeProjectId" :options="projectOptions" class="project-select" /><a-button @click="createProject">新建作品</a-button><a-button @click="renameProject" :disabled="!activeProject">修改名称</a-button></a-space><a-typography-text type="secondary">一个作品可以持续修改脚本、分镜和生成参数，下面的历史记录都属于当前作品。</a-typography-text></a-card
        ><a-card title="创作输入"
          ><a-textarea
            v-model:value="brief"
            :rows="5"
            placeholder="输入主题、产品卖点或视频脚本…"
            @input="parseScript"
          /><a-space wrap class="workbench-actions"
            ><a-segmented
              v-model:value="format"
              :options="['竖屏 9:16', '横屏 16:9', '方形 1:1']"
            /><a-select
              v-model:value="duration"
              :options="durations"
            /><a-select
              v-model:value="videoPreset"
              :options="videoPresets"
              style="min-width: 118px"
            /><a-input-number
              v-model:value="targetDuration"
              :min="5"
              :max="600"
              addon-after="秒"
              style="width: 128px"
            /><a-button
              :loading="planning"
              :disabled="!brief.trim() || !plannerModel"
              @click="planWithLocalModel"
              >用本地模型解析分镜</a-button
            ><a-button
              type="primary"
              :loading="generating"
              :disabled="!brief.trim() || !videoModel"
              @click="generating ? stopGeneration() : startGeneration()"
              ><VideoCameraOutlined />{{ generating ? '停止队列' : '生成视频素材' }}</a-button
            ></a-space
          ><a-typography-text v-if="!videoModel" type="warning"
            >请先在右侧选择视频生成模型</a-typography-text
          ><a-alert
            v-if="shots.length > 1"
            type="info"
            show-icon
            :message="`已识别 ${shots.length} 个分镜，共约 ${targetDuration} 秒`"
            description="当前 MLX 模型一次只生成 5 秒片段；完整科普视频需要按分镜批量生成后再合成。"
            style="margin-top: 16px"
          /><a-alert
            v-if="activeBatch"
            :type="generating || activeBatchRunning ? 'info' : 'warning'"
            show-icon
            :message="activeBatchRunning || generating ? `正在处理：${activeBatch.currentTitle || `第 ${activeBatch.nextIndex + 1} 个分镜`} · 已完成 ${activeBatch.nextIndex}/${activeBatch.shots.length}` : `批量任务已暂停：已完成 ${activeBatch.nextIndex}/${activeBatch.shots.length} 个分镜`"
            :description="activeBatchRunning || generating ? `${currentPhaseLabel}${currentJobMessage ? `：${currentJobMessage}` : ''}。切换页面不会丢失任务。` : '可以继续任务，从未完成的分镜开始；已生成的片段会复用。'"
            style="margin-top: 16px"
          ><template #action><a-button v-if="!generating && !activeBatchRunning" size="small" type="primary" @click="resumeBatch">继续任务</a-button></template></a-alert
          /><a-alert
            v-if="jobError"
            type="error"
            show-icon
            :message="jobError"
            style="margin-top: 16px"
          />
          <div v-if="artifact" class="workbench-result">
            <video
              v-if="artifact.type === 'video'"
              :src="artifact.url"
              controls
            /><a v-if="artifact.url" :href="artifact.url" download
              >下载生成素材</a
            >
          </div></a-card
        ><a-card title="作品记录" class="workbench-card history-card"
          ><a-empty v-if="!projectHistory.length" description="当前作品还没有生成记录" /><a-list v-else size="small" :data-source="projectHistory"
            ><template #renderItem="{ item }"><a-list-item :class="{ 'history-selected': item.id === selectedHistoryId }" @click="restoreHistory(item)"><a-list-item-meta :title="item.title" :description="`${item.status} · ${item.format} · ${item.duration} · ${item.createdAt}`" /><a-space size="small"><a-button v-if="item.status.includes('生成中') || item.status.includes('暂停')" type="link" size="small" @click.stop="continueHistory(item)">继续</a-button><a-button v-if="item.status.includes('生成中') && activeBatch?.historyId === item.id" type="link" danger size="small" @click.stop="stopHistory(item)">停止</a-button><a-button v-if="item.artifactURL" type="link" size="small" @click.stop="restoreHistory(item)">查看</a-button><a-button v-if="item.artifacts?.length" type="link" size="small" :loading="recomposeBusy[item.id]" @click.stop="recomposeHistory(item)">重新合成</a-button><a-button type="link" danger size="small" @click.stop="deleteHistory(item)">删除</a-button></a-space></a-list-item></template></a-list
          ></a-card
        ><a-card v-if="shots.length > 1" title="队列进度" class="workbench-card queue-card"
          ><a-progress :percent="queuePercent" :status="queueStatus" /><div class="queue-summary"><strong>{{ queueCompleted }}/{{ shots.length }} 个分镜</strong><span>已耗时 {{ formatDuration(queueElapsed) }}</span><span v-if="queueEstimate > 0">预计还需 {{ formatDuration(queueEstimate) }}</span><span>后续：{{ composeStatus }}</span></div><a-steps v-if="currentJob" size="small" class="queue-steps" :current="currentStepIndex"><a-step v-for="step in currentJob.steps" :key="step.key" :title="step.label" :description="step.status === 'running' ? '进行中' : step.status === 'done' ? '已完成' : step.status === 'error' ? '失败' : '等待执行'" /></a-steps>
          <a-alert v-if="currentJob?.status === 'failed'" type="error" show-icon :message="`第 ${(activeBatch?.nextIndex || 0) + 1} 个分镜生成失败`" :description="currentJob.error || currentJob.message || '运行时没有返回具体原因'" style="margin-bottom: 14px"><template #action><a-button size="small" @click="retryCurrentScene">重试当前分镜</a-button></template></a-alert><a-list size="small" :data-source="shots"><template #renderItem="{ item, index }"><a-list-item><span class="queue-index">{{ index + 1 }}</span><a-list-item-meta :title="item.title" :description="item.status" /><span v-if="item.elapsedMs">{{ formatDuration(item.elapsedMs) }}</span><a-button v-if="item.status === '失败'" type="link" size="small" @click="retryScene(index)">重试</a-button></a-list-item></template></a-list
          ><a-alert v-if="currentJob?.warning" type="warning" show-icon message="旁白处理提示" :description="currentJob.warning" style="margin-bottom: 14px" />
          ></a-card
        ><a-card title="分镜草稿" class="workbench-card"
          ><template #extra><a-button v-if="shots.length" size="small" @click="saveStoryboard">保存分镜草稿</a-button></template
          ><a-empty
            v-if="!shots.length"
            description="还没有分镜，填写创作内容后点击生成视频素材"
          /><a-list v-else bordered :data-source="shots"
            ><template #renderItem="{ item, index }"
              ><a-list-item
                ><div class="scene-editor"><div class="scene-editor-head"><strong>镜头 {{ index + 1 }} · {{ item.title }}</strong><a-space size="small"><a-tag>{{ item.status }}</a-tag><a-button size="small" :loading="keyframeBusy[index]" :disabled="!imageModel" @click="generateKeyframe(index)">生成关键帧</a-button><a v-if="item.artifactURL" :href="item.artifactURL" target="_blank">查看片段</a></a-space></div><a-textarea v-model:value="item.detail" :rows="3" placeholder="画面提示词、旁白和字幕" @change="saveStoryboard" /><div v-if="item.keyframeURL || item.artifactURL" class="artifact-actions"><img v-if="item.keyframeURL" class="keyframe-preview" :src="item.keyframeURL" alt="关键帧" @click="previewArtifact(item.keyframeURL, 'image')" /><video v-else-if="item.artifactURL" class="keyframe-preview" :src="item.artifactURL" muted preload="metadata" @click="previewArtifact(item.artifactURL, 'video')" /><a-button size="small" @click.stop="openArtifactLocation(item)">打开保存位置</a-button></div></div></a-list-item
              ></template
            ></a-list
          ></a-card
        ></a-col
      ><a-col :xs="24" :lg="8"
        ><a-card title="模型配置"
          ><a-form layout="vertical"
            ><a-form-item label="脚本/分镜模型"
              ><a-select
                v-model:value="plannerModel"
                :options="modelOptions('文本')"
                placeholder="自动推荐" /></a-form-item
            ><a-form-item label="视频生成模型"
              ><a-select
                v-model:value="videoModel"
                :options="modelOptions('视频')"
                placeholder="选择视频模型" /></a-form-item
            ><a-form-item label="图片参考模型"
              ><a-select
                v-model:value="imageModel"
                :options="modelOptions('图片')"
                placeholder="可选"
                allow-clear /></a-form-item
            ><a-typography-text type="secondary"
              >默认按模型能力推荐，用户选择会保存在当前工作台。</a-typography-text
            ></a-form
          ></a-card
        ><a-card title="制作设置" class="workbench-card"
          ><a-form layout="vertical"
            ><a-form-item label="视觉风格"
              ><a-select v-model:value="style" :options="styles" /></a-form-item
            ><a-form-item label="配音"
              ><a-select v-model:value="voice" :options="voices" /></a-form-item
            ><a-form-item label="字幕"
              ><a-switch v-model:checked="subtitles" />
              自动生成字幕</a-form-item
            ></a-form
          ></a-card
        ><a-card title="制作工作流" class="workbench-card workflow-card"
          ><a-steps direction="vertical" size="small"><a-step v-for="step in workflowSteps" :key="step.key" :title="step.title" :description="step.description" :status="step.status" /></a-steps><a-alert v-if="workflowError" type="error" show-icon message="任务需要处理" :description="workflowError" style="margin-top:16px" /></a-card></a-col
    ></a-row>
    <a-modal v-model:open="previewOpen" :footer="null" width="860px" title="生成结果预览"><img v-if="previewType === 'image'" :src="previewURL" class="artifact-preview" alt="生成结果" /><video v-else :src="previewURL" class="artifact-preview" controls autoplay /></a-modal>
  </div>
</template>
<script setup lang="ts">
import { computed, h, onMounted, onUnmounted, ref, watch } from "vue";
import { Input, message, Modal } from "ant-design-vue";
import { VideoCameraOutlined } from "@ant-design/icons-vue";
import { api } from "../../services/api";
import type { ModelManifest } from "../../types/api";
type Shot = { title: string; detail: string; status: string; artifactURL?: string; artifactPath?: string; keyframeURL?: string; keyframePath?: string; startedAt?: number; finishedAt?: number; elapsedMs?: number };
const brief = ref("");
const format = ref("竖屏 9:16");
const duration = ref("5 秒");
const targetDuration = ref(5);
const videoPreset = ref("balanced");
const style = ref("写实");
const voice = ref("自然女声");
const subtitles = ref(true);
const shots = ref<Shot[]>([]);
const durations = [
  { label: "5 秒（当前模型）", value: "5 秒" },
];
const videoPresets = [
  { label: "清晰度：快速", value: "fast" },
  { label: "清晰度：均衡", value: "balanced" },
  { label: "清晰度：高", value: "quality" },
];
const styles = [
  { label: "写实", value: "写实" },
  { label: "电影感", value: "电影感" },
  { label: "插画", value: "插画" },
];
const voices = [
  { label: "系统中文女声", value: "系统中文女声" },
  { label: "暂不配音（静音）", value: "暂不配音" },
];
const models = ref<ModelManifest[]>([]);
const plannerModel = ref("");
const videoModel = ref("");
const imageModel = ref("");
const keyframeBusy = ref<Record<number, boolean>>({});
const recomposeBusy = ref<Record<string, boolean>>({});
const generating = ref(false);
const planning = ref(false);
const jobError = ref("");
const artifact = ref<{ type: string; url: string }>();
const previewOpen = ref(false); const previewURL = ref(''); const previewType = ref('image');
type HistoryItem = { id: string; projectId?: string; title: string; prompt?: string; format: string; duration: string; videoPreset: string; createdAt: string; artifactURL?: string; artifacts?: string[]; status: string };
type Project = { id: string; name: string; createdAt: string; updatedAt: string };
const history = ref<HistoryItem[]>([]);
const projects = ref<Project[]>([]);
const activeProjectId = ref("");
const selectedHistoryId = ref("");
const currentJobId = ref("");
const historyKey = "modeldock-short-video-history";
const batchKey = "modeldock-short-video-batch";
const activeBatch = ref<{ historyId: string; prompt: string; shots: Shot[]; nextIndex: number; startedAt: number; endedAt?: number; currentTitle?: string; currentJobId?: string }>();
const activeBatchRunning = ref(false);
const currentJob = ref<Awaited<ReturnType<typeof api.generationJob>>>();
const composeStatus = ref("等待素材完成");
const clockNow = ref(Date.now());
let clockTimer: number | undefined;
let activePollTimer: number | undefined;
const queueCompleted = computed(() => shots.value.filter(shot => shot.status === "已完成").length);
const queuePercent = computed(() => shots.value.length ? Math.round((queueCompleted.value + (composeStatus.value === "已完成" ? 1 : 0)) / (shots.value.length + 1) * 100) : 0);
const queueStatus = computed(() => jobError.value || currentJob.value?.status === "failed" ? "exception" : queueCompleted.value === shots.value.length && shots.value.length > 1 && composeStatus.value === "已完成" ? "success" : "active");
const queueElapsed = computed(() => activeBatch.value ? Math.max(0, (activeBatch.value.endedAt || clockNow.value) - activeBatch.value.startedAt) : shots.value.reduce((sum, shot) => sum + (shot.elapsedMs || 0), 0));
const averageShotMs = computed(() => { const done = shots.value.filter(shot => shot.elapsedMs); return done.length ? done.reduce((sum, shot) => sum + (shot.elapsedMs || 0), 0) / done.length : 0; });
const queueEstimate = computed(() => averageShotMs.value * Math.max(0, shots.value.length - queueCompleted.value));
const currentStepIndex = computed(() => { const index = currentJob.value?.steps.findIndex(step => step.status === "running") ?? -1; return index >= 0 ? index : Math.max(0, (currentJob.value?.steps.length || 1) - 1); });
const currentPhaseLabel = computed(() => ({ analyzing: "正在分析脚本", planning: "正在规划运行方案", loading: "正在加载模型", acting: "正在生成当前分镜", testing: "正在检查生成结果", completed: "当前分镜已完成", failed: "当前分镜失败" } as Record<string, string>)[currentJob.value?.phase || ""] || (activeBatchRunning.value ? "正在准备当前分镜" : "任务已暂停"));
const currentJobMessage = computed(() => currentJob.value?.message || "");
const activeProject = computed(() => projects.value.find(project => project.id === activeProjectId.value));
const projectOptions = computed(() => projects.value.map(project => ({ label: project.name, value: project.id })));
const projectHistory = computed(() => history.value.filter(item => (item.projectId || "default-project") === activeProjectId.value));
const projectStateKey = "modeldock-short-video-project-state";
type ProjectState = { brief: string; format: string; targetDuration: number; videoPreset: string; style: string; voice: string; subtitles: boolean; plannerModel: string; videoModel: string; imageModel: string; shots: Shot[]; batch?: typeof activeBatch.value };
function saveProjectState(id = activeProjectId.value) { if (!id) return; const all = JSON.parse(localStorage.getItem(projectStateKey) || "{}"); all[id] = { brief: brief.value, format: format.value, targetDuration: targetDuration.value, videoPreset: videoPreset.value, style: style.value, voice: voice.value, subtitles: subtitles.value, plannerModel: plannerModel.value, videoModel: videoModel.value, imageModel: imageModel.value, shots: shots.value, batch: activeBatch.value }; localStorage.setItem(projectStateKey, JSON.stringify(all)); }
function loadProjectState(id: string) { const all = JSON.parse(localStorage.getItem(projectStateKey) || "{}"); const state = all[id] as ProjectState | undefined; if (!state) { brief.value = ""; shots.value = []; activeBatch.value = undefined; artifact.value = undefined; return; } brief.value = state.brief || ""; format.value = state.format || format.value; targetDuration.value = state.targetDuration || targetDuration.value; videoPreset.value = state.videoPreset || videoPreset.value; style.value = state.style || style.value; voice.value = state.voice || voice.value; subtitles.value = state.subtitles ?? subtitles.value; plannerModel.value = state.plannerModel || plannerModel.value; videoModel.value = state.videoModel || videoModel.value; imageModel.value = state.imageModel || imageModel.value; shots.value = state.shots || []; activeBatch.value = state.batch; artifact.value = undefined; }
watch(activeProjectId, (id, previous) => { if (previous) saveProjectState(previous); if (id) { loadProjectState(id); persistProjects(); } });
watch([brief, format, targetDuration, videoPreset, style, voice, subtitles, plannerModel, videoModel, imageModel, shots, activeBatch], () => { if (activeProjectId.value) saveProjectState(); }, { deep: true });
const workflowError = computed(() => currentJob.value?.error || jobError.value || currentJob.value?.warning || "");
const workflowSteps = computed(() => {
  const videoDone = shots.value.length > 0 && queueCompleted.value === shots.value.length;
  const videoFailed = currentJob.value?.status === "failed" || Boolean(jobError.value);
  return [
    { key: "plan", title: "脚本规划", description: planning.value ? "本地文本模型正在解析" : shots.value.length ? `已生成 ${shots.value.length} 个分镜草稿` : "等待解析脚本", status: planning.value ? "process" : shots.value.length ? "finish" : "wait" },
    { key: "storyboard", title: "确认分镜", description: shots.value.length ? "可编辑画面、旁白和字幕" : "等待脚本规划", status: shots.value.length ? "finish" : "wait" },
    { key: "keyframe", title: "关键帧（可选）", description: Object.keys(keyframeBusy.value).some(key => keyframeBusy.value[Number(key)]) ? "正在生成关键帧" : shots.value.some(shot => shot.keyframeURL) ? "已生成部分参考图" : "可用本地图片模型生成参考图", status: Object.keys(keyframeBusy.value).some(key => keyframeBusy.value[Number(key)]) ? "process" : shots.value.some(shot => shot.keyframeURL) ? "finish" : "wait" },
    { key: "video", title: "视频片段", description: videoFailed ? "有分镜失败，可单独重试" : generating.value ? `${queueCompleted.value}/${shots.value.length} 个分镜已完成` : videoDone ? "全部分镜已完成" : "等待开始生成", status: videoFailed ? "error" : generating.value ? "process" : videoDone ? "finish" : "wait" },
    { key: "voice", title: "中文旁白", description: voice.value === "暂不配音" ? "已选择静音" : videoDone ? "随分镜生成并处理" : "等待视频片段完成", status: voice.value === "暂不配音" ? "finish" : videoDone ? "finish" : "wait" },
    { key: "compose", title: "合成导出", description: composeStatus.value === "合成中" ? "ffmpeg 正在统一音视频时间轴" : composeStatus.value === "已完成" ? "成片已生成，可播放和下载" : "等待所有片段完成", status: composeStatus.value === "合成中" ? "process" : composeStatus.value === "已完成" ? "finish" : "wait" },
  ] as Array<{ key: string; title: string; description: string; status: "wait" | "process" | "finish" | "error" }>;
});
function formatDuration(value: number) { const seconds = Math.max(0, Math.round(value / 1000)); return seconds < 60 ? `${seconds} 秒` : `${Math.floor(seconds / 60)} 分 ${seconds % 60} 秒`; }
function previewArtifact(url: string, type: string) { previewURL.value = url; previewType.value = type; previewOpen.value = true; }
async function openArtifactLocation(item: Shot) { const path = item.keyframePath || item.artifactPath || ''; if (!path) { message.info('当前结果没有记录本地保存路径，请使用查看片段或浏览器下载'); return; } try { await api.revealFile(path); } catch (error) { message.error(error instanceof Error ? error.message : '打开保存位置失败'); } }
function persistBatch(status: string) {
  if (!activeBatch.value) return;
  const historyItem = history.value.find(item => item.id === activeBatch.value?.historyId);
  const payload = { batch: activeBatch.value, history: historyItem };
  localStorage.setItem(batchKey, JSON.stringify(activeBatch.value));
  void api.saveVideoBatch(activeBatch.value.historyId, status, payload);
}
function persistProjects() {
  localStorage.setItem("modeldock-short-video-projects", JSON.stringify(projects.value));
  localStorage.setItem("modeldock-short-video-active-project", activeProjectId.value);
}
function ensureProject() {
  const legacy = projects.value.find(project => project.id === "default-project");
  if (!projects.value.length) projects.value.push({ id: "default-project", name: "未命名作品", createdAt: new Date().toLocaleString(), updatedAt: new Date().toLocaleString() });
  if (!activeProjectId.value || !projects.value.some(project => project.id === activeProjectId.value)) activeProjectId.value = legacy?.id || projects.value[0].id;
  history.value.forEach(item => { if (!item.projectId) item.projectId = "default-project"; });
  persistProjects();
}
function createProject() {
  let name = "新作品";
  Modal.confirm({ title: "新建作品", content: h(Input, { value: name, maxlength: 80, autofocus: true, placeholder: "请输入作品名称", "onUpdate:value": (value: string) => { name = value; } }), okText: "创建", cancelText: "取消", onOk() { const trimmed = name.trim(); if (!trimmed) { message.warning("作品名称不能为空"); return Promise.reject(); } const now = new Date().toLocaleString(); const project = { id: `project-${Date.now()}`, name: trimmed, createdAt: now, updatedAt: now }; projects.value.unshift(project); activeProjectId.value = project.id; brief.value = ""; shots.value = []; artifact.value = undefined; activeBatch.value = undefined; selectedHistoryId.value = ""; persistProjects(); localStorage.removeItem(batchKey); message.success("作品已创建"); return Promise.resolve(); } });
}
function renameProject() {
  if (!activeProject.value) return;
  let name = activeProject.value.name;
  Modal.confirm({ title: "修改作品名称", content: h(Input, { value: name, maxlength: 80, autofocus: true, placeholder: "请输入作品名称", "onUpdate:value": (value: string) => { name = value; } }), okText: "保存", cancelText: "取消", onOk() { const trimmed = name.trim(); if (!trimmed) { message.warning("作品名称不能为空"); return Promise.reject(); } activeProject.value!.name = trimmed; activeProject.value!.updatedAt = new Date().toLocaleString(); persistProjects(); return Promise.resolve(); } });
}
function saveStoryboard() {
  if (activeBatch.value) {
    activeBatch.value.shots = shots.value;
    persistBatch("draft");
  }
  localStorage.setItem(`${batchKey}-draft`, JSON.stringify({ prompt: brief.value, shots: shots.value, updatedAt: Date.now() }));
  message.success("分镜草稿已保存");
}
async function refreshActiveBatchStatus() {
  if (!activeBatch.value?.currentJobId) return;
  try {
    const state = await api.generationJob(activeBatch.value.currentJobId);
    currentJob.value = state;
    activeBatchRunning.value = state.status === "running";
    if (!activeBatchRunning.value && (state.status === "failed" || state.status === "cancelled")) { activeBatch.value.endedAt = activeBatch.value.endedAt || Date.now(); activeBatch.value.currentJobId = undefined; persistBatch("paused"); }
  } catch { activeBatchRunning.value = false; }
}
let timer: number | undefined;
function modelOptions(capability: string) {
  return models.value
    .filter(
      (item) =>
        item.managed &&
        item.available &&
        (capability === "视频" && /mlx/i.test(item.name)
          ? true
          : capability === "文本"
            ? !(item.task || []).some((t) => /图片|视频|音频/.test(t))
            : (item.task || []).some((t) => t.includes(capability))),
    )
    .map((item) => ({
      label:
        item.name +
        (capability === "视频" && /mlx/i.test(item.name)
          ? " · MLX 视频脚本"
          : ""),
      value: item.id,
    }));
}
function parseScript() {
  const text = brief.value;
  const pattern = /【\s*(\d+)\s*-\s*(\d+)\s*秒\s*】([\s\S]*?)(?=【\s*\d+\s*-\s*\d+\s*秒\s*】|【\s*结尾\s*】|$)/g;
  const parsed: Shot[] = [];
  let detectedDuration = 0;
  let match: RegExpExecArray | null;
  while ((match = pattern.exec(text))) {
    const start = Number(match[1]);
    const end = Number(match[2]);
    parsed.push({ title: `${start}-${end} 秒`, detail: match[3].trim().replace(/\s+/g, " ").slice(0, 180), status: "待生成" });
    detectedDuration = Math.max(detectedDuration, end);
  }
  if (parsed.length) { shots.value = parsed; targetDuration.value = detectedDuration; }
}
async function planWithLocalModel() {
  if (!brief.value.trim() || !plannerModel.value) { message.warning(!brief.value.trim() ? "请先填写脚本" : "请先选择本地脚本/分镜模型"); return; }
  planning.value = true; jobError.value = "";
  const plannerPrompt = `你是短视频分镜规划器。请把下面的中文短视频脚本转换成严格 JSON，不要输出 Markdown 或解释。JSON 格式必须是：{"title":"","scenes":[{"start":0,"end":5,"visualPrompt":"","narration":"","subtitle":""}]}。要求：按原脚本时间段拆分；每个 scene 时长不超过 5 秒，超过 5 秒必须继续拆分；start/end 为数字；visualPrompt 只写画面描述；narration 只写旁白，没有旁白就为空；subtitle 只写字幕。脚本如下：\n${brief.value}`;
  try {
    const submitted = await api.generate(plannerModel.value, plannerPrompt, "", { modality: "text" });
    if (submitted.status === "not_ready") throw new Error(submitted.message || "本地脚本模型不可用");
    const response = await waitForJobResponse(submitted.id);
    const jsonText = response.replace(/^```(?:json)?\s*/i, "").replace(/\s*```$/i, "").trim();
    const plan = JSON.parse(jsonText) as { scenes?: Array<{ start: number; end: number; visualPrompt: string; narration?: string; subtitle?: string }>; title?: string };
    if (!Array.isArray(plan.scenes) || !plan.scenes.length) throw new Error("本地模型没有返回有效分镜");
    shots.value = plan.scenes.filter(scene => Number.isFinite(scene.start) && Number.isFinite(scene.end) && scene.end > scene.start).map(scene => ({ title: `${scene.start}-${scene.end} 秒`, detail: [scene.visualPrompt, scene.narration ? `旁白：${scene.narration}` : "", scene.subtitle ? `字幕：${scene.subtitle}` : ""].filter(Boolean).join(" "), status: "待生成" }));
    targetDuration.value = Math.max(...plan.scenes.map(scene => scene.end));
    message.success(`本地模型已规划 ${shots.value.length} 个分镜`);
  } catch (error) {
    message.error(error instanceof Error ? error.message : "本地模型解析失败");
    parseScript();
  } finally { planning.value = false; }
}
async function waitForJobResponse(id: string): Promise<string> {
  return await new Promise((resolve, reject) => {
    let poll: number | undefined;
    const check = async () => {
      try {
        const state = await api.generationJob(id);
        if (state.status === "completed") { if (poll) window.clearInterval(poll); resolve(state.response || ""); }
        else if (state.status === "failed" || state.status === "cancelled") { if (poll) window.clearInterval(poll); reject(new Error(state.error || state.message || "任务已停止")); }
      } catch (error) { if (poll) window.clearInterval(poll); reject(error); }
    };
    void check(); poll = window.setInterval(check, 1000);
  });
}
async function waitForVideo(promptText: string, imagePath = "") {
  const submitted = await api.generate(videoModel.value, promptText, imagePath, {
    modality: "video",
    videoPreset: videoPreset.value,
    audioMode: voice.value === "暂不配音" ? "mute" : "zh-system",
    size: format.value.includes("9:16") ? "576x1024" : format.value.includes("16:9") ? "1024x576" : "768x768",
  });
  if (submitted.status === "not_ready") throw new Error(submitted.message || "视频模型不可用");
  currentJobId.value = submitted.id;
  if (activeBatch.value) { activeBatch.value.currentJobId = submitted.id; activeBatch.value.currentTitle = activeBatch.value.shots[activeBatch.value.nextIndex]?.title; localStorage.setItem(batchKey, JSON.stringify(activeBatch.value)); }
  return await new Promise<{ url: string; path: string }>((resolve, reject) => {
    let poll: number | undefined;
    const check = async () => {
      try {
        const state = await api.generationJob(submitted.id);
        currentJob.value = state;
        if (state.status === "completed") { if (poll) window.clearInterval(poll); resolve({ url: state.artifactURL || "", path: state.artifactPath || "" }); }
        else if (state.status === "failed" || state.status === "cancelled") { if (poll) window.clearInterval(poll); reject(new Error(state.error || state.message || "任务已停止")); }
      } catch (error) { if (poll) window.clearInterval(poll); reject(error); }
    };
    void check();
    poll = window.setInterval(check, 1000);
  });
}
async function generateKeyframe(index: number) {
  const shot = shots.value[index];
  if (!shot || !imageModel.value) { message.warning("请先选择图片参考模型"); return; }
  keyframeBusy.value[index] = true;
  try {
    const submitted = await api.generate(imageModel.value, shot.detail, "", { modality: "image", size: "768x768" });
    if (submitted.status === "not_ready") throw new Error(submitted.message || "图片模型不可用");
    const state = await waitForJob(submitted.id);
    if (!state.artifactURL || !state.artifactPath) throw new Error("图片模型没有返回关键帧文件");
    shot.keyframeURL = state.artifactURL; shot.keyframePath = state.artifactPath; saveStoryboard();
    message.success(`镜头 ${index + 1} 关键帧已生成`);
  } catch (error) { message.error(error instanceof Error ? error.message : "关键帧生成失败"); }
  finally { keyframeBusy.value[index] = false; }
}
async function waitForJob(id: string): Promise<Awaited<ReturnType<typeof api.generationJob>>> {
  return await new Promise((resolve, reject) => {
    let poll: number | undefined;
    const check = async () => { try { const state = await api.generationJob(id); if (state.status === "completed") { if (poll) window.clearInterval(poll); resolve(state); } else if (state.status === "failed" || state.status === "cancelled") { if (poll) window.clearInterval(poll); reject(new Error(state.error || state.message || "任务已停止")); } } catch (error) { if (poll) window.clearInterval(poll); reject(error); } };
    void check(); poll = window.setInterval(check, 1000);
  });
}
async function stopGeneration() {
  if (currentJobId.value) {
    try { await api.stopGeneration(currentJobId.value); message.info("已请求停止当前分镜"); }
    catch (error) { message.error(error instanceof Error ? error.message : "停止任务失败"); }
  }
  if (activeBatch.value) { activeBatch.value.endedAt = Date.now(); persistBatch("paused"); }
  generating.value = false;
  activeBatchRunning.value = false;
}
async function startGeneration() {
  if (shots.value.length > 1) return batchGenerate();
  return generateVideo();
}
async function batchGenerate() {
  if (!brief.value.trim() || !videoModel.value) { message.warning(!brief.value.trim() ? "请先填写创作内容" : "请选择视频生成模型"); return; }
  generating.value = true; jobError.value = ""; artifact.value = undefined;
  const existing = activeBatch.value;
  const historyItem: HistoryItem = existing ? (history.value.find(item => item.id === existing.historyId) || { id: existing.historyId, projectId: activeProjectId.value, title: brief.value.trim().slice(0, 48), prompt: brief.value.trim(), format: format.value, duration: `${targetDuration.value} 秒`, videoPreset: videoPreset.value, createdAt: new Date().toLocaleString(), status: "继续中" }) : { id: `video-${Date.now()}`, projectId: activeProjectId.value, title: brief.value.trim().slice(0, 48), prompt: brief.value.trim(), format: format.value, duration: `${targetDuration.value} 秒`, videoPreset: videoPreset.value, createdAt: new Date().toLocaleString(), status: "排队中" };
  if (!existing) activeBatch.value = { historyId: historyItem.id, prompt: brief.value.trim(), shots: shots.value, nextIndex: 0, startedAt: Date.now() };
  history.value = history.value.filter(item => item.id !== historyItem.id);
  history.value.unshift(historyItem);
  history.value = history.value.slice(0, 50); selectedHistoryId.value = historyItem.id; localStorage.setItem(historyKey, JSON.stringify(history.value));
  persistBatch("running");
  const queue = activeBatch.value?.shots || shots.value;
  const artifacts: string[] = queue.slice(0, activeBatch.value?.nextIndex || 0).map(shot => shot.artifactURL || "").filter(Boolean);
  try {
    for (let index = activeBatch.value?.nextIndex || 0; index < queue.length; index += 1) {
      if (!generating.value) { historyItem.status = "已暂停"; localStorage.setItem(historyKey, JSON.stringify(history.value)); return; }
      const shot = queue[index]; shot.status = `生成中（${index + 1}/${queue.length}）`; shot.startedAt = Date.now(); composeStatus.value = "等待素材完成";
      historyItem.status = `生成中（${index + 1}/${queue.length}）`; localStorage.setItem(historyKey, JSON.stringify(history.value));
      if (activeBatch.value) { activeBatch.value.currentTitle = shot.title; persistBatch("running"); }
      const result = await waitForVideo(shot.detail, shot.keyframePath || ""); const url = result.url; shot.artifactURL = url; shot.artifactPath = result.path; shot.status = "已完成"; shot.finishedAt = Date.now(); shot.elapsedMs = shot.finishedAt - (shot.startedAt || shot.finishedAt); artifacts.push(url);
      if (activeBatch.value) { activeBatch.value.nextIndex = index + 1; persistBatch("running"); }
      historyItem.status = `已完成 ${index + 1}/${queue.length}`; localStorage.setItem(historyKey, JSON.stringify(history.value));
    }
    composeStatus.value = "合成中";
    historyItem.artifacts = artifacts;
    localStorage.setItem(historyKey, JSON.stringify(history.value));
    const composed = await api.composeMedia(artifacts);
    composeStatus.value = "已完成";
    artifact.value = { type: "video", url: composed.artifactURL }; historyItem.artifactURL = composed.artifactURL; historyItem.status = "已完成"; localStorage.setItem(historyKey, JSON.stringify(history.value)); if (activeBatch.value) { activeBatch.value.endedAt = Date.now(); persistBatch("completed"); } activeBatch.value = undefined; localStorage.removeItem(batchKey);
  } catch (error) {
    if (activeBatch.value && !generating.value) { historyItem.status = "已暂停"; activeBatch.value.endedAt = Date.now(); localStorage.setItem(historyKey, JSON.stringify(history.value)); persistBatch("paused"); }
    else { jobError.value = error instanceof Error ? error.message : "批量生成失败"; historyItem.status = "失败"; localStorage.setItem(historyKey, JSON.stringify(history.value)); }
  } finally { generating.value = false; }
}
async function resumeBatch() {
  if (!activeBatch.value) return;
  shots.value = activeBatch.value.shots;
  await batchGenerate();
}
async function generateVideo() {
  if (!brief.value.trim() || !videoModel.value) {
    message.warning(
      !brief.value.trim() ? "请先填写创作内容" : "请选择视频生成模型",
    );
    return;
  }
  generating.value = true;
  jobError.value = "";
  artifact.value = undefined;
  const historyItem: HistoryItem = { id: `video-${Date.now()}`, projectId: activeProjectId.value, title: brief.value.trim().slice(0, 48), prompt: brief.value.trim(), format: format.value, duration: duration.value, videoPreset: videoPreset.value, createdAt: new Date().toLocaleString(), status: "生成中" };
  history.value.unshift(historyItem);
  history.value = history.value.slice(0, 50);
  selectedHistoryId.value = historyItem.id;
  localStorage.setItem(historyKey, JSON.stringify(history.value));
  try {
    const submitted = await api.generate(videoModel.value, brief.value, "", { modality: "video", videoPreset: videoPreset.value, audioMode: voice.value === "暂不配音" ? "mute" : "zh-system", size: format.value.includes("9:16") ? "576x1024" : format.value.includes("16:9") ? "1024x576" : "768x768" });
    if (submitted.status === "not_ready")
      throw new Error(submitted.message || "视频模型不可用");
    currentJobId.value = submitted.id;
    const read = async () => {
      const state = await api.generationJob(submitted.id);
      if (state.status === "completed") {
        artifact.value = { type: "video", url: state.artifactURL || "" };
        historyItem.status = "已完成";
        historyItem.artifactURL = state.artifactURL || "";
        localStorage.setItem(historyKey, JSON.stringify(history.value));
        generating.value = false;
        window.clearInterval(timer);
        return true;
      }
      if (state.status === "failed" || state.status === "cancelled")
        throw new Error(state.error || state.message || "生成失败");
      return false;
    };
    if (!(await read()))
      timer = window.setInterval(async () => {
        try {
          if (await read()) window.clearInterval(timer);
        } catch (error) {
          generating.value = false;
          window.clearInterval(timer);
          jobError.value = error instanceof Error ? error.message : "生成失败";
          historyItem.status = "失败";
          localStorage.setItem(historyKey, JSON.stringify(history.value));
        }
      }, 1000);
  } catch (error) {
    generating.value = false;
    jobError.value =
      error instanceof Error ? error.message : "提交生成任务失败";
    historyItem.status = "失败";
    localStorage.setItem(historyKey, JSON.stringify(history.value));
  }
}
function restoreHistory(item: HistoryItem) {
  selectedHistoryId.value = item.id;
  brief.value = item.prompt || item.title;
  format.value = item.format;
  duration.value = item.duration;
  videoPreset.value = item.videoPreset || "balanced";
  artifact.value = item.artifactURL ? { type: "video", url: item.artifactURL } : undefined;
  if (!activeBatch.value || activeBatch.value.historyId !== item.id) parseScript();
  if (!activeBatch.value && item.status.includes("生成中") && shots.value.length > 1) {
    activeBatch.value = { historyId: item.id, prompt: brief.value, shots: shots.value, nextIndex: 0, startedAt: Date.now() };
    localStorage.setItem(batchKey, JSON.stringify(activeBatch.value));
  }
}
async function continueHistory(item: HistoryItem) {
  if (activeBatch.value?.historyId !== item.id) activeBatch.value = undefined;
  restoreHistory(item);
  if (!activeBatch.value || activeBatch.value.historyId !== item.id) {
    const completed = shots.value.filter(shot => shot.status === "已完成").length;
    activeBatch.value = { historyId: item.id, prompt: brief.value, shots: shots.value, nextIndex: completed, startedAt: Date.now() };
    localStorage.setItem(batchKey, JSON.stringify(activeBatch.value));
  }
  item.status = "排队中";
  localStorage.setItem(historyKey, JSON.stringify(history.value));
  await batchGenerate();
}
async function stopHistory(item: HistoryItem) {
  if (activeBatch.value?.historyId === item.id) await stopGeneration();
  item.status = "已暂停";
  localStorage.setItem(historyKey, JSON.stringify(history.value));
}
async function retryScene(index: number) {
  if (!activeBatch.value) return;
  activeBatch.value.nextIndex = index;
  for (let i = index; i < activeBatch.value.shots.length; i += 1) { activeBatch.value.shots[i].status = "待生成"; activeBatch.value.shots[i].artifactURL = undefined; activeBatch.value.shots[i].elapsedMs = undefined; }
  currentJob.value = undefined;
  persistBatch("paused");
  const item = history.value.find(entry => entry.id === activeBatch.value?.historyId);
  if (item) await continueHistory(item);
}
async function retryCurrentScene() { await retryScene(activeBatch.value?.nextIndex || 0); }
async function recomposeHistory(item: HistoryItem) {
  if (!item.artifacts?.length) return;
  recomposeBusy.value[item.id] = true;
  try { const result = await api.composeMedia(item.artifacts); item.artifactURL = result.artifactURL; localStorage.setItem(historyKey, JSON.stringify(history.value)); message.success("视频已重新合成"); }
  catch (error) { message.error(error instanceof Error ? error.message : "重新合成失败"); }
  finally { recomposeBusy.value[item.id] = false; }
}
function deleteHistory(item: HistoryItem) {
  Modal.confirm({ title: "删除历史作品", content: `确定删除“${item.title}”的历史记录吗？已生成的视频文件不会删除。`, okText: "删除记录", cancelText: "取消", okType: "danger", async onOk() { history.value = history.value.filter(entry => entry.id !== item.id); localStorage.setItem(historyKey, JSON.stringify(history.value)); await api.deleteVideoBatch(item.id).catch(() => undefined); if (activeBatch.value?.historyId === item.id) { activeBatch.value = undefined; localStorage.removeItem(batchKey); generating.value = false; activeBatchRunning.value = false; } if (selectedHistoryId.value === item.id) { selectedHistoryId.value = ""; artifact.value = undefined; } message.success("历史作品记录已删除"); } });
}
onMounted(async () => {
  models.value = await api.models();
  try { projects.value = JSON.parse(localStorage.getItem("modeldock-short-video-projects") || "[]"); } catch { projects.value = []; }
  const loadedHistory: HistoryItem[] = JSON.parse(localStorage.getItem(historyKey) || "[]");
  history.value = Array.from(new Map(loadedHistory.map(item => [item.id, item])).values());
  try { activeProjectId.value = localStorage.getItem("modeldock-short-video-active-project") || ""; } catch { activeProjectId.value = ""; }
  ensureProject();
  try {
    const stored = await api.videoBatches();
    for (const record of stored.batches) {
      const saved = record.payload as { history?: HistoryItem; batch?: typeof activeBatch.value };
      if (saved.history) {
        const artifacts = saved.batch?.shots?.map(shot => shot.artifactURL || "").filter(Boolean) || [];
        if (artifacts.length) saved.history.artifacts = artifacts;
        const existing = history.value.find(item => item.id === saved.history?.id);
        if (existing && artifacts.length) existing.artifacts = artifacts;
        else if (!existing) history.value.push(saved.history);
      }
    }
    const running = stored.batches.find(record => record.status === "running" || record.status === "paused");
    if (running && !localStorage.getItem(batchKey)) { const saved = running.payload as { batch?: typeof activeBatch.value }; if (saved.batch) localStorage.setItem(batchKey, JSON.stringify(saved.batch)); }
  } catch { /* 旧版本服务没有批量任务表时继续使用本地缓存 */ }
  localStorage.setItem(historyKey, JSON.stringify(history.value));
  const savedBatch = localStorage.getItem(batchKey);
  if (savedBatch) { try { activeBatch.value = JSON.parse(savedBatch); if (activeBatch.value && !activeBatch.value.startedAt) activeBatch.value.startedAt = Date.now(); shots.value = activeBatch.value?.shots || []; const savedHistory = history.value.find(item => item.id === activeBatch.value?.historyId); brief.value = activeBatch.value?.prompt || savedHistory?.prompt || ""; format.value = savedHistory?.format || format.value; videoPreset.value = savedHistory?.videoPreset || videoPreset.value; await refreshActiveBatchStatus(); } catch { localStorage.removeItem(batchKey); } }
  if (!activeBatch.value) {
    const draft = localStorage.getItem(`${batchKey}-draft`);
    if (draft) { try { const parsed = JSON.parse(draft) as { prompt?: string; shots?: Shot[] }; if (parsed.shots?.length) { shots.value = parsed.shots; if (parsed.prompt) brief.value = parsed.prompt; } } catch { localStorage.removeItem(`${batchKey}-draft`); } }
    const latestRunning = history.value.find(item => item.status.includes("生成中"));
    if (latestRunning) restoreHistory(latestRunning);
  }
  const activeId = activeBatch.value?.historyId;
  let historyChanged = false;
  for (const item of history.value) {
    if (item.status.includes("生成中") && item.id !== activeId) { item.status = "已暂停"; historyChanged = true; }
  }
  if (historyChanged) localStorage.setItem(historyKey, JSON.stringify(history.value));
  const video = modelOptions("视频");
  videoModel.value = videoModel.value || video[0]?.value || "";
  const text = modelOptions("文本");
  plannerModel.value = plannerModel.value || text[0]?.value || "";
});
onUnmounted(() => window.clearInterval(timer));
clockTimer = window.setInterval(() => { clockNow.value = Date.now(); }, 1000);
activePollTimer = window.setInterval(() => { void refreshActiveBatchStatus(); }, 2000);
onUnmounted(() => window.clearInterval(clockTimer));
onUnmounted(() => window.clearInterval(activePollTimer));
</script>
<style scoped>
.media-workbench { max-width: 1380px; }
.project-card { margin-bottom: 18px; }
.project-toolbar { margin-bottom: 12px; }
.project-select { min-width: 260px; }
.workbench-actions { align-items: center; width: 100%; }
.workbench-actions :deep(.ant-select) { min-width: 118px; }
.workbench-result { margin-top: 20px; padding: 16px; border: 1px solid var(--theme-border); border-radius: 12px; background: var(--theme-bg); }
.workbench-result video { display: block; width: 100%; max-height: 620px; object-fit: contain; border-radius: 8px; background: #0b0d10; }
.workbench-result a { display: inline-block; margin-top: 12px; color: var(--theme-accent); }
.history-card :deep(.ant-list-item) { cursor: pointer; border-radius: 8px; padding-inline: 10px; }
.history-card :deep(.ant-list-item:hover), .history-card :deep(.history-selected) { background: color-mix(in srgb, var(--theme-accent) 10%, var(--theme-surface)); }
.history-card :deep(.ant-list-item-meta-title) { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.queue-card .queue-summary { display: flex; flex-wrap: wrap; gap: 16px; margin: 12px 0; color: var(--theme-muted); }
.queue-card .queue-summary strong { color: var(--theme-text); }
.queue-card .queue-steps { margin: 14px 0 18px; overflow-x: auto; }
.queue-card :deep(.ant-list-item) { gap: 10px; padding: 10px 4px; }
.queue-index { width: 24px; color: var(--theme-muted); text-align: center; }
.scene-editor { width: 100%; min-width: 0; }
.scene-editor-head { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 10px; }
.scene-editor :deep(.ant-input) { line-height: 1.6; }
.keyframe-preview { display: block; width: 160px; max-height: 160px; margin-top: 10px; object-fit: cover; border-radius: 8px; border: 1px solid var(--theme-border); }
.artifact-actions { display:flex; align-items:flex-end; gap:12px; flex-wrap:wrap; }
.keyframe-preview { cursor: zoom-in; }
.artifact-preview { display:block; width:100%; max-height:72vh; object-fit:contain; border-radius:10px; background:#0b0d10; }
.workflow-card :deep(.ant-steps-item) { min-width: 0; }
.workflow-card :deep(.ant-steps-item-content) { min-width: 0; }
.workflow-card :deep(.ant-steps-item-title), .workflow-card :deep(.ant-steps-item-description) { overflow-wrap: anywhere; white-space: normal; line-height: 1.5; }
.workflow-card :deep(.ant-steps-item-description) { max-width: 100%; }
.workflow-card :deep(.ant-alert-description) { white-space: pre-wrap; overflow-wrap: anywhere; }
.workflow-card :deep(.ant-steps-item-wait .ant-steps-item-icon) { background:color-mix(in srgb,var(--theme-bg) 60%,var(--theme-surface)); border-color:var(--theme-border); color:var(--theme-muted); }
.workflow-card :deep(.ant-steps-item-wait .ant-steps-item-title), .workflow-card :deep(.ant-steps-item-wait .ant-steps-item-description) { color:var(--theme-muted); }
[data-theme="dark"] .workflow-card :deep(.ant-steps-item-icon) { background:#202c3d!important; border-color:#53657e!important; color:var(--theme-muted)!important; }
[data-theme="dark"] .workflow-card :deep(.ant-steps-item-process .ant-steps-item-icon) { background:var(--theme-accent)!important; border-color:var(--theme-accent)!important; color:#fff!important; }
</style>
