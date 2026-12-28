package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"sensecraft-cloud-terminal/internal/enum"
)

func watcherFlashBlock() map[string]any {
	return map[string]any{
		"id": "block_flash_watcher", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "113991315", "device_type": "37", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/muse-gadget.bin", "firmware_name": "muse-gadget.bin",
			"firmware_size": "2232320", "flash_address": "0x0", "muse_gadget": true, "full_flash": false,
		},
	}
}

func toolBlockBody(block map[string]any) map[string]any {
	return map[string]any{"deployment": map[string]any{"blocks": []any{block}}}
}

func TestToolBlocksRequireOneConfigEnvelope(t *testing.T) {
	for kind := range appToolConfigKeys {
		t.Run(kind, func(t *testing.T) {
			for _, cfg := range []any{nil, "", []any{}} {
				block := map[string]any{"id": "tool", "type": kind, "config": cfg}
				if err := ValidateDeploymentBlocks(toolBlockBody(block)); err == nil {
					t.Fatalf("accepted invalid config %T", cfg)
				}
			}
			block := map[string]any{"id": "tool", "type": kind, "config": map[string]any{}}
			if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
				t.Fatalf("a pending tool may have an empty config: %v", err)
			}
			block["config"] = map[string]any{"config": map[string]any{"device_id": "123"}}
			if err := ValidateDeploymentBlocks(toolBlockBody(block)); err == nil {
				t.Fatal("accepted an extra config.config wrapper")
			}
		})
	}
}

func TestFlashFirmwareLiftsFlatFieldsThenDropsThem(t *testing.T) {
	block := watcherFlashBlock()
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatal(err)
	}
	if _, flat := block["firmware_url"]; flat {
		t.Fatal("config-only block gained a root firmware_url")
	}

	const firmwareURL = "https://example.invalid/muse-gadget.bin"
	flat := map[string]any{
		"id": "flat", "type": "flash-firmware",
		"device_id": "113991315", "device_type": "37", "flash_mode": "bin",
		"firmware_url": firmwareURL, "firmware_name": "muse-gadget.bin",
		"firmware_size": "2232320", "flash_address": "0x0", "muse_gadget": true, "full_flash": false,
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(flat)); err != nil {
		t.Fatal(err)
	}
	if _, still := flat["firmware_url"]; still {
		t.Fatal("flat firmware_url was posted on the block")
	}
	lifted := flat["config"].(map[string]any)
	if lifted["firmware_url"] != firmwareURL || lifted["muse_gadget"] != true {
		t.Fatalf("flat settings were not copied into config: %#v", lifted)
	}

	mixed := watcherFlashBlock()
	mixed["firmware_url"] = "https://example.invalid/other.bin"
	if err := ValidateDeploymentBlocks(toolBlockBody(mixed)); err != nil {
		t.Fatal(err)
	}
	if _, still := mixed["firmware_url"]; still {
		t.Fatal("root firmware_url survived")
	}
	if mixed["config"].(map[string]any)["firmware_url"] != firmwareURL {
		t.Fatalf("config lost to a different root value: %#v", mixed["config"])
	}
}

func TestFlashPrecheckFieldsShape(t *testing.T) {
	base := func() map[string]any {
		block := watcherFlashBlock()
		cfg := block["config"].(map[string]any)
		cfg["muse_gadget"] = false
		cfg["full_flash"] = false
		cfg["firmware_url"] = "https://example.invalid/merged.bin"
		cfg["firmware_name"] = "merged.bin"
		cfg["firmware_size"] = "524288"
		return block
	}
	ok := base()
	ok["config"].(map[string]any)["precheck_fields"] = []any{
		map[string]any{"key": "wifi_ssid", "name": "SSID", "type": "string", "required": true, "tooltip": "2.4GHz"},
		map[string]any{"key": "interval", "name": "秒", "type": "integer", "default": 60, "secret": false},
	}
	ok["config"].(map[string]any)["write_policy"] = "full_image"
	ok["config"].(map[string]any)["mcu_target"] = "esp-idf/sensecap-watcher"
	ok["config"].(map[string]any)["firmware_sha256"] = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	ok["config"].(map[string]any)["flash_baud_rate"] = 3000000
	ok["config"].(map[string]any)["post_flash_config"] = map[string]any{
		"protocol": "serial-json-v2", "app_id": "sensecap-watcher.cloud_capability_test",
		"schema_version": 1, "baud_rate": 115200,
	}
	ok["config"].(map[string]any)["sensecraft_capabilities"] = []any{"serial-json-v1"}
	if err := ValidateDeploymentBlocks(toolBlockBody(ok)); err != nil {
		t.Fatalf("codecraft-flash keys + valid precheck should pass: %v", err)
	}

	badInfo := base()
	badInfo["config"].(map[string]any)["precheck_fields"] = []any{
		map[string]any{"key": "x", "name": "X", "type": "string", "info": "legacy tooltip"},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(badInfo)); err == nil || !strings.Contains(err.Error(), "unsupported key") {
		t.Fatalf("expected reject info key, got %v", err)
	}

	badProtocol := base()
	badProtocol["config"].(map[string]any)["precheck_fields"] = []any{
		map[string]any{"key": "wifi_ssid", "name": "SSID", "type": "string"},
	}
	badProtocol["config"].(map[string]any)["post_flash_config"] = map[string]any{
		"protocol": "serial-json-v3", "app_id": "demo", "schema_version": 1, "baud_rate": 115200,
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(badProtocol)); err == nil || !strings.Contains(err.Error(), "serial-json-v1 or serial-json-v2") {
		t.Fatalf("expected reject unknown protocol, got %v", err)
	}

	badType := base()
	badType["config"].(map[string]any)["precheck_fields"] = []any{
		map[string]any{"key": "x", "name": "X", "type": "bool"},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(badType)); err == nil || !strings.Contains(err.Error(), "string\" or \"integer") {
		t.Fatalf("expected type error, got %v", err)
	}

	badSecretDefault := base()
	badSecretDefault["config"].(map[string]any)["precheck_fields"] = []any{
		map[string]any{"key": "wifi_password", "name": "Wi-Fi password", "type": "string", "secret": true, "default": "nope"},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(badSecretDefault)); err == nil || !strings.Contains(err.Error(), "must not set default") {
		t.Fatalf("expected secret default reject, got %v", err)
	}

	badCaps := base()
	badCaps["config"].(map[string]any)["sensecraft_capabilities"] = map[string]any{"a": 1}
	if err := ValidateDeploymentBlocks(toolBlockBody(badCaps)); err == nil || !strings.Contains(err.Error(), "sensecraft_capabilities") {
		t.Fatalf("expected capabilities array error, got %v", err)
	}
}

func TestFlashFirmwareChecksConfigValues(t *testing.T) {
	for _, tc := range []struct {
		key   string
		value any
	}{
		{"firmware_size", 2232320}, {"firmware_size", "large"}, {"firmware_url", "./firmware.bin"},
		{"flash_address", "0x20000"}, {"flash_mode", "hex"}, {"device_id", 113991315},
		{"muse_gadget", "false"}, {"full_flash", 1},
	} {
		t.Run(tc.key+"/"+reflect.TypeOf(tc.value).String(), func(t *testing.T) {
			block := watcherFlashBlock()
			block["config"].(map[string]any)[tc.key] = tc.value
			if err := ValidateDeploymentBlocks(toolBlockBody(block)); err == nil {
				t.Fatal("accepted invalid firmware settings")
			}
		})
	}
	coerced := watcherFlashBlock()
	coerced["config"].(map[string]any)["full_flash"] = true
	if err := ValidateDeploymentBlocks(toolBlockBody(coerced)); err != nil {
		t.Fatalf("muse_gadget true should coerce full_flash false: %v", err)
	}
	if coerced["config"].(map[string]any)["full_flash"] != false {
		t.Fatalf("expected full_flash coerced to false: %#v", coerced["config"])
	}
	block := watcherFlashBlock()
	cfg := block["config"].(map[string]any)
	cfg["device_id"] = "113991115"
	cfg["device_type"] = "32"
	cfg["muse_gadget"] = false
	cfg["full_flash"] = false
	cfg["firmware_url"] = "https://example.invalid/app.bin"
	cfg["firmware_name"] = "app.bin"
	cfg["flash_mode"] = "zip"
	cfg["project_zip_url"] = "https://example.invalid/project.zip"
	cfg["project_zip_size"] = "1234"
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatalf("nested ZIP fields should remain supported: %v", err)
	}
}

func TestFlashFirmwareMuseFlagsRequireMuseSKU(t *testing.T) {
	block := watcherFlashBlock()
	cfg := block["config"].(map[string]any)
	cfg["muse_gadget"] = false
	cfg["full_flash"] = true
	cfg["firmware_url"] = "https://example.invalid/merged.bin"
	cfg["firmware_name"] = "merged.bin"
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatalf("full_flash on a Muse SKU should be allowed: %v", err)
	}

	cfg["device_id"] = "113991115"
	cfg["firmware_url"] = "https://example.invalid/app.bin"
	cfg["firmware_name"] = "app.bin"
	cfg["muse_gadget"] = true
	cfg["full_flash"] = false
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatalf("non-Muse muse_gadget should be coerced off: %v", err)
	}
	if block["config"].(map[string]any)["muse_gadget"] != false {
		t.Fatal("non-Muse muse_gadget should become false")
	}
	cfg["muse_gadget"] = false
	cfg["full_flash"] = true
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatalf("non-Muse full_flash should be coerced off: %v", err)
	}
	if block["config"].(map[string]any)["full_flash"] != false {
		t.Fatal("non-Muse full_flash should become false")
	}
}

func TestFlashFirmwareRequiresDeviceIDAndRejectsUnsafeZip(t *testing.T) {
	pending := map[string]any{"id": "flash_pending", "type": "flash-firmware", "config": map[string]any{}}
	if err := ValidateDeploymentBlocks(toolBlockBody(pending)); err != nil {
		t.Fatalf("empty flash config scaffold should remain allowed: %v", err)
	}

	missingSKU := map[string]any{
		"id": "flash_nosku", "type": "flash-firmware",
		"config": map[string]any{
			"flash_mode": "bin", "firmware_url": "https://example.invalid/app.bin",
			"firmware_name": "app.bin", "firmware_size": "1234",
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(missingSKU)); err == nil {
		t.Fatal("accepted flash-firmware with firmware but empty device_id")
	} else if !strings.Contains(err.Error(), "device_id is required") {
		t.Fatalf("expected clear device_id reason, got: %v", err)
	}

	e1001Zip := map[string]any{
		"id": "flash_e1001_zip", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "100073581", "flash_mode": "zip",
			"project_zip_url": "https://example.invalid/project.zip", "project_zip_size": "1234",
			"muse_gadget": false, "full_flash": true,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(e1001Zip)); err == nil {
		t.Fatal("accepted zip on E1001")
	} else if !strings.Contains(err.Error(), "flash_mode \"zip\" rejected") {
		t.Fatalf("expected clear zip rejection, got: %v", err)
	}

	unknownZip := map[string]any{
		"id": "flash_unknown_zip", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "999999999", "flash_mode": "zip",
			"project_zip_url": "https://example.invalid/project.zip", "project_zip_size": "1234",
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(unknownZip)); err == nil {
		t.Fatal("accepted zip on unknown SKU")
	}
}

func TestFlashFirmwareRejectsMuseFilenameWithoutMuseFlag(t *testing.T) {
	block := map[string]any{
		"id": "flash_muse_name", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "100073581", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/muse-gadget.bin", "firmware_name": "muse-gadget.bin",
			"firmware_size": "524288", "flash_address": "0x90000",
			"muse_gadget": false, "full_flash": true,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err == nil {
		t.Fatal("accepted muse-gadget.bin while muse_gadget is false")
	} else if !strings.Contains(err.Error(), "muse_gadget is false") {
		t.Fatalf("expected clear muse filename mismatch reason, got: %v", err)
	}
}

func TestFlashFirmwareRequiresFirmwareSizeWithURL(t *testing.T) {
	block := map[string]any{
		"id": "flash_nosize", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "113991054", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/application.bin", "firmware_name": "application.bin",
			"muse_gadget": false, "full_flash": false,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err == nil {
		t.Fatal("accepted firmware_url without firmware_size")
	} else if !strings.Contains(err.Error(), "firmware_size is required") {
		t.Fatalf("expected size required reason, got: %v", err)
	}
}

func TestFlashFirmwareRejectsImplausibleSizes(t *testing.T) {
	tooSmall := map[string]any{
		"id": "flash_small", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "113991315", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/app.bin", "firmware_name": "app.bin",
			"firmware_size": "1234", "flash_address": "0x0",
			"muse_gadget": false, "full_flash": true,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(tooSmall)); err == nil {
		t.Fatal("accepted tiny bin for Watcher 0x0 merged address")
	} else if !strings.Contains(err.Error(), "too small for flash_address 0x0") {
		t.Fatalf("expected clear small-merge reason, got: %v", err)
	}

	tooLarge := map[string]any{
		"id": "flash_huge", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "100073581", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/merged.bin", "firmware_name": "merged.bin",
			"firmware_size": "8388608", "flash_address": "0x90000",
			"muse_gadget": false, "full_flash": true,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(tooLarge)); err == nil {
		t.Fatal("accepted 8MiB image for E1001 0x90000")
	} else if !strings.Contains(err.Error(), "too large for flash_address 0x90000") {
		t.Fatalf("expected clear large-app-region reason, got: %v", err)
	}
}

func TestFlashFirmwareDefaultsFullFlashAndAddress(t *testing.T) {
	block := map[string]any{
		"id": "flash_e1002", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "100017057", "device_type": "29", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/app.bin", "firmware_name": "app.bin",
			"firmware_size": "1234", "muse_gadget": false,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatal(err)
	}
	cfg := block["config"].(map[string]any)
	if cfg["full_flash"] != true {
		t.Fatalf("Muse SKU with muse off should default full_flash true: %#v", cfg)
	}
	if cfg["flash_address"] != "0x90000" {
		t.Fatalf("E1002 should fill 0x90000: %#v", cfg)
	}

	keepOff := map[string]any{
		"id": "flash_keep", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "100017057", "device_type": "29", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/app.bin", "firmware_name": "app.bin",
			"firmware_size": "1234", "flash_address": "0x90000",
			"muse_gadget": false, "full_flash": false,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(keepOff)); err != nil {
		t.Fatal(err)
	}
	if keepOff["config"].(map[string]any)["full_flash"] != false {
		t.Fatal("E1002 explicit full_flash false must be kept")
	}

	// Sticky / Indicator / 1.47: force full_flash even when explicit false
	for _, sku := range []string{"100056818", "114993068", "100069905"} {
		forced := map[string]any{
			"id": "flash_force_" + sku, "type": "flash-firmware",
			"config": map[string]any{
				"device_id": sku, "device_type": "", "flash_mode": "bin",
				"firmware_url": "https://example.invalid/merged.bin", "firmware_name": "merged.bin",
				"firmware_size": "1048576", "flash_address": "0x0",
				"muse_gadget": false, "full_flash": false,
			},
		}
		if err := ValidateDeploymentBlocks(toolBlockBody(forced)); err != nil {
			t.Fatalf("%s: %v", sku, err)
		}
		if forced["config"].(map[string]any)["full_flash"] != true {
			t.Fatalf("%s: merged-at-0x0 Muse board must force full_flash true, got %#v", sku, forced["config"])
		}
	}

	// Watcher: never erase-all; coerce historical true → false
	for _, sku := range []string{"113991315", "113991275", "114993275"} {
		watcher := map[string]any{
			"id": "flash_watcher_" + sku, "type": "flash-firmware",
			"config": map[string]any{
				"device_id": sku, "device_type": "37", "flash_mode": "bin",
				"firmware_url": "https://example.invalid/merged.bin", "firmware_name": "merged.bin",
				"firmware_size": "1048576", "flash_address": "0x0",
				"muse_gadget": false, "full_flash": true,
			},
		}
		if err := ValidateDeploymentBlocks(toolBlockBody(watcher)); err != nil {
			t.Fatalf("%s: %v", sku, err)
		}
		if watcher["config"].(map[string]any)["full_flash"] != false {
			t.Fatalf("%s: Watcher must coerce full_flash false, got %#v", sku, watcher["config"])
		}
	}
}

func TestFlashFirmwareRejectsIllegalFixedAddresses(t *testing.T) {
	cases := []struct {
		name, sku, bad, want, size string
	}{
		{"e1002", "100017057", "0x0", "0x90000", "524288"},
		{"wio", "102991299", "0x0", "0x4000", "131072"},
		{"watcher", "113991315", "0x10000", "0x0", "1048576"},
		{"sticky", "100056818", "0x10000", "0x0", "1048576"},
		{"indicator", "114993068", "0x10000", "0x0", "1048576"},
		{"d1001", "100058144", "0x90000", "0x0", "1048576"},
		{"l2pro", "100029766", "0x4000", "0x0", "1048576"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			block := map[string]any{
				"id": "flash_reject_addr", "type": "flash-firmware",
				"config": map[string]any{
					"device_id": tc.sku, "device_type": "", "flash_mode": "bin",
					"firmware_url": "https://example.invalid/app.bin", "firmware_name": "app.bin",
					"firmware_size": tc.size, "flash_address": tc.bad,
					"muse_gadget": false, "full_flash": isMuseGadgetSKU(tc.sku),
				},
			}
			err := ValidateDeploymentBlocks(toolBlockBody(block))
			if err == nil {
				t.Fatalf("accepted unsafe flash_address %s for %s (must be %s)", tc.bad, tc.sku, tc.want)
			}
			if !strings.Contains(err.Error(), "unsafe for device_id") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected fixed-address rejection naming %s, got: %v", tc.want, err)
			}
		})
	}

	muse := watcherFlashBlock()
	muse["config"].(map[string]any)["firmware_url"] = "https://example.invalid/app.bin"
	muse["config"].(map[string]any)["firmware_name"] = "app.bin"
	if err := ValidateDeploymentBlocks(toolBlockBody(muse)); err == nil {
		t.Fatal("accepted muse_gadget with a non muse-gadget.bin")
	}
}

func TestFlashFirmwareD1001NameDoesNotUseE100xAddress(t *testing.T) {
	// SKU 未进硬表时，CLI 会按 materials[].name 猜地址；D1001 名称含 reTerminal，不能落到 E100x 的 0x90000。
	policy, ok := flashPolicyFromMaterialName("reTerminal D1001")
	if !ok || policy.defaultAddress != "0x0" || !policy.fixed {
		t.Fatalf("D1001 name policy %#v ok=%v", policy, ok)
	}
	e1001, ok := flashPolicyFromMaterialName("reTerminal E1001")
	if !ok || e1001.defaultAddress != "0x90000" {
		t.Fatalf("E1001 name policy should stay 0x90000: %#v ok=%v", e1001, ok)
	}

	block := map[string]any{
		"id": "flash_d1001", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "100058144", "device_type": "63", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/merged.bin", "firmware_name": "merged.bin",
			"firmware_size": "1048576",
			"muse_gadget": false, "full_flash": false,
		},
	}
	body := toolBlockBody(block)
	body["materials"] = []any{map[string]any{"id": "100058144", "name": "reTerminal D1001"}}
	if err := ValidateDeploymentBlocks(body); err != nil {
		t.Fatal(err)
	}
	if block["config"].(map[string]any)["flash_address"] != "0x0" {
		t.Fatalf("D1001 should fill 0x0, got %#v", block["config"])
	}
}

func TestFlashFirmwareL2ProDoesNotUseWioTerminalAddress(t *testing.T) {
	// 截图里的失败就是 SKU 100029766 不在设备表。登记后应固定 0x0，且不能套 Wio Terminal 的 0x4000。
	policy, ok := flashPolicyFromMaterialName("Wio Tracker L2 Pro")
	if !ok || policy.defaultAddress != "0x0" || !policy.fixed {
		t.Fatalf("L2 Pro name policy %#v ok=%v", policy, ok)
	}
	wio, ok := flashPolicyFromMaterialName("Wio Terminal")
	if !ok || wio.defaultAddress != "0x4000" {
		t.Fatalf("Wio Terminal name policy should stay 0x4000: %#v ok=%v", wio, ok)
	}

	block := map[string]any{
		"id": "flash_l2pro", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "100029766", "device_type": "64", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/merged.bin", "firmware_name": "merged.bin",
			"firmware_size": "1048576",
			"muse_gadget": false, "full_flash": false,
		},
	}
	body := toolBlockBody(block)
	body["materials"] = []any{map[string]any{"id": "100029766", "name": "Wio Tracker L2 Pro"}}
	if err := ValidateDeploymentBlocks(body); err != nil {
		t.Fatal(err)
	}
	if block["config"].(map[string]any)["flash_address"] != "0x0" {
		t.Fatalf("L2 Pro should fill 0x0, got %#v", block["config"])
	}

	// 没有 materials[].name 时，只要 SKU 在硬表里也不能再报 unknown。
	skuOnly := map[string]any{
		"id": "flash_l2pro_sku", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "100029766", "device_type": "64", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/merged.bin", "firmware_name": "merged.bin",
			"firmware_size": "1048576",
			"muse_gadget": false, "full_flash": false,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(skuOnly)); err != nil {
		t.Fatal(err)
	}
	if skuOnly["config"].(map[string]any)["flash_address"] != "0x0" {
		t.Fatalf("L2 Pro SKU-only should fill 0x0, got %#v", skuOnly["config"])
	}
}

func TestFlashFirmwareGroveAllowsSmallBinAtZero(t *testing.T) {
	block := map[string]any{
		"id": "flash_grove", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "110061162", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/fw.bin", "firmware_name": "fw.bin",
			"firmware_size": "1234", "flash_address": "0x0",
			"muse_gadget": false, "full_flash": false,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatalf("Grove Beginner must allow small .bin at 0x0 (not an ESP merge): %v", err)
	}
}

func TestFlashFirmwareRejectsApplicationPackageOnWatcherMerged(t *testing.T) {
	// Repro: mid-size app-only bin (≥200KiB) named *application* with 0x0 after
	// an Agent mistakenly treated Watcher like ordinary XIAO.
	block := map[string]any{
		"id": "flash_watcher_app", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "113991315", "device_type": "37", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/photo_viewer-application.bin",
			"firmware_name": "photo_viewer-application.bin",
			"firmware_size": "281376", "flash_address": "0x0",
			"muse_gadget": false, "full_flash": true,
		},
	}
	err := ValidateDeploymentBlocks(toolBlockBody(block))
	if err == nil {
		t.Fatal("accepted Watcher application-only package as merged 0x0 firmware")
	}
	if !strings.Contains(err.Error(), "application-only package") {
		t.Fatalf("expected application-package rejection, got: %v", err)
	}

	// Same package with leftover 0x10000 must also fail (no silent coerce).
	block["config"].(map[string]any)["flash_address"] = "0x10000"
	err = ValidateDeploymentBlocks(toolBlockBody(block))
	if err == nil {
		t.Fatal("accepted Watcher flash_address 0x10000")
	}
	if !strings.Contains(err.Error(), "unsafe for device_id") {
		t.Fatalf("expected fixed-address rejection, got: %v", err)
	}
}

func TestFlashFirmwareApplicationURLFillsXiaoAddress(t *testing.T) {
	block := map[string]any{
		"id": "flash_xiao", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "113991054", "device_type": "32", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/application.bin", "firmware_name": "application.bin",
			"firmware_size": "1234", "muse_gadget": false, "full_flash": false,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatal(err)
	}
	if block["config"].(map[string]any)["flash_address"] != "0x10000" {
		t.Fatalf("application firmware should fill 0x10000: %#v", block["config"])
	}

	unknown := map[string]any{
		"id": "flash_unknown", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "999999999", "device_type": "", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/application.bin", "firmware_name": "application.bin",
			"firmware_size": "1234", "muse_gadget": false, "full_flash": false,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(unknown)); err == nil {
		t.Fatal("accepted unknown device_id without materials name")
	} else if !strings.Contains(err.Error(), "not in flash-firmware.device_defaults") {
		t.Fatalf("expected unknown-SKU reason, got: %v", err)
	}
	named := toolBlockBody(map[string]any{
		"id": "flash_unknown_named", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "999999999", "device_type": "", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/application.bin", "firmware_name": "application.bin",
			"firmware_size": "524288", "muse_gadget": false, "full_flash": false,
		},
	})
	named["materials"] = []any{
		map[string]any{"id": "999999999", "name": "XIAO 2.13\" ePaper Display", "quantity": "1"},
	}
	if err := ValidateDeploymentBlocks(named); err != nil {
		t.Fatal(err)
	}
	if addr := named["deployment"].(map[string]any)["blocks"].([]any)[0].(map[string]any)["config"].(map[string]any)["flash_address"]; addr != "0x90000" {
		t.Fatalf("named e-paper unknown SKU should coerce to 0x90000: %#v", addr)
	}
}

func TestFlashFirmwareNameRulesForEpaperAndIPS(t *testing.T) {
	body := toolBlockBody(map[string]any{
		"id": "flash_epaper", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "epaper-sku-1", "device_type": "", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/app.bin", "firmware_name": "app.bin",
			"firmware_size": "1234", "flash_address": "0x0",
			"muse_gadget": false, "full_flash": false,
		},
	})
	body["materials"] = []any{
		map[string]any{"id": "epaper-sku-1", "name": "XIAO 2.13\" ePaper Display", "quantity": "1"},
	}
	if err := ValidateDeploymentBlocks(body); err == nil || !strings.Contains(err.Error(), "0x90000") {
		t.Fatalf("e-paper by name should reject 0x0 (fixed at 0x90000), got: %v", err)
	}

	// Empty address still fills the name-based default.
	fill := toolBlockBody(map[string]any{
		"id": "flash_epaper_fill", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "epaper-sku-1", "device_type": "", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/app.bin", "firmware_name": "app.bin",
			"firmware_size": "1234", "muse_gadget": false, "full_flash": false,
		},
	})
	fill["materials"] = body["materials"]
	if err := ValidateDeploymentBlocks(fill); err != nil {
		t.Fatal(err)
	}
	if fill["deployment"].(map[string]any)["blocks"].([]any)[0].(map[string]any)["config"].(map[string]any)["flash_address"] != "0x90000" {
		t.Fatalf("e-paper by name should fill 0x90000 when address omitted")
	}

	ips := toolBlockBody(map[string]any{
		"id": "flash_ips", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "ips-sku-1", "device_type": "", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/merged.bin", "firmware_name": "merged.bin",
			"firmware_size": "1048576", "flash_address": "0x10000",
			"muse_gadget": false, "full_flash": false,
		},
	})
	ips["materials"] = []any{
		map[string]any{"sku": "ips-sku-1", "name": `XIAO 1.14" IPS Display (ESP32-S3)`, "quantity": "1"},
	}
	if err := ValidateDeploymentBlocks(ips); err == nil || !strings.Contains(err.Error(), "0x0") {
		t.Fatalf("IPS by name should reject 0x10000 (fixed at 0x0), got: %v", err)
	}
}

func TestFlashFirmwareIndicatorAliasAllowsMuse(t *testing.T) {
	block := map[string]any{
		"id": "flash_d1s", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "114993069", "device_type": "", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/muse-gadget.bin", "firmware_name": "muse-gadget.bin",
			"firmware_size": "1234", "flash_address": "0x0",
			"muse_gadget": true, "full_flash": false,
		},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatalf("Indicator D1S alias should allow Muse: %v", err)
	}
}

// museWatcherBlock 构造一个开启 Muse 的 Watcher 烧录块，precheck 由各用例按需设置。
func museWatcherBlock() map[string]any {
	return map[string]any{
		"id": "flash_muse", "type": "flash-firmware",
		"config": map[string]any{
			"device_id": "113991315", "flash_mode": "bin",
			"firmware_url": "https://example.invalid/muse-gadget.bin", "firmware_name": "muse-gadget.bin",
			"firmware_size": "1234567", "muse_gadget": true, "full_flash": false,
		},
	}
}

// findPrecheckField 按 key 取出 precheck 字段，并返回同 key 出现的次数（用于检查不重复注入）。
func findPrecheckField(t *testing.T, cfg map[string]any, key string) (map[string]any, int) {
	t.Helper()
	fields, ok := cfg["precheck_fields"].([]any)
	if !ok {
		t.Fatalf("precheck_fields should be an array, got %T", cfg["precheck_fields"])
	}
	var hit map[string]any
	count := 0
	for _, item := range fields {
		f, _ := item.(map[string]any)
		if stringFromMap(f, "key") == key {
			hit = f
			count++
		}
	}
	return hit, count
}

// 缺陷场景：AI 上传 Muse 应用时没声明 sdk_token，Hub 识别不到参数，用户无法填写 token。
func TestFlashFirmwareMuseAddsSdkTokenDeclaration(t *testing.T) {
	block := museWatcherBlock()
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatalf("Muse block without precheck should be completed, got: %v", err)
	}
	cfg := block["config"].(map[string]any)
	field, count := findPrecheckField(t, cfg, "sdk_token")
	if count != 1 {
		t.Fatalf("sdk_token should be declared exactly once, got %d", count)
	}
	if field["secret"] != true || field["required"] != true || field["type"] != "string" {
		t.Fatalf("sdk_token must be a required secret string, got %#v", field)
	}
	if _, hasDefault := field["default"]; hasDefault {
		t.Fatal("sdk_token must never carry a default value")
	}
	// 字段口径与后端存量迁移一致，新旧 Muse 应用的弹窗表现才一致。
	if field["name"] != "Muse Gadget SDK token" || field["max_bytes"] != 64 {
		t.Fatalf("sdk_token field should match the Hub doc (name/max_bytes), got %#v", field)
	}
	// CLI 不能替固件编造写参协议：没声明就保持没有，Hub 前端会走旧的 >sdk_token= 写入。
	if _, present := cfg["post_flash_config"]; present {
		t.Fatalf("CLI must not invent post_flash_config for Muse, got %#v", cfg["post_flash_config"])
	}

	// 再跑一次（如 app update）不能重复注入。
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatal(err)
	}
	if _, count := findPrecheckField(t, cfg, "sdk_token"); count != 1 {
		t.Fatalf("second normalization duplicated sdk_token: %d", count)
	}
}

// 作者已有声明：保留其它字段与已有写参声明，只把 sdk_token 纠正为必填密钥。
func TestFlashFirmwareMuseKeepsExistingDeclarations(t *testing.T) {
	block := museWatcherBlock()
	cfg := block["config"].(map[string]any)
	customPFC := map[string]any{"protocol": "serial-json-v1", "app_id": "muse-gadget", "schema_version": 2, "baud_rate": 115200}
	cfg["post_flash_config"] = customPFC
	cfg["precheck_fields"] = []any{
		map[string]any{"key": "sdk_token", "name": "token", "type": "string", "required": false},
		map[string]any{"key": "city", "name": "City", "type": "string", "required": true},
	}
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatal(err)
	}
	field, count := findPrecheckField(t, cfg, "sdk_token")
	if count != 1 || field["required"] != true || field["secret"] != true || field["name"] != "token" {
		t.Fatalf("existing sdk_token should be kept and corrected, got count=%d %#v", count, field)
	}
	if _, count := findPrecheckField(t, cfg, "city"); count != 1 {
		t.Fatal("other precheck fields must be preserved")
	}
	if cfg["post_flash_config"].(map[string]any)["schema_version"] != 2 {
		t.Fatal("existing post_flash_config must not be overwritten")
	}
}

// 明文 token 不能被悄悄删掉，必须报错让作者处理。
func TestFlashFirmwareMuseRejectsSdkTokenDefault(t *testing.T) {
	block := museWatcherBlock()
	cfg := block["config"].(map[string]any)
	cfg["precheck_fields"] = []any{
		map[string]any{"key": "sdk_token", "name": "token", "type": "string", "default": "placeholder"},
	}
	err := ValidateDeploymentBlocks(toolBlockBody(block))
	if err == nil || !strings.Contains(err.Error(), "must not set default") {
		t.Fatalf("sdk_token with default should be rejected, got: %v", err)
	}
}

// 非 Muse 固件（即便是 Muse 可用的板子）不应被注入 token 参数。
func TestFlashFirmwareNonMuseDoesNotAddSdkToken(t *testing.T) {
	block := watcherFlashBlock()
	cfg := block["config"].(map[string]any)
	cfg["muse_gadget"] = false
	cfg["firmware_url"] = "https://example.invalid/merged-binary.bin"
	cfg["firmware_name"] = "merged-binary.bin"
	if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
		t.Fatal(err)
	}
	if raw, present := cfg["precheck_fields"]; present {
		if _, count := findPrecheckField(t, cfg, "sdk_token"); count != 0 {
			t.Fatalf("non-Muse block should not get sdk_token, got %#v", raw)
		}
	}
	if _, present := cfg["post_flash_config"]; present {
		t.Fatal("non-Muse block should not get a Muse post_flash_config")
	}
}

func TestOtherToolConfigRepresentations(t *testing.T) {
	for _, flow := range []any{map[string]any{"nodes": []any{}}, []any{map[string]any{"id": "node-1"}}} {
		block := map[string]any{"id": "flow", "type": "node-red", "config": map[string]any{"flow_data": flow}}
		if err := ValidateDeploymentBlocks(toolBlockBody(block)); err != nil {
			t.Fatal(err)
		}
	}
	bad := map[string]any{"id": "flow", "type": "node-red", "config": map[string]any{"flow_data": "[]"}}
	if err := ValidateDeploymentBlocks(toolBlockBody(bad)); err == nil {
		t.Fatal("accepted a stringified flow inside config")
	}
	aily := map[string]any{"id": "aily", "type": "aily-blockly", "config": map[string]any{"project_id": "123", "config": ""}}
	if err := ValidateDeploymentBlocks(toolBlockBody(aily)); err != nil {
		t.Fatalf("Aily's documented extension string is not a config wrapper: %v", err)
	}
	flat := map[string]any{"id": "model", "type": "deploy-ai-model", "model": map[string]any{}, "config": map[string]any{}}
	if err := ValidateDeploymentBlocks(toolBlockBody(flat)); err == nil {
		t.Fatal("accepted flattened settings on a different tool type")
	}
}

func TestMalformedToolRejectedBeforeCreateOrUpdateWrites(t *testing.T) {
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"app_id": "12345", "be_public": 0}})
	}))
	defer srv.Close()
	s := appServiceForTest(t, srv)
	block := map[string]any{"id": "tool", "type": "flash-firmware", "config": "flat"}
	body := toolBlockBody(block)
	body["app_name"] = "Watcher"
	encoded, _ := json.Marshal(body)
	path := filepath.Join(t.TempDir(), "payload.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateApp(AppCreateParams{FromJSON: path}); err == nil {
		t.Fatal("create accepted a malformed tool")
	}
	if _, err := s.UpdateApp(AppUpdateParams{AppID: "12345", FromJSON: path, Yes: true}); err == nil {
		t.Fatal("update accepted a malformed tool")
	}
	if posts != 0 {
		t.Fatalf("malformed tools must fail before creating an orphan or writing an update; posts=%d", posts)
	}
}

func TestCreateAndUpdatePersistRendererReadableConfig(t *testing.T) {
	stubFirmwareFetcher(t, []byte("clean firmware"), nil)
	var writes []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := map[string]any{"app_id": "12345", "be_public": 0}
		if r.URL.Path == enum.AIApiPathAppUpdate {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			writes = append(writes, body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer srv.Close()
	s := appServiceForTest(t, srv)
	// 已带完整 Muse 声明的配置应原样落库；缺声明时的自动补齐另见 TestFlashFirmwareMuseAddsSdkTokenDeclaration。
	// 数字用 float64，与 JSON 往返后的类型一致，DeepEqual 才有意义。
	flash := watcherFlashBlock()
	flashCfg := flash["config"].(map[string]any)
	flashCfg["precheck_fields"] = []any{map[string]any{
		"key": "sdk_token", "name": "Muse Gadget SDK token", "type": "string", "secret": true, "required": true,
	}}
	// 作者/固件自带的 post_flash_config 必须原样保留（CLI 只是不再自己编一个）。
	flashCfg["post_flash_config"] = map[string]any{
		"protocol": "serial-json-v1", "app_id": "muse-gadget", "schema_version": float64(1), "baud_rate": float64(115200),
	}
	blocks := []any{
		map[string]any{"id": "intro", "type": "paragraph", "content": "Connect the Watcher."},
		map[string]any{"id": "step", "type": "step", "title": "Flash firmware", "content": "Flash firmware"},
		flash,
	}
	body := map[string]any{"deployment": map[string]any{"blocks": blocks}}
	path := filepath.Join(t.TempDir(), "payload.json")
	write := func() {
		t.Helper()
		encoded, _ := json.Marshal(body)
		if err := os.WriteFile(path, encoded, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	body["app_name"] = "Watcher"
	write()
	if _, err := s.CreateApp(AppCreateParams{FromJSON: path}); err != nil {
		t.Fatal(err)
	}
	delete(body, "app_name")
	write()
	if _, err := s.UpdateApp(AppUpdateParams{AppID: "12345", FromJSON: path, Yes: true}); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 2 {
		t.Fatalf("update writes=%d", len(writes))
	}
	for _, sent := range writes {
		saved := sent["deployment"].(map[string]any)["blocks"].([]any)
		if len(saved) != 3 || !reflect.DeepEqual(saved[:2], blocks[:2]) {
			t.Fatal("surrounding document blocks were lost or changed")
		}
		flash := saved[2].(map[string]any)
		cfg := flash["config"].(map[string]any)
		if !reflect.DeepEqual(cfg, blocks[2].(map[string]any)["config"]) {
			t.Fatal("renderer-readable config was changed or discarded")
		}
		if _, flat := flash["firmware_url"]; flat {
			t.Fatal("posted flat firmware fields")
		}
	}
}

// 端到端复现缺陷：AI 生成的 Muse 上传清单漏了 sdk_token，create/update 发给平台的请求体必须带上声明，
// 否则 Hub 识别不到 token 参数，烧录弹窗没有输入框。
func TestCreateAndUpdateSendMuseSdkTokenDeclaration(t *testing.T) {
	stubFirmwareFetcher(t, []byte("clean firmware"), nil)
	var writes []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == enum.AIApiPathAppUpdate {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			writes = append(writes, body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"app_id": "12345", "be_public": 0}})
	}))
	defer srv.Close()
	s := appServiceForTest(t, srv)
	body := map[string]any{"app_name": "Muse Watcher", "deployment": map[string]any{"blocks": []any{museWatcherBlock()}}}
	path := filepath.Join(t.TempDir(), "payload.json")
	encoded, _ := json.Marshal(body)
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateApp(AppCreateParams{FromJSON: path}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateApp(AppUpdateParams{AppID: "12345", FromJSON: path, Yes: true}); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 2 {
		t.Fatalf("expected create+update writes, got %d", len(writes))
	}
	for i, sent := range writes {
		cfg := sent["deployment"].(map[string]any)["blocks"].([]any)[0].(map[string]any)["config"].(map[string]any)
		field, count := findPrecheckField(t, cfg, "sdk_token")
		if count != 1 || field["required"] != true || field["secret"] != true {
			t.Fatalf("write %d: platform must receive one required secret sdk_token, got count=%d %#v", i, count, field)
		}
		if _, present := cfg["post_flash_config"]; present {
			t.Fatalf("write %d: CLI must not invent post_flash_config, got %#v", i, cfg["post_flash_config"])
		}
	}
}
