package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modeldock/modeldock/internal/bgexec"
	"github.com/modeldock/modeldock/internal/model"
)

const llamaServerIdleTimeout = 10 * time.Minute

var llamaServer = struct {
	sync.Mutex
	cmd      *exec.Cmd
	done     chan struct{}
	baseURL  string
	modelID  string
	key      string
	stderr   *bytes.Buffer
	lastUsed time.Time
	idle     *time.Timer
}{}

func llamaCPPGenerate(ctx context.Context, m model.Manifest, input Input) (string, error) {
	server, err := llamaServerPath(os.Getenv("MODELDOCK_LLAMA_CPP_PATH"))
	if err != nil {
		return "", err
	}
	modelPath, err := ggufPath(m)
	if err != nil {
		return "", err
	}
	ctxSize := envInt("MODELDOCK_LLAMA_CTX_SIZE", 4096)
	mmproj := mmprojPath(m)
	// Chat templates and tool schemas add tokens that are not present in the
	// plain message text. Keep a safety margin so the server does not reject a
	// request that lands exactly on a context boundary.
	neededContext := estimateInputTokens(input.Messages) + estimateRawTokens(input.Tools) + envInt("MODELDOCK_LLAMA_MAX_TOKENS", 2048) + 4096
	if neededContext > ctxSize {
		ctxSize = nextContextSize(neededContext)
	}
	key := modelPath + "\x00" + server + "\x00" + os.Getenv("MODELDOCK_LLAMA_CPP_MODE") + "\x00" + strconv.Itoa(ctxSize)
	key += "\x00" + mmproj + "\x00" + os.Getenv("MODELDOCK_LLAMA_API_KEY") + "\x00" + llamaServerOptionsKey()
	llamaServer.Lock()
	defer llamaServer.Unlock()
	if llamaServer.key != key || llamaServer.done == nil || processStopped(llamaServer.done) {
		stopLlamaServerLocked()
		if err = startLlamaServerLocked(ctx, key, server, modelPath, mmproj, ctxSize); err != nil {
			stopLlamaServerLocked()
			return "", err
		}
	}
	baseURL := llamaServer.baseURL
	client := &http.Client{Timeout: 0}
	if err = waitForLlamaServer(ctx, client, baseURL, llamaServer.done, func() error { return nil }, llamaServer.stderr); err != nil {
		stderrText := ""
		if llamaServer.stderr != nil {
			stderrText = strings.TrimSpace(llamaServer.stderr.String())
		}
		stopLlamaServerLocked()
		if strings.Contains(strings.ToLower(stderrText), "unknown pre-tokenizer type") {
			return "", fmt.Errorf("当前 llama.cpp 版本不支持该模型的 qwen4 tokenizer，请在“运行时设置”中更新 llama.cpp 后重试。原始信息：%s", stderrText)
		}
		return "", err
	}
	messages := input.Messages
	if len(messages) == 0 {
		messages = []Message{{Role: "user", Content: input.Prompt}}
	}
	// Qwen4 may spend the whole output budget in reasoning_content when
	// thinking is enabled. ModelDock displays the final answer in the chat
	// area, so disable template thinking by default and keep the Agent steps
	// as the visible execution process.
	requestPayload := map[string]any{
		"model":       "local-model",
		"messages":    messages,
		"stream":      false,
		"max_tokens":  envInt("MODELDOCK_LLAMA_MAX_TOKENS", 2048),
		"temperature": 0.7,
		"chat_template_kwargs": map[string]any{
			"enable_thinking": false,
		},
	}
	if len(input.Tools) > 0 {
		var tools any
		if json.Unmarshal(input.Tools, &tools) == nil {
			requestPayload["tools"] = tools
		}
	}
	payload, err := json.Marshal(requestPayload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		stopLlamaServerLocked()
		return "", fmt.Errorf("llama-server request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		stopLlamaServerLocked()
		return "", fmt.Errorf("llama-server returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var result struct {
		Choices []struct {
			Message struct {
				Role      string `json:"role"`
				Content   string `json:"content"`
				ToolCalls []struct {
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err = json.NewDecoder(resp.Body).Decode(&result); err != nil {
		stopLlamaServerLocked()
		return "", fmt.Errorf("decode llama-server response: %w", err)
	}
	if len(result.Choices) == 0 {
		stopLlamaServerLocked()
		return "", errors.New("llama-server returned no response choices")
	}
	scheduleLlamaServerStopLocked()
	message := result.Choices[0].Message
	if len(message.ToolCalls) > 0 {
		var out strings.Builder
		for _, call := range message.ToolCalls {
			var args map[string]any
			_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
			out.WriteString("<tool_call><function=")
			out.WriteString(call.Function.Name)
			out.WriteString(">")
			for name, value := range args {
				encoded, _ := json.Marshal(value)
				out.WriteString("<parameter=")
				out.WriteString(name)
				out.WriteString(">")
				out.Write(encoded)
				out.WriteString("</parameter>")
			}
			out.WriteString("</function></tool_call>")
		}
		return out.String(), nil
	}
	return message.Content, nil
}

// StartLlamaServer starts a managed native llama-server instance for direct
// OpenAI-compatible clients. It does not send a completion request.
func StartLlamaServer(ctx context.Context, m model.Manifest) (string, error) {
	server, err := llamaServerPath(os.Getenv("MODELDOCK_LLAMA_CPP_PATH"))
	if err != nil {
		return "", err
	}
	modelPath, err := ggufPath(m)
	if err != nil {
		return "", err
	}
	ctxSize := envInt("MODELDOCK_LLAMA_CTX_SIZE", 4096)
	mmproj := mmprojPath(m)
	key := modelPath + "\x00" + server + "\x00" + os.Getenv("MODELDOCK_LLAMA_CPP_MODE") + "\x00" + strconv.Itoa(ctxSize)
	key += "\x00" + mmproj + "\x00" + os.Getenv("MODELDOCK_LLAMA_API_KEY") + "\x00" + llamaServerOptionsKey()
	llamaServer.Lock()
	defer llamaServer.Unlock()
	if llamaServer.key == key && llamaServer.done != nil && !processStopped(llamaServer.done) {
		return llamaServer.baseURL, nil
	}
	stopLlamaServerLocked()
	if err = startLlamaServerLocked(ctx, key, server, modelPath, mmproj, ctxSize); err != nil {
		stopLlamaServerLocked()
		return "", err
	}
	llamaServer.modelID = m.ID
	return llamaServer.baseURL, nil
}

func StopLlamaServer() { llamaServer.Lock(); defer llamaServer.Unlock(); stopLlamaServerLocked() }

func LlamaServerStatus() (string, bool, string, string) {
	llamaServer.Lock()
	defer llamaServer.Unlock()
	if llamaServer.done == nil || processStopped(llamaServer.done) {
		return "", false, "", ""
	}
	log := ""
	if llamaServer.stderr != nil {
		log = llamaServer.stderr.String()
	}
	return llamaServer.baseURL, true, log, llamaServer.modelID
}

func startLlamaServerLocked(ctx context.Context, key, server, modelPath, mmproj string, ctxSize int) error {
	var err error
	port := envInt("MODELDOCK_LLAMA_CPP_PORT", 0)
	if port == 0 {
		var err error
		port, err = freeTCPPort()
		if err != nil {
			return fmt.Errorf("allocate llama.cpp port: %w", err)
		}
	}
	if ctxSize < 512 {
		ctxSize = 512
	}
	args := []string{"--model", modelPath, "--host", "127.0.0.1", "--port", strconv.Itoa(port), "--ctx-size", strconv.Itoa(ctxSize), "--jinja", "--metrics"}
	appendPositive := func(flag, env string) {
		if value := envInt(env, 0); value > 0 {
			args = append(args, flag, strconv.Itoa(value))
		}
	}
	appendPositive("--threads", "MODELDOCK_LLAMA_THREADS")
	appendPositive("--threads-batch", "MODELDOCK_LLAMA_THREADS_BATCH")
	appendPositive("--batch-size", "MODELDOCK_LLAMA_BATCH_SIZE")
	appendPositive("--ubatch-size", "MODELDOCK_LLAMA_UBATCH_SIZE")
	appendPositive("--parallel", "MODELDOCK_LLAMA_PARALLEL")
	appendPositive("--threads-http", "MODELDOCK_LLAMA_THREADS_HTTP")
	appendPositive("--keep", "MODELDOCK_LLAMA_KEEP")
	if strings.EqualFold(os.Getenv("MODELDOCK_LLAMA_CONT_BATCHING"), "true") || os.Getenv("MODELDOCK_LLAMA_CONT_BATCHING") == "1" {
		args = append(args, "--cont-batching")
	}
	if strings.EqualFold(os.Getenv("MODELDOCK_LLAMA_MMAP"), "false") || os.Getenv("MODELDOCK_LLAMA_MMAP") == "0" {
		args = append(args, "--no-mmap")
	}
	if strings.EqualFold(os.Getenv("MODELDOCK_LLAMA_MLOCK"), "true") || os.Getenv("MODELDOCK_LLAMA_MLOCK") == "1" {
		args = append(args, "--mlock")
	}
	if strings.EqualFold(os.Getenv("MODELDOCK_LLAMA_NO_KV_OFFLOAD"), "true") || os.Getenv("MODELDOCK_LLAMA_NO_KV_OFFLOAD") == "1" {
		args = append(args, "--no-kv-offload")
	}
	if split := strings.TrimSpace(os.Getenv("MODELDOCK_LLAMA_SPLIT_MODE")); split != "" && split != "auto" {
		args = append(args, "--split-mode", split)
	}
	if split := strings.TrimSpace(os.Getenv("MODELDOCK_LLAMA_TENSOR_SPLIT")); split != "" {
		args = append(args, "--tensor-split", split)
	}
	if gpu := envInt("MODELDOCK_LLAMA_MAIN_GPU", -1); gpu >= 0 {
		args = append(args, "--main-gpu", strconv.Itoa(gpu))
	}
	if numa := strings.TrimSpace(os.Getenv("MODELDOCK_LLAMA_NUMA")); numa != "" && numa != "none" {
		args = append(args, "--numa", numa)
	}
	if scaling := strings.TrimSpace(os.Getenv("MODELDOCK_LLAMA_ROPE_SCALING")); scaling != "" && scaling != "none" {
		args = append(args, "--rope-scaling", scaling)
	}
	if value := strings.TrimSpace(os.Getenv("MODELDOCK_LLAMA_ROPE_SCALE")); value != "" {
		args = append(args, "--rope-scale", value)
	}
	if value := strings.TrimSpace(os.Getenv("MODELDOCK_LLAMA_ROPE_FREQ_BASE")); value != "" {
		args = append(args, "--rope-freq-base", value)
	}
	if value := strings.TrimSpace(os.Getenv("MODELDOCK_LLAMA_ROPE_FREQ_SCALE")); value != "" {
		args = append(args, "--rope-freq-scale", value)
	}
	if value := strings.TrimSpace(os.Getenv("MODELDOCK_LLAMA_CACHE_TYPE_K")); value != "" && value != "auto" {
		args = append(args, "--cache-type-k", value)
	}
	if value := strings.TrimSpace(os.Getenv("MODELDOCK_LLAMA_CACHE_TYPE_V")); value != "" && value != "auto" {
		args = append(args, "--cache-type-v", value)
	}
	if value := strings.TrimSpace(os.Getenv("MODELDOCK_LLAMA_SEED")); value != "" {
		args = append(args, "--seed", value)
	}
	if mmproj != "" {
		args = append(args, "--mmproj", mmproj)
	}
	if key := strings.TrimSpace(os.Getenv("MODELDOCK_LLAMA_API_KEY")); key != "" {
		args = append(args, "--api-key", key)
	}
	if strings.EqualFold(os.Getenv("MODELDOCK_LLAMA_FLASH_ATTN"), "true") || os.Getenv("MODELDOCK_LLAMA_FLASH_ATTN") == "1" {
		args = append(args, "--flash-attn", "on")
	}
	if strings.EqualFold(os.Getenv("MODELDOCK_LLAMA_CPP_MODE"), "cpu") {
		args = append(args, "--n-gpu-layers", "0")
	} else {
		layers := envInt("MODELDOCK_LLAMA_GPU_LAYERS", 99)
		args = append(args, "--n-gpu-layers", strconv.Itoa(layers))
	}
	cmd := bgexec.Command(server, args...)
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("start llama-server: %w", err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() { waitErr = cmd.Wait(); close(done) }()
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: 0}
	if err = waitForLlamaServer(ctx, client, baseURL, done, func() error { return waitErr }, stderr); err != nil {
		_ = cmd.Process.Kill()
		<-done
		if strings.Contains(strings.ToLower(stderr.String()), "unknown pre-tokenizer type") {
			return fmt.Errorf("当前 llama.cpp 版本不支持该模型的 qwen4 tokenizer，请在“运行时设置”中更新 llama.cpp 后重试。原始信息：%s", strings.TrimSpace(stderr.String()))
		}
		return err
	}
	llamaServer.cmd, llamaServer.done, llamaServer.baseURL = cmd, done, baseURL
	llamaServer.modelID = key
	llamaServer.key, llamaServer.stderr = key, stderr
	return nil
}

// LlamaServerMetrics reads the native Prometheus metrics exposed by llama-server.
func LlamaServerMetrics(ctx context.Context) (string, error) {
	llamaServer.Lock()
	baseURL, running := llamaServer.baseURL, llamaServer.done != nil && !processStopped(llamaServer.done)
	llamaServer.Unlock()
	if !running || baseURL == "" {
		return "", fmt.Errorf("llama-server 未运行")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/metrics", nil)
	if err != nil {
		return "", err
	}
	response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		return "", fmt.Errorf("llama-server metrics 返回 %s", response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 256*1024))
	return string(body), err
}

func llamaServerOptionsKey() string {
	keys := []string{"MODELDOCK_LLAMA_THREADS", "MODELDOCK_LLAMA_THREADS_BATCH", "MODELDOCK_LLAMA_BATCH_SIZE", "MODELDOCK_LLAMA_UBATCH_SIZE", "MODELDOCK_LLAMA_PARALLEL", "MODELDOCK_LLAMA_THREADS_HTTP", "MODELDOCK_LLAMA_KEEP", "MODELDOCK_LLAMA_CONT_BATCHING", "MODELDOCK_LLAMA_MMAP", "MODELDOCK_LLAMA_MLOCK", "MODELDOCK_LLAMA_NO_KV_OFFLOAD", "MODELDOCK_LLAMA_SPLIT_MODE", "MODELDOCK_LLAMA_TENSOR_SPLIT", "MODELDOCK_LLAMA_MAIN_GPU", "MODELDOCK_LLAMA_NUMA", "MODELDOCK_LLAMA_ROPE_SCALING", "MODELDOCK_LLAMA_ROPE_SCALE", "MODELDOCK_LLAMA_ROPE_FREQ_BASE", "MODELDOCK_LLAMA_ROPE_FREQ_SCALE", "MODELDOCK_LLAMA_CACHE_TYPE_K", "MODELDOCK_LLAMA_CACHE_TYPE_V", "MODELDOCK_LLAMA_SEED"}
	values := make([]string, 0, len(keys))
	for _, key := range keys {
		values = append(values, os.Getenv(key))
	}
	return strings.Join(values, "\x00")
}

func estimateInputTokens(messages []Message) int {
	total := 0
	for _, message := range messages {
		total += len([]rune(message.Content)) / 4
	}
	if total < 1 {
		return 1
	}
	return total
}

func estimateRawTokens(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	return len(raw) / 4
}

func nextContextSize(required int) int {
	size := 4096
	for size < required && size < 131072 {
		size *= 2
	}
	return size
}

func envInt(name string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func processStopped(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func scheduleLlamaServerStopLocked() {
	llamaServer.lastUsed = time.Now()
	if llamaServer.idle != nil {
		llamaServer.idle.Stop()
	}
	key := llamaServer.key
	llamaServer.idle = time.AfterFunc(llamaServerIdleTimeout, func() {
		llamaServer.Lock()
		defer llamaServer.Unlock()
		if llamaServer.key == key && time.Since(llamaServer.lastUsed) >= llamaServerIdleTimeout {
			stopLlamaServerLocked()
		}
	})
}

func stopLlamaServerLocked() {
	if llamaServer.idle != nil {
		llamaServer.idle.Stop()
		llamaServer.idle = nil
	}
	if llamaServer.cmd != nil && llamaServer.cmd.Process != nil && llamaServer.done != nil && !processStopped(llamaServer.done) {
		_ = llamaServer.cmd.Process.Kill()
		<-llamaServer.done
	}
	llamaServer.cmd, llamaServer.done = nil, nil
	llamaServer.baseURL, llamaServer.key, llamaServer.stderr, llamaServer.modelID = "", "", nil, ""
}

func StopLlamaCPP() {
	llamaServer.Lock()
	defer llamaServer.Unlock()
	stopLlamaServerLocked()
}

func waitForLlamaServer(ctx context.Context, client *http.Client, baseURL string, done <-chan struct{}, waitErr func() error, stderr *bytes.Buffer) error {
	timer := time.NewTimer(3 * time.Minute)
	defer timer.Stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			err := waitErr()
			if err == nil {
				err = errors.New("llama-server exited before becoming ready")
			}
			return fmt.Errorf("llama-server stopped during model loading: %w: %s", err, strings.TrimSpace(stderr.String()))
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errors.New("llama-server did not finish loading the model within 3 minutes")
		case <-ticker.C:
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/health", nil)
			if err != nil {
				return err
			}
			resp, err := client.Do(req)
			if err != nil {
				continue
			}
			resp.Body.Close()
			if resp.StatusCode/100 == 2 {
				return nil
			}
		}
	}
}

func llamaServerPath(configured string) (string, error) {
	if configured == "" {
		return "", errors.New("未找到 llama-server 路径，请在运行时设置中配置 llama-server.exe")
	}
	p := filepath.Clean(configured)
	if info, err := os.Stat(p); err == nil && info.IsDir() {
		p = filepath.Join(p, llamaServerName())
	} else if strings.Contains(strings.ToLower(filepath.Base(p)), "llama-cli") {
		p = filepath.Join(filepath.Dir(p), llamaServerName())
	}
	if info, err := os.Stat(p); err != nil || info.IsDir() {
		return "", fmt.Errorf("找不到 llama-server 可执行文件：%s", p)
	}
	return p, nil
}

func llamaServerName() string {
	if runtime.GOOS == "windows" {
		return "llama-server.exe"
	}
	return "llama-server"
}

func freeTCPPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}
