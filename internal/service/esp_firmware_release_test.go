package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeReleaseDir(t *testing.T, bin []byte, mut func(map[string]any)) string {
	t.Helper()
	dir := t.TempDir()
	sum := sha256.Sum256(bin)
	sha := hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(dir, "firmware.bin"), bin, 0o644); err != nil {
		t.Fatal(err)
	}
	man := map[string]any{
		"schema_version": 2,
		"kind":           "firmware-release",
		"target":         "esp-idf/wio-tracker-l2",
		"format":         "bin",
		"purpose":        "factory",
		"image": map[string]any{
			"file":   "firmware.bin",
			"size":   len(bin),
			"sha256": sha,
		},
		"layout": map[string]any{
			"base_address": 0,
		},
		"flash_baud_rate": 115200,
		"post_flash_config": map[string]any{
			"protocol":       "serial-json-v2",
			"app_id":         "wio-tracker-l2.config_demo",
			"schema_version": 1,
			"baud_rate":      115200,
		},
		"precheck_fields": []any{
			map[string]any{"key": "wifi_ssid", "name": "Wi-Fi SSID", "type": "string", "required": true, "max_bytes": 32},
			map[string]any{"key": "wifi_password", "name": "Wi-Fi password", "type": "string", "secret": true},
			map[string]any{"key": "api_token", "name": "API token", "type": "string", "secret": true},
			map[string]any{"key": "report_interval_s", "name": "Scan interval (seconds)", "type": "integer", "default": 60, "minimum": 1, "maximum": 3600},
		},
	}
	if mut != nil {
		mut(man)
	}
	raw, err := json.Marshal(man)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLoadEspFirmwareReleaseOK(t *testing.T) {
	bin := []byte(strings.Repeat("A", 4096))
	dir := writeReleaseDir(t, bin, nil)
	rel, err := LoadEspFirmwareRelease(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rel.BinSize != int64(len(bin)) || rel.Manifest.FlashBaudRate != 115200 {
		t.Fatalf("unexpected release: %#v", rel)
	}
	if rel.Manifest.PostFlashConfig["protocol"] != "serial-json-v2" {
		t.Fatalf("post_flash_config: %#v", rel.Manifest.PostFlashConfig)
	}
}

func TestLoadEspFirmwareReleaseRejectsTamperedBin(t *testing.T) {
	bin := []byte(strings.Repeat("B", 2048))
	dir := writeReleaseDir(t, bin, nil)
	// truncate / replace bin after manifest written
	if err := os.WriteFile(filepath.Join(dir, "firmware.bin"), bin[:100], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadEspFirmwareRelease(dir); err == nil || !strings.Contains(err.Error(), "size") {
		t.Fatalf("expected size mismatch, got %v", err)
	}
}

func TestLoadEspFirmwareReleaseRejectsBadSHA(t *testing.T) {
	bin := []byte(strings.Repeat("C", 1024))
	dir := writeReleaseDir(t, bin, func(m map[string]any) {
		img := m["image"].(map[string]any)
		img["sha256"] = strings.Repeat("0", 64)
	})
	if _, err := LoadEspFirmwareRelease(dir); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("expected sha mismatch, got %v", err)
	}
}

func TestAssertReleaseAddressMatchesSKU(t *testing.T) {
	bin := []byte(strings.Repeat("D", 1024))
	dir := writeReleaseDir(t, bin, nil)
	rel, err := LoadEspFirmwareRelease(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Sticky accepts 0x0
	if addr, err := AssertReleaseAddressMatchesSKU(rel, "100056818", nil); err != nil || addr != "0x0" {
		t.Fatalf("sticky: addr=%s err=%v", addr, err)
	}
	// E1001 requires 0x90000 — reject factory 0x0
	if _, err := AssertReleaseAddressMatchesSKU(rel, "100073581", nil); err == nil || !strings.Contains(err.Error(), "0x90000") {
		t.Fatalf("expected E1001 reject, got %v", err)
	}
}

func TestBuildFlashFirmwareBlockFromRelease(t *testing.T) {
	// 0x0 合并镜像体积门槛与 ValidateDeploymentBlocks 一致（≥ 200KiB）
	bin := []byte(strings.Repeat("E", flashMinMergedFirmwareBytes))
	dir := writeReleaseDir(t, bin, nil)
	rel, err := LoadEspFirmwareRelease(dir)
	if err != nil {
		t.Fatal(err)
	}
	block, err := BuildFlashFirmwareBlockFromRelease(rel, "100056818", "0x0", "https://example/fw.bin", "firmware.bin", rel.BinSize)
	if err != nil {
		t.Fatal(err)
	}
	cfg := block["config"].(map[string]any)
	if cfg["flash_mode"] != "bin" || cfg["flash_baud_rate"] != 115200 {
		t.Fatalf("config: %#v", cfg)
	}
	fields := cfg["precheck_fields"].([]any)
	if len(fields) != 4 {
		t.Fatalf("fields=%d", len(fields))
	}
	ssid := fields[0].(map[string]any)
	if ssid["max_bytes"] == nil {
		t.Fatalf("wifi_ssid missing max_bytes: %#v", ssid)
	}
	body := map[string]any{
		"deployment": map[string]any{"blocks": []any{block}},
	}
	if err := ValidateDeploymentBlocks(body); err != nil {
		t.Fatalf("ValidateDeploymentBlocks: %v", err)
	}
}
