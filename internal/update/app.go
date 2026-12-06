package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strconv"
	"strings"
	"time"
)

const releaseAPI = "https://api.github.com/repos/ligson/ModelDock/releases/latest"

type Asset struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	DownloadURL string `json:"downloadURL"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256,omitempty"`
}

type Release struct {
	TagName     string    `json:"tagName"`
	Name        string    `json:"name"`
	HTMLURL     string    `json:"htmlURL"`
	PublishedAt time.Time `json:"publishedAt"`
	Body        string    `json:"body"`
	Current     string    `json:"current"`
	Update      bool      `json:"updateAvailable"`
	Platform    string    `json:"platform"`
	Desktop     Asset     `json:"desktopAsset"`
	Service     Asset     `json:"serviceAsset"`
}

type DownloadResult struct {
	Release Release `json:"release"`
	Kind    string  `json:"kind"`
	Asset   Asset   `json:"asset"`
	Path    string  `json:"path"`
}

type githubRelease struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	Body        string `json:"body"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

func Check(ctx context.Context, client *http.Client, current string, desktop bool) (Release, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseAPI, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ModelDock/"+current)
	resp, err := client.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("读取 ModelDock GitHub Release 失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		resp.Body.Close()
		return checkReleasePage(ctx, client, current, desktop)
	}
	if resp.StatusCode/100 != 2 {
		resp.Body.Close()
		return Release{}, fmt.Errorf("读取 ModelDock GitHub Release 失败: %s", resp.Status)
	}
	var raw githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&raw); err != nil {
		return Release{}, fmt.Errorf("解析 ModelDock Release 失败: %w", err)
	}
	latest := strings.TrimPrefix(strings.TrimSpace(raw.TagName), "v")
	published, _ := time.Parse(time.RFC3339, raw.PublishedAt)
	result := Release{TagName: raw.TagName, Name: raw.Name, Body: raw.Body, HTMLURL: raw.HTMLURL, PublishedAt: published, Current: current, Update: compare(latest, strings.TrimPrefix(current, "v")) > 0, Platform: stdruntime.GOOS + "/" + stdruntime.GOARCH}
	for _, item := range raw.Assets {
		asset := Asset{Name: item.Name, DownloadURL: item.BrowserDownloadURL, Size: item.Size}
		lower := strings.ToLower(item.Name)
		if strings.Contains(lower, "checksums") || strings.Contains(lower, "sha256") {
			continue
		}
		if matchesPlatform(lower) {
			if strings.Contains(lower, "desktop") {
				if result.Desktop.Name == "" {
					result.Desktop = asset
				}
			} else if strings.Contains(lower, "modeldock-") && result.Service.Name == "" {
				result.Service = asset
			}
		}
	}
	if desktop && result.Desktop.Name == "" {
		result.Desktop = result.Service
	}
	return result, nil
}

func checkReleasePage(ctx context.Context, client *http.Client, current string, desktop bool) (Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://github.com/ligson/ModelDock/releases/latest", nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("User-Agent", "ModelDock/"+current)
	resp, err := client.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("读取 ModelDock Release 页面失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 || resp.Request == nil || resp.Request.URL == nil {
		return Release{}, fmt.Errorf("读取 ModelDock Release 页面失败: %s", resp.Status)
	}
	path := strings.Trim(resp.Request.URL.Path, "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || parts[len(parts)-1] == "" {
		return Release{}, fmt.Errorf("无法从 GitHub Release 页面确定版本")
	}
	tag := parts[len(parts)-1]
	result := releaseFromTag(tag, current, desktop)
	result.Body = fetchChangelogBody(ctx, client, tag)
	return result, nil
}

func fetchChangelogBody(ctx context.Context, client *http.Client, tag string) string {
	url := "https://raw.githubusercontent.com/ligson/ModelDock/" + tag + "/CHANGELOG.md"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "ModelDock/"+tag)
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return ""
	}
	lines := strings.Split(string(body), "\n")
	start := -1
	for index, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "## "+tag) {
			start = index + 1
			break
		}
	}
	if start < 0 {
		return ""
	}
	end := len(lines)
	for index := start; index < len(lines); index++ {
		if strings.HasPrefix(strings.TrimSpace(lines[index]), "## ") {
			end = index
			break
		}
	}
	return strings.TrimSpace(strings.Join(lines[start:end], "\n"))
}

func releaseFromTag(tag, current string, desktop bool) Release {
	tag = strings.TrimSpace(tag)
	assetName := platformAssetName(tag, desktop)
	asset := Asset{Name: assetName, DownloadURL: "https://github.com/ligson/ModelDock/releases/download/" + tag + "/" + assetName}
	result := Release{TagName: tag, Name: "ModelDock " + tag, HTMLURL: "https://github.com/ligson/ModelDock/releases/tag/" + tag, Current: current, Update: compare(strings.TrimPrefix(tag, "v"), strings.TrimPrefix(current, "v")) > 0, Platform: stdruntime.GOOS + "/" + stdruntime.GOARCH}
	if desktop {
		result.Desktop = asset
	} else {
		result.Service = asset
	}
	return result
}

func platformAssetName(tag string, desktop bool) string {
	// GitHub tags include the leading "v", while release asset names use the
	// semantic version without it.
	version := strings.TrimPrefix(strings.TrimSpace(tag), "v")
	platform := stdruntime.GOOS
	arch := stdruntime.GOARCH
	if platform == "darwin" {
		if desktop {
			return fmt.Sprintf("modeldock-desktop-%s-darwin-%s.dmg", version, arch)
		}
		return fmt.Sprintf("modeldock-%s-darwin-%s.tar.gz", version, arch)
	}
	if platform == "windows" {
		if desktop {
			return fmt.Sprintf("modeldock-desktop-%s-windows-amd64.zip", version)
		}
		return fmt.Sprintf("modeldock-%s-windows-amd64.tar.gz", version)
	}
	return fmt.Sprintf("modeldock-%s-linux-%s.tar.gz", version, arch)
}

func Download(ctx context.Context, client *http.Client, release Release, kind string) (DownloadResult, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Minute}
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	asset := release.Service
	if kind == "desktop" {
		asset = release.Desktop
	}
	if kind != "desktop" && kind != "service" {
		return DownloadResult{}, fmt.Errorf("更新类型必须是 desktop 或 service")
	}
	if asset.DownloadURL == "" {
		return DownloadResult{}, fmt.Errorf("当前平台没有可用的 ModelDock %s 更新包", kind)
	}
	root, err := os.UserConfigDir()
	if err != nil {
		return DownloadResult{}, err
	}
	dir := filepath.Join(root, "ModelDock", "updates")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return DownloadResult{}, err
	}
	tmp, err := os.CreateTemp(dir, ".modeldock-update-*")
	if err != nil {
		return DownloadResult{}, err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.DownloadURL, nil)
	if err != nil {
		_ = tmp.Close()
		return DownloadResult{}, err
	}
	req.Header.Set("User-Agent", "ModelDock/"+release.Current)
	resp, err := client.Do(req)
	if err != nil {
		_ = tmp.Close()
		return DownloadResult{}, fmt.Errorf("下载 ModelDock 更新失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		_ = tmp.Close()
		if resp.StatusCode == http.StatusNotFound {
			return DownloadResult{}, fmt.Errorf("更新包不存在：%s。请先在 GitHub Release 页面确认该平台构建已完成", asset.Name)
		}
		return DownloadResult{}, fmt.Errorf("更新包下载失败：%s", resp.Status)
	}
	hash := sha256.New()
	if _, err := io.Copy(tmp, io.TeeReader(resp.Body, hash)); err != nil {
		_ = tmp.Close()
		return DownloadResult{}, err
	}
	if err := tmp.Close(); err != nil {
		return DownloadResult{}, err
	}
	finalPath := filepath.Join(dir, filepath.Base(asset.Name))
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return DownloadResult{}, err
	}
	asset.SHA256 = hex.EncodeToString(hash.Sum(nil))
	return DownloadResult{Release: release, Kind: kind, Asset: asset, Path: finalPath}, nil
}

func matchesPlatform(name string) bool {
	osName, archName := stdruntime.GOOS, stdruntime.GOARCH
	osMatch := (osName == "darwin" && (strings.Contains(name, "darwin") || strings.Contains(name, "macos"))) ||
		(osName == "windows" && strings.Contains(name, "windows")) ||
		(osName == "linux" && strings.Contains(name, "linux"))
	if !osMatch {
		return false
	}
	if archName == "arm64" {
		return strings.Contains(name, "arm64")
	}
	return strings.Contains(name, "amd64") || strings.Contains(name, "x86_64") || strings.Contains(name, "x64")
}

func compare(a, b string) int {
	parse := func(value string) [3]int {
		var result [3]int
		parts := strings.Split(strings.TrimPrefix(value, "v"), ".")
		for i := 0; i < len(parts) && i < len(result); i++ {
			digits := strings.TrimLeft(parts[i], "0123456789")
			if digits == parts[i] {
				continue
			}
			if digits == "" {
				digits = parts[i]
			} else {
				digits = parts[i][:len(parts[i])-len(digits)]
			}
			result[i], _ = strconv.Atoi(digits)
		}
		return result
	}
	left, right := parse(a), parse(b)
	for i := range left {
		if left[i] > right[i] {
			return 1
		}
		if left[i] < right[i] {
			return -1
		}
	}
	return 0
}
