package runtime

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/modeldock/modeldock/internal/bgexec"
)

var ansiEscape = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
var llamaBuild = regexp.MustCompile(`(?i)\b(?:build[ :]+|version:\s*)b?([0-9]{3,})\b`)
var preTokenizer = regexp.MustCompile(`(?i)unknown pre-tokenizer type:\s*['"]?([a-z0-9_.-]+)`)

func ProbeLlamaVersion(ctx context.Context, server string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := bgexec.CommandContext(ctx, server, "--version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("无法启动 llama-server 验证版本，请检查依赖库和驱动（%w）", err)
	}
	match := llamaBuild.FindStringSubmatch(ansiEscape.ReplaceAllString(string(out), ""))
	if match == nil {
		return "", fmt.Errorf("无法识别 llama-server 构建号")
	}
	return "b" + match[1], nil
}

// Server status polling reads stderr while the process is still writing.
type llamaLog struct {
	mu   sync.Mutex
	data []byte
}

func (l *llamaLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.data = append(l.data, p...)
	if len(l.data) > 65536 {
		l.data = l.data[len(l.data)-65536:]
	}
	return len(p), nil
}
func (l *llamaLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return ansiEscape.ReplaceAllString(string(l.data), "")
}

func loadError(log string, err error) error {
	log = strings.TrimSpace(ansiEscape.ReplaceAllString(log, ""))
	summary := "llama.cpp 加载模型失败，请检查运行时和模型文件。"
	if m := preTokenizer.FindStringSubmatch(log); m != nil {
		summary = fmt.Sprintf("当前 llama.cpp 不支持 %s 分词器，请更新运行时后重试。", m[1])
	}
	return fmt.Errorf("%s\n原始信息：%w\n%s", summary, err, log)
}
