package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunPublishPrecheckDetectsPlaintextAndSuggestsWiFi(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "codecraft-app.json")
	manifest := map[string]any{
		"info": map[string]any{
			"app_name": "WiFi Lamp",
			"excerpt":  "control lamps over wifi",
			"scene":    "2",
		},
		"deployment": map[string]any{
			"blocks": []any{
				map[string]any{
					"id":   "f1",
					"type": "flash-firmware",
					"config": map[string]any{
						"device_id": "100056818",
						// 故意放明文形态（自检应失败且不回显值）
						"note": "api_key=sk-abcdefghijklmnopqrstuvwxyz",
					},
				},
			},
		},
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := RunPublishPrecheck(PublishPrecheckOptions{ManifestPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf("expected failure on plaintext secret, got %#v", res)
	}
	joined := findingsText(res)
	if !strings.Contains(joined, "plaintext") && !strings.Contains(joined, "明文") {
		t.Fatalf("expected plaintext finding, got %s", joined)
	}
	if strings.Contains(joined, "sk-abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("must not echo secret value in findings: %s", joined)
	}
	if len(res.SuggestedPrecheck) == 0 {
		t.Fatalf("expected wifi/precheck suggestions, got none")
	}
	// 规则层命中时仍必须带 AI 自检提示词（APPLICA-10：规则不能单独当完整方案）
	if strings.TrimSpace(res.AIPrompt) == "" {
		t.Fatal("expected non-empty ai_prompt even when rules fail")
	}
	if strings.Contains(res.AIPrompt, "sk-abcdefghijklmnopqrstuvwxyz") {
		t.Fatal("ai_prompt must not embed secret values")
	}
}

// TestRunPublishPrecheckDetectsAmapHex 覆盖高德类 32 位 hex / amap_key 赋值快拦。
func TestRunPublishPrecheckDetectsAmapHex(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.json")
	// 伪造 32 hex，非真实密钥；仅验证规则能拦、且不回显。
	fakeHex := "aabbccddeeff00112233445566778899"
	manifest := map[string]any{
		"info": map[string]any{"app_name": "Weather", "excerpt": "amap demo", "scene": "2"},
		"deployment": map[string]any{
			"blocks": []any{
				map[string]any{
					"type": "flash-firmware",
					"config": map[string]any{
						"note": "amap_key=" + fakeHex,
					},
				},
			},
		},
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := RunPublishPrecheck(PublishPrecheckOptions{ManifestPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatal("expected amap/hex plaintext failure")
	}
	if strings.Contains(findingsText(res), fakeHex) {
		t.Fatal("must not echo amap hex in findings")
	}
	if strings.TrimSpace(res.AIPrompt) == "" {
		t.Fatal("expected ai_prompt")
	}
}

// TestRunPublishPrecheckAlwaysReturnsAIPrompt 干净 manifest 也必须返回 AI 提示词。
func TestRunPublishPrecheckAlwaysReturnsAIPrompt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.json")
	_ = os.WriteFile(path, []byte(`{"info":{"app_name":"a","excerpt":"b","scene":"7"},"deployment":{"blocks":[]}}`), 0o644)
	res, err := RunPublishPrecheck(PublishPrecheckOptions{ManifestPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("clean manifest should pass rules: %s", findingsText(res))
	}
	if !strings.Contains(res.AIPrompt, "密钥泄露自检") {
		t.Fatalf("expected Chinese AI prompt, got %q", res.AIPrompt[:min(80, len(res.AIPrompt))])
	}
	if !strings.Contains(res.AIPrompt, path) {
		t.Fatalf("prompt should mention manifest path %q", path)
	}
}

func TestSecretLeakAIPromptMentionsBins(t *testing.T) {
	p := SecretLeakAIPrompt("/tmp/app.json", []string{"/build/out/fw.bin", ""})
	if !strings.Contains(p, "fw.bin") {
		t.Fatalf("expected bin basename in prompt: %s", p)
	}
	if strings.Contains(p, "/build/out/") {
		t.Fatal("prompt should use basename only, not full path that may leak workspace layout unnecessarily")
	}
}

func TestRunPublishPrecheckRejectsSecretDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.json")
	manifest := map[string]any{
		"info": map[string]any{"app_name": "x", "excerpt": "y", "scene": "7"},
		"deployment": map[string]any{
			"blocks": []any{
				map[string]any{
					"type": "flash-firmware",
					"config": map[string]any{
						"precheck_fields": []any{
							map[string]any{
								"key": "wifi_password", "name": "Wi-Fi password", "type": "string",
								"secret": true, "default": "should-not-exist",
							},
						},
					},
				},
			},
		},
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := RunPublishPrecheck(PublishPrecheckOptions{ManifestPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatal("expected secret_has_default failure")
	}
	if !strings.Contains(findingsText(res), "secret_has_default") && !strings.Contains(findingsText(res), "default") {
		t.Fatalf("expected default error, got %s", findingsText(res))
	}
}

func TestRunPublishPrecheckApplySuggestions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.json")
	manifest := map[string]any{
		"info": map[string]any{"app_name": "Home", "excerpt": "smart home wifi", "scene": "2"},
		"deployment": map[string]any{
			"blocks": []any{
				map[string]any{"type": "flash-firmware", "config": map[string]any{"device_id": "1"}},
			},
		},
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := RunPublishPrecheck(PublishPrecheckOptions{
		ManifestPath: path, ApplySuggestions: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.SuggestedPrecheck) == 0 {
		t.Fatal("expected suggestions for wifi content")
	}
	updated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updated), `"wifi_password"`) {
		t.Fatalf("expected wifi_password written to manifest, got %s", updated)
	}
	if strings.Contains(string(updated), `"default"`) {
		t.Fatalf("secret suggestions must not write default: %s", updated)
	}
}

func TestScanBinSecrets(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fw.bin")
	// 嵌入可识别的明文形态
	payload := append([]byte{0x00, 0x01}, []byte("password=SuperSecretValue99")...)
	payload = append(payload, 0x00)
	if err := os.WriteFile(bin, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	mani := filepath.Join(dir, "app.json")
	_ = os.WriteFile(mani, []byte(`{"info":{"app_name":"a","excerpt":"b","scene":"7"},"deployment":{"blocks":[]}}`), 0o644)
	res, err := RunPublishPrecheck(PublishPrecheckOptions{ManifestPath: mani, BinPaths: []string{bin}})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatal("expected bin plaintext failure")
	}
	if strings.Contains(findingsText(res), "SuperSecretValue99") {
		t.Fatal("must not echo bin secret")
	}
}

// TestScanBinSecretsDetectsLongHex 固件可打印串中的 ≥32 hex 也应被拦（与 manifest 规则对齐）。
func TestScanBinSecretsDetectsLongHex(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fw.bin")
	fakeHex := "0123456789abcdef0123456789abcdef"
	payload := append([]byte{0xff}, []byte(fakeHex)...)
	payload = append(payload, 0x00)
	if err := os.WriteFile(bin, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	mani := filepath.Join(dir, "app.json")
	_ = os.WriteFile(mani, []byte(`{"info":{"app_name":"a","excerpt":"b","scene":"7"},"deployment":{"blocks":[]}}`), 0o644)
	res, err := RunPublishPrecheck(PublishPrecheckOptions{ManifestPath: mani, BinPaths: []string{bin}})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatal("expected bin long-hex failure")
	}
	if strings.Contains(findingsText(res), fakeHex) {
		t.Fatal("must not echo bin hex")
	}
	if !strings.Contains(res.AIPrompt, "fw.bin") {
		t.Fatalf("ai_prompt should mention bin: %s", res.AIPrompt)
	}
}

// TestRunPublishPrecheckDoesNotEnforceLocalSceneCatalog 锁住口径：
// precheck 不得用本地 1–7 目录判 scene。空 scene、超出旧范围的 id 都不应因此失败。
// 合法 scene 由写入路径对照云端 app_scenarios_array，不在这条离线命令里复制一份。
func TestRunPublishPrecheckDoesNotEnforceLocalSceneCatalog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.json")
	for _, scene := range []string{"99", "8", ""} {
		manifest := map[string]any{
			"info":       map[string]any{"app_name": "x", "excerpt": "y", "scene": scene},
			"deployment": map[string]any{"blocks": []any{}},
		}
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := RunPublishPrecheck(PublishPrecheckOptions{ManifestPath: path})
		if err != nil {
			t.Fatal(err)
		}
		if !res.OK {
			t.Fatalf("scene %q must not fail secret-only precheck: %s", scene, findingsText(res))
		}
		text := findingsText(res)
		if strings.Contains(text, "scene_invalid") || strings.Contains(text, "scene_missing") || strings.Contains(text, "1–7") {
			t.Fatalf("scene %q must not emit a local catalog finding: %s", scene, text)
		}
	}
}

func findingsText(res *PublishPrecheckResult) string {
	var b strings.Builder
	for _, f := range res.Findings {
		b.WriteString(f.Code)
		b.WriteByte(':')
		b.WriteString(f.Message)
		b.WriteByte(';')
	}
	return b.String()
}
