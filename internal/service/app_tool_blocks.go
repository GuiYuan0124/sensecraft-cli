package service

import (
	"encoding/json"
	"fmt"
	"log"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const flashConfigLogPrefix = "[flash_config]"

// precheck Field 仅允许与 codecraft-flash / 硬件 app-config 契约一致的键。
// tooltip：Hub 展示文案；max_bytes/minimum/maximum：硬件侧约束（issue #14 ESP release 导入）。
var precheckFieldAllowedKeys = map[string]struct{}{
	"key": {}, "name": {}, "type": {}, "required": {}, "secret": {}, "default": {}, "tooltip": {},
	"max_bytes": {}, "minimum": {}, "maximum": {},
}

var precheckFieldTypes = map[string]struct{}{
	"string": {}, "integer": {},
}

// These are config-relative paths for modern deployment.blocks entries.
// Legacy deployment[].tools[] flattened fields are a different wire format.
var appToolConfigKeys = map[string][]string{
	"flash-firmware": {
		"device_id", "device_type", "flash_mode",
		"firmware_url", "firmware_name", "firmware_size", "flash_address",
		"project_zip_url", "project_zip_name", "project_zip_size", "precheck_fields",
		"muse_gadget", "full_flash",
		// codecraft-flash Hub 部署块扩展键：CLI 白名单放行，结构深校验留给 flash SDK / Hub。
		"write_policy", "mcu_target", "mcu_variant", "firmware_sha256", "flash_baud_rate",
		"flash_ranges", "flash_upgrade_ranges", "flash_selected_ranges",
		"post_flash_config", "sensecraft_capabilities",
	},
	"deploy-ai-model": {
		"model", "model.type", "model.model", "device_type", "powerMode", "conf", "iou", "threshold", "triggerAction", "deploy_tool_entry", "firmware_url",
	},
	"ai-vibration": {"detectionType", "deviceType", "windowSize", "isPower", "gpio", "dStatus"},
	"deploy-container-app": {
		"app_id", "app_key", "app_display_name", "app_icon", "app_description",
		"architecture", "architectures", "version", "version_options", "install_form",
		"merged_service", "user_override_flags", "form_field_values", "raw_by_version", "detail_form_fields",
	},
	"node-red":     {"flow_data_url", "flow_data", "model_id", "model_data"},
	"aily-blockly": {"project_id", "device_id", "config"},
}

// museGadgetSKUs matches tool-blocks.md plus known same-row aliases that App
// keeps via production-type grouping (Indicator D1S/D1Pro, Watcher enclosure).
var museGadgetSKUs = map[string]struct{}{
	"114993068": {}, // Indicator D1
	"114993069": {}, // Indicator D1S
	"114993070": {}, // Indicator D1L
	"114993071": {}, // Indicator D1Pro
	"113991315": {}, // Watcher
	"113991275": {}, // Watcher
	"114993275": {}, // Watcher white enclosure (same production type)
	"100073581": {}, // E1001
	"100017057": {}, // E1002
	"100069905": {}, // XIAO 1.47" Touch
	"100056818": {}, // Sticky
}

func isMuseGadgetSKU(deviceID string) bool {
	_, ok := museGadgetSKUs[strings.TrimSpace(deviceID)]
	return ok
}

// isMuseGadgetDevice mirrors App isMuseGadgetFlashDevice when materials are
// available: known SKUs, plus Indicator / Watcher family by product name.
func isMuseGadgetDevice(deviceID string, materials []map[string]any) bool {
	if isMuseGadgetSKU(deviceID) {
		return true
	}
	name := strings.ToLower(materialNameForSKU(materials, deviceID))
	if name == "" {
		return false
	}
	if strings.Contains(name, "sensecap") && strings.Contains(name, "indicator") {
		return true
	}
	if strings.Contains(name, "watcher") && !strings.Contains(name, "xiao") {
		return true
	}
	return false
}

// Watcher Muse SKUs never erase-all (preserve nvsfactory / EUI), even though
// non-Muse firmware is still a merged image at 0x0. Aligns with App
// isWatcherMuseFlashDevice / resolveEffectiveFullFlash.
var watcherMuseFlashSKUs = map[string]struct{}{
	"113991315": {},
	"113991275": {},
	"114993275": {},
}

func isWatcherMuseFlashDevice(deviceID string) bool {
	_, ok := watcherMuseFlashSKUs[strings.TrimSpace(deviceID)]
	return ok
}

// isMuseMergedZeroAddressDevice mirrors App: Muse-capable boards whose only
// non-Muse address is 0x0 (Sticky / Watcher / Indicator / 1.47). E100x stays
// at 0x90000 and is not forced. Grove is 0x0 but not Muse-capable.
func isMuseMergedZeroAddressDevice(deviceID string, materials []map[string]any) bool {
	if !isMuseGadgetDevice(deviceID, materials) {
		return false
	}
	policy, ok := resolveFlashAddressPolicy(deviceID, materials)
	if !ok || !policy.fixed || policy.defaultAddress != "0x0" {
		return false
	}
	return true
}

// shouldForceFullFlashWhenMuseOff mirrors App: Sticky / Indicator / 1.47 keep
// full_flash true when Muse is off. Watcher is excluded (never erase-all).
func shouldForceFullFlashWhenMuseOff(cfg map[string]any, materials []map[string]any) bool {
	if cfg == nil {
		return false
	}
	if muse, ok := cfg["muse_gadget"].(bool); ok && muse {
		return false
	}
	id := strings.TrimSpace(stringFromMap(cfg, "device_id"))
	if isWatcherMuseFlashDevice(id) {
		return false
	}
	return isMuseMergedZeroAddressDevice(id, materials)
}

// flashAddressPolicy returns the device default flash_address.
// fixed means any other address is rejected on create/update (E100x/Wio/
// Watcher/Sticky/Indicator/1.47 only keep one safe option). Ordinary XIAO
// keeps 0x0 / 0x10000, so fixed is false.
type flashAddressPolicy struct {
	defaultAddress string
	fixed          bool
	fileHint       string
}

var flashAddressBySKU = map[string]flashAddressPolicy{
	"114993068": {defaultAddress: "0x0", fixed: true, fileHint: "merged ESP32-S3 .bin from 0x0 only; do not write 0x10000"},
	"114993069": {defaultAddress: "0x0", fixed: true, fileHint: "merged ESP32-S3 .bin from 0x0 only; do not write 0x10000"},
	"114993070": {defaultAddress: "0x0", fixed: true, fileHint: "merged ESP32-S3 .bin from 0x0 only; do not write 0x10000"},
	"114993071": {defaultAddress: "0x0", fixed: true, fileHint: "merged ESP32-S3 .bin from 0x0 only; do not write 0x10000"},
	"113991315": {defaultAddress: "0x0", fixed: true, fileHint: "merged .bin from 0x0 on Xiao/ESP32-S3 port; do not write 0x10000"},
	"113991275": {defaultAddress: "0x0", fixed: true, fileHint: "merged .bin from 0x0 on Xiao/ESP32-S3 port; do not write 0x10000"},
	"114993275": {defaultAddress: "0x0", fixed: true, fileHint: "merged .bin from 0x0 on Xiao/ESP32-S3 port; do not write 0x10000"},
	"100073581": {defaultAddress: "0x90000", fixed: true, fileHint: "application-region .bin only; do not write 0x0 (restore bootloader via full_flash)"},
	"100017057": {defaultAddress: "0x90000", fixed: true, fileHint: "application-region .bin only; do not write 0x0 (restore bootloader via full_flash)"},
	"100069905": {defaultAddress: "0x0", fixed: true, fileHint: "merged .bin from 0x0 only; do not write 0x10000"},
	"100056818": {defaultAddress: "0x0", fixed: true, fileHint: "merged .bin from 0x0 only; do not write 0x10000"},
	// D1001 名称带 reTerminal，但芯片是 ESP32-P4，合并包固定写 0x0，不能落到下面 E100x 的 0x90000。
	"100058144": {defaultAddress: "0x0", fixed: true, fileHint: "merged ESP32-P4 .bin from 0x0 only; do not write 0x90000 or 0x10000"},
	// L2 Pro 是 ESP32-S3 厂测合并包，固定写 0x0；名称含 Wio 但不能套用 Wio Terminal 的 0x4000。
	"100029766": {defaultAddress: "0x0", fixed: true, fileHint: "merged ESP32-S3 factory .bin from 0x0 only; do not write 0x4000 or 0x10000"},
	"102991299": {defaultAddress: "0x4000", fixed: true, fileHint: "application .bin at 0x4000 only; do not write 0x0 (bootloader via UF2/J-Link)"},
	"110061162": {defaultAddress: "0x0", fixed: true, fileHint: ".bin from 0x0 or .hex with in-file addresses"},
	"113991054": {defaultAddress: "0x0", fixed: false, fileHint: "URL with application → 0x10000, otherwise 0x0"},
	"113991115": {defaultAddress: "0x0", fixed: false, fileHint: "URL with application → 0x10000, otherwise 0x0"},
	"113991254": {defaultAddress: "0x0", fixed: false, fileHint: "URL with application → 0x10000, otherwise 0x0"}, // XIAO ESP32C6
}

var xiaoEeDiyKitRE = regexp.MustCompile(`(?i)\bee0[2-5]\b`)

func lookupFlashAddressPolicy(deviceID string) (flashAddressPolicy, bool) {
	p, ok := flashAddressBySKU[strings.TrimSpace(deviceID)]
	return p, ok
}

func materialNameForSKU(materials []map[string]any, deviceID string) string {
	id := strings.TrimSpace(deviceID)
	if id == "" || len(materials) == 0 {
		return ""
	}
	for _, row := range materials {
		if row == nil {
			continue
		}
		for _, key := range []string{"sku", "id", "device_id"} {
			if strings.TrimSpace(stringFromMap(row, key)) == id {
				return strings.TrimSpace(stringFromMap(row, "name"))
			}
		}
	}
	return ""
}

// flashPolicyFromMaterialName mirrors App hmiEspFlashProfile name rules when
// the SKU is not in the hard table (e-paper / IPS / Indicator aliases).
func flashPolicyFromMaterialName(name string) (flashAddressPolicy, bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return flashAddressPolicy{}, false
	}
	if strings.Contains(n, "sticky") {
		return flashAddressPolicy{defaultAddress: "0x0", fixed: true, fileHint: "merged .bin from 0x0 only; do not write 0x10000"}, true
	}
	if strings.Contains(n, "sensecap") && strings.Contains(n, "indicator") {
		return flashAddressPolicy{defaultAddress: "0x0", fixed: true, fileHint: "merged ESP32-S3 .bin from 0x0 only; do not write 0x10000"}, true
	}
	if strings.Contains(n, "watcher") && !strings.Contains(n, "xiao") {
		return flashAddressPolicy{defaultAddress: "0x0", fixed: true, fileHint: "merged .bin from 0x0 only; do not write 0x10000"}, true
	}
	if strings.Contains(n, "wio") && strings.Contains(n, "terminal") {
		return flashAddressPolicy{defaultAddress: "0x4000", fixed: true, fileHint: "application .bin at 0x4000 only; do not write 0x0"}, true
	}
	// L2 / L2 Pro 名称也含 Wio，必须单独认，不能落到 Wio Terminal 的 0x4000。
	if strings.Contains(n, "wio") && strings.Contains(n, "tracker") && strings.Contains(n, "l2") {
		return flashAddressPolicy{defaultAddress: "0x0", fixed: true, fileHint: "merged ESP32-S3 factory .bin from 0x0 only; do not write 0x4000 or 0x10000"}, true
	}
	// 必须先于通用 reTerminal 规则：D1001 名称也含 reterminal，误判成 0x90000 会把合并包写到应用区，设备起不来。
	if strings.Contains(n, "d1001") {
		return flashAddressPolicy{defaultAddress: "0x0", fixed: true, fileHint: "merged ESP32-P4 .bin from 0x0 only; do not write 0x90000 or 0x10000"}, true
	}
	if strings.Contains(n, "reterminal") && !strings.Contains(n, "sticky") {
		return flashAddressPolicy{defaultAddress: "0x90000", fixed: true, fileHint: "application-region .bin only; do not write 0x0"}, true
	}
	if strings.Contains(n, "xiao") {
		if strings.Contains(n, "nrf") || strings.Contains(n, "52840") {
			return flashAddressPolicy{}, false
		}
		isIps := strings.Contains(n, "ips")
		isTouchEsp := strings.Contains(n, "touch") && strings.Contains(n, "display") && strings.Contains(n, "esp32")
		if isIps || isTouchEsp {
			return flashAddressPolicy{defaultAddress: "0x0", fixed: true, fileHint: "merged .bin from 0x0 only; do not write 0x10000"}, true
		}
		if strings.Contains(n, "sense") || strings.Contains(n, "watcher") || strings.Contains(n, "trmnl") {
			return flashAddressPolicy{}, false
		}
		if strings.Contains(n, "round") {
			return flashAddressPolicy{}, false
		}
		isDisplay := strings.Contains(n, "display")
		isEeDiy := xiaoEeDiyKitRE.MatchString(n)
		isEpaperDiy := strings.Contains(n, "epaper") && strings.Contains(n, "diy")
		if isDisplay || isEeDiy || isEpaperDiy {
			return flashAddressPolicy{defaultAddress: "0x90000", fixed: true, fileHint: "application-region .bin only (XIAO e-paper / EE DIY); do not write 0x0"}, true
		}
	}
	return flashAddressPolicy{}, false
}

func resolveFlashAddressPolicy(deviceID string, materials []map[string]any) (flashAddressPolicy, bool) {
	if p, ok := lookupFlashAddressPolicy(deviceID); ok {
		return p, true
	}
	return flashPolicyFromMaterialName(materialNameForSKU(materials, deviceID))
}

func flashMaterialsFromBody(body map[string]any) []map[string]any {
	if body == nil {
		return nil
	}
	var out []map[string]any
	appendRows := func(raw any) {
		list, ok := raw.([]any)
		if !ok {
			return
		}
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
	}
	appendRows(body["materials"])
	if bom, ok := body["bom"].(map[string]any); ok {
		appendRows(bom["materials"])
	}
	return out
}

// isSupportedFlashAddress 允许的单文件 flash_address（与 codecraft-flash 非 0 写入对齐）。
// 不含 0x20000：Muse 应用偏移由站点多段路径写入，不进 Hub 单字段。
func isSupportedFlashAddress(addr string) bool {
	switch strings.TrimSpace(addr) {
	case "0x0", "0x4000", "0x10000", "0x90000":
		return true
	default:
		return false
	}
}

// flashBuildArtifactHint tells Agents what binary shape to upload for this address.
// The CLI does not compile firmware.
func flashBuildArtifactHint(address string, museCapable bool) string {
	switch address {
	case "0x0":
		hint := "upload merged firmware at 0x0 (bootloader+partitions+app in one .bin)"
		if museCapable {
			hint += "; or upload muse-gadget.bin when muse_gadget is true"
		}
		return hint
	case "0x90000":
		hint := "upload application-region .bin only at 0x90000 (no bootloader in the file)"
		if museCapable {
			hint += "; or upload muse-gadget.bin when muse_gadget is true"
		}
		return hint
	case "0x4000":
		return "upload application-region .bin at 0x4000 (Wio); do not upload a 0x0 image over the UF2 bootloader"
	case "0x10000":
		return "upload application package .bin at 0x10000 (often *application*); use 0x0 only when uploading a merged image"
	default:
		return "follow tool-blocks.md / firmware advise --list for this device"
	}
}

func looksLikeApplicationFirmware(firmwareURL, firmwareName string) bool {
	combined := strings.ToLower(firmwareURL + " " + firmwareName + " " + path.Base(strings.Split(firmwareURL, "?")[0]))
	return strings.Contains(combined, "application")
}

// flashFirmwareConfigHasPayload is true when the block is more than an empty
// scaffold and therefore needs a concrete device_id before create/update.
func flashFirmwareConfigHasPayload(cfg map[string]any) bool {
	if cfg == nil {
		return false
	}
	for _, key := range []string{
		"firmware_url", "firmware_name", "firmware_size", "flash_address", "flash_mode",
		"project_zip_url", "project_zip_name", "project_zip_size", "device_type",
		"write_policy", "mcu_target", "mcu_variant", "firmware_sha256",
	} {
		if strings.TrimSpace(stringFromMap(cfg, key)) != "" {
			return true
		}
	}
	if _, ok := cfg["muse_gadget"]; ok {
		return true
	}
	if _, ok := cfg["full_flash"]; ok {
		return true
	}
	if _, ok := cfg["precheck_fields"]; ok {
		return true
	}
	if _, ok := cfg["post_flash_config"]; ok {
		return true
	}
	if _, ok := cfg["flash_ranges"]; ok {
		return true
	}
	if _, ok := cfg["flash_upgrade_ranges"]; ok {
		return true
	}
	if _, ok := cfg["flash_selected_ranges"]; ok {
		return true
	}
	if _, ok := cfg["flash_baud_rate"]; ok {
		return true
	}
	if _, ok := cfg["sensecraft_capabilities"]; ok {
		return true
	}
	return false
}

// flashZipAllowed reports whether flash_mode=zip is valid for this board.
// Only ordinary XIAO ESP32 rows (non-fixed address policy) accept zip.
func flashZipAllowed(deviceID string, materials []map[string]any) (bool, string) {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		return false, "set config.device_id to an ordinary XIAO ESP32 SKU (for example 113991054 C3, 113991254 C6, 113991115 S3 Sense) before using flash_mode zip"
	}
	if policy, ok := resolveFlashAddressPolicy(id, materials); ok {
		if policy.fixed {
			return false, fmt.Sprintf(
				"device_id %s only accepts a single .bin (%s) at flash_address %s; set flash_mode to \"bin\". Zip is only for ordinary XIAO ESP32 (C3/C6/S3 Sense, …)",
				id, policy.fileHint, policy.defaultAddress,
			)
		}
		return true, ""
	}
	return false, fmt.Sprintf(
		"device_id %q is not a known ordinary XIAO zip target. Use flash_mode \"bin\", or set device_id to a listed XIAO SKU from sensecraft-cli app blocks → flash-firmware.device_defaults (zip examples: 113991054, 113991254, 113991115)",
		id,
	)
}

func looksLikeMuseGadgetFirmware(firmwareURL, firmwareName string) bool {
	combined := strings.ToLower(firmwareURL + " " + firmwareName + " " + path.Base(strings.Split(firmwareURL, "?")[0]))
	return strings.Contains(combined, "muse-gadget")
}

// normalizeFlashFirmwareConfig mirrors App editor defaults for Muse / address.
// It only fills missing values and forces Muse↔full_flash mutual exclusion.
// materials (BOM / create payload) unlock name-based e-paper / IPS policies.
func normalizeFlashFirmwareConfig(cfg map[string]any, materials []map[string]any) {
	if cfg == nil {
		return
	}
	deviceID := strings.TrimSpace(stringFromMap(cfg, "device_id"))
	museGadget, museOK := cfg["muse_gadget"].(bool)
	if !museOK {
		museGadget = false
	}
	museDevice := isMuseGadgetDevice(deviceID, materials)
	if museGadget && !museDevice {
		cfg["muse_gadget"] = false
		museGadget = false
	}
	if museGadget {
		if v, present := cfg["full_flash"]; !present {
			cfg["full_flash"] = false
		} else if _, ok := v.(bool); ok {
			cfg["full_flash"] = false
		}
		// Non-bool values stay for validateAppToolBlock to reject.
		ensureMuseSdkTokenDeclaration(cfg)
	} else if museDevice {
		if isWatcherMuseFlashDevice(deviceID) {
			// Watcher: never erase-all (preserve nvsfactory); coerce historical true → false.
			cfg["full_flash"] = false
		} else if isMuseMergedZeroAddressDevice(deviceID, materials) {
			// Sticky/Indicator/1.47: force full erase; ignore explicit false
			// (matches App editor lock when writing merged firmware at 0x0).
			cfg["full_flash"] = true
		} else if _, present := cfg["full_flash"]; !present {
			// E100x etc.: default full erase once; explicit false is kept.
			cfg["full_flash"] = true
		}
	} else if v, ok := cfg["full_flash"].(bool); ok && v {
		cfg["full_flash"] = false
	}

	addr := strings.TrimSpace(stringFromMap(cfg, "flash_address"))
	if policy, ok := resolveFlashAddressPolicy(deviceID, materials); ok {
		if addr == "" {
			next := policy.defaultAddress
			if !policy.fixed && looksLikeApplicationFirmware(stringFromMap(cfg, "firmware_url"), stringFromMap(cfg, "firmware_name")) {
				next = "0x10000"
			}
			cfg["flash_address"] = next
		}
		// Do not silently rewrite a wrong fixed address (e.g. Watcher 0x10000).
		// validateAppToolBlock rejects it so create/update fail with a clear reason.
		return
	}
	// Do not apply XIAO application→0x10000 to unknown SKUs (would mis-address
	// e-paper / IPS when BOM names are missing).
}

// museSdkTokenKey 是 Hub 识别 Muse SDK token 参数的唯一 key（sensecraft-app v1.13 起只认已发布的这个声明）。
const museSdkTokenKey = "sdk_token"

// museSdkTokenField 返回 Muse SDK token 的烧录参数声明（不含任何真实值）。
// 字段定义与后端存量迁移脚本（hub_v12_03_muse_apps）保持一致，新旧应用的弹窗表现才一致。
// token 形如 mgst_ 加 43 个字符，共 48 字节，max_bytes 留到 64 与后端口径对齐。
func museSdkTokenField() map[string]any {
	return map[string]any{
		"key":       museSdkTokenKey,
		"name":      "Muse Gadget SDK token",
		"type":      "string",
		"secret":    true,
		"required":  true,
		"max_bytes": 64,
		"tooltip":   "从 gadgets.muse.ai 获取，格式为 mgst_...",
	}
}

// ensureMuseSdkTokenDeclaration 给 muse_gadget=true 的烧录块补齐 SDK token 参数声明。
//
// 为什么在 CLI 补：Hub 前端只在 precheck_fields 含 sdk_token 时显示 token 输入框，
// 不再因 muse_gadget 自动注入。Muse 固件不填 token 无法配对，AI 生成的上传清单又常漏掉
// 这个声明，结果平台侧“识别不到 token、无法配置”。
//
// 边界：
//   - precheck_fields 不是数组时不动，留给 validateFlashPrecheckFields 报错；
//   - 已声明 sdk_token 时强制 secret/required 为 true（不填就用不了固件），其余属性保留；
//     若作者给它写了 default，仍由校验拒绝，绝不悄悄删掉以免掩盖明文 token；
//   - 不碰 post_flash_config：新应用的写参声明应来自固件自身的配置描述，CLI 写死协议会让
//     Hub 去对一个并不应答该协议的固件发 configure；没有声明时前端自动走旧的 `>sdk_token=` 写入。
func ensureMuseSdkTokenDeclaration(cfg map[string]any) {
	var fields []any
	if raw, present := cfg["precheck_fields"]; present && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return
		}
		fields = list
	}
	declared := false
	for _, item := range fields {
		field, ok := item.(map[string]any)
		if !ok || strings.TrimSpace(stringFromMap(field, "key")) != museSdkTokenKey {
			continue
		}
		declared = true
		if field["secret"] != true || field["required"] != true {
			log.Printf("%s Muse sdk_token 声明改为 secret=true required=true（原 secret=%v required=%v）", flashConfigLogPrefix, field["secret"], field["required"])
		}
		field["secret"] = true
		field["required"] = true
	}
	if !declared {
		cfg["precheck_fields"] = append(fields, museSdkTokenField())
		log.Printf("%s Muse 烧录块缺少 sdk_token 参数声明，已自动补上 device_id=%s", flashConfigLogPrefix, stringFromMap(cfg, "device_id"))
	}
}

func validateAppToolBlock(block map[string]any, kind string, index int, materials []map[string]any) error {
	keys, tool := appToolConfigKeys[kind]
	if !tool {
		return nil
	}
	label := fmt.Sprintf("deployment.blocks[%d] (%s)", index, kind)
	cfg, ok := block["config"].(map[string]any)
	if !ok || cfg == nil {
		return fmt.Errorf("%s requires a config object; put tool settings inside block.config (flat legacy tool fields are not rendered)", label)
	}
	for _, key := range keys {
		root := strings.SplitN(key, ".", 2)[0]
		if root == "config" {
			continue // Aily's config.config is a string, not another tool wrapper.
		}
		if _, flat := block[root]; flat {
			return fmt.Errorf("%s: move %s inside config; do not mix flat settings and config", label, root)
		}
	}
	switch cfg["config"].(type) {
	case map[string]any, []any:
		return fmt.Errorf("%s: remove the extra config.config wrapper; tool settings belong directly in block.config", label)
	}
	if kind == "node-red" {
		if flow := cfg["flow_data"]; flow != nil {
			switch flow.(type) {
			case map[string]any, []any:
			default:
				return fmt.Errorf("%s: config.flow_data must be an object or array, not a JSON string", label)
			}
		}
		if model := cfg["model_data"]; model != nil {
			if _, ok := model.(map[string]any); !ok {
				return fmt.Errorf("%s: config.model_data must be an object or null", label)
			}
		}
	}
	if kind != "flash-firmware" {
		return nil
	}
	for _, key := range []string{"device_id", "device_type", "firmware_name", "project_zip_name", "firmware_size", "project_zip_size", "flash_mode", "flash_address", "firmware_url", "project_zip_url"} {
		if value, present := cfg[key]; present {
			if _, ok := value.(string); !ok {
				return fmt.Errorf("%s: config.%s must be a string (use an empty string for a pending value)", label, key)
			}
		}
	}
	for _, key := range []string{"firmware_url", "project_zip_url"} {
		if value, _ := cfg[key].(string); value != "" {
			if err := validateHTTPOrHTTPSURL(value, label+" config."+key); err != nil {
				// Do not echo private/signed URLs from the payload.
				return fmt.Errorf("%s: config.%s must be an http(s) URL", label, key)
			}
		}
	}
	for _, key := range []string{"firmware_size", "project_zip_size"} {
		if value, _ := cfg[key].(string); value != "" {
			size, err := strconv.ParseUint(value, 10, 64)
			if err != nil || size == 0 {
				return fmt.Errorf("%s: config.%s must be a positive byte count string (decimal bytes, no units). Copy the `size` field from `file upload` JSON — do not invent a value", label, key)
			}
		}
	}
	if modeHint, _ := cfg["flash_mode"].(string); modeHint != "zip" {
		if url := strings.TrimSpace(stringFromMap(cfg, "firmware_url")); url != "" {
			if strings.TrimSpace(stringFromMap(cfg, "firmware_size")) == "" {
				return fmt.Errorf("%s: config.firmware_size is required when config.firmware_url is set — copy the numeric `size` from the type-4 `file upload` response so CLI can check merged vs app-region plausibility", label)
			}
		}
	} else if zipURL := strings.TrimSpace(stringFromMap(cfg, "project_zip_url")); zipURL != "" {
		if strings.TrimSpace(stringFromMap(cfg, "project_zip_size")) == "" {
			return fmt.Errorf("%s: config.project_zip_size is required when config.project_zip_url is set — copy the numeric `size` from the upload response", label)
		}
	}
	mode, _ := cfg["flash_mode"].(string)
	if mode != "" && mode != "bin" && mode != "zip" {
		return fmt.Errorf("%s: config.flash_mode must be \"bin\" or \"zip\" (got %q); .hex is only selected inside Grove Beginner bin mode when the file itself is .hex", label, mode)
	}
	address, _ := cfg["flash_address"].(string)
	// 与 codecraft-flash 一致：显式放行应用区非 0（0x90000 / 0x10000 / 0x4000）；Muse 0x20000 仍禁止写入该字段。
	if address != "" && !isSupportedFlashAddress(address) {
		return fmt.Errorf("%s: unsupported config.flash_address %q — allowed values are 0x0, 0x4000, 0x10000, 0x90000 (never 0x20000; Muse app offset is applied by the site multi-segment path). See sensecraft-cli app blocks → flash-firmware.device_defaults", label, address)
	}
	deviceID := strings.TrimSpace(stringFromMap(cfg, "device_id"))
	if deviceID == "" && flashFirmwareConfigHasPayload(cfg) {
		return fmt.Errorf("%s: config.device_id is required before create/update once flash-firmware has firmware or flash settings. Resolve the material SKU with `sensecraft-cli app bom search` or `app blocks` → flash-firmware.device_defaults (examples: Watcher 113991315, E1001 100073581, XIAO C3 113991054). An empty config object {} is still allowed as a pending scaffold", label)
	}
	if deviceID != "" && flashFirmwareConfigHasPayload(cfg) {
		if _, knownSKU := lookupFlashAddressPolicy(deviceID); !knownSKU {
			if _, named := flashPolicyFromMaterialName(materialNameForSKU(materials, deviceID)); !named {
				return fmt.Errorf("%s: config.device_id %q is not in flash-firmware.device_defaults and no matching materials[].name was provided for that id. Unknown SKUs cannot safely choose 0x0 vs 0x10000 vs 0x90000 (e-paper/IPS depend on the catalog name). Fix by: (1) use a listed SKU from `sensecraft-cli app blocks`, or (2) add a BOM materials row with id/sku=%s and the exact product name from `app bom search`, then retry", label, deviceID, deviceID)
			}
		}
	}
	if mode == "zip" {
		if ok, reason := flashZipAllowed(deviceID, materials); !ok {
			return fmt.Errorf("%s: config.flash_mode \"zip\" rejected — %s", label, reason)
		}
	}
	if policy, ok := resolveFlashAddressPolicy(deviceID, materials); ok && policy.fixed && address != "" && address != policy.defaultAddress {
		return fmt.Errorf("%s: config.flash_address %q is unsafe for device_id %s — this board is fixed at %s (%s). Omit flash_address to let CLI fill the default, or set it to %s", label, address, deviceID, policy.defaultAddress, policy.fileHint, policy.defaultAddress)
	}
	for _, key := range []string{"muse_gadget", "full_flash"} {
		if value, present := cfg[key]; present {
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("%s: config.%s must be a JSON boolean true/false, not a string or number (got %T). String \"false\" can be treated as truthy in some readers", label, key, value)
			}
		}
	}
	if cfg["muse_gadget"] == true && cfg["full_flash"] == true {
		return fmt.Errorf("%s: config.full_flash must be false when config.muse_gadget is true — Muse uses a multi-segment layout without erase-all; the editor hides full_flash while Muse is on", label)
	}
	if (cfg["muse_gadget"] == true || cfg["full_flash"] == true) && !isMuseGadgetDevice(deviceID, materials) {
		return fmt.Errorf("%s: config.muse_gadget/full_flash can be true only for Muse-capable SKUs (Indicator/Watcher/E1001/E1002/1.47 Touch/Sticky). device_id %q is not in that set — set both flags false, or change device_id after checking app blocks → flash-firmware.device_defaults", label, deviceID)
	}
	name := stringFromMap(cfg, "firmware_name")
	url := stringFromMap(cfg, "firmware_url")
	if cfg["muse_gadget"] == true {
		if (name != "" || url != "") && !looksLikeMuseGadgetFirmware(url, name) {
			return fmt.Errorf("%s: muse_gadget is true but firmware_url/firmware_name do not look like muse-gadget.bin (firmware_name=%q). Upload Muse SDK output as muse-gadget.bin only; the app site writes it at 0x20000 and keeps flash_address as the device default (do not write 0x20000). Or set muse_gadget false for a normal merged/app-region image", label, name)
		}
	} else if (name != "" || url != "") && looksLikeMuseGadgetFirmware(url, name) {
		return fmt.Errorf("%s: firmware_url/firmware_name look like muse-gadget.bin but muse_gadget is false (firmware_name=%q). Either set muse_gadget true and full_flash false on a Muse-capable SKU, or upload a normal board image (merged at 0x0 / app-region at 0x90000|0x4000|0x10000) and rename so the file does not contain \"muse-gadget\"", label, name)
	}
	if err := validateFlashFirmwareShape(label, cfg, materials); err != nil {
		return err
	}
	// Hub v1.2：precheck_fields 与 codecraft-flash Field 对齐；其余 flash 扩展键仅放行。
	if err := validateFlashPrecheckFields(label, cfg); err != nil {
		return err
	}
	// 写参声明有则校验协议；当前硬件固件是 serial-json-v2，Muse 存量仍是 v1。
	if raw, ok := cfg["post_flash_config"]; ok && raw != nil {
		pfc, isMap := raw.(map[string]any)
		if !isMap {
			log.Printf("%s post_flash_config 非对象", flashConfigLogPrefix)
			return fmt.Errorf("%s: config.post_flash_config must be an object", label)
		}
		if err := validatePostFlashConfig(label, pfc); err != nil {
			return err
		}
	}
	if caps, ok := cfg["sensecraft_capabilities"]; ok && caps != nil {
		if _, isArr := caps.([]any); !isArr {
			log.Printf("%s sensecraft_capabilities 须为数组", flashConfigLogPrefix)
			return fmt.Errorf("%s: config.sensecraft_capabilities must be an array", label)
		}
	}
	return nil
}

// validatePostFlashConfig 校验烧录后写参声明。
// protocol 只接受 serial-json-v1（Muse 存量）和 serial-json-v2（当前硬件固件）。
func validatePostFlashConfig(label string, pfc map[string]any) error {
	protocol := strings.TrimSpace(stringFromMap(pfc, "protocol"))
	if protocol != "serial-json-v1" && protocol != "serial-json-v2" {
		log.Printf("%s post_flash_config.protocol 不支持 protocol=%s", flashConfigLogPrefix, protocol)
		return fmt.Errorf("%s: config.post_flash_config.protocol must be serial-json-v1 or serial-json-v2", label)
	}
	appID := strings.TrimSpace(stringFromMap(pfc, "app_id"))
	if appID == "" || len(appID) > 96 {
		return fmt.Errorf("%s: config.post_flash_config.app_id is required", label)
	}
	for _, r := range appID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			continue
		}
		return fmt.Errorf("%s: config.post_flash_config.app_id is invalid", label)
	}
	schemaVersion, ok := intFromAny(pfc["schema_version"])
	if !ok || schemaVersion < 1 {
		return fmt.Errorf("%s: config.post_flash_config.schema_version must be an integer >= 1", label)
	}
	baudRate, ok := intFromAny(pfc["baud_rate"])
	if !ok || baudRate < 9600 || baudRate > 921600 {
		return fmt.Errorf("%s: config.post_flash_config.baud_rate must be an integer between 9600 and 921600", label)
	}
	return nil
}

// intFromAny 把 JSON 数字收成 int。CLI 解码后常见 float64。
func intFromAny(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float64:
		if n != float64(int(n)) {
			return 0, false
		}
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	default:
		return 0, false
	}
}

// validateFlashPrecheckFields 校验烧录后参数字段定义。
// 空数组表示省略参数步骤（合法）；拒绝未知键（含历史 info）。
func validateFlashPrecheckFields(label string, cfg map[string]any) error {
	raw, ok := cfg["precheck_fields"]
	if !ok || raw == nil {
		return nil
	}
	fields, ok := raw.([]any)
	if !ok {
		log.Printf("%s precheck_fields 非数组", flashConfigLogPrefix)
		return fmt.Errorf("%s: config.precheck_fields must be an array", label)
	}
	for i, item := range fields {
		field, ok := item.(map[string]any)
		if !ok {
			log.Printf("%s precheck_fields[%d] 非对象", flashConfigLogPrefix, i)
			return fmt.Errorf("%s: config.precheck_fields[%d] must be an object", label, i)
		}
		for k := range field {
			if _, allowed := precheckFieldAllowedKeys[k]; !allowed {
				// 与 flash SDK deny_unknown_fields 一致；info 等需先扩契约再放行。
				log.Printf("%s 拒绝未知 Field 键 %q index=%d", flashConfigLogPrefix, k, i)
				return fmt.Errorf("%s: config.precheck_fields[%d] has unsupported key %q (allowed: key,name,type,required,secret,default,tooltip,max_bytes,minimum,maximum)", label, i, k)
			}
		}
		key := strings.TrimSpace(stringFromMap(field, "key"))
		if key == "" {
			return fmt.Errorf("%s: config.precheck_fields[%d] requires non-empty string key", label, i)
		}
		if strings.TrimSpace(stringFromMap(field, "name")) == "" {
			return fmt.Errorf("%s: config.precheck_fields[%d] (%s) requires non-empty string name", label, i, key)
		}
		typ := stringFromMap(field, "type")
		if _, ok := precheckFieldTypes[typ]; !ok {
			return fmt.Errorf("%s: config.precheck_fields[%d] (%s) type must be \"string\" or \"integer\"", label, i, key)
		}
		if v, present := field["required"]; present {
			if _, ok := v.(bool); !ok {
				return fmt.Errorf("%s: config.precheck_fields[%d] (%s) required must be a boolean", label, i, key)
			}
		}
		secret := false
		if v, present := field["secret"]; present {
			b, ok := v.(bool)
			if !ok {
				return fmt.Errorf("%s: config.precheck_fields[%d] (%s) secret must be a boolean", label, i, key)
			}
			secret = b
		}
		// 密钥类参数标 secret 时禁止 default（真实值只在烧录时填写）
		if secret {
			if _, hasDefault := field["default"]; hasDefault {
				log.Printf("%s secret 字段禁止 default key=%s", flashConfigLogPrefix, key)
				return fmt.Errorf("%s: config.precheck_fields[%d] (%s) secret fields must not set default", label, i, key)
			}
		}
		if v, present := field["tooltip"]; present {
			if _, ok := v.(string); !ok {
				return fmt.Errorf("%s: config.precheck_fields[%d] (%s) tooltip must be a string", label, i, key)
			}
		}
		for _, numKey := range []string{"max_bytes", "minimum", "maximum"} {
			if v, present := field[numKey]; present {
				switch v.(type) {
				case float64, float32, int, int32, int64, json.Number:
					// ok
				default:
					return fmt.Errorf("%s: config.precheck_fields[%d] (%s) %s must be a number", label, i, key, numKey)
				}
			}
		}
	}
	log.Printf("%s 校验通过 fields=%d", flashConfigLogPrefix, len(fields))
	return nil
}

// Size heuristics when only firmware_size is available (create/update has no
// local bytes). Conservative gates to catch the common AI mistake of shipping
// an app-only bin as a 0x0 merge, or a whole-flash image as an app-region bin.
const (
	flashMinMergedFirmwareBytes   = 200 * 1024       // bootloader+table+app is rarely smaller
	flashMaxAppRegionFirmwareBytes = 4 * 1024 * 1024 // >4MiB usually means a full-chip dump/merge
)

func validateFlashFirmwareShape(label string, cfg map[string]any, materials []map[string]any) error {
	if cfg == nil {
		return nil
	}
	mode := strings.TrimSpace(stringFromMap(cfg, "flash_mode"))
	if mode == "zip" {
		return nil
	}
	sizeStr := strings.TrimSpace(stringFromMap(cfg, "firmware_size"))
	if sizeStr == "" {
		return nil
	}
	size, err := strconv.ParseUint(sizeStr, 10, 64)
	if err != nil || size == 0 {
		return nil
	}
	deviceID := strings.TrimSpace(stringFromMap(cfg, "device_id"))
	addr := strings.TrimSpace(stringFromMap(cfg, "flash_address"))
	policy, hasPolicy := resolveFlashAddressPolicy(deviceID, materials)
	if addr == "" && hasPolicy {
		addr = policy.defaultAddress
	}
	name := stringFromMap(cfg, "firmware_name")
	url := stringFromMap(cfg, "firmware_url")
	if name == "" {
		name = "(unnamed)"
	}

	if cfg["muse_gadget"] == true {
		if size > flashMaxAppRegionFirmwareBytes {
			return fmt.Errorf("%s: firmware_size %s bytes (%s) is too large for Muse muse-gadget.bin (app segment at 0x20000). A file this big usually looks like a whole-flash/merged image — rebuild/export the Muse app binary only, or set muse_gadget false and use the board's merged/app-region recipe from device_defaults.build_artifact", label, sizeStr, name)
		}
		return nil
	}

	switch addr {
	case "0x0":
		// Grove Beginner is plain .bin/.hex at 0x0 — never apply the ESP merge floor.
		expectsMerge := boardExpectsMergedFirmwareAtZero(deviceID, materials)
		if expectsMerge && size < flashMinMergedFirmwareBytes {
			return fmt.Errorf("%s: firmware_size %s bytes (%s) is too small for flash_address 0x0 on device_id %s — 0x0 expects a merged image (bootloader+partitions+app), typically ≥ %d bytes. Rebuild with the board merge recipe (see device_defaults.build_artifact), or if this is an application-only package on ordinary XIAO use flash_address 0x10000 and a name/URL containing \"application\"", label, sizeStr, name, deviceID, flashMinMergedFirmwareBytes)
		}
		// Ordinary XIAO also uses 0x0 for merges; keep the size floor when the
		// address is explicitly 0x0 (empty address + application name fills 0x10000).
		if !expectsMerge && !isGroveBeginnerSKU(deviceID) && size < flashMinMergedFirmwareBytes {
			return fmt.Errorf("%s: firmware_size %s bytes (%s) is too small for flash_address 0x0 on device_id %s — 0x0 expects a merged image (bootloader+partitions+app), typically ≥ %d bytes. Rebuild with the board merge recipe (see device_defaults.build_artifact), or if this is an application-only package on ordinary XIAO use flash_address 0x10000 and a name/URL containing \"application\"", label, sizeStr, name, deviceID, flashMinMergedFirmwareBytes)
		}
		// Mid-size app-only bins often clear the ≥200KiB merge floor. Name/URL
		// containing "application" is the documented signal for SSCMA/app packages.
		if expectsMerge && looksLikeApplicationFirmware(url, name) {
			return fmt.Errorf("%s: firmware_url/firmware_name %q looks like an application-only package, but device_id %s flash_address 0x0 requires a merged image (bootloader+partitions+app). Rebuild with the board merge recipe (device_defaults.build_artifact), then re-upload. Ordinary XIAO application packages use flash_address 0x10000 — not Watcher/Sticky/Indicator/IPS/1.47", label, name, deviceID)
		}
	case "0x90000", "0x4000", "0x10000":
		if size > flashMaxAppRegionFirmwareBytes {
			hint := "application-region .bin only (no bootloader in the file)"
			if hasPolicy {
				hint = policy.fileHint
			}
			return fmt.Errorf("%s: firmware_size %s bytes (%s) is too large for flash_address %s on device_id %s — that offset expects an %s, typically ≤ %d bytes. A file this big usually looks like a 0x0 merged/whole-flash image; rebuild the app-region artifact or switch the board/address to match a merged image at 0x0", label, sizeStr, name, addr, deviceID, hint, flashMaxAppRegionFirmwareBytes)
		}
	}
	return nil
}

// alignFlashFirmwareBlock copies flat flash settings into config, then drops
// those fields from the block. The app site reads block.config only.
// A filled config wins over a different value on the block.
func alignFlashFirmwareBlock(block map[string]any, materials []map[string]any) {
	if block == nil {
		return
	}
	raw, exists := block["config"]
	cfg, isMap := raw.(map[string]any)
	if exists && !isMap {
		return
	}
	if !exists {
		if !flashBlockHasFlatSettings(block) {
			return
		}
		cfg = map[string]any{}
	}
	keys := appToolConfigKeys["flash-firmware"]
	for _, key := range keys {
		root, rootOK := block[key]
		cfgVal, cfgOK := cfg[key]
		if rootOK && (!cfgOK || flashSettingBlank(cfgVal) && !flashSettingBlank(root)) {
			cfg[key] = root
		}
	}
	normalizeFlashFirmwareConfig(cfg, materials)
	block["config"] = cfg
	for _, key := range keys {
		delete(block, key)
	}
}

func flashBlockHasFlatSettings(block map[string]any) bool {
	for _, key := range appToolConfigKeys["flash-firmware"] {
		if _, ok := block[key]; ok {
			return true
		}
	}
	return false
}

func flashSettingBlank(v any) bool {
	if v == nil {
		return true
	}
	text, ok := v.(string)
	return ok && strings.TrimSpace(text) == ""
}
