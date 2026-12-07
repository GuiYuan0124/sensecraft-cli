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

// PublishPrecheckResult 发布前自检结果。
type PublishPrecheckResult struct {
	OK                  bool                     `json:"ok"`
	SceneID             int                      `json:"scene_id,omitempty"`
	SceneSource         string                   `json:"scene_source,omitempty"`
	Findings            []PrecheckFinding        `json:"findings"`
	SuggestedPrecheck   []SuggestedPrecheckField `json:"suggested_precheck_fields"`
	ExistingPrecheckKeys []string                `json:"existing_precheck_keys,omitempty"`
}

// 常见密钥字段名（规则扫描）；命中后要求进 precheck_fields 且不得明文落盘。
var secretFieldNameHints = []string{
	"wifi_password", "wifi_passwd", "wifi_psk", "wlan_password",
	"password", "passwd", "api_key", "apikey", "access_key", "secret",
	"secret_key", "token", "auth_token", "device_key", "sdk_token",
}

// secretValueRE 对齐 validate_manifest.py：匹配凭证「值」形态，不因单纯出现 password 一词误报。
var secretValueRE = regexp.MustCompile(`(?i)(mgst_[A-Za-z0-9_-]{6,}|sk-[A-Za-z0-9_-]{8,}|bearer\s+[A-Za-z0-9._-]{8,}|(?:access[_-]?key|password|passwd|secret|api[_-]?key)\s*[:=]\s*\S{6,})`)

var longHexRE = regexp.MustCompile(`(?i)\b[0-9a-f]{40,}\b`)

// PublishPrecheckOptions 自检选项。
type PublishPrecheckOptions struct {
	ManifestPath string
	BinPaths     []string
	// ApplySuggestions 为 true 时，在用户已确认的前提下把建议字段写入 manifest（不写真实值）。
	ApplySuggestions bool
	// SkipAI 跳过 AI 补漏（仅规则）。
	SkipAI bool
}

// RunPublishPrecheck 对 manifest（及可选 bin）做发布前自检。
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
	}

	info, _ := root["info"].(map[string]any)
	appName := stringFromMap(info, "app_name")
	excerpt := stringFromMap(info, "excerpt")
	introduction := extractIntroduction(root)
	sceneRaw := stringFromMap(info, "scene")

	existingKeys, existingFields := collectExistingPrecheck(root)
	result.ExistingPrecheckKeys = existingKeys

	// 1) 场景：合法 1–7；缺省或可疑时规则/AI 建议
	sceneID := 0
	if sceneRaw != "" {
		if n, ok := parsePositiveInt(sceneRaw); ok {
			sceneID = n
		}
	}
	if sceneID > 0 && IsValidNewSceneID(sceneID) {
		result.SceneID = sceneID
		result.SceneSource = "manifest"
	} else {
		if sceneRaw != "" {
			result.Findings = append(result.Findings, PrecheckFinding{
				Severity: "error",
				Code:     "scene_invalid",
				Message:  fmt.Sprintf("scene 须为 1–7，当前=%q", sceneRaw),
				Location: "info.scene",
			})
			result.OK = false
		}
		if !opts.SkipAI {
			id, src, err := ClassifyHubScene(appName, excerpt, introduction)
			if err != nil {
				log.Printf("%s 场景分类失败: %v", publishPrecheckLogPrefix, err)
			} else {
				result.SceneID = id
				result.SceneSource = src
				result.Findings = append(result.Findings, PrecheckFinding{
					Severity: "warning",
					Code:     "scene_suggested",
					Message:  fmt.Sprintf("建议 scene=%d（来源 %s）", id, src),
					Location: "info.scene",
				})
			}
		}
	}

	// 2) 规则扫明文密钥（manifest 文本，不回显命中值）
	scanTextSecrets(string(raw), "manifest", result)

	// 3) 规则扫常见字段名：配置里出现密钥语义但未声明 precheck_fields
	suggestFromFieldNames(root, existingKeys, result)

	// 4) 已有 precheck_fields：secret 不得带 default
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

	// 5) AI 补漏（场景已在上面；这里扫「是否还有漏网密钥语义」）
	if !opts.SkipAI {
		aiSuggestSecrets(appName, excerpt, introduction, string(raw), existingKeys, result)
	}

	// 6) 扫描 bin：只报告「发现疑似明文」，不改二进制、不打印值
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

func extractIntroduction(root map[string]any) string {
	// 优先从 editor/blocks 拼一段纯文本，避免把整份 JSON 塞进 prompt
	for _, key := range []string{"editor", "content"} {
		if v, ok := root[key]; ok {
			b, _ := json.Marshal(v)
			s := string(b)
			if len(s) > 2000 {
				s = s[:2000]
			}
			return s
		}
	}
	return ""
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

func scanTextSecrets(text, location string, result *PublishPrecheckResult) {
	if secretValueRE.MatchString(text) || longHexRE.MatchString(text) {
		result.Findings = append(result.Findings, PrecheckFinding{
			Severity: "error",
			Code:     "plaintext_secret",
			Message:  "检测到疑似明文密钥/密码形态；请从发布物移除明文，并在 precheck_fields 声明参数（secret=true，不要写 default）",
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
		result.SuggestedPrecheck = append(result.SuggestedPrecheck, SuggestedPrecheckField{
			Key:      hint,
			Name:     name,
			Type:     "string",
			Required: true,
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
				Key: "wifi_ssid", Name: "Wi-Fi SSID", Type: "string", Required: true, Secret: false,
				Tooltip: "烧录时填写；勿硬编码到固件",
			})
		}
		if _, ok := existingSet["wifi_password"]; !ok && !suggestedHasKey(result.SuggestedPrecheck, "wifi_password") {
			result.SuggestedPrecheck = append(result.SuggestedPrecheck, SuggestedPrecheckField{
				Key: "wifi_password", Name: "Wi-Fi password", Type: "string", Required: true, Secret: true,
				Tooltip: "烧录时填写；secret 字段禁止 default",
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

func aiSuggestSecrets(appName, excerpt, introduction, manifestText string, existing []string, result *PublishPrecheckResult) {
	cfg := LoadLLMConfig()
	if cfg.Mock {
		return
	}
	var b strings.Builder
	b.WriteString("Scan this SenseCraft Hub app for runtime secrets that must be user-provided at flash time (Wi-Fi password, API keys, tokens).\n")
	b.WriteString("Return a JSON array of objects: [{\"key\":\"snake_case\",\"name\":\"label\",\"secret\":true}].\n")
	b.WriteString("If none, return []. Do not include real secret values. Keys already declared: ")
	b.WriteString(strings.Join(existing, ","))
	b.WriteString("\nApp name: " + appName + "\nExcerpt: " + excerpt + "\n")
	snippet := manifestText
	if len(snippet) > 4000 {
		snippet = snippet[:4000]
	}
	b.WriteString("Manifest excerpt: " + snippet)
	text, err := ChatCompletion(cfg, "Return only JSON array.", b.String())
	if err != nil || text == "" {
		return
	}
	text = strings.TrimSpace(text)
	// 剥离 markdown 代码围栏
	if i := strings.Index(text, "["); i >= 0 {
		if j := strings.LastIndex(text, "]"); j > i {
			text = text[i : j+1]
		}
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(text), &items); err != nil {
		log.Printf("%s AI 密钥建议解析失败（忽略）", publishPrecheckLogPrefix)
		return
	}
	existingSet := map[string]struct{}{}
	for _, k := range existing {
		existingSet[strings.ToLower(k)] = struct{}{}
	}
	for _, it := range items {
		key := strings.TrimSpace(stringFromMap(it, "key"))
		if key == "" || !isSafePrecheckKey(key) {
			continue
		}
		if _, ok := existingSet[strings.ToLower(key)]; ok {
			continue
		}
		if suggestedHasKey(result.SuggestedPrecheck, key) {
			continue
		}
		name := strings.TrimSpace(stringFromMap(it, "name"))
		if name == "" {
			name = humanizeKey(key)
		}
		secret := true
		if v, ok := it["secret"].(bool); ok {
			secret = v
		}
		result.SuggestedPrecheck = append(result.SuggestedPrecheck, SuggestedPrecheckField{
			Key: key, Name: name, Type: "string", Required: true, Secret: secret,
			Tooltip: "AI 建议：烧录时填写，勿写入明文",
		})
		result.Findings = append(result.Findings, PrecheckFinding{
			Severity: "warning",
			Code:     "ai_secret_suggested",
			Message:  fmt.Sprintf("AI 建议将 %q 声明为 precheck_fields（secret=%v）", key, secret),
		})
		existingSet[strings.ToLower(key)] = struct{}{}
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
	if secretValueRE.MatchString(text) {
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

func isSafePrecheckKey(key string) bool {
	if key == "" || len(key) > 64 {
		return false
	}
	for i, r := range key {
		if i == 0 {
			if !unicode.IsLetter(r) {
				return false
			}
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			continue
		}
		return false
	}
	return true
}

func parsePositiveInt(s string) (int, bool) {
	s = strings.TrimSpace(s)
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, len(s) > 0
}
