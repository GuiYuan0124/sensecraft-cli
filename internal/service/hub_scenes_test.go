package service

import (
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
	if kind != OldSceneClassify || mapped != nil {
		t.Fatalf("old 1 needs keyword classify, got kind=%s mapped=%v", kind, mapped)
	}
	kind, mapped, _ = ResolveOldSceneRule("")
	if kind != OldSceneOther || mapped == nil || *mapped != 7 {
		t.Fatalf("empty → other 7, got kind=%s mapped=%v", kind, mapped)
	}
}

func TestClassifySceneByKeywords(t *testing.T) {
	if id := ClassifySceneByKeywords("Arcade Game", "high score puzzle", ""); id != 3 {
		t.Fatalf("expected game=3 got %d", id)
	}
	if id := ClassifySceneByKeywords("Home Hub", "smart home light control", ""); id != 2 {
		t.Fatalf("expected smart home=2 got %d", id)
	}
	if id := ClassifySceneByKeywords("Untitled", "xyz", ""); id != 7 {
		t.Fatalf("expected other=7 got %d", id)
	}
}
