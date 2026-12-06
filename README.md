<div align="center">

<img src="web/public/modeldock-icon.svg" alt="ModelDock" width="96" height="96">

# ModelDock

**本地 AI 模型管理中心**

发现、下载、管理和运行本地模型，让 llama.cpp、Ollama、MLX 与 ComfyUI 在一个工作台中协同工作。

<p>
  <a href="https://github.com/ligson/ModelDock/releases"><img src="https://img.shields.io/github/v/release/ligson/ModelDock?style=flat-square&logo=github&label=Release" alt="Release"></a>
  <a href="https://github.com/ligson/ModelDock/actions/workflows/release.yml"><img src="https://img.shields.io/github/actions/workflow/status/ligson/ModelDock/release.yml?style=flat-square&logo=github-actions&label=Build" alt="Build"></a>
  <a href="https://github.com/ligson/ModelDock/blob/main/go.mod"><img src="https://img.shields.io/badge/Go-1.24%2B-00ADD8?style=flat-square&logo=go" alt="Go"></a>
  <a href="https://github.com/ligson/ModelDock/tree/main/web"><img src="https://img.shields.io/badge/Vue-3-4FC08D?style=flat-square&logo=vuedotjs&logoColor=white" alt="Vue 3"></a>
  <a href="https://github.com/ligson/ModelDock/tree/main/web"><img src="https://img.shields.io/badge/TypeScript-5-3178C6?style=flat-square&logo=typescript&logoColor=white" alt="TypeScript"></a>
  <a href="https://github.com/ligson/ModelDock/tree/main/web"><img src="https://img.shields.io/badge/Vite-6-646CFF?style=flat-square&logo=vite&logoColor=white" alt="Vite"></a>
  <a href="https://www.antdv.com/"><img src="https://img.shields.io/badge/Ant%20Design%20Vue-4-1677FF?style=flat-square&logo=antdesign&logoColor=white" alt="Ant Design Vue"></a>
  <a href="https://wails.io/"><img src="https://img.shields.io/badge/Wails-2-DF0000?style=flat-square&logo=go&logoColor=white" alt="Wails"></a>
  <a href="https://www.sqlite.org/"><img src="https://img.shields.io/badge/SQLite-3-003B57?style=flat-square&logo=sqlite&logoColor=white" alt="SQLite"></a>
</p>

</div>

## 项目定位

ModelDock 面向需要在个人电脑上运行 AI 模型的开发者和创作者。它把模型文件、运行时、硬件能力、生成任务和 OpenAI 兼容接口集中管理，适配 Windows、Linux 和 macOS。

模型文件由用户自行选择存储目录。ModelDock 会扫描多个目录并把模型信息、大小、能力类型、运行时和可用性保存到 SQLite，后续启动时直接读取数据库，用户也可以手动重新扫描。

## 功能一览

- 模型市场
  - 搜索 Hugging Face、ModelScope 和 Ollama
  - 展示下载量、收藏数、模型大小、量化方式和任务类型
  - 支持断点续传、暂停、继续、取消、重试和 SHA-256 校验
- 本地模型管理
  - 配置多个模型目录并扫描已有模型
  - 统一管理 GGUF、MLX、Ollama 等模型
  - 设置模型别名，页面优先显示简短名称
  - 查看模型大小、路径、能力、可用性和测试结果
- 本地运行时
  - llama.cpp 原生 llama-server
  - Ollama
  - Apple Silicon MLX
  - ComfyUI
  - ffmpeg
  - 根据操作系统、CPU、内存、GPU 和显存给出运行建议
- 模型交互
  - 支持连续对话和历史主题
  - Markdown 渲染、源码复制和附件输入
  - 展示思考、规划、执行和测试过程
  - 支持文本、图片、视频和音频模型的统一入口
- 短视频与短剧工作台
  - 脚本解析、分镜草稿、批量队列和断点继续
  - 每个分镜独立重试、停止和继续
  - 中文旁白、字幕、转场和 ffmpeg 合成
  - 任务进度、预计剩余时间、失败原因和历史作品持久化
- 本地 OpenAI 兼容 API
  - 对外提供 `/v1/models`、`/v1/chat/completions` 和 `/v1/responses`
  - 可供 Codex、Claude、Pi、Open WebUI 和 OpenAI SDK 使用
  - API Key、请求日志、输入输出 token、生成速度和每日统计保存到 SQLite
- 硬件监控
  - CPU、内存、磁盘 I/O、GPU 利用率、显存和温度曲线
  - CPU 温度和风扇转速
  - Apple Silicon 使用 Apple GPU 和统一内存展示
- 桌面客户端
  - Wails 原生窗口
  - 浏览器服务模式和桌面模式共用同一套 Vue 页面与 SQLite 数据

## 技术栈

| 层次 | 技术 |
| --- | --- |
| 服务端 | Go 1.24+、标准库 `net/http` |
| 数据库 | SQLite，纯 Go 驱动 `modernc.org/sqlite` |
| Web 前端 | Vue 3、TypeScript、Vite、Ant Design Vue |
| 桌面端 | Wails 2 |
| 模型运行时 | llama.cpp、Ollama、MLX、ComfyUI |
| 媒体处理 | ffmpeg |
| 自动构建 | GitHub Actions |

## 快速开始

### 从源码运行服务

需要 Go 1.24 或更高版本。

```bash
git clone git@github.com:ligson/ModelDock.git
cd ModelDock
go run ./cmd/modeldock serve
```

默认访问地址是 [http://127.0.0.1:8787](http://127.0.0.1:8787)，模型默认存放在用户目录下的 `ModelDock` 文件夹，SQLite 数据库位于系统用户配置目录。

### 构建服务端

```bash
make build
./bin/modeldock serve
```

`make build` 会先安装前端依赖、执行 TypeScript 类型检查、构建 Vue 页面，再把页面嵌入 Go 服务。

### 开发环境

macOS/Linux 使用统一脚本管理服务：

```bash
./scripts/modeldock-dev.sh start
./scripts/modeldock-dev.sh status
./scripts/modeldock-dev.sh restart
./scripts/modeldock-dev.sh stop
```

Windows 使用 PowerShell：

```powershell
powershell -ExecutionPolicy Bypass -File scripts/modeldock-dev.ps1 -Action start
```

### Wails 桌面客户端

macOS/Linux 开发环境可以使用：

```bash
./scripts/modeldock-desktop.sh
```

桌面启动器会编译并启动本地 ModelDock 服务，自动选择空闲端口，关闭窗口时同步停止服务。

macOS 从浏览器下载的未公证应用可能被 Gatekeeper 拦截并提示“应用已损坏，无法打开”。首次使用时，在 Finder 中右键点击 `ModelDock.app`，选择“打开”，再确认打开。也可以在终端移除下载隔离标记：

```bash
xattr -dr com.apple.quarantine /Applications/ModelDock.app
```

正式分发需要使用 Apple Developer 证书签名并完成 notarization 公证。

## 本地 API

启动 llama-server 后，在“本地 API”页面查看 Base URL 和 API Key。默认地址类似：

```text
http://127.0.0.1:8686/v1
```

示例请求：

```bash
curl http://127.0.0.1:8686/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer sk-your-key' \
  -d '{
    "model": "your-model-id",
    "messages": [{"role": "user", "content": "你好"}]
  }'
```

ModelDock 默认只监听 `127.0.0.1`。如需局域网访问，请在设置中显式配置监听地址并启用认证。

## 目录结构

```text
ModelDock/
├── cmd/modeldock/                 # Go 服务入口
├── cmd/modeldock-desktop/         # Wails 桌面入口
├── internal/api/                  # HTTP API 和嵌入式前端
├── internal/db/                   # SQLite 持久化
├── internal/download/             # 下载任务和断点续传
├── internal/local/                # 本地模型扫描
├── internal/monitor/              # 跨平台硬件监控
├── internal/runtime/              # llama.cpp、Ollama、MLX、ComfyUI 适配
├── internal/source/               # Hugging Face、ModelScope、Ollama 来源
├── web/src/pages/                 # 按菜单拆分的 Vue 页面
├── web/src/components/            # 公共 Vue 组件
├── scripts/                       # 开发、桌面和发版脚本
├── docs/                          # 产品设计、开发规则和上下文
└── .github/workflows/             # GitHub Actions
```

## 发布版本

查看当前版本：

```bash
go run ./cmd/modeldock --version
```

发布下一个补丁版本：

```bash
RELEASE_NOTES="本次版本说明" ./scripts/release.sh
```

脚本会递增版本号、更新 `CHANGELOG.md`、运行 Go 和前端检查、提交代码、创建 `v*` tag 并推送。GitHub Actions 随后构建以下产物并创建 GitHub Release：

- macOS arm64 / x86_64 `.dmg` 桌面安装包，内含带图标的 `ModelDock.app`
- Windows x86_64 桌面客户端安装包，支持自定义安装目录、开始菜单和可选桌面快捷方式，并内含应用图标
- Windows x86_64 便携 ZIP，内含带图标且隐藏命令行窗口的 `.exe`
- macOS arm64 / x86_64 服务端二进制
- Linux arm64 / x86_64 服务端二进制
- Windows x86_64 服务端二进制
- SHA-256 校验文件

## 文档

- [产品设计方案](docs/产品设计方案.md)
- [当前上下文](docs/当前上下文.md)
- [开发规则](docs/development_rules.md)
- [更新日志](CHANGELOG.md)

## 参与开发

提交代码前请运行：

```bash
go test ./...
npm run typecheck --prefix web
npm run build --prefix web
```

前端页面按 `web/src/pages/<菜单>/index.vue` 拆分，公共逻辑放入 `components`、`services`、`types` 和 `utils`。普通 HTTP JSON 接口统一返回 `success`、`data`、`errorMsg` 和 `error` 字段。模型权重、数据库、日志、代理凭据和本地运行时文件不应提交到 Git。
