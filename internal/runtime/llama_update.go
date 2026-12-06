package runtime

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"time"
)

type LlamaRelease struct {
	Tag   string
	Asset string
	Path  string
}

type releaseAsset struct{ Name, URL, SHA256 string }

func UpdateLlamaServer(ctx context.Context) (LlamaRelease, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://github.com/ggml-org/llama.cpp/releases/latest", nil)
	if err != nil {
		return LlamaRelease{}, err
	}
	request.Header.Set("User-Agent", "ModelDock/1.0")
	response, err := client.Do(request)
	if err != nil {
		return LlamaRelease{}, fmt.Errorf("读取 llama.cpp Release 失败: %w", err)
	}
	response.Body.Close()
	if response.Request == nil || response.Request.URL == nil {
		return LlamaRelease{}, fmt.Errorf("无法确定 llama.cpp Release 版本")
	}
	tag := filepath.Base(response.Request.URL.Path)
	assets, err := releaseAssets(ctx, client, tag)
	if err != nil {
		return LlamaRelease{}, err
	}
	asset, err := chooseAsset(assets)
	if err != nil {
		return LlamaRelease{}, err
	}
	archive, err := downloadRelease(ctx, client, asset)
	if err != nil {
		return LlamaRelease{}, err
	}
	defer os.Remove(archive)
	root := ConfiguredRoot()
	if root == "" {
		root, _ = os.UserConfigDir()
		root = filepath.Join(root, "ModelDock", "runtimes")
	}
	installDir := filepath.Join(root, "llama.cpp", tag)
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		return LlamaRelease{}, err
	}
	if err := extractArchive(archive, installDir); err != nil {
		return LlamaRelease{}, err
	}
	server := findServer(installDir)
	if server == "" {
		return LlamaRelease{}, fmt.Errorf("Release %s 中没有找到 llama-server 可执行文件", tag)
	}
	return LlamaRelease{Tag: tag, Asset: asset.Name, Path: server}, nil
}

func releaseAssets(ctx context.Context, client *http.Client, tag string) ([]releaseAsset, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://github.com/ggml-org/llama.cpp/releases/expanded_assets/"+tag, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "ModelDock/1.0")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 8*1024*1024))
	if err != nil || response.StatusCode/100 != 2 {
		return nil, fmt.Errorf("读取 llama.cpp Release 资产失败: %s", response.Status)
	}
	text := string(body)
	var assets []releaseAsset
	for _, block := range strings.Split(text, "<li ") {
		start := strings.Index(block, "releases/download/")
		if start < 0 {
			continue
		}
		rest := block[start+len("releases/download/"):]
		end := strings.IndexAny(rest, "\"'")
		if end < 0 {
			continue
		}
		path := rest[:end]
		parts := strings.Split(path, "/")
		if len(parts) < 2 {
			continue
		}
		name := parts[len(parts)-1]
		checksum := ""
		if index := strings.Index(block, "sha256:"); index >= 0 {
			checksum = strings.TrimSpace(strings.Split(strings.TrimSpace(block[index+len("sha256:"):]), "<")[0])
		}
		assets = append(assets, releaseAsset{Name: name, URL: "https://github.com/ggml-org/llama.cpp/releases/download/" + path, SHA256: checksum})
	}
	return assets, nil
}

func chooseAsset(assets []releaseAsset) (releaseAsset, error) {
	for _, asset := range assets {
		name := strings.ToLower(asset.Name)
		if strings.Contains(name, "source") || !(strings.HasSuffix(name, ".zip") || strings.HasSuffix(name, ".tar.gz")) {
			continue
		}
		if stdruntime.GOOS == "darwin" && (strings.Contains(name, "macos") || strings.Contains(name, "darwin")) && ((stdruntime.GOARCH == "arm64" && strings.Contains(name, "arm64")) || (stdruntime.GOARCH == "amd64" && (strings.Contains(name, "x64") || strings.Contains(name, "x86_64")))) {
			return asset, nil
		}
		if stdruntime.GOOS == "windows" && strings.Contains(name, "win") && ((stdruntime.GOARCH == "amd64" && (strings.Contains(name, "x64") || strings.Contains(name, "amd64"))) || (stdruntime.GOARCH == "arm64" && strings.Contains(name, "arm64"))) {
			return asset, nil
		}
		if stdruntime.GOOS == "linux" && strings.Contains(name, "linux") && ((stdruntime.GOARCH == "amd64" && (strings.Contains(name, "x64") || strings.Contains(name, "x86_64"))) || (stdruntime.GOARCH == "arm64" && strings.Contains(name, "arm64"))) {
			return asset, nil
		}
	}
	return releaseAsset{}, fmt.Errorf("官方 Release 没有匹配当前平台 %s/%s 的 llama-server 构建包", stdruntime.GOOS, stdruntime.GOARCH)
}

func downloadRelease(ctx context.Context, client *http.Client, asset releaseAsset) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "ModelDock/1.0")
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		return "", fmt.Errorf("下载 Release 失败: %s", response.Status)
	}
	suffix := ".tar.gz"
	if strings.HasSuffix(strings.ToLower(asset.Name), ".zip") {
		suffix = ".zip"
	}
	file, err := os.CreateTemp("", "modeldock-llama-*"+suffix)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err = io.Copy(io.MultiWriter(file, hash), response.Body); err != nil {
		return "", err
	}
	if asset.SHA256 != "" && !strings.EqualFold(asset.SHA256, hex.EncodeToString(hash.Sum(nil))) {
		return "", fmt.Errorf("Release SHA-256 校验失败")
	}
	return file.Name(), nil
}

func extractArchive(archive, target string) error {
	if strings.HasSuffix(strings.ToLower(archive), ".zip") {
		return extractZip(archive, target)
	}
	return extractTarGz(archive, target)
}

func extractZip(path, target string) error {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer reader.Close()
	for _, item := range reader.File {
		if err := extractEntry(item.Name, item.FileInfo().IsDir(), func() (io.ReadCloser, error) { return item.Open() }, target); err != nil {
			return err
		}
	}
	return nil
}

func extractTarGz(path, target string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gz.Close()
	archive := tar.NewReader(gz)
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := header.Name
		if err := extractEntry(name, header.FileInfo().IsDir(), func() (io.ReadCloser, error) { return io.NopCloser(archive), nil }, target); err != nil {
			return err
		}
	}
	return nil
}

func extractEntry(name string, dir bool, open func() (io.ReadCloser, error), target string) error {
	clean := filepath.Clean(name)
	if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("Release 包含非法路径")
	}
	destination := filepath.Join(target, clean)
	if dir {
		return os.MkdirAll(destination, 0o755)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	reader, err := open()
	if err != nil {
		return err
	}
	defer reader.Close()
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	defer output.Close()
	_, err = io.Copy(output, reader)
	return err
}

func findServer(root string) string {
	var result string
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() && (info.Name() == "llama-server" || info.Name() == "llama-server.exe") && result == "" {
			result = path
		}
		return nil
	})
	return result
}
