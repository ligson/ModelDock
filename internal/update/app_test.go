package update

import (
	"runtime"
	"strings"
	"testing"
)

func TestPlatformAssetNameStripsTagPrefix(t *testing.T) {
	for _, desktop := range []bool{false, true} {
		name := platformAssetName("v0.1.9", desktop)
		if strings.Contains(name, "-v0.1.9-") {
			t.Fatalf("asset name kept tag prefix: %s", name)
		}
		if !strings.Contains(name, "0.1.9") {
			t.Fatalf("asset name omitted version: %s", name)
		}
		if !strings.Contains(name, runtime.GOOS) && !(runtime.GOOS == "darwin" && strings.Contains(name, "darwin")) {
			t.Fatalf("asset name omitted platform: %s", name)
		}
	}
}
