//go:build wails

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/modeldock/modeldock/internal/bgexec"
	"github.com/modeldock/modeldock/internal/version"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
)

func main() {
	addr := freeAddress()
	serverPath := os.Getenv("MODELDOCK_SERVER_BIN")
	if serverPath == "" {
		serverPath = filepath.Join(filepath.Dir(os.Args[0]), "modeldock")
	}
	server := bgexec.Command(serverPath, "serve", "--addr", addr)
	server.Env = append(os.Environ(), "MODELDOCK_DESKTOP=1")
	server.Stdout, server.Stderr = os.Stdout, os.Stderr
	if err := server.Start(); err != nil {
		panic(fmt.Errorf("启动 ModelDock 服务失败: %w", err))
	}
	defer server.Process.Kill()
	waitForHealth(addr)
	target, _ := url.Parse("http://" + addr + "?desktop=1")
	err := wails.Run(&options.App{
		Title:     "ModelDock " + version.Tag(),
		Frameless: runtime.GOOS == "windows",
		Width:     1180, Height: 760, MinWidth: 960, MinHeight: 620,
		BackgroundColour: options.NewRGB(15, 23, 42),
		Mac:              &mac.Options{TitleBar: mac.TitleBarHidden()},
		CSSDragProperty:  "--wails-draggable", CSSDragValue: "drag",
		AssetServer: &assetserver.Options{Handler: httputil.NewSingleHostReverseProxy(target)},
		OnShutdown:  func(ctx context.Context) { _ = server.Process.Kill() },
	})
	if err != nil {
		panic(err)
	}
}

func waitForHealth(addr string) {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		response, err := client.Get("http://" + addr + "/api/health")
		if err == nil {
			response.Body.Close()
			if response.StatusCode < 500 {
				return
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	panic("ModelDock 服务启动超时")
}

func freeAddress() string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "127.0.0.1:8788"
	}
	addr := listener.Addr().String()
	listener.Close()
	return addr
}
