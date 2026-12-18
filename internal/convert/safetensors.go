// Package convert contains optional model format conversion helpers. ModelDock
// does not embed the Python converter because its dependencies and supported
// architectures change with llama.cpp releases. It discovers the converter
// supplied with the user's llama.cpp installation and runs it without a shell.
package convert

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/modeldock/modeldock/internal/bgexec"
)

type Result struct {
	Path      string
	Quant     string
	Converter string
	Quantizer string
	Output    string
}

func ConvertSafeTensors(ctx context.Context, sourceDir, runtimePath, pythonPath, quantization string) (Result, error) {
	if sourceDir == "" {
		return Result{}, errors.New("没有找到 SafeTensors 模型目录")
	}
	if st, err := os.Stat(sourceDir); err != nil || !st.IsDir() {
		return Result{}, fmt.Errorf("SafeTensors 模型目录不存在：%s", sourceDir)
	}
	script, err := findConverter(runtimePath)
	if err != nil {
		return Result{}, err
	}
	python, prefix, err := findPython(pythonPath)
	if err != nil {
		return Result{}, err
	}
	quant := strings.ToLower(strings.TrimSpace(quantization))
	if quant == "" {
		quant = "f16"
	}
	if !isQuantization(quant) {
		return Result{}, fmt.Errorf("不支持的 GGUF 量化参数：%s", quantization)
	}
	outputDir := filepath.Join(sourceDir, "converted", "gguf")
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return Result{}, fmt.Errorf("创建转换目录失败：%w", err)
	}
	base := filepath.Base(filepath.Clean(sourceDir))
	f16Path := filepath.Join(outputDir, base+"-F16.gguf")
	args := append(prefix, script, sourceDir, "--outfile", f16Path, "--outtype", outType(quant))
	if err := run(ctx, python, args...); err != nil {
		return Result{}, fmt.Errorf("SafeTensors 转 GGUF 失败：%w", err)
	}
	result := Result{Path: f16Path, Quant: strings.ToUpper(quant), Converter: script, Output: f16Path}
	if quant == "f16" || quant == "bf16" {
		return result, nil
	}
	quantizer, err := findQuantizer(runtimePath)
	if err != nil {
		return Result{}, err
	}
	finalPath := filepath.Join(outputDir, base+"-"+strings.ToUpper(quant)+".gguf")
	if err := run(ctx, quantizer, f16Path, finalPath, strings.ToUpper(quant)); err != nil {
		return Result{}, fmt.Errorf("GGUF 量化失败：%w", err)
	}
	_ = os.Remove(f16Path)
	result.Path, result.Output, result.Quant, result.Quantizer = finalPath, finalPath, strings.ToUpper(quant), quantizer
	return result, nil
}

func run(ctx context.Context, program string, args ...string) error {
	cmd := bgexec.CommandContext(ctx, program, args...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" && len(text) > 1800 {
			text = text[len(text)-1800:]
		}
		if text == "" {
			return err
		}
		return fmt.Errorf("%w：%s", err, text)
	}
	return nil
}

func findConverter(runtimePath string) (string, error) {
	for _, dir := range searchDirs(runtimePath) {
		for _, name := range []string{"convert_hf_to_gguf.py", "convert_hf_to_gguf_update.py"} {
			candidate := filepath.Join(dir, name)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
		}
	}
	return "", errors.New("未找到 llama.cpp 的 SafeTensors 转 GGUF 脚本，请在运行时设置中配置包含 convert_hf_to_gguf.py 的 llama.cpp 目录")
}

func findQuantizer(runtimePath string) (string, error) {
	for _, dir := range searchDirs(runtimePath) {
		for _, name := range []string{"llama-quantize", "llama-quantize.exe"} {
			candidate := filepath.Join(dir, name)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
		}
	}
	for _, name := range []string{"llama-quantize", "llama-quantize.exe"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errors.New("未找到 llama-quantize，无法生成 Q4/Q5/Q8 等量化 GGUF；先配置完整的 llama.cpp 发布包")
}

func findPython(configured string) (string, []string, error) {
	candidates := []string{}
	if configured != "" {
		candidates = append(candidates, configured)
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates, "python", "py")
	} else {
		candidates = append(candidates, "python3", "python")
	}
	for _, candidate := range candidates {
		if p, err := exec.LookPath(candidate); err == nil {
			if filepath.Base(p) == "py" {
				return p, []string{"-3"}, nil
			}
			return p, nil, nil
		}
	}
	return "", nil, errors.New("未找到 Python 运行时；SafeTensors 转 GGUF 需要 llama.cpp 官方转换脚本和 Python")
}

func searchDirs(runtimePath string) []string {
	seen := map[string]bool{}
	result := []string{}
	add := func(path string) {
		if path == "" {
			return
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			path = filepath.Dir(path)
		}
		path, _ = filepath.Abs(path)
		if !seen[path] {
			seen[path] = true
			result = append(result, path)
		}
	}
	add(runtimePath)
	if runtimePath != "" {
		add(filepath.Dir(runtimePath))
	}
	if configured := os.Getenv("MODELDOCK_LLAMA_CPP_PATH"); configured != "" {
		add(configured)
	}
	if p, err := exec.LookPath("llama-server"); err == nil {
		add(p)
	}
	if p, err := exec.LookPath("llama-cli"); err == nil {
		add(p)
	}
	return result
}

func isQuantization(value string) bool {
	switch strings.ToLower(value) {
	case "f16", "bf16", "q8_0", "q6_k", "q5_k_m", "q5_k_s", "q4_k_m", "q4_k_s", "q3_k_m", "q2_k":
		return true
	default:
		return false
	}
}

func outType(quant string) string {
	if quant == "bf16" {
		return "bf16"
	}
	return "f16"
}
