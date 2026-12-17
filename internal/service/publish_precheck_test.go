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

// 合成 32 位 hex（高德 Web Key / MD5 形态）；测试数据非真实凭证。
const fakeAmapHex32 = "0123456789abcdef0123456789abcdef"

func TestRunPublishPrecheckDetectsAmapStyleHexAndAssignments(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		note string
	}{
		{"bare_hex32", fakeAmapHex32},
		{"amap_key_assign", "amap_key=" + fakeAmapHex32},
		{"gaode_key_assign", "gaode_key:" + fakeAmapHex32},
		{"key_eq_hex32", "key=" + fakeAmapHex32},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".json")
			manifest := map[string]any{
				"info": map[string]any{"app_name": "Weather", "excerpt": "amap weather demo", "scene": "7"},
				"deployment": map[string]any{
					"blocks": []any{
						map[string]any{
							"type":   "flash-firmware",
							"config": map[string]any{"device_id": "100056818", "note": tc.note},
						},
					},
				},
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
			if res.OK {
				t.Fatalf("expected plaintext intercept for %s, got %#v", tc.name, res)
			}
			joined := findingsText(res)
			if !strings.Contains(joined, "plaintext") && !strings.Contains(joined, "明文") {
				t.Fatalf("expected plaintext finding for %s, got %s", tc.name, joined)
			}
			if strings.Contains(joined, fakeAmapHex32) {
				t.Fatalf("must not echo amap-style secret for %s: %s", tc.name, joined)
			}
		})
	}
}

func TestRunPublishPrecheckIgnoresShortHex(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "short.json")
	// 16 位 hex / 短颜色值不应触发 ≥32 规则
	manifest := map[string]any{
		"info": map[string]any{
			"app_name": "Color",
			"excerpt":  "theme #ff00aa and id deadbeefcafebabe",
			"scene":    "7",
		},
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
		t.Fatalf("short hex must not fail precheck: %s", findingsText(res))
	}
}

func TestScanBinSecretsDetectsAmapHex32(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fw.bin")
	payload := append([]byte{0x00}, []byte("cfg "+fakeAmapHex32+" end")...)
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
		t.Fatal("expected bin amap-hex plaintext failure")
	}
	if strings.Contains(findingsText(res), fakeAmapHex32) {
		t.Fatal("must not echo bin amap-style secret")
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
