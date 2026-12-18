package runtime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/modeldock/modeldock/internal/bgexec"
)

// PrepareVideoAudio removes the model's uncontrolled audio and, when a scene
// contains a 旁白 field, replaces it with a Chinese system TTS track.
func PrepareVideoAudio(ctx context.Context, videoPath, prompt string) (string, error) {
	if strings.TrimSpace(videoPath) == "" {
		return videoPath, nil
	}
	ffmpeg, err := findFFmpeg()
	if err != nil {
		return videoPath, err
	}
	narration := extractNarration(prompt)
	tempVideo := videoPath + ".audio.tmp.mp4"
	defer os.Remove(tempVideo)
	if narration == "" {
		if err := run(ctx, ffmpeg, "-y", "-i", videoPath, "-f", "lavfi", "-i", "anullsrc=channel_layout=stereo:sample_rate=48000", "-map", "0:v:0", "-map", "1:a:0", "-c:v", "copy", "-c:a", "aac", "-shortest", tempVideo); err != nil {
			return videoPath, fmt.Errorf("移除模型原生音频失败：%w", err)
		}
	} else {
		audioPath := videoPath + ".tts.aiff"
		defer os.Remove(audioPath)
		if err := synthesizeChinese(ctx, narration, audioPath); err != nil {
			// Never reintroduce the model's possibly English track when TTS is
			// unavailable. Fall back to a silent video and report the reason.
			if muteErr := run(ctx, ffmpeg, "-y", "-i", videoPath, "-f", "lavfi", "-i", "anullsrc=channel_layout=stereo:sample_rate=48000", "-map", "0:v:0", "-map", "1:a:0", "-c:v", "copy", "-c:a", "aac", "-shortest", tempVideo); muteErr != nil {
				return videoPath, fmt.Errorf("中文配音失败且无法静音：%w", muteErr)
			}
			if err := os.Rename(tempVideo, videoPath); err != nil {
				return videoPath, err
			}
			return videoPath, fmt.Errorf("中文配音不可用，已生成静音视频：%w", err)
		}
		if err := run(ctx, ffmpeg, "-y", "-i", videoPath, "-i", audioPath, "-map", "0:v:0", "-map", "1:a:0", "-c:v", "copy", "-c:a", "aac", "-shortest", tempVideo); err != nil {
			return videoPath, fmt.Errorf("合并中文配音失败：%w", err)
		}
	}
	if err := os.Rename(tempVideo, videoPath); err != nil {
		return videoPath, err
	}
	return videoPath, nil
}

func synthesizeChinese(ctx context.Context, text, output string) error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("当前系统没有内置中文 TTS 适配器")
	}
	say, err := exec.LookPath("say")
	if err != nil {
		return err
	}
	voice := "Ting-Ting"
	if _, err := bgexec.CommandContext(ctx, say, "-v", voice, "-o", output, text).CombinedOutput(); err != nil {
		return fmt.Errorf("系统中文语音不可用：%w", err)
	}
	return nil
}

func findFFmpeg() (string, error) {
	for _, candidate := range []string{"ffmpeg", "/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg", "/usr/bin/ffmpeg"} {
		if filepath.IsAbs(candidate) {
			if _, err := os.Stat(candidate); err == nil {
				return candidate, nil
			}
		} else if found, err := exec.LookPath(candidate); err == nil {
			return found, nil
		}
	}
	return "", fmt.Errorf("未找到 ffmpeg")
}

var narrationPattern = regexp.MustCompile(`旁白(?:（[^）]*）)?\s*[：:]\s*([^\n]+)`)

func extractNarration(prompt string) string {
	matches := narrationPattern.FindAllStringSubmatch(prompt, -1)
	parts := make([]string, 0, len(matches))
	for _, match := range matches {
		if len(match) > 1 {
			text := strings.TrimSpace(match[1])
			text = strings.Trim(text, "* ")
			if text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, " ")
}

func run(ctx context.Context, command string, args ...string) error {
	if output, err := bgexec.CommandContext(ctx, command, args...).CombinedOutput(); err != nil {
		detail := strings.TrimSpace(string(output))
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("%s", detail)
	}
	return nil
}
