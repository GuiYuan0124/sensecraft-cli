package service

import (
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
