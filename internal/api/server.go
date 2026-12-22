package api

import (
	"archive/zip"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	stdruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modeldock/modeldock/internal/bgexec"
	"github.com/modeldock/modeldock/internal/catalog"
	"github.com/modeldock/modeldock/internal/convert"
	"github.com/modeldock/modeldock/internal/db"
	"github.com/modeldock/modeldock/internal/download"
	"github.com/modeldock/modeldock/internal/host"
	localmodels "github.com/modeldock/modeldock/internal/local"
	"github.com/modeldock/modeldock/internal/model"
	"github.com/modeldock/modeldock/internal/monitor"
	"github.com/modeldock/modeldock/internal/recommend"
	"github.com/modeldock/modeldock/internal/runtime"
	"github.com/modeldock/modeldock/internal/source"
	appupdate "github.com/modeldock/modeldock/internal/update"
	"github.com/modeldock/modeldock/internal/version"
)

//go:embed static
var staticFiles embed.FS

type Server struct {
	DB             *db.DB
	Downloads      *download.Manager
	Runtimes       runtime.Registry
	GenerationMu   sync.RWMutex
	Generations    map[string]*GenerationJob
	ConversationMu sync.RWMutex
	Conversations  map[string][]ChatMessage
	ConversionMu   sync.RWMutex
	Conversions    map[string]context.CancelFunc
	monitorCancel  context.CancelFunc
}

func (s *Server) StartMonitorSampler() {
	if s.DB == nil || s.monitorCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.monitorCancel = cancel
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		sampleNow := func() {
			sample := monitor.SampleNow(ctx)
			payload, err := json.Marshal(sample)
			if err == nil {
				_ = s.DB.SaveMonitorSample(ctx, sample.Timestamp, string(payload))
			}
			days, _ := strconv.Atoi(s.DB.Setting(ctx, "monitor.retention_days", "7"))
			if days < 1 {
				days = 7
			}
			before := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
			_ = s.DB.DeleteMonitorSamples(ctx, &before)
		}
		sampleNow()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sampleNow()
			}
		}
	}()
}

func (s *Server) StopMonitorSampler() {
	if s.monitorCancel != nil {
		s.monitorCancel()
		s.monitorCancel = nil
	}
}

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type GenerationStep struct {
	Key        string    `json:"key"`
	Label      string    `json:"label"`
	Status     string    `json:"status"`
	Detail     string    `json:"detail,omitempty"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt,omitempty"`
}
type GenerationJob struct {
	ID             string             `json:"id"`
	ModelID        string             `json:"modelId"`
	ConversationID string             `json:"conversationId,omitempty"`
	Status         string             `json:"status"`
	Phase          string             `json:"phase"`
	Message        string             `json:"message,omitempty"`
	Response       string             `json:"response,omitempty"`
	ArtifactURL    string             `json:"artifactURL,omitempty"`
	ArtifactPath   string             `json:"artifactPath,omitempty"`
	ArtifactName   string             `json:"artifactName,omitempty"`
	ArtifactBytes  int64              `json:"artifactBytes,omitempty"`
	Error          string             `json:"error,omitempty"`
	Warning        string             `json:"warning,omitempty"`
	StartedAt      time.Time          `json:"startedAt"`
	FinishedAt     time.Time          `json:"finishedAt,omitempty"`
	Steps          []GenerationStep   `json:"steps"`
	Cancel         context.CancelFunc `json:"-"`
}

func (s *Server) persistGeneration(job *GenerationJob) {
	if s.DB == nil || job == nil {
		return
	}
	payload, err := json.Marshal(job)
	if err == nil {
		_ = s.DB.SaveGenerationJob(context.Background(), job.ID, job.Status, string(payload))
	}
}

// RestoreGenerationJobs reloads durable job records after a service restart.
// Running jobs cannot be resumed safely because their worker process may be gone.
func (s *Server) RestoreGenerationJobs(ctx context.Context) error {
	records, err := s.DB.GenerationJobs(ctx)
	if err != nil {
		return err
	}
	if s.Generations == nil {
		s.Generations = map[string]*GenerationJob{}
	}
	for _, record := range records {
		var job GenerationJob
		if json.Unmarshal([]byte(record.Payload), &job) != nil {
			continue
		}
		if job.Status == "running" {
			job.Status = "failed"
			job.Phase = "failed"
			job.Error = "服务重启导致任务中断；原运行进程未恢复"
			job.Message = "任务已中断"
			job.FinishedAt = time.Now().UTC()
			for i := range job.Steps {
				if job.Steps[i].Status == "running" || job.Steps[i].Status == "pending" {
					job.Steps[i].Status = "error"
					job.Steps[i].Detail = job.Error
					job.Steps[i].FinishedAt = job.FinishedAt
				}
			}
		}
		copy := job
		s.Generations[job.ID] = &copy
		if job.Status == "failed" && record.Status == "running" {
			s.persistGeneration(&copy)
		}
	}
	return nil
}

// RestoreConversions marks conversions whose worker disappeared with the
// service as failed and keeps their diagnostic record for the user.
func (s *Server) RestoreConversions(ctx context.Context) error {
	jobs, err := s.DB.Conversions(ctx, "")
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if job.Status == "running" || job.Status == "queued" {
			job.Status = "failed"
			job.Error = "ModelDock 服务重启导致转换进程中断，请重新点击转换"
			if err := s.DB.SaveConversion(ctx, job); err != nil {
				return err
			}
		}
	}
	return nil
}

type APIResponse struct {
	Success  bool   `json:"success"`
	Data     any    `json:"data"`
	ErrorMsg string `json:"errorMsg"`
	Error    string `json:"error"`
}

type apiCaptureWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *apiCaptureWriter) Header() http.Header { return w.header }
func (w *apiCaptureWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *apiCaptureWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(p)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", s.health)
	mux.HandleFunc("/api/models", s.models)
	mux.HandleFunc("/api/models/", s.model)
	mux.HandleFunc("/api/tasks", s.tasks)
	mux.HandleFunc("/api/tasks/", s.task)
	mux.HandleFunc("/api/search", s.search)
	mux.HandleFunc("/api/source/manifest", s.manifest)
	mux.HandleFunc("/api/host", s.host)
	mux.HandleFunc("/api/monitor", s.monitor)
	mux.HandleFunc("/api/monitor/history", s.monitorHistory)
	mux.HandleFunc("/api/monitor/hardware", s.monitorHardware)
	mux.HandleFunc("/api/recommend", s.recommend)
	mux.HandleFunc("/api/catalog", s.catalog)
	mux.HandleFunc("/api/storage", s.storage)
	mux.HandleFunc("/api/storage/roots", s.storageRoots)
	mux.HandleFunc("/api/storage/migrate", s.storageMigrate)
	mux.HandleFunc("/api/network/proxy", s.networkProxy)
	mux.HandleFunc("/api/network/proxy/test", s.networkProxyTest)
	mux.HandleFunc("/api/network/api", s.networkAPI)
	mux.HandleFunc("/api/network/api/logs", s.networkAPILogs)
	mux.HandleFunc("/api/network/api/summary", s.networkAPISummary)
	mux.HandleFunc("/api/generate", s.generate)
	mux.HandleFunc("/api/generate/jobs/", s.generationJob)
	mux.HandleFunc("/api/uploads", s.upload)
	mux.HandleFunc("/api/inputs/", s.inputFile)
	mux.HandleFunc("/api/artifacts/", s.artifact)
	mux.HandleFunc("/api/files/reveal", s.revealFile)
	mux.HandleFunc("/api/media/compose", s.composeMedia)
	mux.HandleFunc("/api/video/batches", s.videoBatches)
	mux.HandleFunc("/api/runtime/plan", s.runtimePlan)
	mux.HandleFunc("/api/runtime", s.runtime)
	mux.HandleFunc("/api/runtime/engines", s.runtimeEngines)
	mux.HandleFunc("/api/runtime/processes", s.runtimeProcesses)
	mux.HandleFunc("/api/runtime/llama/start", s.startLlamaRuntime)
	mux.HandleFunc("/api/runtime/llama/stop", s.stopLlamaRuntime)
	mux.HandleFunc("/api/runtime/llama/status", s.llamaRuntimeStatus)
	mux.HandleFunc("/api/runtime/llama/metrics", s.llamaRuntimeMetrics)
	mux.HandleFunc("/api/runtime/llama/token-summary", s.llamaTokenSummary)
	mux.HandleFunc("/api/runtime/llama/update", s.updateLlamaRuntime)
	mux.HandleFunc("/api/app/update/check", s.checkAppUpdate)
	mux.HandleFunc("/api/app/update/download", s.downloadAppUpdate)
	mux.HandleFunc("/api/runtime/ffmpeg", s.installFFmpeg)
	mux.HandleFunc("/api/runtime/comfyui", s.comfyUI)
	mux.HandleFunc("/api/runtime/comfyui/prepare", s.prepareComfyUI)
	mux.HandleFunc("/api/runtime/comfyui/component-download", s.downloadComfyComponent)
	mux.HandleFunc("/api/runtime/comfyui/restart", s.restartComfyUI)
	mux.HandleFunc("/api/runtime/comfyui/start", s.startComfyUI)
	mux.HandleFunc("/api/runtime/comfyui/log", s.comfyUILog)
	mux.HandleFunc("/api/ollama", s.ollama)
	mux.HandleFunc("/api/ollama/import", s.ollamaImport)
	mux.HandleFunc("/api/local/scan", s.localScan)
	mux.HandleFunc("/api/local/scan-all", s.localScanAll)
	mux.HandleFunc("/api/local/import", s.localImport)
	mux.HandleFunc("/api/local/unimport", s.localUnimport)
	ui, _ := fs.Sub(staticFiles, "static")
	fileHandler := http.FileServer(http.FS(ui))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/v1/") {
			fileHandler.ServeHTTP(w, r)
			return
		}
		capture := &apiCaptureWriter{header: make(http.Header)}
		mux.ServeHTTP(capture, r)
		status := capture.status
		if status == 0 {
			status = http.StatusOK
		}
		if status >= 400 {
			msg := strings.TrimSpace(capture.body.String())
			if msg == "" {
				msg = http.StatusText(status)
			}
			writeJSONStatus(w, status, APIResponse{Success: false, Data: nil, ErrorMsg: msg, Error: msg})
			return
		}
		for key, values := range capture.header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write(capture.body.Bytes())
	})
}

func (s *Server) openAIRequestAllowed(r *http.Request) bool {
	if strings.ToLower(s.DB.Setting(r.Context(), "api.openai.enabled", "false")) != "true" {
		return true
	}
	key := s.DB.Setting(r.Context(), "api.openai.key", "")
	value := strings.TrimSpace(r.Header.Get("Authorization"))
	return key != "" && value == "Bearer "+key
}

func (s *Server) networkAPI(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.Method == http.MethodGet {
		writeJSON(w, map[string]any{"enabled": strings.ToLower(s.DB.Setting(ctx, "api.openai.enabled", "false")) == "true", "keyConfigured": s.DB.Setting(ctx, "api.openai.key", "") != ""})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Enabled bool   `json:"enabled"`
		Key     string `json:"key"`
	}
	if json.NewDecoder(r.Body).Decode(&input) != nil {
		http.Error(w, "API 设置格式不正确", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(input.Key) == "" && input.Enabled && s.DB.Setting(ctx, "api.openai.key", "") == "" {
		http.Error(w, "开启 API Key 前请填写密钥", http.StatusBadRequest)
		return
	}
	if input.Key != "" {
		if err := s.DB.SetSetting(ctx, "api.openai.key", strings.TrimSpace(input.Key)); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	}
	if err := s.DB.SetSetting(ctx, "api.openai.enabled", strconv.FormatBool(input.Enabled)); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	_ = os.Setenv("MODELDOCK_LLAMA_API_KEY", s.DB.Setting(ctx, "api.openai.key", ""))
	writeJSON(w, map[string]any{"enabled": input.Enabled, "keyConfigured": strings.TrimSpace(input.Key) != "" || s.DB.Setting(ctx, "api.openai.key", "") != ""})
}

func (s *Server) networkAPILogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	logs, err := s.DB.APICallLogs(r.Context(), 100)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, logs)
}

func (s *Server) networkAPISummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	summary, err := s.DB.APICallSummary(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, summary)
}

type openAIModel struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName,omitempty"`
	Object      string `json:"object"`
	Created     int64  `json:"created"`
	OwnedBy     string `json:"owned_by"`
}

func (s *Server) openAIModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	models, err := s.DB.Models(r.Context())
	if err != nil {
		s.writeOpenAIError(w, http.StatusInternalServerError, "读取本地模型失败")
		return
	}
	created := time.Now().Unix()
	data := make([]openAIModel, 0, len(models))
	for _, model := range models {
		if !model.Managed || !model.Available || !openAIChatCapable(model) {
			continue
		}
		data = append(data, openAIModel{ID: model.ID, DisplayName: firstNonEmpty(model.Alias, model.Name), Object: "model", Created: created, OwnedBy: "modeldock"})
	}
	writeOpenAIJSON(w, map[string]any{"object": "list", "data": data})
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func openAIChatCapable(model model.Manifest) bool {
	format := strings.ToLower(model.Format)
	name := strings.ToLower(model.ID + " " + model.Name + " " + strings.Join(model.Task, " "))
	if format != "gguf" && format != "ollama" {
		return false
	}
	for _, marker := range []string{"qwen-image", "qwen_image", "text-to-image", "image-generation", "image-editing", "diffusion", "flux", "sdxl", "wan2", "vae", "video"} {
		if strings.Contains(name, marker) {
			return false
		}
	}
	return true
}

func (s *Server) openAIChatCompletions(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	logStatus, logErr := http.StatusOK, ""
	var logModel string
	var inputTokens, outputTokens int
	defer func() {
		_ = s.DB.AddAPICallLog(context.Background(), db.APICallLog{Endpoint: "/v1/chat/completions", Model: logModel, Status: logStatus, LatencyMS: time.Since(started).Milliseconds(), InputTokens: inputTokens, OutputTokens: outputTokens, Error: logErr})
	}()
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Model       string          `json:"model"`
		Messages    json.RawMessage `json:"messages"`
		Input       json.RawMessage `json:"input"`
		Prompt      string          `json:"prompt"`
		Tools       json.RawMessage `json:"tools"`
		Temperature *float64        `json:"temperature"`
		MaxTokens   int             `json:"max_tokens"`
		Stream      bool            `json:"stream"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		logStatus, logErr = http.StatusBadRequest, "model 和 messages 为必填项"
		s.writeOpenAIError(w, http.StatusBadRequest, "model 和 messages 为必填项")
		return
	}
	messages := openAIInputMessages(input.Messages)
	if len(messages) == 0 {
		messages = openAIInputMessages(input.Input)
	}
	if len(messages) == 0 && strings.TrimSpace(input.Prompt) != "" {
		messages = []runtime.Message{{Role: "user", Content: input.Prompt}}
	}
	if strings.TrimSpace(input.Model) == "" {
		input.Model = s.defaultOpenAIModel(r.Context())
	}
	if strings.TrimSpace(input.Model) == "" || len(messages) == 0 {
		logStatus, logErr = http.StatusBadRequest, "没有识别到模型或消息内容"
		s.writeOpenAIError(w, http.StatusBadRequest, "没有识别到模型或消息内容，请检查客户端的模型配置")
		return
	}
	logModel = input.Model
	manifest, err := s.DB.Model(r.Context(), input.Model)
	if err != nil || !manifest.Managed || !manifest.Available {
		logStatus, logErr = http.StatusNotFound, "模型不存在或尚未纳入管理"
		s.writeOpenAIError(w, http.StatusNotFound, "模型不存在或尚未纳入管理")
		return
	}
	reg := s.Runtimes
	if len(reg.Adapters()) == 0 {
		reg = runtime.NewRegistry()
	}
	plan := reg.Plan(r.Context(), manifest, s.detectHost(r.Context()))
	if plan.Status != runtime.Ready {
		logStatus, logErr = http.StatusServiceUnavailable, plan.Reason
		s.writeOpenAIError(w, http.StatusServiceUnavailable, plan.Reason)
		return
	}
	ctx := r.Context()
	var answer string
	if manifest.Source == "ollama" || manifest.Format == "ollama" || plan.Adapter == "ollama" {
		payload, _ := json.Marshal(map[string]any{"model": manifest.Name, "messages": messages, "stream": false})
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, s.ollamaURL(ctx)+"/api/chat", bytes.NewReader(payload))
		if reqErr != nil {
			logStatus, logErr = http.StatusBadRequest, reqErr.Error()
			s.writeOpenAIError(w, http.StatusBadRequest, reqErr.Error())
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, reqErr := (&http.Client{Timeout: 0}).Do(req)
		if reqErr != nil {
			logStatus, logErr = http.StatusBadGateway, reqErr.Error()
			s.writeOpenAIError(w, http.StatusBadGateway, "Ollama 请求失败："+reqErr.Error())
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			logStatus, logErr = http.StatusBadGateway, "Ollama 返回 "+resp.Status
			s.writeOpenAIError(w, http.StatusBadGateway, "Ollama 返回 "+resp.Status)
			return
		}
		var result struct {
			Message runtime.Message `json:"message"`
		}
		if err = json.NewDecoder(resp.Body).Decode(&result); err != nil {
			logStatus, logErr = http.StatusBadGateway, "解析 Ollama 响应失败"
			s.writeOpenAIError(w, http.StatusBadGateway, "解析 Ollama 响应失败")
			return
		}
		answer = result.Message.Content
	} else {
		answer, err = reg.GenerateInput(ctx, manifest, runtime.Input{Messages: messages, Tools: input.Tools})
		if err != nil {
			logStatus, logErr = http.StatusBadGateway, err.Error()
			s.writeOpenAIError(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	for _, msg := range messages {
		inputTokens += estimateTokens(msg.Content)
	}
	outputTokens = estimateTokens(answer)
	toolCalls := parseModelToolCalls(answer)
	message := map[string]any{"role": "assistant", "content": answer}
	finishReason := "stop"
	if len(toolCalls) > 0 {
		message["content"] = nil
		message["tool_calls"] = toolCalls
		finishReason = "tool_calls"
	}
	response := map[string]any{
		"id":      fmt.Sprintf("chatcmpl-%d", time.Now().UnixNano()),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   manifest.ID,
		"choices": []map[string]any{{"index": 0, "message": message, "finish_reason": finishReason}},
	}
	if input.Stream {
		writeOpenAIStream(w, response, answer)
		return
	}
	writeOpenAIJSON(w, response)
}

func parseModelToolCalls(text string) []map[string]any {
	callRE := regexp.MustCompile(`(?s)<tool_call>\s*<function=([^>]+)>(.*?)</function>\s*</tool_call>`)
	parameterRE := regexp.MustCompile(`(?s)<parameter=([^>]+)>(.*?)</parameter>`)
	matches := callRE.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(matches))
	for index, match := range matches {
		args := map[string]string{}
		for _, parameter := range parameterRE.FindAllStringSubmatch(match[2], -1) {
			args[strings.TrimSpace(parameter[1])] = strings.TrimSpace(parameter[2])
		}
		arguments, _ := json.Marshal(args)
		out = append(out, map[string]any{"id": fmt.Sprintf("call_modeldock_%d", index+1), "type": "function", "function": map[string]string{"name": strings.TrimSpace(match[1]), "arguments": string(arguments)}})
	}
	return out
}

func writeOpenAIStream(w http.ResponseWriter, response map[string]any, answer string) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	delta := map[string]any{"role": "assistant", "content": answer}
	finishReason := any(nil)
	if calls := parseModelToolCalls(answer); len(calls) > 0 {
		delta["content"] = nil
		delta["tool_calls"] = calls
		finishReason = "tool_calls"
	}
	chunk := map[string]any{"id": response["id"], "object": "chat.completion.chunk", "created": response["created"], "model": response["model"], "choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finishReason}}}
	data, _ := json.Marshal(chunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	finish := map[string]any{"id": response["id"], "object": "chat.completion.chunk", "created": response["created"], "model": response["model"], "choices": []map[string]any{{"index": 0, "delta": map[string]string{}, "finish_reason": firstNonEmptyString(finishReason, "stop")}}}
	data, _ = json.Marshal(finish)
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
}

func firstNonEmptyString(value any, fallback string) string {
	if text, ok := value.(string); ok && text != "" {
		return text
	}
	return fallback
}

func openAIInputMessages(raw json.RawMessage) []runtime.Message {
	if len(raw) == 0 {
		return nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil && strings.TrimSpace(text) != "" {
		return []runtime.Message{{Role: "user", Content: text}}
	}
	var items []struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		ToolCalls  json.RawMessage `json:"tool_calls"`
		ToolCallID string          `json:"tool_call_id"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	out := make([]runtime.Message, 0, len(items))
	for _, item := range items {
		role := item.Role
		if role == "" {
			role = "user"
		}
		content := openAIContentText(item.Content)
		if content == "" && len(item.ToolCalls) > 0 {
			content = string(item.ToolCalls)
		}
		if item.Role == "tool" && item.ToolCallID != "" {
			content = "tool_call_id=" + item.ToolCallID + "\n" + content
		}
		if content != "" {
			out = append(out, runtime.Message{Role: role, Content: content})
		}
	}
	return out
}

func openAIContentText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out strings.Builder
	for _, part := range parts {
		if part.Text != "" {
			out.WriteString(part.Text)
		}
	}
	return out.String()
}

func (s *Server) defaultOpenAIModel(ctx context.Context) string {
	models, err := s.DB.Models(ctx)
	if err != nil {
		return ""
	}
	for _, item := range models {
		if item.Managed && item.Available && openAIChatCapable(item) {
			return item.ID
		}
	}
	return ""
}

func (s *Server) openAIResponses(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Model    string          `json:"model"`
		Input    json.RawMessage `json:"input"`
		Messages json.RawMessage `json:"messages"`
		Tools    json.RawMessage `json:"tools"`
		Stream   bool            `json:"stream"`
	}
	if json.NewDecoder(r.Body).Decode(&input) != nil {
		s.writeOpenAIError(w, 400, "请求格式不正确")
		return
	}
	messages := openAIInputMessages(input.Messages)
	if len(messages) == 0 {
		messages = openAIInputMessages(input.Input)
	}
	payload, _ := json.Marshal(map[string]any{"model": input.Model, "messages": messages, "tools": input.Tools, "stream": input.Stream})
	req := r.Clone(r.Context())
	req.Body = io.NopCloser(bytes.NewReader(payload))
	req.ContentLength = int64(len(payload))
	req.Header.Set("Content-Type", "application/json")
	s.openAIChatCompletions(w, req)
}

func estimateTokens(text string) int {
	n := len([]rune(text))
	if n == 0 {
		return 0
	}
	value := n / 4
	if value < 1 {
		return 1
	}
	return value
}

func (s *Server) writeOpenAIError(w http.ResponseWriter, status int, message string) {
	writeOpenAIJSONStatus(w, status, map[string]any{"error": map[string]any{"message": message, "type": "modeldock_error", "code": status}})
}

func writeOpenAIJSON(w http.ResponseWriter, value any) {
	writeOpenAIJSONStatus(w, http.StatusOK, value)
}

func writeOpenAIJSONStatus(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// comfyUI downloads the upstream ComfyUI source into a ModelDock-managed
// directory. External installations are never modified by this endpoint.
func (s *Server) comfyUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Path   string `json:"path"`
		Action string `json:"action"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.Path) == "" {
		http.Error(w, "ComfyUI 目录不能为空", http.StatusBadRequest)
		return
	}
	if in.Action != "install" && in.Action != "update" {
		http.Error(w, "不支持的 ComfyUI 操作", http.StatusBadRequest)
		return
	}
	path, err := filepath.Abs(strings.TrimSpace(in.Path))
	if err != nil {
		http.Error(w, "ComfyUI 目录无效", http.StatusBadRequest)
		return
	}
	configured := s.DB.Setting(r.Context(), "runtime.comfyui.path", "")
	mode := s.DB.Setting(r.Context(), "runtime.comfyui.mode", "external")
	if mode != "managed" || (configured != "" && filepath.Clean(configured) != filepath.Clean(path)) {
		http.Error(w, "只有 ModelDock 管理的 ComfyUI 目录允许自动安装或更新", http.StatusBadRequest)
		return
	}
	if err := installComfySource(r.Context(), path, in.Action == "update"); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	_ = s.DB.SetSetting(r.Context(), "runtime.comfyui.path", path)
	writeJSON(w, discoverComfyEngine(path, "managed", s.DB.Setting(r.Context(), "runtime.comfyui.api_port", "8188"), "false"))
}

func (s *Server) startComfyUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Path string `json:"path"`
		Port int    `json:"port"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.Path) == "" {
		http.Error(w, "ComfyUI 目录不能为空", http.StatusBadRequest)
		return
	}
	if in.Port < 1 || in.Port > 65535 {
		in.Port = 8188
	}
	if err := startComfyProcess(in.Path, in.Port, s.DB.Setting(r.Context(), "runtime.comfyui.mode", "external") == "managed"); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	mode := s.DB.Setting(r.Context(), "runtime.comfyui.mode", "external")
	writeJSON(w, discoverComfyEngine(in.Path, mode, fmt.Sprint(in.Port), s.DB.Setting(r.Context(), "runtime.comfyui.auto_update", "false")))
}

func (s *Server) restartComfyUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Path string `json:"path"`
		Port int    `json:"port"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if strings.TrimSpace(in.Path) == "" {
		in.Path = s.DB.Setting(r.Context(), "runtime.comfyui.path", "")
	}
	if strings.TrimSpace(in.Path) == "" {
		http.Error(w, "请先在运行时设置中配置 ComfyUI 目录", http.StatusBadRequest)
		return
	}
	if in.Port < 1 || in.Port > 65535 {
		in.Port = 8188
	}
	if err := stopComfyProcess(in.Port); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := startComfyProcess(in.Path, in.Port, s.DB.Setting(r.Context(), "runtime.comfyui.mode", "external") == "managed"); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	mode := s.DB.Setting(r.Context(), "runtime.comfyui.mode", "external")
	writeJSON(w, discoverComfyEngine(in.Path, mode, fmt.Sprint(in.Port), s.DB.Setting(r.Context(), "runtime.comfyui.auto_update", "false")))
}

func stopComfyProcess(port int) error {
	if !comfyHealth(port) {
		return nil
	}
	if stdruntime.GOOS == "windows" {
		out, err := bgexec.Command("cmd", "/c", "netstat -ano -p tcp").Output()
		if err != nil {
			return fmt.Errorf("无法查找 ComfyUI 进程：%w", err)
		}
		needle := fmt.Sprintf(":%d", port)
		pids := map[string]bool{}
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 5 && strings.Contains(fields[1], needle) {
				pids[fields[4]] = true
			}
		}
		for pid := range pids {
			if err := bgexec.Command("taskkill", "/PID", pid, "/T", "/F").Run(); err != nil {
				return fmt.Errorf("无法停止 ComfyUI 进程：%w", err)
			}
		}
	} else {
		if err := bgexec.Command("sh", "-c", fmt.Sprintf("lsof -ti tcp:%d | xargs -r kill", port)).Run(); err != nil {
			return fmt.Errorf("无法停止 ComfyUI 进程：%w", err)
		}
	}
	for i := 0; i < 20; i++ {
		time.Sleep(250 * time.Millisecond)
		if !comfyHealth(port) {
			return nil
		}
	}
	return errors.New("ComfyUI 进程未退出，请关闭后重试")
}

// prepareComfyUI installs the small adapter needed by GGUF image models and
// adds the selected model directory to ComfyUI's search paths. It is explicit
// because an external ComfyUI installation must never be changed silently.
func (s *Server) prepareComfyUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		ModelID string `json:"modelId"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.ModelID) == "" {
		http.Error(w, "modelId 不能为空", http.StatusBadRequest)
		return
	}
	m, err := s.DB.Model(r.Context(), in.ModelID)
	if err != nil {
		http.Error(w, "模型不存在", http.StatusNotFound)
		return
	}
	root := s.DB.Setting(r.Context(), "runtime.comfyui.path", "")
	if strings.TrimSpace(root) == "" {
		http.Error(w, "请先在运行时设置中配置 ComfyUI 目录", http.StatusBadRequest)
		return
	}
	if _, err = os.Stat(filepath.Join(root, "main.py")); err != nil {
		http.Error(w, "ComfyUI 目录中没有 main.py", http.StatusBadRequest)
		return
	}
	if err = installComfyGGUFNode(r.Context(), root); err != nil {
		http.Error(w, "安装 ComfyUI-GGUF 失败："+err.Error(), http.StatusBadGateway)
		return
	}
	if m.LocalPath == "" {
		http.Error(w, "模型没有本地路径，无法自动接入 ComfyUI", http.StatusBadRequest)
		return
	}
	if err = addComfyModelPath(root, m.LocalPath); err != nil {
		http.Error(w, "接入模型目录失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"installed": true, "node": "ComfyUI-GGUF", "modelPath": m.LocalPath, "restartRequired": true, "recommendations": []map[string]any{
		{"kind": "text_encoder", "name": "qwen3vl_8b_w4a8.safetensors", "folder": "models/text_encoders", "sizeBytes": int64(6312105364), "url": "https://huggingface.co/Comfy-Org/Qwen-Image-2.1/resolve/main/text_encoders/qwen3vl_8b_w4a8.safetensors"},
		{"kind": "vae", "name": "qwen_image_2.1_vae_bf16.safetensors", "folder": "models/vae", "sizeBytes": int64(675509688), "url": "https://huggingface.co/Comfy-Org/Qwen-Image-2.1/resolve/main/vae/qwen_image_2.1_vae_bf16.safetensors"},
	}, "message": "已安装 ComfyUI-GGUF 并接入模型目录；请重启 ComfyUI 后重新生成。推荐组件：qwen3vl_8b_w4a8.safetensors（约 5.9 GB）放入 models/text_encoders，qwen_image_2.1_vae_bf16.safetensors（约 645 MB）放入 models/vae。下载地址来自 Comfy-Org/Qwen-Image-2.1"})
}

func (s *Server) downloadComfyComponent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "组件参数无效", http.StatusBadRequest)
		return
	}
	components := map[string]struct {
		Role, Folder, Path string
	}{
		"qwen3vl_8b_w4a8.safetensors":         {"Qwen-Image 文本编码器", "text_encoders", "text_encoders/qwen3vl_8b_w4a8.safetensors"},
		"qwen_image_2.1_vae_bf16.safetensors": {"Qwen-Image VAE 解码器", "vae", "vae/qwen_image_2.1_vae_bf16.safetensors"},
	}
	component, ok := components[strings.TrimSpace(in.Name)]
	if !ok {
		http.Error(w, "不支持的组件文件", http.StatusBadRequest)
		return
	}
	root := s.DB.Setting(r.Context(), "runtime.comfyui.path", "")
	if root == "" {
		http.Error(w, "请先配置 ComfyUI 目录", http.StatusBadRequest)
		return
	}
	manifest, err := (source.HuggingFace{}).Manifest(r.Context(), "Comfy-Org/Qwen-Image-2.1")
	if err != nil {
		http.Error(w, "读取 Hugging Face 组件清单失败："+err.Error(), http.StatusBadGateway)
		return
	}
	var file model.File
	for _, candidate := range manifest.Files {
		if candidate.Path == component.Path {
			file = candidate
			break
		}
	}
	if file.URL == "" {
		http.Error(w, "官方仓库中未找到该组件文件", http.StatusBadGateway)
		return
	}
	target := filepath.Join(root, "models", component.Folder)
	if err := os.MkdirAll(target, 0755); err != nil {
		http.Error(w, "无法创建组件目录："+err.Error(), http.StatusInternalServerError)
		return
	}
	id := "component:qwen-image:" + strings.TrimSuffix(component.Folder, "s") + ":" + strings.TrimSuffix(component.Role, " ")
	file.Path = in.Name
	m := model.Manifest{ID: id, Name: in.Name, Source: "huggingface", Format: "safetensors", Task: []string{"comfyui-component"}, LocalPath: target, Available: false, Files: []model.File{file}, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := s.DB.SaveModel(r.Context(), m); err != nil {
		http.Error(w, "保存组件任务失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	task, err := s.Downloads.Start(context.Background(), m)
	if err != nil {
		http.Error(w, "创建下载任务失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"task": task, "name": in.Name, "role": component.Role, "target": target})
}

func (s *Server) comfyUILog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	path := s.DB.Setting(r.Context(), "runtime.comfyui.path", "")
	if strings.TrimSpace(path) == "" {
		http.Error(w, "尚未配置 ComfyUI 目录", http.StatusBadRequest)
		return
	}
	data, err := os.ReadFile(filepath.Join(path, "modeldock-comfyui.log"))
	if err != nil && !os.IsNotExist(err) {
		http.Error(w, "读取 ComfyUI 日志失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	const maxLogBytes = 16000
	if len(data) > maxLogBytes {
		data = data[len(data)-maxLogBytes:]
	}
	writeJSON(w, map[string]string{"path": filepath.Join(path, "modeldock-comfyui.log"), "content": string(data)})
}

func startComfyProcess(root string, port int, managed bool) error {
	root, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil {
		return fmt.Errorf("ComfyUI 目录无效：%w", err)
	}
	if stdruntime.GOOS == "darwin" && strings.HasSuffix(strings.ToLower(root), ".app") {
		if comfyHealth(port) {
			return nil
		}
		if err := exec.Command("open", root).Run(); err != nil {
			return fmt.Errorf("无法打开 Comfy Desktop：%w", err)
		}
		for i := 0; i < 120; i++ {
			time.Sleep(500 * time.Millisecond)
			if comfyHealth(port) {
				return nil
			}
		}
		return fmt.Errorf("Comfy Desktop 已打开，但 API 端口 %d 尚未就绪", port)
	}
	if info, err := os.Stat(filepath.Join(root, "main.py")); err != nil || info.IsDir() {
		return fmt.Errorf("目录中没有 ComfyUI main.py")
	}
	if comfyHealth(port) {
		return nil
	}
	python := ""
	systemPython := ""
	for _, candidate := range []string{
		filepath.Join(root, "python_embeded", "python.exe"),
		"python", "python3",
	} {
		if filepath.IsAbs(candidate) {
			if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
				systemPython = candidate
				break
			}
			continue
		}
		if found, lookErr := exec.LookPath(candidate); lookErr == nil {
			systemPython = found
			break
		}
	}
	logFile, err := os.OpenFile(filepath.Join(root, "modeldock-comfyui.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("无法创建 ComfyUI 日志：%w", err)
	}
	defer logFile.Close()
	if systemPython == "" {
		return fmt.Errorf("未找到 Python。请安装 Python 3.10+，ModelDock 会自动准备其余依赖")
	}
	python = comfyVenvPython(root)
	if !managed {
		if _, statErr := os.Stat(python); statErr != nil {
			return fmt.Errorf("外部 ComfyUI 未找到独立 Python 环境；请先在该目录准备依赖，ModelDock 不会修改外部目录")
		}
	}
	if managed {
		if _, statErr := os.Stat(python); statErr != nil {
			if err := runComfyCommand(logFile, systemPython, "-m", "venv", filepath.Join(root, "venv")); err != nil {
				return fmt.Errorf("创建 ComfyUI 独立环境失败：%w；请查看日志", err)
			}
		}
		if _, nvidiaErr := exec.LookPath("nvidia-smi"); nvidiaErr == nil && !comfyTorchCUDA(python) {
			if err := runComfyCommand(logFile, python, "-m", "pip", "install", "--disable-pip-version-check", "--force-reinstall", "--no-deps", "--index-url", "https://download.pytorch.org/whl/cu128", "torch", "torchvision", "torchaudio"); err != nil {
				return fmt.Errorf("CUDA 版 PyTorch 安装失败：%w；请查看日志", err)
			}
			if !comfyTorchCUDA(python) {
				return fmt.Errorf("已安装依赖，但当前 PyTorch 仍不支持 CUDA；请查看日志")
			}
		}
	}
	if managed {
		if _, markerErr := os.Stat(filepath.Join(root, ".modeldock-deps-ready")); markerErr != nil {
			requirements := filepath.Join(root, "requirements.txt")
			if _, reqErr := os.Stat(requirements); reqErr != nil {
				return fmt.Errorf("未找到 requirements.txt")
			}
			if err := runComfyCommand(logFile, python, "-m", "pip", "install", "--disable-pip-version-check", "-r", requirements); err != nil {
				return fmt.Errorf("ComfyUI 依赖安装失败：%w；请查看日志", err)
			}
			if markerErr := os.WriteFile(filepath.Join(root, ".modeldock-deps-ready"), []byte(time.Now().UTC().Format(time.RFC3339)), 0644); markerErr != nil {
				return fmt.Errorf("无法保存依赖状态：%w", markerErr)
			}
		}
	}
	cmd := bgexec.Command(python, "main.py", "--listen", "127.0.0.1", "--port", fmt.Sprint(port))
	cmd.Dir, cmd.Stdout, cmd.Stderr = root, logFile, logFile
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 ComfyUI 失败：%w", err)
	}
	go func() { _ = cmd.Wait() }()
	for i := 0; i < 20; i++ {
		time.Sleep(500 * time.Millisecond)
		if comfyHealth(port) {
			return nil
		}
	}
	return fmt.Errorf("ComfyUI 进程已启动但服务未响应，请查看 %s", filepath.Join(root, "modeldock-comfyui.log"))
}

func comfyTorchCUDA(python string) bool {
	out, err := bgexec.Command(python, "-c", "import torch; print('1' if torch.cuda.is_available() else '0')").Output()
	return err == nil && strings.TrimSpace(string(out)) == "1"
}

func comfyVenvPython(root string) string {
	if stdruntime.GOOS == "windows" {
		return filepath.Join(root, "venv", "Scripts", "python.exe")
	}
	return filepath.Join(root, "venv", "bin", "python")
}

func runComfyCommand(logFile *os.File, command string, args ...string) error {
	_, _ = fmt.Fprintf(logFile, "\n[%s] ModelDock 自动执行：%s %s\n", time.Now().UTC().Format(time.RFC3339), command, strings.Join(args, " "))
	cmd := bgexec.Command(command, args...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	return cmd.Run()
}

func installComfySource(ctx context.Context, target string, update bool) error {
	if !update {
		if info, err := os.Stat(target); err == nil && info.IsDir() {
			if _, mainErr := os.Stat(filepath.Join(target, "main.py")); mainErr == nil {
				return fmt.Errorf("目标目录已经存在 ComfyUI，请使用更新操作")
			}
			entries, readErr := os.ReadDir(target)
			if readErr != nil {
				return fmt.Errorf("无法检查目标目录：%w", readErr)
			}
			if len(entries) == 0 {
				if removeErr := os.Remove(target); removeErr != nil {
					return fmt.Errorf("无法准备空目标目录：%w", removeErr)
				}
			} else {
				return fmt.Errorf("目标目录已有文件，请选择空目录或使用更新操作")
			}
		}
	}
	archiveURL := "https://codeload.github.com/comfyanonymous/ComfyUI/zip/refs/heads/master"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL, nil)
	if err != nil {
		return err
	}
	client := source.NewHTTPClient(2 * time.Minute)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载 ComfyUI 失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("下载 ComfyUI 失败：HTTP %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 200<<20))
	if err != nil {
		return fmt.Errorf("读取 ComfyUI 压缩包失败：%w", err)
	}
	if len(data) == 0 {
		return fmt.Errorf("ComfyUI 下载内容为空")
	}
	temp, err := os.MkdirTemp(filepath.Dir(target), ".modeldock-comfyui-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("ComfyUI 压缩包无效：%w", err)
	}
	root := ""
	for _, file := range reader.File {
		name := filepath.ToSlash(file.Name)
		parts := strings.Split(strings.Trim(name, "/"), "/")
		if len(parts) < 2 || parts[0] == "" {
			continue
		}
		if root == "" {
			root = parts[0]
		}
		if parts[0] != root || strings.Contains(name, "..") {
			continue
		}
		rel := filepath.FromSlash(strings.Join(parts[1:], "/"))
		outPath := filepath.Join(temp, rel)
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(outPath, 0755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
			return err
		}
		in, err := file.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(outPath)
		if err == nil {
			_, err = io.Copy(out, in)
			_ = out.Close()
		}
		_ = in.Close()
		if err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(temp, "main.py")); err != nil {
		return fmt.Errorf("ComfyUI 压缩包中没有 main.py")
	}
	backup := ""
	if update {
		if _, err := os.Stat(target); err == nil {
			backup = target + ".backup-" + time.Now().UTC().Format("20060102-150405")
			if err := os.Rename(target, backup); err != nil {
				return fmt.Errorf("备份旧 ComfyUI 失败：%w", err)
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	if err := os.Rename(temp, target); err != nil {
		if backup != "" {
			_ = os.Rename(backup, target)
		}
		return fmt.Errorf("安装 ComfyUI 失败：%w", err)
	}
	// temp is now the installed target; do not remove it in the deferred cleanup.
	temp = ""
	return nil
}

func installComfyGGUFNode(ctx context.Context, root string) error {
	target := filepath.Join(root, "custom_nodes", "ComfyUI-GGUF")
	if _, err := os.Stat(filepath.Join(target, "nodes.py")); err == nil {
		return nil
	}
	resp, err := source.NewHTTPClient(2 * time.Minute).Do(func() *http.Request {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://codeload.github.com/city96/ComfyUI-GGUF/zip/refs/heads/main", nil)
		return req
	}())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 100<<20))
	if err != nil {
		return err
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	temp, err := os.MkdirTemp(filepath.Join(root, "custom_nodes"), ".modeldock-gguf-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	base := ""
	for _, file := range reader.File {
		parts := strings.Split(strings.Trim(filepath.ToSlash(file.Name), "/"), "/")
		if len(parts) < 2 || strings.Contains(file.Name, "..") {
			continue
		}
		if base == "" {
			base = parts[0]
		}
		if parts[0] != base {
			continue
		}
		outPath := filepath.Join(temp, filepath.FromSlash(strings.Join(parts[1:], "/")))
		if file.FileInfo().IsDir() {
			if err = os.MkdirAll(outPath, 0755); err != nil {
				return err
			}
			continue
		}
		if err = os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
			return err
		}
		in, openErr := file.Open()
		if openErr != nil {
			return openErr
		}
		out, createErr := os.Create(outPath)
		if createErr == nil {
			_, createErr = io.Copy(out, in)
			_ = out.Close()
		}
		_ = in.Close()
		if createErr != nil {
			return createErr
		}
	}
	if _, err = os.Stat(filepath.Join(temp, "nodes.py")); err != nil {
		return errors.New("压缩包中没有 nodes.py")
	}
	if _, err = os.Stat(target); err == nil {
		_ = os.RemoveAll(target)
	}
	if err = os.Rename(temp, target); err != nil {
		return err
	}
	temp = ""
	return nil
}

func addComfyModelPath(root, modelPath string) error {
	modelPath, err := filepath.Abs(modelPath)
	if err != nil {
		return err
	}
	config := filepath.Join(root, "extra_model_paths.yaml")
	data, _ := os.ReadFile(config)
	marker := "# ModelDock managed model path"
	if strings.Contains(string(data), marker) {
		return nil
	}
	entry := fmt.Sprintf("\n%s\nmodeldock:\n  base_path: %s\n  unet: .\n  diffusion_models: .\n  clip: .\n  text_encoders: .\n  vae: .\n", marker, yamlPath(modelPath))
	return os.WriteFile(config, append(data, []byte(entry)...), 0644)
}

func yamlPath(path string) string {
	return strings.ReplaceAll(strings.ReplaceAll(path, "\\", "/"), "\"", "\\\"")
}
func writeJSON(w http.ResponseWriter, v any) {
	writeJSONStatus(w, http.StatusOK, APIResponse{Success: true, Data: v})
}
func writeJSONStatus(w http.ResponseWriter, status int, response APIResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(response)
}
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]string{"status": "ok", "service": "modeldock", "version": version.Value, "tag": version.Tag()})
}

func (s *Server) ollamaURL(ctx context.Context) string {
	value := strings.TrimSpace(s.DB.Setting(ctx, "ollama.base_url", "http://127.0.0.1:11434"))
	return strings.TrimRight(value, "/")
}

func (s *Server) ollama(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var in struct {
			BaseURL string `json:"baseURL"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.BaseURL) == "" {
			http.Error(w, "baseURL is required", http.StatusBadRequest)
			return
		}
		u, err := url.Parse(strings.TrimRight(strings.TrimSpace(in.BaseURL), "/"))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			http.Error(w, "Ollama 地址必须是 http 或 https URL", http.StatusBadRequest)
			return
		}
		if err = s.DB.SetSetting(r.Context(), "ollama.base_url", strings.TrimRight(in.BaseURL, "/")); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	base := s.ollamaURL(r.Context())
	models, err := (source.Ollama{BaseURL: base}).Search(r.Context(), "")
	result := map[string]any{"baseURL": base, "connected": err == nil, "models": models}
	if err != nil {
		result["error"] = fmt.Sprintf("无法连接 Ollama：%v", err)
	}
	writeJSON(w, result)
}

func (s *Server) ollamaImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.Name) == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	m, err := (source.Ollama{BaseURL: s.ollamaURL(r.Context())}).Manifest(r.Context(), strings.TrimSpace(in.Name))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	m.Managed = true
	if err = s.DB.SaveModel(r.Context(), m); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, m)
}
func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		v, e := s.DB.Models(r.Context())
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		writeJSON(w, v)
	case http.MethodPost:
		var m model.Manifest
		if e := json.NewDecoder(r.Body).Decode(&m); e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		if m.ID == "" || m.Name == "" {
			http.Error(w, "id and name are required", 400)
			return
		}
		if e := s.DB.SaveModel(r.Context(), m); e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		writeJSON(w, m)
	default:
		w.WriteHeader(405)
	}
}
func (s *Server) model(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/models/")
	if strings.HasPrefix(id, "conversions/") {
		s.conversion(w, r, strings.TrimPrefix(id, "conversions/"))
		return
	}
	if strings.HasSuffix(id, "/convert") && r.Method == http.MethodPost {
		s.startModelConversion(w, r, strings.TrimSuffix(id, "/convert"))
		return
	}
	if r.Method == http.MethodPatch && strings.HasSuffix(id, "/alias") {
		id = strings.TrimSuffix(id, "/alias")
		var input struct {
			Alias string `json:"alias"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil {
			http.Error(w, "别名设置格式不正确", 400)
			return
		}
		if len([]rune(strings.TrimSpace(input.Alias))) > 80 {
			http.Error(w, "模型别名不能超过 80 个字符", 400)
			return
		}
		if err := s.DB.SetModelAlias(r.Context(), id, input.Alias); err != nil {
			http.Error(w, err.Error(), 404)
			return
		}
		m, err := s.DB.Model(r.Context(), id)
		if err != nil {
			http.Error(w, err.Error(), 404)
			return
		}
		writeJSON(w, m)
		return
	}
	if r.Method == http.MethodPost && strings.HasSuffix(id, "/test") {
		id = strings.TrimSuffix(id, "/test")
		m, e := s.DB.Model(r.Context(), id)
		if e != nil {
			http.Error(w, e.Error(), 404)
			return
		}
		ok, detail := verifyLocalModel(m)
		m.Available = ok
		m.LastScanned = time.Now().UTC()
		_ = s.DB.SaveModel(r.Context(), m)
		status := "unavailable"
		if ok {
			status = "available"
		}
		writeJSON(w, map[string]any{"status": status, "name": m.Name, "path": m.LocalPath, "detail": detail})
		return
	}
	if r.Method == http.MethodDelete {
		m, e := s.DB.Model(r.Context(), id)
		if e != nil {
			http.Error(w, e.Error(), 404)
			return
		}
		if r.URL.Query().Get("deleteFiles") == "true" && m.LocalPath != "" {
			if !m.Managed {
				http.Error(w, "只有已纳入管理的模型才能由 ModelDock 删除文件", 403)
				return
			}
			if err := deleteManagedPath(s, m.LocalPath); err != nil {
				http.Error(w, err.Error(), 409)
				return
			}
		}
		if e := s.DB.DeleteModel(r.Context(), id); e != nil {
			http.Error(w, e.Error(), 404)
			return
		}
		w.WriteHeader(204)
		return
	}
	if r.Method == http.MethodPost && strings.HasSuffix(id, "/download") {
		id = strings.TrimSuffix(id, "/download")
		m, e := s.DB.Model(r.Context(), id)
		if e != nil {
			http.Error(w, e.Error(), 404)
			return
		}
		t, e := s.Downloads.Start(context.Background(), m)
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		writeJSON(w, t)
		return
	}
	http.Error(w, "method not allowed", 405)
}

func (s *Server) conversion(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet || id == "" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	job, err := s.DB.Conversion(r.Context(), id)
	if err != nil {
		http.Error(w, "转换任务不存在", http.StatusNotFound)
		return
	}
	writeJSON(w, job)
}

func (s *Server) startModelConversion(w http.ResponseWriter, r *http.Request, modelID string) {
	if modelID == "" {
		http.Error(w, "模型 ID 不能为空", http.StatusBadRequest)
		return
	}
	m, err := s.DB.Model(r.Context(), modelID)
	if err != nil {
		http.Error(w, "模型不存在", http.StatusNotFound)
		return
	}
	if !strings.EqualFold(m.Format, "safetensors") {
		http.Error(w, "只有 SafeTensors 文本模型需要转换为 GGUF", http.StatusBadRequest)
		return
	}
	if !m.Available || m.LocalPath == "" {
		http.Error(w, "模型文件尚未下载完成，请先下载并扫描模型", http.StatusConflict)
		return
	}
	if modelLooksLikeImageOrVideo(m) {
		http.Error(w, "图片或视频 SafeTensors 不能转换为 GGUF，请使用 ComfyUI/Diffusers 运行", http.StatusUnprocessableEntity)
		return
	}
	var input struct {
		Quantization string `json:"quantization"`
	}
	_ = json.NewDecoder(r.Body).Decode(&input)
	quant := strings.ToLower(strings.TrimSpace(input.Quantization))
	if quant == "" {
		quant = "q4_k_m"
	}
	now := time.Now().UTC()
	job := model.ConversionJob{ID: fmt.Sprintf("convert-%d", now.UnixNano()), ModelID: modelID, Status: "queued", Target: "gguf", Quantization: quant, CreatedAt: now, UpdatedAt: now}
	if err = s.DB.SaveConversion(r.Context(), job); err != nil {
		http.Error(w, "创建转换任务失败", http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.ConversionMu.Lock()
	if s.Conversions == nil {
		s.Conversions = map[string]context.CancelFunc{}
	}
	s.Conversions[job.ID] = cancel
	s.ConversionMu.Unlock()
	go s.runModelConversion(ctx, job, m)
	writeJSON(w, job)
}

func (s *Server) runModelConversion(ctx context.Context, job model.ConversionJob, m model.Manifest) {
	defer func() {
		s.ConversionMu.Lock()
		delete(s.Conversions, job.ID)
		s.ConversionMu.Unlock()
	}()
	job.Status = "running"
	_ = s.DB.SaveConversion(context.Background(), job)
	runtimePath := s.DB.Setting(context.Background(), "runtime.llama_cpp.path", os.Getenv("MODELDOCK_LLAMA_CPP_PATH"))
	pythonPath := s.DB.Setting(context.Background(), "runtime.python.path", "")
	result, err := convert.ConvertSafeTensors(ctx, m.LocalPath, runtimePath, pythonPath, job.Quantization)
	if err != nil {
		job.Status, job.Error = "failed", err.Error()
		_ = s.DB.SaveConversion(context.Background(), job)
		return
	}
	info, err := os.Stat(result.Path)
	if err != nil {
		job.Status, job.Error = "failed", "转换完成但找不到输出 GGUF 文件"
		_ = s.DB.SaveConversion(context.Background(), job)
		return
	}
	converted := model.Manifest{
		ID: modelIDForConversion(m.ID, result.Quant), Name: m.Name + " · " + result.Quant,
		Alias: m.Alias, Parameters: m.Parameters, Quant: result.Quant, Source: "local", Format: "gguf",
		Task: []string{"文本"}, Runtimes: []string{"llama.cpp", "ollama"},
		Files: []model.File{{Path: result.Path, Size: info.Size()}}, LocalPath: filepath.Dir(result.Path),
		Available: true, SizeBytes: info.Size(), Managed: true, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err = s.DB.SaveModel(context.Background(), converted); err != nil {
		job.Status, job.Error = "failed", "GGUF 已生成，但写入模型索引失败："+err.Error()
		_ = s.DB.SaveConversion(context.Background(), job)
		return
	}
	job.Status, job.OutputModelID, job.OutputPath = "completed", converted.ID, result.Path
	_ = s.DB.SaveConversion(context.Background(), job)
}

func modelIDForConversion(sourceID, quant string) string {
	return sourceID + "-converted-gguf-" + strings.ToLower(strings.ReplaceAll(quant, " ", "-"))
}

func modelLooksLikeImageOrVideo(m model.Manifest) bool {
	text := strings.ToLower(m.Name + " " + m.ID + " " + strings.Join(m.Task, " "))
	for _, marker := range []string{"diffusion", "flux", "sdxl", "qwen-image", "image", "video", "wan2", "text-to-image", "text-to-video"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func deleteManagedPath(s *Server, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	roots, err := s.DB.StorageRoots(context.Background())
	if err != nil {
		return err
	}
	allowed := false
	for _, root := range roots {
		rp, e := filepath.Abs(root.Path)
		if e == nil && (abs == rp || strings.HasPrefix(abs, strings.TrimRight(rp, string(filepath.Separator))+string(filepath.Separator))) {
			allowed = true
			break
		}
	}
	if !allowed {
		return fmt.Errorf("模型路径不在已配置的存储目录内")
	}
	if abs == string(filepath.Separator) || abs == "." {
		return fmt.Errorf("拒绝删除危险路径")
	}
	return os.RemoveAll(abs)
}

func verifyLocalModel(m model.Manifest) (bool, string) {
	if m.LocalPath == "" {
		return false, "没有记录本地文件夹"
	}
	st, err := os.Stat(m.LocalPath)
	if err != nil {
		return false, "找不到模型文件夹"
	}
	if !st.IsDir() {
		return false, "模型路径不是文件夹"
	}
	if len(m.Files) == 0 {
		return false, "模型没有文件清单"
	}
	checked := 0
	for _, file := range m.Files {
		p := file.Path
		if !filepath.IsAbs(p) {
			p = filepath.Join(m.LocalPath, p)
		}
		fi, e := os.Stat(p)
		if e == nil && !fi.IsDir() {
			if file.Size > 0 && fi.Size() != file.Size {
				return false, "模型文件大小与记录不一致"
			}
			checked++
			continue
		}
		if fi, e = os.Stat(filepath.Join(m.LocalPath, file.Path)); e == nil && fi.IsDir() {
			checked++
			continue
		}
		if strings.HasPrefix(m.ID, "local:") && checked == 0 { // Scanned model records store the model directory as the first file path.
			if fi, e = os.Stat(m.LocalPath); e == nil && fi.IsDir() {
				checked++
				continue
			}
		}
		return false, "缺少文件：" + filepath.Base(file.Path)
	}
	if checked == 0 {
		return false, "没有找到可用的模型文件"
	}
	return true, fmt.Sprintf("已检查 %d 项模型文件", checked)
}

func (s *Server) storageMigrate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	var in struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.From == "" || in.To == "" {
		http.Error(w, "from and to are required", 400)
		return
	}
	from, err := filepath.Abs(in.From)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	to, err := filepath.Abs(in.To)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if from == to || strings.HasPrefix(to, strings.TrimRight(from, string(filepath.Separator))+string(filepath.Separator)) {
		http.Error(w, "目标目录不能与来源相同或位于来源目录之内", 400)
		return
	}
	models, err := s.DB.Models(r.Context())
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if err = os.MkdirAll(to, 0755); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	moved := []string{}
	rollback := func() {
		for _, p := range moved {
			_ = os.RemoveAll(p)
		}
	}
	for _, m := range models {
		if m.LocalPath == "" || (m.LocalPath != from && !strings.HasPrefix(m.LocalPath, strings.TrimRight(from, string(filepath.Separator))+string(filepath.Separator))) {
			continue
		}
		rel, e := filepath.Rel(from, m.LocalPath)
		if e != nil {
			rollback()
			http.Error(w, e.Error(), 500)
			return
		}
		dst := filepath.Join(to, rel)
		if _, e = os.Stat(dst); e == nil {
			rollback()
			http.Error(w, "目标位置已存在模型："+rel, 409)
			return
		}
		if e = copyModelTree(m.LocalPath, dst); e != nil {
			rollback()
			http.Error(w, e.Error(), 500)
			return
		}
		moved = append(moved, dst)
	}
	if err = s.DB.RelocateModels(r.Context(), from, to); err != nil {
		rollback()
		http.Error(w, err.Error(), 500)
		return
	}
	_ = s.DB.SaveStorageRoot(r.Context(), db.StorageRoot{ID: db.StorageRootID(to), Path: to, Name: filepath.Base(to), Default: true, Available: true})
	roots, _ := s.DB.StorageRoots(r.Context())
	for _, root := range roots {
		if root.Path == from {
			_ = s.DB.DeleteStorageRoot(r.Context(), root.ID)
		}
	}
	_ = s.DB.SetSetting(r.Context(), "storage.root", to)
	s.Downloads.SetRoot(to)
	writeJSON(w, map[string]any{"status": "migrated", "models": len(moved), "from": from, "to": to})
}

func copyModelTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("不支持迁移特殊文件：%s", path)
		}
		if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		copied, err := os.Stat(target)
		if err != nil {
			return err
		}
		if copied.Size() != info.Size() {
			return fmt.Errorf("迁移校验失败：%s", path)
		}
		return nil
	})
}
func (s *Server) tasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(405)
		return
	}
	v, e := s.DB.Tasks(r.Context())
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	for i := range v {
		if m, err := s.DB.Model(r.Context(), v[i].ModelID); err == nil {
			v[i].ModelName = m.Name
		}
	}
	writeJSON(w, v)
}

func (s *Server) task(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/tasks/"), "/"), "/")
	if len(parts) < 1 || parts[0] == "" {
		http.Error(w, "task id required", 400)
		return
	}
	id := parts[0]
	if r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "events" {
		if _, e := s.DB.Task(r.Context(), id); e != nil {
			http.Error(w, e.Error(), 404)
			return
		}
		events, e := s.DB.TaskEvents(r.Context(), id)
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		writeJSON(w, events)
		return
	}
	if r.Method == http.MethodDelete && len(parts) == 1 {
		t, e := s.DB.Task(r.Context(), id)
		if e != nil {
			http.Error(w, e.Error(), 404)
			return
		}
		if slices.Contains([]string{"queued", "resolving", "downloading", "verifying", "retrying"}, t.Status) {
			http.Error(w, "请先暂停或取消下载任务", 409)
			return
		}
		if e = s.DB.DeleteTask(r.Context(), id); e != nil {
			http.Error(w, e.Error(), 404)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodPost && len(parts) == 2 {
		switch parts[1] {
		case "pause", "cancel", "resume":
			if parts[1] == "resume" {
				t, e := s.Downloads.Resume(r.Context(), id)
				if e != nil {
					http.Error(w, e.Error(), 409)
					return
				}
				writeJSON(w, t)
				return
			}
			status := map[string]string{"pause": "paused", "cancel": "cancelled"}[parts[1]]
			if !s.Downloads.Stop(id, status) {
				if e := s.DB.UpdateTaskStatus(r.Context(), id, status); e != nil {
					http.Error(w, e.Error(), 404)
					return
				}
				kind, detail := "paused", "用户暂停了下载任务"
				if status == "cancelled" {
					kind, detail = "cancelled", "用户取消了下载任务"
				}
				_ = s.DB.AddTaskEvent(r.Context(), id, kind, detail)
			}
			writeJSON(w, map[string]string{"status": parts[1]})
			return
		}
	}
	t, e := s.DB.Task(r.Context(), id)
	if e != nil {
		http.Error(w, e.Error(), 404)
		return
	}
	writeJSON(w, t)
}
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	src := r.URL.Query().Get("source")
	if q == "" {
		http.Error(w, "q is required", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	v, e := source.Search(ctx, src, q)
	if e != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			http.Error(w, "模型源搜索超时：请检查网络、代理或稍后重试", 504)
			return
		}
		http.Error(w, fmt.Sprintf("模型源搜索失败（%s）：%v", src, e), 502)
		return
	}
	writeJSON(w, v)
}

func (s *Server) networkProxy(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		config := source.ProxyConfigSnapshot()
		writeJSON(w, map[string]string{"mode": config.Mode, "url": config.URL, "effective": source.EffectiveProxy()})
		return
	case http.MethodPost:
		var input source.ProxyConfig
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			http.Error(w, "代理设置格式不正确", http.StatusBadRequest)
			return
		}
		if err := source.SetProxyConfig(input); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		config := source.ProxyConfigSnapshot()
		if err := s.DB.SetSetting(ctx, "network.proxy.mode", config.Mode); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := s.DB.SetSetting(ctx, "network.proxy.url", config.URL); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if s.Downloads != nil {
			s.Downloads.SetClient(source.NewHTTPClient(0))
		}
		writeJSON(w, map[string]string{"mode": config.Mode, "url": config.URL, "effective": source.EffectiveProxy()})
		return
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) networkProxyTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://huggingface.co/api/models?limit=1", nil)
	if err != nil {
		http.Error(w, "创建网络测试请求失败", http.StatusInternalServerError)
		return
	}
	resp, err := source.NewHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		http.Error(w, fmt.Sprintf("连接模型社区失败：%v", err), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		http.Error(w, fmt.Sprintf("模型社区返回 HTTP %d", resp.StatusCode), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]string{"message": "连接成功", "effective": source.EffectiveProxy()})
}
func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	var in struct {
		Source        string `json:"source"`
		ID            string `json:"id"`
		Quantization  string `json:"quantization"`
		IncludeMMProj bool   `json:"includeMmproj"`
		InspectOnly   bool   `json:"inspectOnly"`
	}
	if e := json.NewDecoder(r.Body).Decode(&in); e != nil || in.ID == "" {
		http.Error(w, "source and id are required", 400)
		return
	}
	m, e := source.Manifest(r.Context(), in.Source, in.ID)
	if e != nil {
		http.Error(w, e.Error(), 502)
		return
	}
	if strings.TrimSpace(in.Quantization) != "" {
		m, e = selectGGUFQuantization(m, in.Quantization, in.IncludeMMProj)
		if e != nil {
			http.Error(w, e.Error(), http.StatusUnprocessableEntity)
			return
		}
	}
	if in.InspectOnly {
		writeJSON(w, struct {
			model.Manifest
			GGUF []ggufGroup `json:"ggufGroups"`
		}{m, ggufGroups(m.Files)})
		return
	}
	if e = s.DB.SaveModel(r.Context(), m); e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	writeJSON(w, m)
}

func selectGGUFQuantization(m model.Manifest, quantization string, includeMMProj bool) (model.Manifest, error) {
	quant := strings.ToLower(strings.TrimSpace(quantization))
	var selected []model.File
	for _, group := range ggufGroups(m.Files) {
		if strings.EqualFold(group.Quant, quant) {
			selected = group.files
			break
		}
	}
	if len(selected) == 0 {
		return m, fmt.Errorf("没有找到完整且唯一的 GGUF 量化版本，请重新选择")
	}
	m.Format = "gguf"
	if includeMMProj {
		var projection *model.File
		for i := range m.Files {
			name := strings.ToLower(filepath.Base(m.Files[i].Path))
			if !strings.Contains(name, "mmproj") || !strings.HasSuffix(name, ".gguf") {
				continue
			}
			if strings.Contains(name, "q8_0") {
				projection = &m.Files[i]
				break
			}
			if projection == nil || strings.Contains(name, "f16") {
				projection = &m.Files[i]
			}
		}
		if projection == nil {
			return m, fmt.Errorf("所选仓库没有可用的 mmproj 多模态投影文件")
		}
		selected = append(selected, *projection)
	}
	m.Files = selected
	m.Quant = strings.ToUpper(quantization)
	m.ID = m.ID + "-gguf-" + strings.ToLower(quant)
	m.Name = m.Name + " · " + strings.ToUpper(quantization)
	return m, nil
}

func (s *Server) detectHost(ctx context.Context) host.Capability {
	if path := strings.TrimSpace(s.DB.Setting(ctx, "runtime.llama_cpp.path", "")); path != "" {
		_ = os.Setenv("MODELDOCK_LLAMA_CPP_PATH", path)
	}
	mode := strings.TrimSpace(s.DB.Setting(ctx, "runtime.llama_cpp.mode", "cuda"))
	_ = os.Setenv("MODELDOCK_LLAMA_CPP_MODE", mode)
	if path := strings.TrimSpace(s.DB.Setting(ctx, "runtime.comfyui.path", "")); path != "" {
		_ = os.Setenv("MODELDOCK_COMFYUI_PATH", path)
	}
	capability := host.Detect(ctx)
	// launchctl and desktop app environments may not inherit the user's PATH.
	// The configured Ollama HTTP endpoint is the authoritative runtime check.
	ollamaURL := s.ollamaURL(ctx)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, ollamaURL+"/api/tags", nil)
	if err == nil {
		probeCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		request = request.WithContext(probeCtx)
		response, requestErr := (&http.Client{Timeout: 1200 * time.Millisecond}).Do(request)
		cancel()
		if requestErr == nil {
			response.Body.Close()
			if response.StatusCode/100 == 2 {
				found := false
				for index := range capability.Runtimes {
					if capability.Runtimes[index].Name == "ollama" {
						capability.Runtimes[index].Installed = true
						capability.Runtimes[index].Path = ollamaURL
						found = true
					}
				}
				if !found {
					capability.Runtimes = append(capability.Runtimes, host.Runtime{Name: "ollama", Installed: true, Path: ollamaURL})
				}
			}
		}
	}
	return capability
}
func (s *Server) host(w http.ResponseWriter, r *http.Request) {
	capability := s.detectHost(r.Context())
	for i, engine := range capability.Runtimes {
		if engine.Name == "llama.cpp" && engine.Installed {
			capability.Runtimes[i].Version, _ = runtime.ProbeLlamaVersion(r.Context(), engine.Path)
		}
	}
	writeJSON(w, capability)
}

func (s *Server) monitor(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, monitor.SampleNow(r.Context()))
}

func (s *Server) monitorHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var input struct {
			Days  int  `json:"days"`
			Clear bool `json:"clear"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil {
			http.Error(w, "无效的监控设置", http.StatusBadRequest)
			return
		}
		if input.Clear {
			if err := s.DB.DeleteMonitorSamples(r.Context(), nil); err != nil {
				http.Error(w, "清理监控数据失败", 500)
				return
			}
			writeJSON(w, map[string]any{"days": input.Days, "cleared": true})
			return
		}
		if input.Days < 1 || input.Days > 365 {
			http.Error(w, "保留天数需要在 1 到 365 天之间", 400)
			return
		}
		if err := s.DB.SetSetting(r.Context(), "monitor.retention_days", strconv.Itoa(input.Days)); err != nil {
			http.Error(w, "保存监控设置失败", 500)
			return
		}
		before := time.Now().UTC().Add(-time.Duration(input.Days) * 24 * time.Hour)
		_ = s.DB.DeleteMonitorSamples(r.Context(), &before)
		writeJSON(w, map[string]any{"days": input.Days})
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	days, _ := strconv.Atoi(s.DB.Setting(r.Context(), "monitor.retention_days", "7"))
	if days < 1 {
		days = 7
	}
	samples, err := s.DB.MonitorSamples(r.Context(), time.Now().UTC().Add(-time.Duration(days)*24*time.Hour), days*24*60)
	if err != nil {
		http.Error(w, "读取监控历史失败", 500)
		return
	}
	result := make([]json.RawMessage, 0, len(samples))
	for _, payload := range samples {
		result = append(result, json.RawMessage(payload))
	}
	writeJSON(w, map[string]any{"days": days, "samples": result})
}

func (s *Server) monitorHardware(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, monitor.HardwareInfo(r.Context(), s.detectHost(r.Context())))
}
func (s *Server) recommend(w http.ResponseWriter, r *http.Request) {
	ms, e := s.DB.Models(r.Context())
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	h := s.detectHost(r.Context())
	out := make([]recommend.Result, 0, len(ms))
	for _, m := range ms {
		out = append(out, recommend.One(m, h))
	}
	writeJSON(w, out)
}
func (s *Server) catalog(w http.ResponseWriter, r *http.Request) { writeJSON(w, catalog.Popular()) }
func (s *Server) storage(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, map[string]any{"root": s.Downloads.Root, "roots": s.storageRootDetails(r)})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	var in struct {
		Root string `json:"root"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Root == "" {
		http.Error(w, "root is required", 400)
		return
	}
	root, e := filepath.Abs(in.Root)
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	if e = os.MkdirAll(root, 0755); e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	s.Downloads.SetRoot(root)
	if e = s.DB.SetSetting(r.Context(), "storage.root", root); e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	_ = s.DB.SaveStorageRoot(r.Context(), db.StorageRoot{ID: "default", Path: root, Name: filepath.Base(root), Default: true, Available: true})
	writeJSON(w, map[string]string{"root": root})
}
func (s *Server) storageRoots(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		roots, e := s.DB.StorageRoots(r.Context())
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		_ = roots
		writeJSON(w, s.storageRootDetails(r))
	case http.MethodPost:
		var in struct {
			Path    string `json:"path"`
			Name    string `json:"name"`
			Default bool   `json:"default"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Path == "" {
			http.Error(w, "path is required", 400)
			return
		}
		p, e := filepath.Abs(in.Path)
		if e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		if e = os.MkdirAll(p, 0755); e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		id := db.StorageRootID(p)
		r0 := db.StorageRoot{ID: id, Path: p, Name: in.Name, Default: in.Default, Available: true}
		if r0.Name == "" {
			r0.Name = filepath.Base(p)
		}
		if e = s.DB.SaveStorageRoot(r.Context(), r0); e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		writeJSON(w, r0)
	case http.MethodDelete:
		id := r.URL.Query().Get("id")
		if id == "" {
			http.Error(w, "id is required", 400)
			return
		}
		roots, e := s.DB.StorageRoots(r.Context())
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		for _, root := range roots {
			if root.ID == id && root.Default {
				http.Error(w, "默认目录不能移除，请先切换默认目录", 409)
				return
			}
		}
		if e = s.DB.DeleteStorageRoot(r.Context(), id); e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(405)
	}
}

func (s *Server) storageRootDetails(r *http.Request) []map[string]any {
	roots, err := s.DB.StorageRoots(r.Context())
	if err != nil {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(roots))
	for _, root := range roots {
		item := map[string]any{"id": root.ID, "path": root.Path, "name": root.Name, "default": root.Default, "available": root.Available, "lastScanned": root.LastScanned}
		if stat, err := os.Stat(root.Path); err == nil && stat.IsDir() {
			item["available"] = true
			item["totalBytes"], item["freeBytes"] = diskSpace(root.Path)
		} else {
			item["available"] = false
		}
		item["modelCount"], _ = s.DB.ModelCountUnderRoot(r.Context(), root.Path)
		out = append(out, item)
	}
	return out
}
func (s *Server) generate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	var in struct {
		ModelID        string               `json:"modelId"`
		Prompt         string               `json:"prompt"`
		ImagePath      string               `json:"imagePath"`
		Options        runtime.ImageOptions `json:"options"`
		ConversationID string               `json:"conversationId"`
		Messages       []ChatMessage        `json:"messages"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.ModelID == "" || in.Prompt == "" {
		http.Error(w, "modelId and prompt are required", 400)
		return
	}
	m, e := s.DB.Model(r.Context(), in.ModelID)
	if e != nil {
		http.Error(w, "model not found", 404)
		return
	}
	if !m.Managed {
		writeJSON(w, map[string]any{"status": "not_ready", "message": "模型尚未纳入管理，请先在本地模型页面完成纳入管理", "runtime": map[string]string{"status": "needs_setup"}})
		return
	}
	if !m.Available {
		writeJSON(w, map[string]any{"status": "not_ready", "message": "模型文件当前不可用，请先扫描模型目录或检查存储磁盘", "runtime": map[string]string{"status": "needs_setup"}})
		return
	}
	reg := s.Runtimes
	if len(reg.Adapters()) == 0 {
		reg = runtime.NewRegistry()
	}
	plan := reg.Plan(r.Context(), m, s.detectHost(r.Context()))
	if plan.Status != runtime.Ready {
		writeJSON(w, map[string]any{"status": "not_ready", "message": plan.Reason, "runtime": plan})
		return
	}
	now := time.Now().UTC()
	if in.ConversationID == "" {
		in.ConversationID = fmt.Sprintf("conversation-%d", now.UnixNano())
	}
	if len(in.Messages) == 0 {
		in.Messages = []ChatMessage{{Role: "user", Content: in.Prompt}}
	}
	s.ConversationMu.Lock()
	if s.Conversations == nil {
		s.Conversations = map[string][]ChatMessage{}
	}
	s.Conversations[in.ConversationID] = append([]ChatMessage(nil), in.Messages...)
	s.ConversationMu.Unlock()
	id := fmt.Sprintf("generation-%d", now.UnixNano())
	job := &GenerationJob{ID: id, ModelID: in.ModelID, ConversationID: in.ConversationID, Status: "running", Phase: "analyzing", Message: "已接收请求，正在分析模型能力", StartedAt: now, Steps: []GenerationStep{{Key: "analyzing", Label: "分析需求", Status: "running", StartedAt: now}, {Key: "planning", Label: "规划运行方案", Status: "pending"}, {Key: "loading", Label: "加载模型", Status: "pending"}, {Key: "acting", Label: "执行生成", Status: "pending"}, {Key: "testing", Label: "测试结果", Status: "pending"}}}
	s.GenerationMu.Lock()
	if s.Generations == nil {
		s.Generations = map[string]*GenerationJob{}
	}
	s.Generations[id] = job
	s.GenerationMu.Unlock()
	s.persistGeneration(job)
	chatMessages := make([]runtime.Message, len(in.Messages))
	for i, msg := range in.Messages {
		chatMessages[i] = runtime.Message{Role: msg.Role, Content: msg.Content}
	}
	jobCtx, cancel := context.WithCancel(context.Background())
	job.Cancel = cancel
	go s.runGeneration(jobCtx, job, m, reg, plan, runtime.Input{Prompt: in.Prompt, ImagePath: in.ImagePath, Options: in.Options, Messages: chatMessages})
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, job)
}

func (s *Server) runGeneration(ctx context.Context, job *GenerationJob, m model.Manifest, reg runtime.Registry, plan runtime.Plan, input runtime.Input) {
	defer func() {
		if recovered := recover(); recovered != nil {
			s.failGeneration(job, fmt.Errorf("运行时崩溃：%v；已保护 ModelDock 主程序", recovered))
		}
	}()
	update := func(phase, message string) {
		s.GenerationMu.Lock()
		defer s.GenerationMu.Unlock()
		now := time.Now().UTC()
		for i := range job.Steps {
			if job.Steps[i].Key == job.Phase && job.Steps[i].Status == "running" {
				job.Steps[i].Status = "done"
				job.Steps[i].FinishedAt = now
			}
			if job.Steps[i].Key == phase {
				if job.Steps[i].StartedAt.IsZero() {
					job.Steps[i].StartedAt = now
				}
				job.Steps[i].Status = "running"
			}
		}
		job.Phase = phase
		job.Message = message
		s.persistGeneration(job)
	}
	update("planning", "已选择 "+plan.Label+"，准备调用本地运行时")
	update("loading", "正在加载模型和运行环境")
	var answer string
	var err error
	if plan.Adapter == "ollama" || m.Source == "ollama" || m.Format == "ollama" {
		payload, _ := json.Marshal(map[string]any{"model": m.Name, "messages": input.Messages, "stream": false})
		req, _ := http.NewRequest(http.MethodPost, s.ollamaURL(context.Background())+"/api/chat", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Timeout: 0}
		resp, e := client.Do(req)
		if e != nil {
			err = e
		} else {
			defer resp.Body.Close()
			if resp.StatusCode/100 != 2 {
				err = fmt.Errorf("Ollama 返回 %s", resp.Status)
			} else {
				var out struct {
					Message ChatMessage `json:"message"`
				}
				err = json.NewDecoder(resp.Body).Decode(&out)
				answer = out.Message.Content
				s.ConversationMu.Lock()
				s.Conversations[job.ConversationID] = append(s.Conversations[job.ConversationID], ChatMessage{Role: "assistant", Content: answer})
				s.ConversationMu.Unlock()
			}
		}
	} else {
		update("acting", "运行 "+plan.Label)
		answer, err = reg.GenerateInput(ctx, m, input)
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			s.GenerationMu.Lock()
			if job.Status == "running" {
				job.Status, job.Phase = "cancelled", "cancelled"
				job.Error, job.Message = "用户停止了任务", "任务已停止"
				job.FinishedAt = time.Now().UTC()
				for i := range job.Steps {
					if job.Steps[i].Status == "running" || job.Steps[i].Status == "pending" {
						job.Steps[i].Status = "stopped"
						job.Steps[i].Detail = "用户停止了任务"
						job.Steps[i].FinishedAt = job.FinishedAt
					}
				}
			}
			s.GenerationMu.Unlock()
			s.persistGeneration(job)
			return
		}
		s.GenerationMu.Lock()
		job.Status = "failed"
		job.Error = err.Error()
		job.Message = "运行失败"
		job.FinishedAt = time.Now().UTC()
		for i := range job.Steps {
			if job.Steps[i].Status == "running" {
				job.Steps[i].Status = "error"
				job.Steps[i].FinishedAt = job.FinishedAt
			}
		}
		s.GenerationMu.Unlock()
		s.persistGeneration(job)
		return
	}
	if strings.TrimSpace(answer) == "" {
		s.failGeneration(job, errors.New("模型没有返回可显示的正文。可能只生成了思考内容，请关闭思考模式或提高输出上限后重试"))
		return
	}
	if input.Options.Modality == "video" && isArtifactPath(answer) {
		if input.Options.AudioMode == "mute" {
			input.Prompt = ""
		}
		if prepared, audioErr := runtime.PrepareVideoAudio(ctx, answer, input.Prompt); audioErr != nil {
			// The visual result remains usable. The adapter deliberately mutes
			// the model track when Chinese TTS is unavailable instead of keeping
			// an uncontrolled English track.
			answer = prepared
			s.GenerationMu.Lock()
			job.Warning = "中文配音未准备，已使用静音视频：" + audioErr.Error()
			s.GenerationMu.Unlock()
		}
	}
	update("testing", "检查生成结果并准备返回")
	if isArtifactPath(answer) {
		info, statErr := os.Stat(answer)
		if statErr != nil || info.IsDir() || info.Size() == 0 {
			if statErr == nil {
				statErr = fmt.Errorf("生成文件为空")
			}
			s.failGeneration(job, fmt.Errorf("结果文件不可用：%w", statErr))
			return
		}
	}
	s.GenerationMu.Lock()
	job.Status = "completed"
	job.Phase = "completed"
	job.Message = "生成完成，结果已通过检查"
	job.Response = answer
	if isArtifactPath(answer) {
		job.ArtifactName = filepath.Base(answer)
		job.ArtifactPath = answer
		if info, e := os.Stat(answer); e == nil {
			job.ArtifactBytes = info.Size()
		}
		job.ArtifactURL = "/api/artifacts/" + url.PathEscape(filepath.Base(answer))
	}
	job.FinishedAt = time.Now().UTC()
	for i := range job.Steps {
		if job.Steps[i].Status == "running" {
			job.Steps[i].Status = "done"
			job.Steps[i].FinishedAt = job.FinishedAt
		}
	}
	s.GenerationMu.Unlock()
	s.persistGeneration(job)
}

func isArtifactPath(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".png") || strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg") || strings.HasSuffix(lower, ".webp") || strings.HasSuffix(lower, ".mp4") || strings.HasSuffix(lower, ".mov")
}

func (s *Server) failGeneration(job *GenerationJob, err error) {
	s.GenerationMu.Lock()
	defer s.GenerationMu.Unlock()
	job.Status = "failed"
	job.Phase = "failed"
	job.Error = err.Error()
	job.Message = "结果检查失败"
	job.FinishedAt = time.Now().UTC()
	for i := range job.Steps {
		if job.Steps[i].Status == "running" {
			job.Steps[i].Status = "error"
			job.Steps[i].FinishedAt = job.FinishedAt
		}
	}
	s.persistGeneration(job)
}

func (s *Server) generationJob(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/generate/jobs/"), "/")
	if strings.HasSuffix(id, "/cancel") {
		id = strings.TrimSuffix(id, "/cancel")
		s.GenerationMu.Lock()
		job := s.Generations[id]
		if job == nil || job.Status != "running" {
			s.GenerationMu.Unlock()
			http.Error(w, "任务当前不可停止", http.StatusConflict)
			return
		}
		if job.Cancel != nil {
			job.Cancel()
		}
		job.Status, job.Phase, job.Error, job.Message = "cancelled", "cancelled", "用户停止了任务", "任务已停止"
		job.FinishedAt = time.Now().UTC()
		for i := range job.Steps {
			if job.Steps[i].Status == "running" || job.Steps[i].Status == "pending" {
				job.Steps[i].Status = "stopped"
				job.Steps[i].Detail = "用户停止了任务"
				job.Steps[i].FinishedAt = job.FinishedAt
			}
		}
		s.GenerationMu.Unlock()
		s.persistGeneration(job)
		writeJSON(w, job)
		return
	}
	s.GenerationMu.RLock()
	job := s.Generations[id]
	if job != nil {
		copy := *job
		copy.Steps = append([]GenerationStep(nil), job.Steps...)
		job = &copy
	}
	s.GenerationMu.RUnlock()
	if job == nil {
		http.Error(w, "generation job not found", 404)
		return
	}
	writeJSON(w, job)
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		http.Error(w, "无法读取上传文件", 400)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "请选择图片文件", 400)
		return
	}
	defer file.Close()
	cache, err := os.UserCacheDir()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	dir := filepath.Join(cache, "ModelDock", "inputs")
	if err = os.MkdirAll(dir, 0755); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	ext := strings.ToLower(filepath.Ext(header.Filename))
	allowed := map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".webp": true}
	if !allowed[ext] {
		http.Error(w, "只支持 PNG、JPG、JPEG 和 WebP 图片", 400)
		return
	}
	path := filepath.Join(dir, fmt.Sprintf("input-%d%s", time.Now().UnixNano(), ext))
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer out.Close()
	if _, err = io.Copy(out, file); err != nil {
		_ = os.Remove(path)
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, map[string]string{"path": path, "url": "/api/inputs/" + url.PathEscape(filepath.Base(path))})
}

func (s *Server) inputFile(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(strings.TrimPrefix(r.URL.Path, "/api/inputs/"))
	if name == "." || name == "" || strings.Contains(name, "..") {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	path := filepath.Join(cache, "ModelDock", "inputs", name)
	if _, err = os.Stat(path); err != nil {
		http.Error(w, "input not found", http.StatusNotFound)
		return
	}
	http.ServeFile(w, r, path)
}

func (s *Server) artifact(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(strings.TrimPrefix(r.URL.Path, "/api/artifacts/"))
	if name == "." || name == "" || strings.Contains(name, "..") {
		http.Error(w, "invalid artifact", 400)
		return
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	path := filepath.Join(cache, "ModelDock", "outputs", name)
	if _, err = os.Stat(path); err != nil {
		http.Error(w, "artifact not found", 404)
		return
	}
	http.ServeFile(w, r, path)
}

// composeMedia joins artifacts produced by the generation queue. The client
// sends artifact URLs, but only their safe basename is used under the ModelDock
// output directory.
func (s *Server) composeMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Artifacts []string  `json:"artifacts"`
		Durations []float64 `json:"durations"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Artifacts) < 2 {
		http.Error(w, "至少需要两个视频片段", http.StatusBadRequest)
		return
	}
	engine := discoverFFmpegEngine(s.DB.Setting(r.Context(), "runtime.ffmpeg.path", ""))
	if !engine.Installed {
		http.Error(w, "未发现 ffmpeg，请先在运行时设置中准备 ffmpeg", http.StatusBadRequest)
		return
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	outDir := filepath.Join(cache, "ModelDock", "outputs")
	if err = os.MkdirAll(outDir, 0755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	listPath := filepath.Join(outDir, fmt.Sprintf("compose-%d.txt", time.Now().UnixNano()))
	list, cleanup := strings.Builder{}, func() { _ = os.Remove(listPath) }
	paths := make([]string, 0, len(in.Artifacts))
	for _, raw := range in.Artifacts {
		name := filepath.Base(strings.TrimPrefix(strings.TrimSpace(raw), "/api/artifacts/"))
		if name == "." || name == "" || strings.Contains(name, "..") || strings.EqualFold(filepath.Ext(name), ".mp3") {
			cleanup()
			http.Error(w, "视频片段路径无效", http.StatusBadRequest)
			return
		}
		path := filepath.Join(outDir, name)
		if info, statErr := os.Stat(path); statErr != nil || info.IsDir() {
			cleanup()
			http.Error(w, "找不到视频片段："+name, http.StatusNotFound)
			return
		}
		paths = append(paths, path)
		fmt.Fprintf(&list, "file '%s'\n", strings.ReplaceAll(path, "'", "'\\''"))
	}
	if err = os.WriteFile(listPath, []byte(list.String()), 0600); err != nil {
		cleanup()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer cleanup()
	outPath := filepath.Join(outDir, fmt.Sprintf("modeldock-composed-%d.mp4", time.Now().UnixNano()))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	// Normalize each input before concatenation. MLX/system TTS clips can carry
	// 32 kHz or 48 kHz AAC; concat demuxer assumes identical stream headers and
	// otherwise fails with sample-rate index errors.
	args := []string{"-y", "-fflags", "+genpts"}
	for _, path := range paths {
		args = append(args, "-i", path)
	}
	inputArgs := append([]string{}, args...)
	filters := make([]string, 0, len(paths))
	for i := range paths {
		videoFilter := fmt.Sprintf("[%d:v:0]setpts=PTS-STARTPTS,fps=24,format=yuv420p", i)
		audioFilter := fmt.Sprintf("[%d:a:0]aresample=48000,aformat=sample_fmts=fltp:sample_rates=48000:channel_layouts=stereo,asetpts=PTS-STARTPTS", i)
		if i < len(in.Durations) && in.Durations[i] > 0 {
			videoFilter += fmt.Sprintf(",trim=duration=%.3f,setpts=PTS-STARTPTS", in.Durations[i])
			audioFilter += fmt.Sprintf(",atrim=duration=%.3f,asetpts=PTS-STARTPTS", in.Durations[i])
		}
		filters = append(filters, fmt.Sprintf("%s[v%d];%s[a%d]", videoFilter, i, audioFilter, i))
	}
	// Crossfade every boundary instead of hard-cutting between clips. Offsets
	// use measured durations because each MLX clip can be a few frames longer.
	videoLabel, audioLabel := "v0", "a0"
	cumulative := 0.0
	transition := 0.35
	for i := 1; i < len(paths); i++ {
		clipDuration := mediaDuration(paths[i-1])
		if i-1 < len(in.Durations) && in.Durations[i-1] > 0 {
			clipDuration = in.Durations[i-1]
		}
		cumulative += clipDuration
		if cumulative <= 0 {
			cumulative = float64(i) * 5.0
		}
		offset := cumulative - float64(i)*transition
		nextVideo, nextAudio := fmt.Sprintf("vx%d", i), fmt.Sprintf("ax%d", i)
		filters = append(filters, fmt.Sprintf("[%s][v%d]xfade=transition=fade:duration=%.2f:offset=%.3f[%s]", videoLabel, i, transition, offset, nextVideo))
		filters = append(filters, fmt.Sprintf("[%s][a%d]acrossfade=d=%.2f:c1=tri:c2=tri[%s]", audioLabel, i, transition, nextAudio))
		videoLabel, audioLabel = nextVideo, nextAudio
	}
	filters = append(filters, fmt.Sprintf("[%s]copy[v];[%s]anull[a]", videoLabel, audioLabel))
	args = append(args, "-filter_complex", strings.Join(filters, ";"), "-map", "[v]", "-map", "[a]", "-c:v", "libx264", "-preset", "medium", "-pix_fmt", "yuv420p", "-c:a", "aac", "-ar", "48000", "-ac", "2", "-movflags", "+faststart", outPath)
	if output, runErr := bgexec.CommandContext(ctx, engine.Path, args...).CombinedOutput(); runErr != nil {
		// xfade is optional: if an unusual input rejects it, retry with the
		// normalized concat filter so the task still produces a playable file.
		fallbackFilters := make([]string, 0, len(paths)+1)
		for i := range paths {
			videoFilter := fmt.Sprintf("[%d:v:0]setpts=PTS-STARTPTS,fps=24,format=yuv420p", i)
			audioFilter := fmt.Sprintf("[%d:a:0]aresample=48000,aformat=sample_fmts=fltp:sample_rates=48000:channel_layouts=stereo,asetpts=PTS-STARTPTS", i)
			if i < len(in.Durations) && in.Durations[i] > 0 {
				videoFilter += fmt.Sprintf(",trim=duration=%.3f,setpts=PTS-STARTPTS", in.Durations[i])
				audioFilter += fmt.Sprintf(",atrim=duration=%.3f,asetpts=PTS-STARTPTS", in.Durations[i])
			}
			fallbackFilters = append(fallbackFilters, fmt.Sprintf("%s[v%d];%s[a%d]", videoFilter, i, audioFilter, i))
		}
		labels := strings.Builder{}
		for i := range paths {
			fmt.Fprintf(&labels, "[v%d][a%d]", i, i)
		}
		fallbackFilters = append(fallbackFilters, fmt.Sprintf("%sconcat=n=%d:v=1:a=1[v][a]", labels.String(), len(paths)))
		fallbackArgs := append([]string{}, inputArgs...)
		fallbackArgs = append(fallbackArgs, "-filter_complex", strings.Join(fallbackFilters, ";"), "-map", "[v]", "-map", "[a]", "-c:v", "libx264", "-preset", "medium", "-pix_fmt", "yuv420p", "-c:a", "aac", "-ar", "48000", "-ac", "2", "-movflags", "+faststart", outPath)
		if fallback, fallbackErr := bgexec.CommandContext(ctx, engine.Path, fallbackArgs...).CombinedOutput(); fallbackErr != nil {
			detail := strings.TrimSpace(string(fallback))
			if detail == "" {
				detail = strings.TrimSpace(string(output))
				if detail == "" {
					detail = runErr.Error()
				}
			}
			http.Error(w, "视频合成失败："+detail, http.StatusBadGateway)
			return
		}
	}
	info, err := os.Stat(outPath)
	if err != nil || info.Size() == 0 {
		http.Error(w, "视频合成完成但没有找到输出文件", http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"artifactURL": "/api/artifacts/" + url.PathEscape(filepath.Base(outPath)), "artifactName": filepath.Base(outPath), "artifactBytes": info.Size()})
}

func (s *Server) videoBatches(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		records, err := s.DB.VideoBatches(r.Context())
		if err != nil {
			http.Error(w, "读取视频任务失败", http.StatusInternalServerError)
			return
		}
		out := make([]map[string]any, 0, len(records))
		for _, record := range records {
			var payload any
			if json.Unmarshal([]byte(record.Payload), &payload) != nil {
				continue
			}
			out = append(out, map[string]any{"id": record.ID, "status": record.Status, "payload": payload})
		}
		writeJSON(w, map[string]any{"batches": out})
	case http.MethodPost:
		var in struct {
			ID      string          `json:"id"`
			Status  string          `json:"status"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.ID) == "" || len(in.Payload) == 0 {
			http.Error(w, "视频任务数据无效", http.StatusBadRequest)
			return
		}
		if in.Status == "" {
			in.Status = "paused"
		}
		if err := s.DB.SaveVideoBatch(r.Context(), in.ID, in.Status, string(in.Payload)); err != nil {
			http.Error(w, "保存视频任务失败", http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"id": in.ID, "status": in.Status})
	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" {
			http.Error(w, "任务 ID 不能为空", http.StatusBadRequest)
			return
		}
		if err := s.DB.DeleteVideoBatch(r.Context(), id); err != nil {
			http.Error(w, "删除视频任务失败", http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"id": id, "deleted": true})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func mediaDuration(path string) float64 {
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		probe = "/opt/homebrew/bin/ffprobe"
	}
	out, err := bgexec.Command(probe, "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", path).Output()
	if err != nil {
		return 0
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return 0
	}
	return value
}
func (s *Server) runtimePlan(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ModelID string `json:"modelId"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&in) != nil || in.ModelID == "" {
		http.Error(w, "modelId is required", 400)
		return
	}
	m, e := s.DB.Model(r.Context(), in.ModelID)
	if e != nil {
		http.Error(w, "model not found", 404)
		return
	}
	reg := s.Runtimes
	if len(reg.Adapters()) == 0 {
		reg = runtime.NewRegistry()
	}
	writeJSON(w, reg.Plan(r.Context(), m, s.detectHost(r.Context())))
}

func (s *Server) runtime(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		root := s.DB.Setting(r.Context(), "runtime.root", runtime.ConfiguredRoot())
		writeJSON(w, runtimeDirectoryStatus(root))
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Root string `json:"root"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.Root) == "" {
		http.Error(w, "runtime root is required", http.StatusBadRequest)
		return
	}
	root, err := filepath.Abs(strings.TrimSpace(in.Root))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err = os.MkdirAll(root, 0755); err != nil {
		http.Error(w, fmt.Sprintf("无法创建运行时目录：%v", err), http.StatusBadRequest)
		return
	}
	if err = s.DB.SetSetting(r.Context(), "runtime.root", root); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = os.Setenv("MODELDOCK_RUNTIME_ROOT", root)
	writeJSON(w, runtimeDirectoryStatus(root))
}

func (s *Server) runtimeProcesses(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		items, err := runtime.OrphanProcesses()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"processes": items})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		PID int `json:"pid"`
	}
	if json.NewDecoder(r.Body).Decode(&input) != nil || input.PID <= 1 {
		http.Error(w, "进程 ID 无效", http.StatusBadRequest)
		return
	}
	if err := runtime.StopProcess(input.PID); err != nil {
		http.Error(w, "停止运行时失败："+err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"pid": input.PID, "stopped": true})
}

func (s *Server) revealFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Path string `json:"path"`
	}
	if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.Path) == "" {
		http.Error(w, "文件路径不能为空", http.StatusBadRequest)
		return
	}
	path, err := filepath.Abs(input.Path)
	if err != nil {
		http.Error(w, "文件路径无效", http.StatusBadRequest)
		return
	}
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		http.Error(w, "找不到生成文件", http.StatusNotFound)
		return
	}
	var cmd *exec.Cmd
	switch stdruntime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-R", path)
	case "windows":
		cmd = exec.Command("explorer.exe", "/select,", filepath.Clean(path))
	default:
		cmd = exec.Command("xdg-open", filepath.Dir(path))
	}
	if err := cmd.Start(); err != nil {
		http.Error(w, "无法打开文件所在位置："+err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"opened": true, "path": path})
}

type runtimeEngine struct {
	Name                 string `json:"name"`
	Installed            bool   `json:"installed"`
	Path                 string `json:"path,omitempty"`
	Version              string `json:"version,omitempty"`
	Mode                 string `json:"mode"`
	APIPort              int    `json:"apiPort"`
	Source               string `json:"source"`
	Managed              bool   `json:"managed,omitempty"`
	Healthy              bool   `json:"healthy,omitempty"`
	AutoUpdate           bool   `json:"autoUpdate,omitempty"`
	Detail               string `json:"detail,omitempty"`
	ContextSize          int    `json:"contextSize,omitempty"`
	GPULayers            int    `json:"gpuLayers,omitempty"`
	FlashAttention       bool   `json:"flashAttention"`
	MaxTokens            int    `json:"maxTokens,omitempty"`
	RecommendedContext   int    `json:"recommendedContext,omitempty"`
	RecommendedGPULayers int    `json:"recommendedGpuLayers,omitempty"`
	Threads              int    `json:"threads,omitempty"`
	ThreadsBatch         int    `json:"threadsBatch,omitempty"`
	BatchSize            int    `json:"batchSize,omitempty"`
	UBatchSize           int    `json:"ubatchSize,omitempty"`
	Parallel             int    `json:"parallel,omitempty"`
	ContinuousBatching   bool   `json:"continuousBatching"`
	MMap                 bool   `json:"mmap"`
	MLock                bool   `json:"mlock"`
	NUMA                 string `json:"numa,omitempty"`
	RoPEScaling          string `json:"ropeScaling,omitempty"`
	RoPEScale            string `json:"ropeScale,omitempty"`
	RopeFreqBase         string `json:"ropeFreqBase,omitempty"`
	RopeFreqScale        string `json:"ropeFreqScale,omitempty"`
	CacheTypeK           string `json:"cacheTypeK,omitempty"`
	CacheTypeV           string `json:"cacheTypeV,omitempty"`
	Seed                 string `json:"seed,omitempty"`
	ThreadsHTTP          int    `json:"threadsHttp,omitempty"`
	Keep                 int    `json:"keep,omitempty"`
	NoKVOffload          bool   `json:"noKvOffload"`
	SplitMode            string `json:"splitMode,omitempty"`
	TensorSplit          string `json:"tensorSplit,omitempty"`
	MainGPU              int    `json:"mainGpu,omitempty"`
}

func (s *Server) startLlamaRuntime(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		ModelID string `json:"modelId"`
	}
	if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.ModelID) == "" {
		http.Error(w, "modelId is required", 400)
		return
	}
	m, err := s.DB.Model(r.Context(), input.ModelID)
	if err != nil {
		http.Error(w, "模型不存在", 404)
		return
	}
	if !m.Managed || !m.Available || strings.ToLower(m.Format) != "gguf" {
		http.Error(w, "请选择已纳入管理且可用的 GGUF 模型", 400)
		return
	}
	ctxSize := settingInt(s.DB, r.Context(), "runtime.llama_cpp.context_size", 4096)
	applyLlamaEnvironment(s.DB, r.Context())
	_ = os.Setenv("MODELDOCK_LLAMA_CTX_SIZE", strconv.Itoa(ctxSize))
	_ = os.Setenv("MODELDOCK_LLAMA_CPP_PORT", s.DB.Setting(r.Context(), "runtime.llama_cpp.api_port", "8686"))
	_ = os.Setenv("MODELDOCK_LLAMA_API_KEY", s.DB.Setting(r.Context(), "api.openai.key", ""))
	baseURL, err := runtime.StartLlamaServer(r.Context(), m)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	writeJSON(w, map[string]any{"modelId": m.ID, "modelName": firstNonEmpty(m.Alias, m.Name), "baseURL": baseURL, "openAIBaseURL": baseURL + "/v1"})
}

func (s *Server) stopLlamaRuntime(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	runtime.StopLlamaServer()
	writeJSON(w, map[string]string{"status": "stopped"})
}

func (s *Server) llamaRuntimeStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	baseURL, running, log, modelID := runtime.LlamaServerStatus()
	openAIBaseURL := ""
	if running && baseURL != "" {
		openAIBaseURL = baseURL + "/v1"
	}
	writeJSON(w, map[string]any{"running": running, "baseURL": baseURL, "openAIBaseURL": openAIBaseURL, "log": log, "modelId": modelID})
}

func (s *Server) llamaRuntimeMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	raw, err := runtime.LlamaServerMetrics(r.Context())
	if err != nil {
		http.Error(w, "原生模型服务尚未运行", http.StatusServiceUnavailable)
		return
	}
	metrics := make(map[string]float64)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		name := parts[0]
		if index := strings.IndexByte(name, '{'); index >= 0 {
			name = name[:index]
		}
		value, parseErr := strconv.ParseFloat(parts[len(parts)-1], 64)
		if parseErr == nil {
			metrics[name] += value
		}
	}
	_ = s.DB.AddLlamaTokenSample(r.Context(), db.LlamaTokenSample{SampledAt: time.Now().UTC(), PromptTokens: int64(metrics["llamacpp:prompt_tokens_total"]), CachedTokens: int64(metrics["llamacpp:prompt_tokens_cached_total"]), PredictedTokens: int64(metrics["llamacpp:tokens_predicted_total"]), GenerationSeconds: metrics["llamacpp:tokens_predicted_seconds_total"], ProcessingRequests: int64(metrics["llamacpp:requests_processing"])})
	writeJSON(w, metrics)
}

func (s *Server) llamaTokenSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	summary, err := s.DB.LlamaTokenSummary(r.Context())
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, summary)
}

func (s *Server) updateLlamaRuntime(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	result, err := runtime.UpdateLlamaServer(ctx, s.DB.Setting(ctx, "runtime.llama_cpp.mode", "cuda"))
	if err != nil {
		http.Error(w, "llama.cpp 更新失败："+err.Error(), http.StatusBadGateway)
		return
	}
	if err := s.DB.SetSetting(ctx, "runtime.llama_cpp.path", result.Path); err != nil {
		http.Error(w, "llama.cpp 已下载，但保存运行时路径失败", http.StatusInternalServerError)
		return
	}
	runtime.StopLlamaServer()
	_ = os.Setenv("MODELDOCK_LLAMA_CPP_PATH", result.Path)
	writeJSON(w, map[string]any{"message": "llama.cpp 已更新并验证 " + result.Version, "version": result.Version, "tag": result.Tag, "asset": result.Asset, "path": result.Path})
}

func (s *Server) checkAppUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	desktop := os.Getenv("MODELDOCK_DESKTOP") == "1" || r.URL.Query().Get("desktop") == "1"
	release, err := appupdate.Check(ctx, source.NewHTTPClient(30*time.Second), version.Value, desktop)
	if err != nil {
		http.Error(w, "检查 ModelDock 更新失败："+err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, release)
}

func (s *Server) downloadAppUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Kind string `json:"kind"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil && err != io.EOF {
		http.Error(w, "更新请求格式不正确", http.StatusBadRequest)
		return
	}
	desktop := os.Getenv("MODELDOCK_DESKTOP") == "1" || r.URL.Query().Get("desktop") == "1"
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	release, err := appupdate.Check(ctx, source.NewHTTPClient(30*time.Second), version.Value, desktop)
	if err != nil {
		http.Error(w, "检查 ModelDock 更新失败："+err.Error(), http.StatusBadGateway)
		return
	}
	kind := strings.TrimSpace(input.Kind)
	if kind == "" {
		if desktop {
			kind = "desktop"
		} else {
			kind = "service"
		}
	}
	result, err := appupdate.Download(ctx, source.NewHTTPClient(0), release, kind)
	if err != nil {
		http.Error(w, "下载 ModelDock 更新失败："+err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"message": "更新包已下载，请关闭当前程序后替换并重新启动", "path": result.Path, "asset": result.Asset.Name, "kind": result.Kind, "tag": result.Release.TagName})
}

func (s *Server) runtimeEngines(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	path := s.DB.Setting(ctx, "runtime.llama_cpp.path", "")
	mode := s.DB.Setting(ctx, "runtime.llama_cpp.mode", "cuda")
	portText := s.DB.Setting(ctx, "runtime.llama_cpp.api_port", "8686")
	port := 8686
	if _, err := fmt.Sscanf(portText, "%d", &port); err != nil || port < 1 || port > 65535 {
		port = 8686
	}
	if r.Method == http.MethodPost {
		var in struct {
			Path            string `json:"path"`
			FFmpegPath      string `json:"ffmpegPath"`
			Mode            string `json:"mode"`
			APIPort         int    `json:"apiPort"`
			ComfyPath       string `json:"comfyPath"`
			ComfyMode       string `json:"comfyMode"`
			ComfyPort       int    `json:"comfyPort"`
			ComfyAutoUpdate bool   `json:"comfyAutoUpdate"`
			ContextSize     int    `json:"contextSize"`
			GPULayers       int    `json:"gpuLayers"`
			FlashAttention  bool   `json:"flashAttention"`
			MaxTokens       int    `json:"maxTokens"`
			Threads         int    `json:"threads"`
			ThreadsBatch    int    `json:"threadsBatch"`
			BatchSize       int    `json:"batchSize"`
			UBatchSize      int    `json:"ubatchSize"`
			Parallel        int    `json:"parallel"`
			ContinuousBatch bool   `json:"continuousBatching"`
			MMap            *bool  `json:"mmap"`
			MLock           bool   `json:"mlock"`
			NUMA            string `json:"numa"`
			RoPEScaling     string `json:"ropeScaling"`
			RoPEScale       string `json:"ropeScale"`
			RopeFreqBase    string `json:"ropeFreqBase"`
			RopeFreqScale   string `json:"ropeFreqScale"`
			CacheTypeK      string `json:"cacheTypeK"`
			CacheTypeV      string `json:"cacheTypeV"`
			Seed            string `json:"seed"`
			ThreadsHTTP     int    `json:"threadsHttp"`
			Keep            int    `json:"keep"`
			NoKVOffload     bool   `json:"noKvOffload"`
			SplitMode       string `json:"splitMode"`
			TensorSplit     string `json:"tensorSplit"`
			MainGPU         int    `json:"mainGpu"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, "运行时配置格式无效", http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(in.FFmpegPath) == "" {
			_ = s.DB.SetSetting(ctx, "runtime.ffmpeg.path", "")
		} else {
			p, err := filepath.Abs(strings.TrimSpace(in.FFmpegPath))
			if err != nil {
				http.Error(w, "ffmpeg 路径无效", 400)
				return
			}
			if info, statErr := os.Stat(p); statErr != nil || info.IsDir() {
				http.Error(w, "找不到 ffmpeg 可执行文件", 400)
				return
			}
			_ = s.DB.SetSetting(ctx, "runtime.ffmpeg.path", p)
		}
		if strings.TrimSpace(in.Path) != "" {
			p, err := filepath.Abs(strings.TrimSpace(in.Path))
			if err != nil {
				http.Error(w, "llama.cpp 路径无效", 400)
				return
			}
			if _, err = os.Stat(p); err != nil {
				http.Error(w, "找不到 llama.cpp 可执行文件或目录", 400)
				return
			}
			path = p
			_ = s.DB.SetSetting(ctx, "runtime.llama_cpp.path", path)
			_ = os.Setenv("MODELDOCK_LLAMA_CPP_PATH", path)
		}
		if in.Mode == "cpu" || in.Mode == "cuda" {
			mode = in.Mode
			_ = s.DB.SetSetting(ctx, "runtime.llama_cpp.mode", mode)
		}
		if in.APIPort >= 1 && in.APIPort <= 65535 {
			port = in.APIPort
			_ = s.DB.SetSetting(ctx, "runtime.llama_cpp.api_port", fmt.Sprint(port))
		}
		if in.ContextSize >= 512 {
			_ = s.DB.SetSetting(ctx, "runtime.llama_cpp.context_size", strconv.Itoa(in.ContextSize))
			_ = os.Setenv("MODELDOCK_LLAMA_CTX_SIZE", strconv.Itoa(in.ContextSize))
		}
		if in.GPULayers >= 0 {
			_ = s.DB.SetSetting(ctx, "runtime.llama_cpp.gpu_layers", strconv.Itoa(in.GPULayers))
			_ = os.Setenv("MODELDOCK_LLAMA_GPU_LAYERS", strconv.Itoa(in.GPULayers))
		}
		_ = s.DB.SetSetting(ctx, "runtime.llama_cpp.flash_attention", strconv.FormatBool(in.FlashAttention))
		_ = os.Setenv("MODELDOCK_LLAMA_FLASH_ATTN", strconv.FormatBool(in.FlashAttention))
		if in.MaxTokens >= 128 {
			_ = s.DB.SetSetting(ctx, "runtime.llama_cpp.max_tokens", strconv.Itoa(in.MaxTokens))
			_ = os.Setenv("MODELDOCK_LLAMA_MAX_TOKENS", strconv.Itoa(in.MaxTokens))
		}
		if in.Threads >= 0 {
			_ = s.DB.SetSetting(ctx, llamaPlatformKey("threads"), strconv.Itoa(in.Threads))
		}
		if in.ThreadsBatch >= 0 {
			_ = s.DB.SetSetting(ctx, llamaPlatformKey("threads_batch"), strconv.Itoa(in.ThreadsBatch))
		}
		if in.BatchSize >= 0 {
			_ = s.DB.SetSetting(ctx, llamaPlatformKey("batch_size"), strconv.Itoa(in.BatchSize))
		}
		if in.UBatchSize >= 0 {
			_ = s.DB.SetSetting(ctx, llamaPlatformKey("ubatch_size"), strconv.Itoa(in.UBatchSize))
		}
		if in.Parallel >= 0 {
			_ = s.DB.SetSetting(ctx, llamaPlatformKey("parallel"), strconv.Itoa(in.Parallel))
		}
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("continuous_batching"), strconv.FormatBool(in.ContinuousBatch))
		if in.MMap != nil {
			_ = s.DB.SetSetting(ctx, llamaPlatformKey("mmap"), strconv.FormatBool(*in.MMap))
		}
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("mlock"), strconv.FormatBool(in.MLock))
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("numa"), strings.TrimSpace(in.NUMA))
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("rope_scaling"), strings.TrimSpace(in.RoPEScaling))
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("rope_scale"), strings.TrimSpace(in.RoPEScale))
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("rope_freq_base"), strings.TrimSpace(in.RopeFreqBase))
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("rope_freq_scale"), strings.TrimSpace(in.RopeFreqScale))
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("cache_type_k"), strings.TrimSpace(in.CacheTypeK))
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("cache_type_v"), strings.TrimSpace(in.CacheTypeV))
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("seed"), strings.TrimSpace(in.Seed))
		if in.ThreadsHTTP >= 0 {
			_ = s.DB.SetSetting(ctx, llamaPlatformKey("threads_http"), strconv.Itoa(in.ThreadsHTTP))
		}
		if in.Keep >= 0 {
			_ = s.DB.SetSetting(ctx, llamaPlatformKey("keep"), strconv.Itoa(in.Keep))
		}
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("no_kv_offload"), strconv.FormatBool(in.NoKVOffload))
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("split_mode"), strings.TrimSpace(in.SplitMode))
		_ = s.DB.SetSetting(ctx, llamaPlatformKey("tensor_split"), strings.TrimSpace(in.TensorSplit))
		if in.MainGPU >= -1 {
			_ = s.DB.SetSetting(ctx, llamaPlatformKey("main_gpu"), strconv.Itoa(in.MainGPU))
		}
		applyLlamaEnvironment(s.DB, ctx)
		if strings.TrimSpace(in.ComfyPath) != "" {
			p, err := filepath.Abs(strings.TrimSpace(in.ComfyPath))
			if err != nil {
				http.Error(w, "ComfyUI 路径无效", 400)
				return
			}
			if info, statErr := os.Stat(p); statErr != nil || !info.IsDir() {
				http.Error(w, "找不到 ComfyUI 目录", 400)
				return
			}
			_ = s.DB.SetSetting(ctx, "runtime.comfyui.path", p)
		}
		if in.ComfyMode == "managed" || in.ComfyMode == "external" {
			_ = s.DB.SetSetting(ctx, "runtime.comfyui.mode", in.ComfyMode)
		}
		if in.ComfyPort >= 1 && in.ComfyPort <= 65535 {
			_ = s.DB.SetSetting(ctx, "runtime.comfyui.api_port", fmt.Sprint(in.ComfyPort))
		}
		_ = s.DB.SetSetting(ctx, "runtime.comfyui.auto_update", fmt.Sprint(in.ComfyAutoUpdate))
	}
	llama := discoverLlamaEngine(path, s.DB.Setting(ctx, "runtime.root", runtime.ConfiguredRoot()))
	llama.Mode, llama.APIPort = mode, port
	llama.ContextSize = settingInt(s.DB, ctx, "runtime.llama_cpp.context_size", 4096)
	llama.GPULayers = settingInt(s.DB, ctx, "runtime.llama_cpp.gpu_layers", 99)
	llama.FlashAttention = strings.ToLower(s.DB.Setting(ctx, "runtime.llama_cpp.flash_attention", "true")) == "true"
	llama.MaxTokens = settingInt(s.DB, ctx, "runtime.llama_cpp.max_tokens", 2048)
	llama.Threads = llamaSettingInt(s.DB, ctx, "threads", 0)
	llama.ThreadsBatch = llamaSettingInt(s.DB, ctx, "threads_batch", 0)
	llama.BatchSize = llamaSettingInt(s.DB, ctx, "batch_size", 2048)
	llama.UBatchSize = llamaSettingInt(s.DB, ctx, "ubatch_size", 512)
	llama.Parallel = llamaSettingInt(s.DB, ctx, "parallel", -1)
	llama.ContinuousBatching = llamaSetting(s.DB, ctx, "continuous_batching", "true") == "true"
	llama.MMap = llamaSetting(s.DB, ctx, "mmap", "true") != "false"
	llama.MLock = llamaSetting(s.DB, ctx, "mlock", "false") == "true"
	llama.NUMA = llamaSetting(s.DB, ctx, "numa", "none")
	llama.RoPEScaling = llamaSetting(s.DB, ctx, "rope_scaling", "none")
	llama.RoPEScale = llamaSetting(s.DB, ctx, "rope_scale", "")
	llama.RopeFreqBase = llamaSetting(s.DB, ctx, "rope_freq_base", "")
	llama.RopeFreqScale = llamaSetting(s.DB, ctx, "rope_freq_scale", "")
	llama.CacheTypeK = llamaSetting(s.DB, ctx, "cache_type_k", "auto")
	llama.CacheTypeV = llamaSetting(s.DB, ctx, "cache_type_v", "auto")
	llama.Seed = llamaSetting(s.DB, ctx, "seed", "")
	llama.ThreadsHTTP = llamaSettingInt(s.DB, ctx, "threads_http", 0)
	llama.Keep = llamaSettingInt(s.DB, ctx, "keep", 0)
	llama.NoKVOffload = llamaSetting(s.DB, ctx, "no_kv_offload", "false") == "true"
	llama.SplitMode = llamaSetting(s.DB, ctx, "split_mode", "auto")
	llama.TensorSplit = llamaSetting(s.DB, ctx, "tensor_split", "")
	llama.MainGPU = llamaSettingInt(s.DB, ctx, "main_gpu", -1)
	llama.RecommendedContext, llama.RecommendedGPULayers = recommendedLlamaConfig(s.detectHost(ctx))
	engines := []runtimeEngine{llama}
	engines = append(engines, discoverFFmpegEngine(s.DB.Setting(ctx, "runtime.ffmpeg.path", "")))
	engines = append(engines, discoverTTSEngine())
	comfyMode := s.DB.Setting(ctx, "runtime.comfyui.mode", "external")
	comfyPath := s.DB.Setting(ctx, "runtime.comfyui.path", "")
	if comfyMode == "managed" && strings.TrimSpace(comfyPath) == "" {
		root := s.DB.Setting(ctx, "runtime.root", runtime.ConfiguredRoot())
		if strings.TrimSpace(root) != "" {
			comfyPath = filepath.Join(root, "comfyui")
		}
	}
	comfy := discoverComfyEngine(comfyPath, comfyMode, s.DB.Setting(ctx, "runtime.comfyui.api_port", "8188"), s.DB.Setting(ctx, "runtime.comfyui.auto_update", "false"))
	engines = append(engines, comfy)
	for _, detected := range s.detectHost(ctx).Runtimes {
		if detected.Name == "llama.cpp" || detected.Name == "comfyui" || detected.Name == "ffmpeg" || detected.Name == "tts" {
			continue
		}
		engines = append(engines, runtimeEngine{
			Name: detected.Name, Installed: detected.Installed, Path: detected.Path,
			Version: detected.Version, Mode: "系统探测", APIPort: 0,
			Source: "主机探测",
		})
	}
	writeJSON(w, map[string]any{"engines": engines, "serverVersion": version.Tag()})
}

func settingInt(database *db.DB, ctx context.Context, key string, fallback int) int {
	value, err := strconv.Atoi(database.Setting(ctx, key, strconv.Itoa(fallback)))
	if err != nil {
		return fallback
	}
	return value
}

func llamaPlatformKey(key string) string {
	return "runtime.llama_cpp." + stdruntime.GOOS + "." + key
}

func llamaSetting(database *db.DB, ctx context.Context, key, fallback string) string {
	value := strings.TrimSpace(database.Setting(ctx, llamaPlatformKey(key), ""))
	if value == "" {
		value = strings.TrimSpace(database.Setting(ctx, "runtime.llama_cpp."+key, fallback))
	}
	if value == "" {
		return fallback
	}
	return value
}

func llamaSettingInt(database *db.DB, ctx context.Context, key string, fallback int) int {
	value, err := strconv.Atoi(llamaSetting(database, ctx, key, strconv.Itoa(fallback)))
	if err != nil {
		return fallback
	}
	return value
}

func applyLlamaEnvironment(database *db.DB, ctx context.Context) {
	values := map[string]string{
		"MODELDOCK_LLAMA_THREADS":         llamaSetting(database, ctx, "threads", "0"),
		"MODELDOCK_LLAMA_THREADS_BATCH":   llamaSetting(database, ctx, "threads_batch", "0"),
		"MODELDOCK_LLAMA_BATCH_SIZE":      llamaSetting(database, ctx, "batch_size", "2048"),
		"MODELDOCK_LLAMA_UBATCH_SIZE":     llamaSetting(database, ctx, "ubatch_size", "512"),
		"MODELDOCK_LLAMA_PARALLEL":        llamaSetting(database, ctx, "parallel", "-1"),
		"MODELDOCK_LLAMA_CONT_BATCHING":   llamaSetting(database, ctx, "continuous_batching", "true"),
		"MODELDOCK_LLAMA_MMAP":            llamaSetting(database, ctx, "mmap", "true"),
		"MODELDOCK_LLAMA_MLOCK":           llamaSetting(database, ctx, "mlock", "false"),
		"MODELDOCK_LLAMA_NUMA":            llamaSetting(database, ctx, "numa", "none"),
		"MODELDOCK_LLAMA_ROPE_SCALING":    llamaSetting(database, ctx, "rope_scaling", "none"),
		"MODELDOCK_LLAMA_ROPE_SCALE":      llamaSetting(database, ctx, "rope_scale", ""),
		"MODELDOCK_LLAMA_ROPE_FREQ_BASE":  llamaSetting(database, ctx, "rope_freq_base", ""),
		"MODELDOCK_LLAMA_ROPE_FREQ_SCALE": llamaSetting(database, ctx, "rope_freq_scale", ""),
		"MODELDOCK_LLAMA_CACHE_TYPE_K":    llamaSetting(database, ctx, "cache_type_k", "auto"),
		"MODELDOCK_LLAMA_CACHE_TYPE_V":    llamaSetting(database, ctx, "cache_type_v", "auto"),
		"MODELDOCK_LLAMA_SEED":            llamaSetting(database, ctx, "seed", ""),
		"MODELDOCK_LLAMA_THREADS_HTTP":    llamaSetting(database, ctx, "threads_http", "0"),
		"MODELDOCK_LLAMA_KEEP":            llamaSetting(database, ctx, "keep", "0"),
		"MODELDOCK_LLAMA_NO_KV_OFFLOAD":   llamaSetting(database, ctx, "no_kv_offload", "false"),
		"MODELDOCK_LLAMA_SPLIT_MODE":      llamaSetting(database, ctx, "split_mode", "auto"),
		"MODELDOCK_LLAMA_TENSOR_SPLIT":    llamaSetting(database, ctx, "tensor_split", ""),
		"MODELDOCK_LLAMA_MAIN_GPU":        llamaSetting(database, ctx, "main_gpu", "-1"),
	}
	for key, value := range values {
		_ = os.Setenv(key, value)
	}
}

func recommendedLlamaConfig(capability host.Capability) (int, int) {
	memory := capability.MemoryGB
	if memory == 0 {
		return 4096, 99
	}
	contextSize := 4096
	if memory >= 64 {
		contextSize = 16384
	} else if memory >= 32 {
		contextSize = 8192
	}
	return contextSize, 99
}

func discoverTTSEngine() runtimeEngine {
	e := runtimeEngine{Name: "tts", Mode: "中文配音", Source: "未发现", Detail: "推荐使用 Piper 中文音色；系统语音可作为零安装兜底"}
	if stdruntime.GOOS == "darwin" {
		if path, err := exec.LookPath("say"); err == nil {
			return runtimeEngine{Name: "tts", Installed: true, Path: path, Mode: "中文配音", Source: "macOS 系统语音", Detail: "可直接生成中文旁白；更自然的效果可准备 Piper 或 CosyVoice"}
		}
	}
	if stdruntime.GOOS == "windows" {
		if path, err := exec.LookPath("powershell.exe"); err == nil {
			return runtimeEngine{Name: "tts", Installed: true, Path: path, Mode: "中文配音", Source: "Windows 系统语音", Detail: "使用系统已安装的中文语音；可选 Piper 提升一致性"}
		}
	}
	for _, name := range []string{"espeak-ng", "espeak"} {
		if path, err := exec.LookPath(name); err == nil {
			return runtimeEngine{Name: "tts", Installed: true, Path: path, Mode: "中文配音", Source: "Linux 系统语音", Detail: "已发现系统语音；推荐另行准备 Piper 中文音色"}
		}
	}
	return e
}

func discoverFFmpegEngine(configured string) runtimeEngine {
	e := runtimeEngine{Name: "ffmpeg", Mode: "媒体封装", Source: "未发现"}
	candidates := []string{}
	if strings.TrimSpace(configured) != "" {
		candidates = append(candidates, configured)
	}
	for _, name := range []string{"ffmpeg", "/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg", "/usr/bin/ffmpeg"} {
		if filepath.IsAbs(name) {
			candidates = append(candidates, name)
		} else if p, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, p)
		}
	}
	seen := map[string]bool{}
	for _, candidate := range candidates {
		if seen[candidate] {
			continue
		}
		seen[candidate] = true
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		version := ""
		if out, e := bgexec.Command(candidate, "-version").Output(); e == nil {
			lines := strings.SplitN(string(out), "\n", 2)
			version = strings.TrimSpace(lines[0])
		}
		return runtimeEngine{Name: "ffmpeg", Installed: true, Path: candidate, Version: version, Mode: "媒体封装", Source: map[bool]string{true: "已配置", false: "PATH/系统路径"}[strings.TrimSpace(configured) != ""]}
	}
	return e
}

// installFFmpeg uses an already installed system package manager. It never
// downloads an unverified binary into the application directory.
func (s *Server) installFFmpeg(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	var command string
	var args []string
	switch stdruntime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("brew"); err != nil {
			http.Error(w, "未发现 Homebrew，请安装 ffmpeg 后在页面填写可执行文件路径", http.StatusBadRequest)
			return
		}
		command, args = "brew", []string{"install", "ffmpeg"}
	case "windows":
		if _, err := exec.LookPath("winget"); err == nil {
			command, args = "winget", []string{"install", "--id", "Gyan.FFmpeg.Shared", "--exact", "--accept-source-agreements", "--accept-package-agreements"}
		} else if _, err := exec.LookPath("choco"); err == nil {
			command, args = "choco", []string{"install", "ffmpeg", "-y", "--no-progress"}
		} else {
			http.Error(w, "未发现 winget 或 Chocolatey，请安装 ffmpeg 后在页面填写可执行文件路径", http.StatusBadRequest)
			return
		}
	default:
		if _, err := exec.LookPath("apt-get"); err == nil {
			command, args = "apt-get", []string{"update"}
			if os.Geteuid() != 0 {
				if _, sudoErr := exec.LookPath("sudo"); sudoErr != nil {
					http.Error(w, "安装 ffmpeg 需要管理员权限；请安装后在页面填写可执行文件路径", http.StatusBadRequest)
					return
				}
				command, args = "sudo", []string{"-n", "apt-get", "update"}
			}
			if out, err := bgexec.CommandContext(ctx, command, args...).CombinedOutput(); err != nil {
				http.Error(w, fmt.Sprintf("更新软件源失败：%s", strings.TrimSpace(string(out))), http.StatusBadGateway)
				return
			}
			if os.Geteuid() == 0 {
				command, args = "apt-get", []string{"install", "-y", "ffmpeg"}
			} else {
				command, args = "sudo", []string{"-n", "apt-get", "install", "-y", "ffmpeg"}
			}
		} else if _, err := exec.LookPath("dnf"); err == nil {
			command, args = "dnf", []string{"install", "-y", "ffmpeg"}
		} else if _, err := exec.LookPath("pacman"); err == nil {
			command, args = "pacman", []string{"-Sy", "--noconfirm", "ffmpeg"}
		} else {
			http.Error(w, "未发现可用的软件包管理器，请安装 ffmpeg 后在页面填写可执行文件路径", http.StatusBadRequest)
			return
		}
	}
	out, err := bgexec.CommandContext(ctx, command, args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		http.Error(w, "ffmpeg 安装失败："+msg, http.StatusBadGateway)
		return
	}
	engine := discoverFFmpegEngine(s.DB.Setting(ctx, "runtime.ffmpeg.path", ""))
	if !engine.Installed {
		http.Error(w, "安装命令已完成，但暂未找到 ffmpeg，请重新扫描或填写实际路径", http.StatusBadGateway)
		return
	}
	writeJSON(w, engine)
}

func discoverComfyEngine(configured, mode, portText, autoUpdate string) runtimeEngine {
	port := 8188
	if _, err := fmt.Sscanf(portText, "%d", &port); err != nil || port < 1 || port > 65535 {
		port = 8188
	}
	e := runtimeEngine{Name: "comfyui", Mode: mode, APIPort: port, Path: configured, Source: "未发现", Managed: mode == "managed", AutoUpdate: strings.EqualFold(autoUpdate, "true")}
	candidates := []string{}
	if strings.TrimSpace(configured) != "" {
		candidates = append(candidates, configured)
	}
	if root, err := os.UserConfigDir(); err == nil {
		candidates = append(candidates, filepath.Join(root, "ModelDock", "runtimes", "comfyui"))
	}
	if root := runtime.ConfiguredRoot(); root != "" {
		candidates = append(candidates, filepath.Join(root, "comfyui"))
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || !info.IsDir() {
			continue
		}
		main := filepath.Join(candidate, "main.py")
		if _, err = os.Stat(main); err != nil {
			continue
		}
		e.Installed, e.Path, e.Source = true, candidate, "已配置"
		if e.Managed && configured == "" {
			e.Source = "ModelDock 运行时目录"
		}
		e.Healthy = comfyHealth(port)
		e.Detail = "已找到 ComfyUI；" + map[bool]string{true: "服务已连接", false: "服务未启动"}[e.Healthy]
		return e
	}
	if stdruntime.GOOS == "darwin" {
		for _, app := range []string{"/Applications/Comfy Desktop.app", filepath.Join(os.Getenv("HOME"), "Applications", "Comfy Desktop.app")} {
			if info, err := os.Stat(app); err == nil && info.IsDir() {
				e.Installed, e.Path, e.Source = true, app, "Comfy Desktop"
				e.Healthy = comfyHealth(port)
				e.Detail = "已找到 Comfy Desktop；" + map[bool]string{true: "服务已连接", false: "请打开 Comfy Desktop 启动服务"}[e.Healthy]
				return e
			}
		}
	}
	if p, err := exec.LookPath("comfy"); err == nil {
		e.Installed, e.Path, e.Source = true, p, "PATH"
		e.Healthy = comfyHealth(port)
		e.Detail = "已找到命令行入口；" + map[bool]string{true: "服务已连接", false: "服务未启动"}[e.Healthy]
	}
	return e
}

func comfyHealth(port int) bool {
	client := &http.Client{Timeout: 1200 * time.Millisecond}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/system_stats", port))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode/100 == 2
}

func discoverLlamaEngine(configured, root string) runtimeEngine {
	e := runtimeEngine{Name: "llama.cpp", Mode: "cuda", Source: "未发现"}
	candidates := []string{}
	if configured != "" {
		candidates = append(candidates, configured)
	}
	if p, err := os.UserConfigDir(); err == nil {
		candidates = append(candidates, filepath.Join(p, "ModelDock", "runtimes", "llama.cpp"))
	}
	if root != "" {
		candidates = append(candidates, filepath.Join(root, "llama.cpp"))
	}
	for _, name := range []string{"llama-server", "llama-cli", "llama-run"} {
		if p, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, p)
		}
		if stdruntime.GOOS == "windows" {
			if p, err := exec.LookPath(name + ".exe"); err == nil {
				candidates = append(candidates, p)
			}
		}
	}
	for _, candidate := range candidates {
		p := candidate
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			p = filepath.Join(p, "llama-server")
			if stdruntime.GOOS == "windows" {
				p += ".exe"
			}
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			continue
		}
		e.Installed, e.Path, e.Source = true, p, "已配置"
		if strings.HasPrefix(strings.ToLower(filepath.Base(p)), "llama-cli") {
			p = filepath.Join(filepath.Dir(p), strings.Replace(filepath.Base(p), "llama-cli", "llama-server", 1))
			e.Path = p
		}
		e.Version, _ = runtime.ProbeLlamaVersion(context.Background(), p)
		return e
	}
	return e
}

func runtimeDirectoryStatus(root string) map[string]any {
	entries := make([]map[string]any, 0, 4)
	for _, name := range []string{"mlx", "ollama", "llama.cpp", "comfyui"} {
		_, err := os.Stat(filepath.Join(root, name))
		entries = append(entries, map[string]any{"name": name, "installed": err == nil})
	}
	_, err := os.Stat(root)
	return map[string]any{"root": root, "available": err == nil, "runtimes": entries}
}
func (s *Server) localScan(w http.ResponseWriter, r *http.Request) {
	root := s.Downloads.Root
	if v := r.URL.Query().Get("root"); v != "" {
		root = v
	}
	v, e := localmodels.Scan(root)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	writeJSON(w, v)
}
func (s *Server) localScanAll(w http.ResponseWriter, r *http.Request) {
	roots, e := s.DB.StorageRoots(r.Context())
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	all := []localmodels.Candidate{}
	for _, root := range roots {
		if _, statErr := os.Stat(root.Path); statErr != nil {
			root.Available = false
			_ = s.DB.SaveStorageRoot(r.Context(), root)
			continue
		}
		v, scanErr := localmodels.Scan(root.Path)
		if scanErr != nil {
			http.Error(w, scanErr.Error(), 500)
			return
		}
		seen := make([]string, 0, len(v))
		for _, c := range v {
			seen = append(seen, c.Path)
			m0, e0 := s.DB.Model(r.Context(), "local:"+c.Path)
			c.Managed = e0 == nil && m0.Managed
			all = append(all, c)
			m := localmodels.ToManifest(c)
			m.Managed = c.Managed
			m.LocalPath = c.Path
			m.Available = true
			m.SizeBytes = c.Size
			m.LastScanned = time.Now().UTC()
			_ = s.DB.SaveModel(r.Context(), m)
		}
		if e = s.DB.MarkRootModelsUnavailable(r.Context(), root.Path, seen); e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		root.LastScanned = time.Now().UTC()
		root.Available = true
		_ = s.DB.SaveStorageRoot(r.Context(), root)
	}
	writeJSON(w, all)
}

func (s *Server) localUnimport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	var in struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "id or path is required", 400)
		return
	}
	id := in.ID
	if id == "" && in.Path != "" {
		id = "local:" + in.Path
	}
	if id == "" {
		http.Error(w, "id or path is required", 400)
		return
	}
	if e := s.DB.SetModelManaged(r.Context(), id, false); e != nil {
		http.Error(w, e.Error(), 404)
		return
	}
	writeJSON(w, map[string]string{"status": "unmanaged", "id": id})
}
func (s *Server) localImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	var c localmodels.Candidate
	if json.NewDecoder(r.Body).Decode(&c) != nil || c.Path == "" {
		http.Error(w, "path is required", 400)
		return
	}
	m := localmodels.ToManifest(c)
	m.Managed = true
	m.LocalPath = c.Path
	m.Available = true
	m.SizeBytes = c.Size
	m.LastScanned = time.Now().UTC()
	if e := s.DB.SaveModel(r.Context(), m); e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	writeJSON(w, map[string]string{"id": m.ID, "name": m.Name, "status": "imported"})
}
