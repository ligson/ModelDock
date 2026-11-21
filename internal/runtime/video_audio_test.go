package runtime

import "testing"

func TestExtractNarration(t *testing.T) {
	got := extractNarration("画面：火山。\n旁白（清晰、有力量）：在地球深处，岩浆形成。\n字幕：地幔高温")
	if got != "在地球深处，岩浆形成。" { t.Fatalf("unexpected narration: %q", got) }
}
