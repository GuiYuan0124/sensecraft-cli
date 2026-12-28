package service

import (
	"fmt"
	"os"
	"strings"
)

// 官方固件运行时凭证 key。这些值由 Hub 按登录账号写入，不应再作为网页用户必填。
var officialCredentialKeys = []string{"api_origin", "device_eui", "device_key", "org_id"}

// 固件内 Device API 路径 → Hub 官方能力值。只用完整路径，避免二进制里偶然出现 asr/stt 误判。
var officialCapabilityNeedles = []struct {
	needle string
	id     string
}{
	{"/deviceapi/ai-services/v1/chat/completions", "LLM"},
	{"chat/completions", "LLM"},
	{"/deviceapi/ai-services/v1/audio/transcriptions", "ASR"},
	{"audio/transcriptions", "ASR"},
	{"/deviceapi/ai-services/v1/audio/speech", "TTS"},
	{"audio/speech", "TTS"},
	{"/deviceapi/ai-services/v1/images/generations", "Image generation"},
	{"images/generations", "Image generation"},
}

// HasOfficialCredentialFields 判断 precheck_fields 是否同时声明了 4 个官方凭证 key。
func HasOfficialCredentialFields(fields []map[string]any) bool {
	seen := map[string]struct{}{}
	for _, field := range fields {
		key, _ := field["key"].(string)
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		seen[key] = struct{}{}
	}
	for _, need := range officialCredentialKeys {
		if _, ok := seen[need]; !ok {
			return false
		}
	}
	return true
}

// officialDeviceAPIPaths 只用完整 Device API 路径判断“这是官方服务固件”。
// 短串 chat/completions 可能出现在私有兼容接口里，不能拿来强制官方 4 键。
var officialDeviceAPIPaths = []struct {
	needle string
	id     string
}{
	{"/deviceapi/ai-services/v1/chat/completions", "LLM"},
	{"/deviceapi/ai-services/v1/audio/transcriptions", "ASR"},
	{"/deviceapi/ai-services/v1/audio/speech", "TTS"},
	{"/deviceapi/ai-services/v1/images/generations", "Image generation"},
}

// DetectOfficialCapabilitiesFromFirmware 按完整官方路径识别能力，不要求 4 键齐全。
func DetectOfficialCapabilitiesFromFirmware(binPath string) []string {
	data, err := os.ReadFile(binPath)
	if err != nil || len(data) == 0 {
		return nil
	}
	blob := string(data)
	seen := map[string]struct{}{}
	var out []string
	for _, item := range officialDeviceAPIPaths {
		if !strings.Contains(blob, item.needle) {
			continue
		}
		if _, ok := seen[item.id]; ok {
			continue
		}
		seen[item.id] = struct{}{}
		out = append(out, item.id)
	}
	return out
}

// MissingOfficialCredentialKeys 返回官方固件缺少的凭证 key，按固定顺序。
func MissingOfficialCredentialKeys(fields []map[string]any) []string {
	seen := map[string]struct{}{}
	for _, field := range fields {
		key, _ := field["key"].(string)
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		seen[key] = struct{}{}
	}
	var missing []string
	for _, need := range officialCredentialKeys {
		if _, ok := seen[need]; !ok {
			missing = append(missing, need)
		}
	}
	return missing
}

// AssertOfficialReleaseContract 官方服务固件缺 4 键时拒绝导入。
// 缺陷 APPLICA-93：AI 生成配置漏了 api_origin/org_id 后，Hub 会让用户手填官方参数。
func AssertOfficialReleaseContract(fields []map[string]any, binPath string) error {
	caps := DetectOfficialCapabilitiesFromFirmware(binPath)
	if len(caps) == 0 {
		return nil
	}
	missing := MissingOfficialCredentialKeys(fields)
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf(
		"official Device API firmware (%s) is missing precheck_fields: %s; declare api_origin, device_eui, device_key and org_id as optional Hub-filled keys",
		strings.Join(caps, ", "),
		strings.Join(missing, ", "),
	)
}

// InferOfficialCapabilities 仅在官方凭证字段齐全时，按固件字符串推断官方能力。
// 推断不到时返回空，避免把私有应用误标成官方。
func InferOfficialCapabilities(fields []map[string]any, binPath string) []string {
	if !HasOfficialCredentialFields(fields) {
		return nil
	}
	data, err := os.ReadFile(binPath)
	if err != nil || len(data) == 0 {
		return nil
	}
	blob := string(data)
	seen := map[string]struct{}{}
	var out []string
	for _, item := range officialCapabilityNeedles {
		if !strings.Contains(blob, item.needle) {
			continue
		}
		if _, ok := seen[item.id]; ok {
			continue
		}
		seen[item.id] = struct{}{}
		out = append(out, item.id)
	}
	return out
}

// RelaxOfficialAndWiFiRequired 官方凭证与 wifi 名称/密码默认改为选填。
// 其它字段仍尊重上传者声明的 required。
func RelaxOfficialAndWiFiRequired(fields []map[string]any) {
	relax := map[string]struct{}{
		"api_origin":     {},
		"device_eui":     {},
		"device_key":     {},
		"org_id":         {},
		"wifi_ssid":      {},
		"wifi_password":  {},
	}
	for _, field := range fields {
		key, _ := field["key"].(string)
		if _, ok := relax[strings.TrimSpace(key)]; !ok {
			continue
		}
		field["required"] = false
	}
}
