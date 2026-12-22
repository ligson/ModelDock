package runtime

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWindowsRuntimeSelection(t *testing.T) {
	names := []string{"cudart-llama-bin-win-cuda-13.5-x64.zip", "llama-b13368-bin-win-cpu-x64.zip", "llama-b13368-bin-win-cuda-13.5-arm64.zip", "llama-b13368-bin-win-cuda-13.5-x64.zip", "llama-b13368-bin-win-vulkan-x64.zip", "llama-b13368-bin-win-cuda-12.4-x64.zip", "cudart-llama-bin-win-cuda-12.4-x64.zip"}
	var assets []releaseAsset
	for _, n := range names {
		assets = append(assets, releaseAsset{Name: n})
	}
	for _, tc := range []struct {
		cuda string
		vk   bool
		want []int
	}{
		{"13.4", true, []int{5, 6}}, {"13.5", true, []int{3, 0}}, {"13.10", false, []int{3, 0}}, {"12.3", true, []int{4}}, {"", false, []int{1}},
	} {
		got := choosePackages(assets, "windows", "amd64", tc.cuda, tc.vk)
		if len(got) != len(tc.want) {
			t.Fatalf("%v: %v", tc, got)
		}
		for i, w := range tc.want {
			if got[i].Name != names[w] {
				t.Fatalf("%v: %v", tc, got)
			}
		}
	}
	if got := choosePackages(assets[:6], "windows", "amd64", "13.4", false); len(got) != 1 || got[0].Name != names[1] {
		t.Fatalf("missing CUDA libraries: %v", got)
	}
}

func TestLlamaDiagnostics(t *testing.T) {
	for _, name := range []string{"qwen4", "other-model"} {
		var log llamaLog
		log.Write([]byte("\x1b[31mE unknown pre-tokenizer type: '" + name + "'\x1b[0m"))
		msg := loadError(log.String(), errors.New("exit")).Error()
		if strings.Contains(msg, "\x1b") || !strings.Contains(msg, name+" 分词器") || !strings.Contains(msg, "原始信息：") {
			t.Fatal(msg)
		}
	}
	for text, num := range map[string]string{"version: 1.0.0-dev (build 12359, commit abc)": "12359", "version: 13368 (abcd)": "13368"} {
		if m := llamaBuild.FindStringSubmatch(text); len(m) != 2 || m[1] != num {
			t.Fatal(text)
		}
	}
}

type buildTransport func(*http.Request) (*http.Response, error)

func (fn buildTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestWindowsStableReleasePointer(t *testing.T) {
	client := &http.Client{Transport: buildTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Path {
		case "/repos/ggml-org/llama.cpp/releases/latest":
			body = `{"tag_name":"v1.2.0","assets":[{"name":"nightly-tag.txt"}]}`
		case "/ggml-org/llama.cpp/releases/download/v1.2.0/nightly-tag.txt":
			body = "b13368\n"
		case "/repos/ggml-org/llama.cpp/releases/tags/b13368":
			body = strings.ReplaceAll(`{"tag_name":"b13368","assets":[{"name":"cudart-llama-bin-win-cuda-12.4-x64.zip","digest":"sha256:HASH"},{"name":"llama-b13368-bin-win-cuda-12.4-x64.zip","digest":"sha256:HASH"}]}`, "HASH", strings.Repeat("a", 64))
		default:
			t.Fatal(r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	tag, assets, err := officialBuild(t.Context(), client)
	pkgs := choosePackages(assets, "windows", "amd64", "13.4", true)
	if err != nil || tag != "b13368" || len(pkgs) != 2 || pkgs[0].URL != releaseBase+"b13368/llama-b13368-bin-win-cuda-12.4-x64.zip" {
		t.Fatalf("%s %+v %v", tag, pkgs, err)
	}
}
