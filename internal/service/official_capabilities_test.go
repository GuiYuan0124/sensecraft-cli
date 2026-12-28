package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHasOfficialCredentialFields(t *testing.T) {
	fields := []map[string]any{
		{"key": "api_origin"},
		{"key": "device_eui"},
		{"key": "device_key"},
		{"key": "org_id"},
	}
	if !HasOfficialCredentialFields(fields) {
		t.Fatal("expected official credential fields")
	}
	if HasOfficialCredentialFields(fields[:3]) {
		t.Fatal("missing org_id must not count as official credentials")
	}
}

func TestInferOfficialCapabilitiesRequiresCredentialsAndFirmwareStrings(t *testing.T) {
	dir := t.TempDir()
	binPath := filepath.Join(dir, "firmware.bin")
	payload := []byte("xxxx/deviceapi/ai-services/v1/chat/completionsyyyy/deviceapi/ai-services/v1/audio/speechzzzz/deviceapi/ai-services/v1/images/generations")
	if err := os.WriteFile(binPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	officialFields := []map[string]any{
		{"key": "api_origin", "required": true},
		{"key": "device_eui", "required": true},
		{"key": "device_key", "required": true},
		{"key": "org_id", "required": true},
		{"key": "wifi_ssid", "required": true},
	}
	caps := InferOfficialCapabilities(officialFields, binPath)
	if len(caps) != 3 {
		t.Fatalf("caps=%v", caps)
	}
	privateFields := []map[string]any{
		{"key": "wifi_ssid"},
		{"key": "api_token"},
	}
	if got := InferOfficialCapabilities(privateFields, binPath); len(got) != 0 {
		t.Fatalf("private app must not get official capabilities: %v", got)
	}
}

func TestRelaxOfficialAndWiFiRequired(t *testing.T) {
	fields := []map[string]any{
		{"key": "api_origin", "required": true},
		{"key": "wifi_ssid", "required": true},
		{"key": "wifi_password", "required": true},
		{"key": "report_interval_s", "required": true},
	}
	RelaxOfficialAndWiFiRequired(fields)
	if fields[0]["required"] != false || fields[1]["required"] != false || fields[2]["required"] != false {
		t.Fatalf("official/wifi should be optional: %#v", fields)
	}
	if fields[3]["required"] != true {
		t.Fatalf("other fields must keep uploader required: %#v", fields[3])
	}
}

func TestBuildFlashFirmwareBlockFromReleaseWritesOfficialCapabilities(t *testing.T) {
	bin := []byte(strings.Repeat("E", flashMinMergedFirmwareBytes))
	// 把官方 Device API 路径写进镜像，导入后 Hub 才能认出官方应用
	copy(bin[64:], []byte(" /deviceapi/ai-services/v1/chat/completions "))
	dir := writeReleaseDir(t, bin, func(man map[string]any) {
		man["precheck_fields"] = []any{
			map[string]any{"key": "api_origin", "name": "API origin", "type": "string", "required": true},
			map[string]any{"key": "device_eui", "name": "Device EUI", "type": "string", "required": true},
			map[string]any{"key": "device_key", "name": "Device key", "type": "string", "required": true, "secret": true},
			map[string]any{"key": "org_id", "name": "Organization ID", "type": "string", "required": true},
			map[string]any{"key": "wifi_ssid", "name": "Wi-Fi SSID", "type": "string", "required": true},
		}
	})
	rel, err := LoadEspFirmwareRelease(dir)
	if err != nil {
		t.Fatal(err)
	}
	block, err := BuildFlashFirmwareBlockFromRelease(rel, "100056818", "0x0", "https://example/fw.bin", "firmware.bin", rel.BinSize)
	if err != nil {
		t.Fatal(err)
	}
	cfg := block["config"].(map[string]any)
	caps, _ := cfg["sensecraft_capabilities"].([]string)
	if len(caps) != 1 || caps[0] != "LLM" {
		t.Fatalf("expected LLM capabilities, got %#v", cfg["sensecraft_capabilities"])
	}
	fields := cfg["precheck_fields"].([]any)
	ssid := fields[4].(map[string]any)
	if ssid["required"] != false {
		t.Fatalf("wifi_ssid should be optional after import: %#v", ssid)
	}
	origin := fields[0].(map[string]any)
	if origin["required"] != false {
		t.Fatalf("official credential should be optional after import: %#v", origin)
	}
}

func TestBuildFlashFirmwareBlockFromReleaseRejectsMissingOfficialKeys(t *testing.T) {
	// 缺陷 APPLICA-93：官方路径在，但只声明了 EUI/DeviceKey，导入必须失败。
	bin := []byte(strings.Repeat("E", flashMinMergedFirmwareBytes))
	copy(bin[64:], []byte(" /deviceapi/ai-services/v1/chat/completions "))
	dir := writeReleaseDir(t, bin, func(man map[string]any) {
		man["precheck_fields"] = []any{
			map[string]any{"key": "device_eui", "name": "Device EUI", "type": "string", "required": true},
			map[string]any{"key": "device_key", "name": "Device key", "type": "string", "required": true, "secret": true},
		}
	})
	rel, err := LoadEspFirmwareRelease(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = BuildFlashFirmwareBlockFromRelease(rel, "100056818", "0x0", "https://example/fw.bin", "firmware.bin", rel.BinSize)
	if err == nil || !strings.Contains(err.Error(), "api_origin") || !strings.Contains(err.Error(), "org_id") {
		t.Fatalf("expected missing official keys, got %v", err)
	}
}

func TestPrivateChatCompletionsFirmwareDoesNotRequireOfficialKeys(t *testing.T) {
	bin := []byte(strings.Repeat("E", flashMinMergedFirmwareBytes))
	copy(bin[64:], []byte(" https://api.example.com/v1/chat/completions "))
	dir := writeReleaseDir(t, bin, nil)
	rel, err := LoadEspFirmwareRelease(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := AssertOfficialReleaseContract(rel.Manifest.PrecheckFields, rel.BinPath); err != nil {
		t.Fatalf("private firmware should not require official keys: %v", err)
	}
}
