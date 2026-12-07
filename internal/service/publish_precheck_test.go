package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunPublishPrecheckDetectsPlaintextAndSuggestsWiFi(t *testing.T) {
	t.Setenv("SENSECRAFT_LLM_MOCK", "1")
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
}

func TestRunPublishPrecheckRejectsSecretDefault(t *testing.T) {
	t.Setenv("SENSECRAFT_LLM_MOCK", "1")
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
	res, err := RunPublishPrecheck(PublishPrecheckOptions{ManifestPath: path, SkipAI: true})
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
	t.Setenv("SENSECRAFT_LLM_MOCK", "1")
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
		ManifestPath: path, ApplySuggestions: true, SkipAI: true,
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
	t.Setenv("SENSECRAFT_LLM_MOCK", "1")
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
	res, err := RunPublishPrecheck(PublishPrecheckOptions{ManifestPath: mani, BinPaths: []string{bin}, SkipAI: true})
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

func TestClassifyHubSceneMock(t *testing.T) {
	t.Setenv("SENSECRAFT_LLM_MOCK", "1")
	t.Setenv("SENSECRAFT_LLM_API_KEY", "")
	id, src, err := ClassifyHubScene("Sensor Dashboard", "monitor alerts", "")
	if err != nil {
		t.Fatal(err)
	}
	if src != "mock" {
		t.Fatalf("source=%s", src)
	}
	if id != 1 {
		t.Fatalf("expected productivity=1 got %d", id)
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
