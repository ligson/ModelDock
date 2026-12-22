package runtime

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	stdruntime "runtime"
	"strconv"
	"strings"
	"time"

	"github.com/modeldock/modeldock/internal/host"
)

type LlamaRelease struct {
	Version string
	Tag     string
	Asset   string
	Path    string
}

type releaseAsset struct{ Name, URL, SHA256 string }

const releaseBase = "https://github.com/ggml-org/llama.cpp/releases/download/"

func releaseData(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("读取 llama.cpp 发布信息失败 %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

func officialBuild(ctx context.Context, client *http.Client) (string, []releaseAsset, error) {
	endpoint := "https://api.github.com/repos/ggml-org/llama.cpp/releases/"
	target := "latest"
	for range 2 {
		body, err := releaseData(ctx, client, endpoint+target)
		if err != nil {
			return "", nil, err
		}
		var release struct {
			Tag    string `json:"tag_name"`
			Assets []struct{ Name, Digest string }
		}
		if err = json.Unmarshal(body, &release); err != nil {
			return "", nil, err
		}
		if !regexp.MustCompile(`^(b[0-9]+|v[0-9]+\.[0-9]+\.[0-9]+)$`).MatchString(release.Tag) {
			return "", nil, fmt.Errorf("无法确认官方版本号")
		}
		assets := []releaseAsset{}
		pointer := false
		for _, a := range release.Assets {
			if a.Name == "nightly-tag.txt" {
				pointer = true
			}
			if strings.HasPrefix(a.Digest, "sha256:") && len(a.Digest) == 71 {
				assets = append(assets, releaseAsset{a.Name, releaseBase + release.Tag + "/" + a.Name, a.Digest[7:]})
			}
		}
		if !pointer {
			return release.Tag, assets, nil
		}
		tag, err := releaseData(ctx, client, releaseBase+release.Tag+"/nightly-tag.txt")
		if err != nil {
			return "", nil, err
		}
		build := strings.TrimSpace(string(tag))
		if !regexp.MustCompile(`^b[0-9]+$`).MatchString(build) {
			return "", nil, fmt.Errorf("官方构建编号无效")
		}
		target = "tags/" + build
	}
	return "", nil, fmt.Errorf("未找到正式版对应的构建")
}

func cudaLevel(v string) int {
	major, minor, ok := strings.Cut(v, ".")
	a, e := strconv.Atoi(major)
	b, f := strconv.Atoi(minor)
	if !ok || e != nil || f != nil {
		return 0
	}
	return a*1000 + b
}

func choosePackages(assets []releaseAsset, platform, arch, cuda string, vulkan bool) []releaseAsset {
	if arch == "amd64" {
		arch = "x64"
	}
	var cpu, vk releaseAsset
	var best []releaseAsset
	level := 0
	for _, a := range assets {
		name := strings.ToLower(a.Name)
		if !strings.HasPrefix(name, "llama-") {
			continue
		}
		switch platform {
		case "darwin":
			if strings.HasSuffix(name, "-bin-macos-"+arch+".tar.gz") {
				return []releaseAsset{a}
			}
		case "linux":
			if strings.HasSuffix(name, "-bin-ubuntu-"+arch+".tar.gz") || strings.HasSuffix(name, "-bin-linux-"+arch+".tar.gz") {
				return []releaseAsset{a}
			}
		case "windows":
			suffix := "-" + arch + ".zip"
			if strings.HasSuffix(name, "-bin-win-cpu"+suffix) {
				cpu = a
			}
			if strings.HasSuffix(name, "-bin-win-vulkan"+suffix) {
				vk = a
			}
			_, tail, ok := strings.Cut(name, "-bin-win-cuda-")
			if !ok || !strings.HasSuffix(tail, suffix) {
				continue
			}
			n := cudaLevel(strings.TrimSuffix(tail, suffix))
			if n <= level || n > cudaLevel(cuda) {
				continue
			}
			for _, lib := range assets {
				if lib.Name == "cudart-llama-bin-win-cuda-"+tail {
					best = []releaseAsset{a, lib}
					level = n
					break
				}
			}
		}
	}
	if len(best) > 0 {
		return best
	}
	if vulkan && vk.Name != "" {
		return []releaseAsset{vk}
	}
	if cpu.Name != "" {
		return []releaseAsset{cpu}
	}
	return nil
}

func UpdateLlamaServer(ctx context.Context, mode string) (result LlamaRelease, err error) {
	client := &http.Client{Timeout: 30 * time.Second}
	tag, assets, err := officialBuild(ctx, client)
	if err != nil {
		return result, err
	}
	// CUDA archives can total several hundred MB. Keep metadata requests short.
	client.Timeout = 15 * time.Minute
	cuda := ""
	vulkan := false
	if stdruntime.GOOS == "windows" && mode != "cpu" {
		cuda = host.NvidiaCUDAVersion(ctx)
		_, e := os.Stat(filepath.Join(os.Getenv("SystemRoot"), "System32", "vulkan-1.dll"))
		vulkan = e == nil
	}
	packages := choosePackages(assets, stdruntime.GOOS, stdruntime.GOARCH, cuda, vulkan)
	if len(packages) == 0 {
		return result, fmt.Errorf("官方 %s 没有匹配 %s/%s 且可校验的安装包", tag, stdruntime.GOOS, stdruntime.GOARCH)
	}
	root := filepath.Join(ConfiguredRoot(), "llama.cpp")
	if err = os.MkdirAll(root, 0755); err != nil {
		return result, err
	}
	dir, err := os.MkdirTemp(root, tag+"-")
	if err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	target := dir
	for i, a := range packages {
		archive, e := downloadRelease(ctx, client, a)
		if e != nil {
			return result, fmt.Errorf("下载 %s 失败：%w", a.Name, e)
		}
		defer os.Remove(archive)
		if err = extractArchive(archive, target); err != nil {
			return result, err
		}
		if i == 0 {
			result.Path = findServer(dir)
			if result.Path == "" {
				return result, fmt.Errorf("构建 %s 缺少 llama-server", tag)
			}
			target = filepath.Dir(result.Path)
		}
	}
	result.Version, err = ProbeLlamaVersion(ctx, result.Path)
	if err != nil {
		return result, err
	}
	if strings.HasPrefix(tag, "b") && result.Version != tag {
		return result, fmt.Errorf("下载版本 %s 与实测版本 %s 不符，保留原配置", tag, result.Version)
	}
	result.Tag = tag
	result.Asset = packages[0].Name
	return result, nil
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
	keep := false
	defer func() {
		file.Close()
		if !keep {
			os.Remove(file.Name())
		}
	}()
	hash := sha256.New()
	if _, err = io.Copy(io.MultiWriter(file, hash), response.Body); err != nil {
		return "", err
	}
	if !strings.EqualFold(asset.SHA256, hex.EncodeToString(hash.Sum(nil))) {
		return "", fmt.Errorf("Release SHA-256 校验失败")
	}
	keep = true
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
	links := map[string]string{}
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
		if header.Typeflag == tar.TypeSymlink {
			if !filepath.IsLocal(name) || !filepath.IsLocal(header.Linkname) || filepath.Base(header.Linkname) != header.Linkname {
				return fmt.Errorf("无效的动态库链接")
			}
			links[filepath.Join(target, name)] = header.Linkname
			continue
		}
		if err := extractEntry(name, header.FileInfo().IsDir(), func() (io.ReadCloser, error) { return io.NopCloser(archive), nil }, target); err != nil {
			return err
		}
	}
	// Create only same-directory aliases after all regular files have been written.
	for name, dest := range links {
		if err := os.Symlink(dest, name); err != nil {
			return err
		}
	}
	return nil
}

func extractEntry(name string, dir bool, open func() (io.ReadCloser, error), target string) error {
	clean := filepath.Clean(name)
	if clean == "." || !filepath.IsLocal(clean) {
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
