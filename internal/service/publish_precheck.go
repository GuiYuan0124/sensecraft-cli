package service

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

const publishPrecheckLogPrefix = "[publish_precheck]"

// PrecheckFinding 单条自检发现；ValueHint 只描述位置/键名，绝不回显明文密码。
type PrecheckFinding struct {
	Severity string `json:"severity"` // error | warning | info
	Code     string `json:"code"`
	Message  string `json:"message"`
	Location string `json:"location,omitempty"`
}

// SuggestedPrecheckField 建议写入 flash-firmware.config.precheck_fields 的声明（无真实值）。
type SuggestedPrecheckField struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
	Secret   bool   `json:"secret"`
	Tooltip  string `json:"tooltip,omitempty"`
}

// PublishPrecheckResult 发布前密钥自检结果。不含场景枚举判断。
// RulesOnly 为本地规则快拦；完整覆盖依赖 AIPrompt（给 AI agent 的自检提示词）。
type PublishPrecheckResult struct {
	OK                   bool                     `json:"ok"`
	Findings             []PrecheckFinding        `json:"findings"`
	SuggestedPrecheck    []SuggestedPrecheckField `json:"suggested_precheck_fields"`
	ExistingPrecheckKeys []string                 `json:"existing_precheck_keys,omitempty"`
	// AIPrompt 密钥泄露自检提示词；规则扫描不能单独当作完整方案（APPLICA-10）。
	AIPrompt string `json:"ai_prompt"`
}

// 常见密钥字段名（规则扫描）；命中后要求进 precheck_fields 且不得明文落盘。
// 含高德/天气等常用命名，仍属「已知形态」快拦，不能替代 AI 自检。
var secretFieldNameHints = []string{
	"wifi_password", "wifi_passwd", "wifi_psk", "wlan_password",
	"password", "passwd", "api_key", "apikey", "access_key", "secret",
	"secret_key", "token", "auth_token", "device_key", "sdk_token",
	"amap_key", "gaode_key", "weather_key", "amap_web_key",
}

// secretValueRE 对齐 validate_manifest.py：匹配凭证「值」形态，不因单纯出现 password 一词误报。
// 额外覆盖 amap/gaode/weather 赋值，以及 key=32位hex；仍无法覆盖全部密钥形态。
var secretValueRE = regexp.MustCompile(`(?i)(mgst_[A-Za-z0-9_-]{6,}|sk-[A-Za-z0-9_-]{8,}|bearer\s+[A-Za-z0-9._-]{8,}|(?:access[_-]?key|password|passwd|secret|api[_-]?key|amap[_-]?key|gaode[_-]?key|weather[_-]?key|amap[_-]?web[_-]?key)\s*[:=]\s*\S{6,}|(?:^|[^A-Za-z0-9_])key\s*[:=]\s*[0-9a-f]{32}\b)`)

// longHexRE：≥32 位连续 hex（高德 Web Key / MD5 形态）。短于 32 不拦，降低颜色值/短 hash 误报。
var longHexRE = regexp.MustCompile(`(?i)\b[0-9a-f]{32,}\b`)

// PublishPrecheckOptions 自检选项。
type PublishPrecheckOptions struct {
	ManifestPath string
	BinPaths     []string
	// ApplySuggestions 为 true 时，在用户已确认的前提下把建议字段写入 manifest（不写真实值）。
	ApplySuggestions bool
}

// RunPublishPrecheck 对本地 manifest（及可选固件 bin）做发布前密钥自检。
//
// 两层：
// 1) 规则快拦：已知前缀/赋值/长 hex、字段名提示、secret 禁 default；
// 2) 始终返回 AIPrompt，由 create-app Skill / Agent 结合配置、固件嵌明文、源码、应用文案做完整判断。
// 规则层不能单独当作「全面拦截」。场景 id 是否合法不在这里判断。
//
// 参数 opts.ManifestPath 必填；BinPaths 可选。ApplySuggestions 为 true 时把建议声明写回 manifest，不写密钥值。
// 读文件或 JSON 非法时返回 error；规则命中时 error 为空且 Result.OK 为 false。
// 日志和 Findings 只描述位置与字段名，不回显密钥原文。
func RunPublishPrecheck(opts PublishPrecheckOptions) (*PublishPrecheckResult, error) {
	path := strings.TrimSpace(opts.ManifestPath)
	if path == "" {
		return nil, fmt.Errorf("manifest path is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		log.Printf("%s 读取 manifest 失败 path=%s: %v", publishPrecheckLogPrefix, path, err)
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("parse manifest JSON: %w", err)
	}

	result := &PublishPrecheckResult{
		OK:                true,
		Findings:          nil,
		SuggestedPrecheck: nil,
		AIPrompt:          SecretLeakAIPrompt(path, opts.BinPaths),
	}

	existingKeys, existingFields := collectExistingPrecheck(root)
	result.ExistingPrecheckKeys = existingKeys

	// 规则扫明文密钥（manifest 文本，不回显命中值）。场景枚举不在本命令内嵌。
	scanTextSecrets(string(raw), "manifest", result)

	// 规则扫常见字段名：配置里出现密钥语义但未声明 precheck_fields
	suggestFromFieldNames(root, existingKeys, result)

	// 已有 precheck_fields：secret 不得带 default
	for _, f := range existingFields {
		key := strings.TrimSpace(stringFromMap(f, "key"))
		secret, _ := f["secret"].(bool)
		if secret {
			if _, hasDefault := f["default"]; hasDefault {
				result.Findings = append(result.Findings, PrecheckFinding{
					Severity: "error",
					Code:     "secret_has_default",
					Message:  fmt.Sprintf("precheck_fields[%s] 标记 secret 时不得设置 default", key),
					Location: "deployment.blocks[].config.precheck_fields",
				})
				result.OK = false
			}
		}
	}

	// 扫描 bin：只报告「发现疑似明文」，不改二进制、不打印值
	for _, bin := range opts.BinPaths {
		bin = strings.TrimSpace(bin)
		if bin == "" {
			continue
		}
		scanBinSecrets(bin, result)
	}

	if opts.ApplySuggestions && len(result.SuggestedPrecheck) > 0 {
		if err := applyPrecheckSuggestions(path, root, result.SuggestedPrecheck); err != nil {
			log.Printf("%s 写入建议 precheck_fields 失败: %v", publishPrecheckLogPrefix, err)
			return result, err
		}
		result.Findings = append(result.Findings, PrecheckFinding{
			Severity: "info",
			Code:     "precheck_fields_written",
			Message:  "已把建议字段写入 manifest 的 flash-firmware.config.precheck_fields（无真实值）",
		})
	}

	log.Printf("%s 完成 ok=%v findings=%d suggested=%d", publishPrecheckLogPrefix, result.OK, len(result.Findings), len(result.SuggestedPrecheck))
	return result, nil
}

func collectExistingPrecheck(root map[string]any) ([]string, []map[string]any) {
	var keys []string
	var fields []map[string]any
	seen := map[string]struct{}{}
	dep, _ := root["deployment"].(map[string]any)
	blocks, _ := dep["blocks"].([]any)
	for _, b := range blocks {
		block, _ := b.(map[string]any)
		if stringFromMap(block, "type") != "flash-firmware" {
			continue
		}
		cfg, _ := block["config"].(map[string]any)
		raw, _ := cfg["precheck_fields"].([]any)
		for _, item := range raw {
			f, ok := item.(map[string]any)
			if !ok {
				continue
			}
			fields = append(fields, f)
			k := strings.TrimSpace(stringFromMap(f, "key"))
			if k == "" {
				continue
			}
			if _, ok := seen[k]; ok {
				continue
			}
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	return keys, fields
}

// textLooksLikeSecret 判断文本是否含疑似明文密钥形态；不返回命中原文。
func textLooksLikeSecret(text string) bool {
	return secretValueRE.MatchString(text) || longHexRE.MatchString(text)
}

func scanTextSecrets(text, location string, result *PublishPrecheckResult) {
	if textLooksLikeSecret(text) {
		result.Findings = append(result.Findings, PrecheckFinding{
			Severity: "error",
			Code:     "plaintext_secret",
			Message:  "检测到疑似明文密钥/密码形态；请从发布物移除明文，并在烧录参数 precheck_fields 中登记为安装时由用户填写（secret=true，不要写 default）",
			Location: location,
		})
		result.OK = false
	}
}

func suggestFromFieldNames(root map[string]any, existing []string, result *PublishPrecheckResult) {
	existingSet := map[string]struct{}{}
	for _, k := range existing {
		existingSet[strings.ToLower(k)] = struct{}{}
	}
	blob, _ := json.Marshal(root)
	lower := strings.ToLower(string(blob))
	for _, hint := range secretFieldNameHints {
		// 优先匹配 JSON 键名 "hint"，避免正文里偶然出现 password 一词误报
		keyPat := `"` + hint + `"`
		if !strings.Contains(lower, keyPat) && !strings.Contains(lower, hint+"=") && !strings.Contains(lower, hint+":") {
			continue
		}
		if _, ok := existingSet[hint]; ok {
			continue
		}
		// 已建议过则跳过
		if suggestedHasKey(result.SuggestedPrecheck, hint) {
			continue
		}
		name := humanizeKey(hint)
		secret := true
		if hint == "wifi_ssid" {
			secret = false
		}
		required := true
		// wifi 密码按产品口径默认可空：开放网络、设备稍后自己配网都不能被卡住
		if hint == "wifi_password" || hint == "wifi_passwd" || hint == "wifi_psk" || hint == "wlan_password" || hint == "wifi_ssid" {
			required = false
		}
		result.SuggestedPrecheck = append(result.SuggestedPrecheck, SuggestedPrecheckField{
			Key:      hint,
			Name:     name,
			Type:     "string",
			Required: required,
			Secret:   secret,
			Tooltip:  "烧录时由用户填写；勿写入固件或 manifest 明文",
		})
		result.Findings = append(result.Findings, PrecheckFinding{
			Severity: "error",
			Code:     "secret_needs_precheck",
			Message:  fmt.Sprintf("检测到密钥相关字段名 %q：请去掉明文，并声明到 precheck_fields（secret=%v，无 default）", hint, secret),
			Location: "manifest",
		})
		result.OK = false
		existingSet[hint] = struct{}{}
	}
	// Wi-Fi SSID 常与密码成对出现
	if strings.Contains(lower, "wifi") || strings.Contains(lower, "wlan") || strings.Contains(lower, "ssid") {
		if _, ok := existingSet["wifi_ssid"]; !ok && !suggestedHasKey(result.SuggestedPrecheck, "wifi_ssid") {
			result.SuggestedPrecheck = append(result.SuggestedPrecheck, SuggestedPrecheckField{
				Key: "wifi_ssid", Name: "Wi-Fi SSID", Type: "string", Required: false, Secret: false,
				Tooltip: "烧录时填写；可空，开放网络或设备稍后配网时不必卡住",
			})
		}
		if _, ok := existingSet["wifi_password"]; !ok && !suggestedHasKey(result.SuggestedPrecheck, "wifi_password") {
			result.SuggestedPrecheck = append(result.SuggestedPrecheck, SuggestedPrecheckField{
				Key: "wifi_password", Name: "Wi-Fi password", Type: "string", Required: false, Secret: true,
				Tooltip: "烧录时填写；secret 字段禁止 default；可空",
			})
			result.Findings = append(result.Findings, PrecheckFinding{
				Severity: "warning",
				Code:     "wifi_precheck_suggested",
				Message:  "内容涉及 Wi-Fi：建议在 precheck_fields 声明 wifi_ssid / wifi_password（password 标 secret、无 default）",
				Location: "manifest",
			})
		}
	}
}

func scanBinSecrets(binPath string, result *PublishPrecheckResult) {
	data, err := os.ReadFile(binPath)
	if err != nil {
		result.Findings = append(result.Findings, PrecheckFinding{
			Severity: "warning",
			Code:     "bin_unreadable",
			Message:  fmt.Sprintf("无法读取固件文件: %s", filepath.Base(binPath)),
			Location: binPath,
		})
		return
	}
	// 抽可打印 ASCII 串再跑正则，避免把整份二进制当文本误报过多
	var printable strings.Builder
	run := 0
	for _, b := range data {
		if b >= 32 && b < 127 {
			printable.WriteByte(b)
			run++
		} else {
			if run > 0 {
				printable.WriteByte('\n')
			}
			run = 0
		}
	}
	text := printable.String()
	// 与 manifest 共用规则（含 ≥32 hex），避免固件漏拦高德类裸 key。
	if textLooksLikeSecret(text) {
		result.Findings = append(result.Findings, PrecheckFinding{
			Severity: "error",
			Code:     "bin_plaintext_secret",
			Message:  fmt.Sprintf("固件 %s 中发现疑似明文密钥字符串：请重编去掉明文后再上传；CLI 不会修改二进制", filepath.Base(binPath)),
			Location: binPath,
		})
		result.OK = false
	}
}

func applyPrecheckSuggestions(path string, root map[string]any, suggestions []SuggestedPrecheckField) error {
	dep, _ := root["deployment"].(map[string]any)
	if dep == nil {
		dep = map[string]any{}
		root["deployment"] = dep
	}
	blocks, _ := dep["blocks"].([]any)
	var flash map[string]any
	for _, b := range blocks {
		block, _ := b.(map[string]any)
		if stringFromMap(block, "type") == "flash-firmware" {
			flash = block
			break
		}
	}
	if flash == nil {
		flash = map[string]any{"id": "flash-1", "type": "flash-firmware", "config": map[string]any{}}
		blocks = append(blocks, flash)
		dep["blocks"] = blocks
	}
	cfg, _ := flash["config"].(map[string]any)
	if cfg == nil {
		cfg = map[string]any{}
		flash["config"] = cfg
	}
	raw, _ := cfg["precheck_fields"].([]any)
	existing := map[string]struct{}{}
	for _, item := range raw {
		if f, ok := item.(map[string]any); ok {
			existing[strings.ToLower(stringFromMap(f, "key"))] = struct{}{}
		}
	}
	for _, s := range suggestions {
		if _, ok := existing[strings.ToLower(s.Key)]; ok {
			continue
		}
		field := map[string]any{
			"key": s.Key, "name": s.Name, "type": s.Type,
			"required": s.Required, "secret": s.Secret,
		}
		if s.Tooltip != "" {
			field["tooltip"] = s.Tooltip
		}
		// 故意不写 default：secret 禁止 default；非 secret 也由用户烧录时填
		raw = append(raw, field)
		existing[strings.ToLower(s.Key)] = struct{}{}
	}
	cfg["precheck_fields"] = raw
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	log.Printf("%s 写回 manifest path=%s suggested=%d", publishPrecheckLogPrefix, path, len(suggestions))
	return os.WriteFile(path, out, 0o644)
}

func suggestedHasKey(list []SuggestedPrecheckField, key string) bool {
	key = strings.ToLower(key)
	for _, s := range list {
		if strings.ToLower(s.Key) == key {
			return true
		}
	}
	return false
}

func humanizeKey(key string) string {
	parts := strings.Split(key, "_")
	for i, p := range parts {
		if p == "" {
			continue
		}
		r := []rune(p)
		r[0] = unicode.ToUpper(r[0])
		parts[i] = string(r)
	}
	return strings.Join(parts, " ")
}
