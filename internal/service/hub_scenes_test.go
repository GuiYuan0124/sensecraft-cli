package service

import (
	"strings"
	"testing"
)

func TestResolveOldSceneRule(t *testing.T) {
	kind, mapped, _ := ResolveOldSceneRule(2)
	if kind != OldSceneRule || mapped == nil || *mapped != 2 {
		t.Fatalf("old 2 → smart home 2, got kind=%s mapped=%v", kind, mapped)
	}
	kind, mapped, _ = ResolveOldSceneRule(6)
	if kind != OldSceneRule || mapped == nil || *mapped != 5 {
		t.Fatalf("old 6 education → 5, got kind=%s mapped=%v", kind, mapped)
	}
	kind, mapped, _ = ResolveOldSceneRule(1)
	if kind != OldSceneAI || mapped != nil {
		t.Fatalf("old 1 maker needs AI, got kind=%s mapped=%v", kind, mapped)
	}
	kind, mapped, _ = ResolveOldSceneRule("")
	if kind != OldSceneOther || mapped == nil || *mapped != 7 {
		t.Fatalf("empty → other 7, got kind=%s mapped=%v", kind, mapped)
	}
}

func TestParseSceneIDFromAI(t *testing.T) {
	if got := ParseSceneIDFromAI("3"); got != 3 {
		t.Fatalf("got %d", got)
	}
	if got := ParseSceneIDFromAI("scene is 5 please"); got != 5 {
		t.Fatalf("got %d", got)
	}
	if got := ParseSceneIDFromAI("nope"); got != 0 {
		t.Fatalf("got %d", got)
	}
}

func TestMockClassifyScene(t *testing.T) {
	if id := MockClassifyScene("Arcade Game", "high score puzzle", ""); id != 3 {
		t.Fatalf("expected game=3 got %d", id)
	}
	if id := MockClassifyScene("Home Hub", "smart home light control", ""); id != 2 {
		t.Fatalf("expected smart home=2 got %d", id)
	}
	if id := MockClassifyScene("Untitled", "xyz", ""); id != 7 {
		t.Fatalf("expected other=7 got %d", id)
	}
}

func TestBuildSceneClassifyPromptContainsCatalog(t *testing.T) {
	p := BuildSceneClassifyPrompt("n", "e", "i")
	for _, part := range []string{"1 ", "7 ", "Return ONLY"} {
		if !strings.Contains(p, part) {
			t.Fatalf("prompt missing %q:\n%s", part, p)
		}
	}
}
