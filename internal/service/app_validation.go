package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"unicode/utf8"

	"sensecraft-cloud-terminal/internal/client"
	"sensecraft-cloud-terminal/internal/enum"
)

const (
	maxAppNameRunes    = 60
	maxAppExcerptRunes = 300

	sourceRepoURLLogPrefix = "[source_repo_url]"

	// 与 Hub sourceRepoUrl.js 中文文案保持一致，前端/CLI 直接展示。
	msgSourceRepoRequired = "开启允许二次创作后，请填写源码仓库地址。"
	msgSourceRepoFormat   = "请输入有效的源码仓库地址，格式为 https://域名/owner/repo。"
)

// 仅允许三大托管站公开 HTTPS 根地址；自建 GitLab / SSH / HTTP 一律拒绝。
var allowedSourceRepoHosts = map[string]struct{}{
	"github.com": {},
	"gitee.com":  {},
	"gitlab.com": {},
}

// validateAppInfoPatch checks info fields present in a create/update JSON patch.
// Aligns with Console infoForm + publish validateForm + schema (app fields).
// Only keys present in body are validated (sparse update stays sparse).
func validateAppInfoPatch(body map[string]any) error {
	if body == nil {
		return nil
	}
	if _, ok := body["app_name"]; ok {
		if err := validateAppName(stringFromMap(body, "app_name")); err != nil {
			return err
		}
	}
	if _, ok := body["excerpt"]; ok {
		if err := validateAppExcerpt(stringFromMap(body, "excerpt")); err != nil {
			return err
		}
	}
	if _, ok := body["scene"]; ok {
		scene := stringFromMap(body, "scene")
		if scene == "" {
			return fmt.Errorf("scene is required (non-empty id from model constants app_scenarios_array)")
		}
	}
	// 旧 JSON 若仍带该键，只校验 0/1；真正提交前会丢掉，创作侧不再写入。
	if _, ok := body["allow_clone"]; ok {
		if err := validateAppAllowFlag(body, "allow_clone"); err != nil {
			return err
		}
	}
	if _, ok := body["allow_commerce"]; ok {
		if err := validateAppAllowFlag(body, "allow_commerce"); err != nil {
			return err
		}
	}
	// Hub v1.2：二次创作开关，与平台内 allow_clone 解耦
	if _, ok := body["allow_remix"]; ok {
		if err := validateAppAllowFlag(body, "allow_remix"); err != nil {
			return err
		}
	}
	if _, ok := body["images"]; ok {
		if body["images"] == nil {
			return fmt.Errorf("images is required (non-empty URL array; at least 1, max %d)", MaxAppImageCount)
		}
		imgs := normalizeAppImages(body["images"])
		if len(imgs) == 0 {
			return fmt.Errorf("images must contain at least 1 URL (Console: at least one image; max %d)", MaxAppImageCount)
		}
		if err := validateAppImageCount(imgs); err != nil {
			return err
		}
		for _, u := range imgs {
			if err := validateAppImageURL(u); err != nil {
				return err
			}
		}
	}
	// source_repo_url 的「必填」依赖最终 allow_remix，
	// 在 applyAppPatch 解析 allow_remix 之后走 resolveSourceRepoForSave。
	// 这里只对「本次显式传入且非空」的值做格式校验，尽早失败。
	if raw, ok := body["source_repo_url"]; ok && raw != nil {
		if text, isStr := raw.(string); isStr {
			if strings.TrimSpace(text) != "" {
				if _, err := normalizeSourceRepoURL(text); err != nil {
					return err
				}
			}
		} else {
			return fmt.Errorf("%s", msgSourceRepoFormat)
		}
	}
	return nil
}

// normalizeSourceRepoURL 规范化并校验二次创作源码仓地址。
// 合法返回 https://host/owner/repo；非法返回与 Hub 一致的中文错误。
// 规则：仅 HTTPS；host 白名单；path 恰好两段；拒绝 userinfo/query/hash；
// 剥 www.、尾斜杠、.git。不请求远端，仓库不存在也可保存。
func normalizeSourceRepoURL(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		log.Printf("%s 拒绝空地址", sourceRepoURLLogPrefix)
		return "", fmt.Errorf("%s", msgSourceRepoFormat)
	}
	parsed, err := url.Parse(text)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		log.Printf("%s 解析失败 raw=%q", sourceRepoURLLogPrefix, text)
		return "", fmt.Errorf("%s", msgSourceRepoFormat)
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		log.Printf("%s 拒绝非 HTTPS scheme=%q", sourceRepoURLLogPrefix, parsed.Scheme)
		return "", fmt.Errorf("%s", msgSourceRepoFormat)
	}
	// 根地址两段 path，不允许账号密码、查询串、锚点。
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		log.Printf("%s 拒绝 userinfo/query/hash", sourceRepoURLLogPrefix)
		return "", fmt.Errorf("%s", msgSourceRepoFormat)
	}

	host := strings.ToLower(parsed.Hostname())
	host = strings.TrimPrefix(host, "www.")
	if _, ok := allowedSourceRepoHosts[host]; !ok {
		log.Printf("%s 拒绝非白名单 host=%q", sourceRepoURLLogPrefix, host)
		return "", fmt.Errorf("%s", msgSourceRepoFormat)
	}

	segs := sourceRepoPathSegments(parsed.Path)
	if len(segs) != 2 {
		log.Printf("%s path 段数不为 2 segs=%v", sourceRepoURLLogPrefix, segs)
		return "", fmt.Errorf("%s", msgSourceRepoFormat)
	}
	owner, repo := segs[0], segs[1]
	if owner == "" || repo == "" || strings.ContainsAny(owner, "?#") || strings.ContainsAny(repo, "?#") {
		return "", fmt.Errorf("%s", msgSourceRepoFormat)
	}
	return "https://" + host + "/" + owner + "/" + repo, nil
}

// sourceRepoPathSegments 去掉尾斜杠与末段 .git 后拆分 path。
func sourceRepoPathSegments(pathname string) []string {
	path := strings.TrimRight(pathname, "/")
	if strings.HasSuffix(strings.ToLower(path), ".git") {
		path = path[:len(path)-4]
	}
	var segs []string
	for _, p := range strings.Split(path, "/") {
		if p != "" {
			segs = append(segs, p)
		}
	}
	return segs
}

// dropRetiredAllowClone 从创作请求里去掉已下架的 allow_clone。
// Hub v1.2 创建/编辑不再携带该参数；服务端缺省按 0 落库。平台内 clone 仍读服务端字段，不走这条写入路径。
func dropRetiredAllowClone(body map[string]any) {
	if body == nil {
		return
	}
	if _, ok := body["allow_clone"]; ok {
		delete(body, "allow_clone")
		log.Printf("[allow_clone] 创作请求已去掉下架字段 allow_clone")
	}
}

// OmitRetiredAllowClone 从 CLI 对外 JSON 去掉 allow_clone，避免创建/查看结果再带出该字段。
// 内部 clone 判断仍读服务端原始 view，不走这里。
func OmitRetiredAllowClone(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return raw
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	if !omitRetiredAllowCloneValue(v) {
		return raw
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

func omitRetiredAllowCloneValue(v any) bool {
	changed := false
	switch node := v.(type) {
	case map[string]any:
		if _, ok := node["allow_clone"]; ok {
			delete(node, "allow_clone")
			changed = true
		}
		for _, child := range node {
			if omitRetiredAllowCloneValue(child) {
				changed = true
			}
		}
	case []any:
		for _, child := range node {
			if omitRetiredAllowCloneValue(child) {
				changed = true
			}
		}
	}
	return changed
}

// resolveSourceRepoForSave 按 allow_remix（二次创作）规则处理源码仓字段（对齐 Hub）。
// 故意不读 allow_clone：平台内 Clone 与二次创作是两套能力。
// - 开启二次创作：必填合法地址，返回规范化 URL
// - 关闭：可不填；未改字段则不动（ok=false）；空串存空；非空仍规范化
// touched 表示 patch 是否显式携带 source_repo_url（合并前判断）。
func resolveSourceRepoForSave(allowRemix any, rawURL any, touched bool, existingURL any) (normalized string, apply bool, err error) {
	remixOn := allowCloneIsOne(allowRemix)
	if b, ok := allowRemix.(bool); ok && b {
		remixOn = true
	}
	if s, ok := allowRemix.(string); ok && strings.TrimSpace(s) == "1" {
		remixOn = true
	}

	if remixOn {
		candidate := existingURL
		if touched {
			candidate = rawURL
		}
		text, ok := candidate.(string)
		if !ok || strings.TrimSpace(text) == "" {
			// 开启二次创作时地址必填：patch 未带则回退已有值，仍空则报中文必填错误。
			log.Printf("%s allow_remix=1 缺少源码仓地址 touched=%v", sourceRepoURLLogPrefix, touched)
			return "", false, fmt.Errorf("%s", msgSourceRepoRequired)
		}
		out, err := normalizeSourceRepoURL(text)
		if err != nil {
			return "", false, err
		}
		log.Printf("%s 二次创作开启 url=%s", sourceRepoURLLogPrefix, out)
		return out, true, nil
	}

	// 关闭二次创作：未改字段则不动，避免稀疏更新误清空。
	if !touched {
		return "", false, nil
	}
	if rawURL == nil {
		log.Printf("%s 二次创作关闭，显式清空", sourceRepoURLLogPrefix)
		return "", true, nil
	}
	text, ok := rawURL.(string)
	if !ok {
		return "", false, fmt.Errorf("%s", msgSourceRepoFormat)
	}
	if strings.TrimSpace(text) == "" {
		log.Printf("%s 二次创作关闭，显式空串", sourceRepoURLLogPrefix)
		return "", true, nil
	}
	out, err := normalizeSourceRepoURL(text)
	if err != nil {
		return "", false, err
	}
	log.Printf("%s 二次创作关闭仍规范化非空 url=%s", sourceRepoURLLogPrefix, out)
	return out, true, nil
}

func validateAppExcerpt(excerpt string) error {
	excerpt = strings.TrimSpace(excerpt)
	if excerpt == "" {
		return fmt.Errorf("excerpt is required")
	}
	if utf8.RuneCountInString(excerpt) > maxAppExcerptRunes {
		return fmt.Errorf("excerpt max length is %d", maxAppExcerptRunes)
	}
	return nil
}

func validateAppAllowFlag(body map[string]any, key string) error {
	v := body[key]
	if v == nil {
		return fmt.Errorf("%s is required (0 or 1)", key)
	}
	if b, ok := v.(bool); ok {
		_ = b
		return nil
	}
	n, ok := asInt(v)
	if !ok || (n != 0 && n != 1) {
		return fmt.Errorf("%s must be 0 or 1 (got %v)", key, v)
	}
	return nil
}

func validateAppImageURL(raw string) error {
	return validateHTTPOrHTTPSURL(raw, "images")
}

// validateHTTPOrHTTPSURL rejects empty / non-http(s) URLs (Console uploads always produce https CDN URLs).
func validateHTTPOrHTTPSURL(raw, field string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("%s contains an empty URL", field)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%s contains invalid URL %q (expect http(s) URL)", field, raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%s contains invalid URL %q (expect http(s) URL)", field, raw)
	}
	return nil
}

// validateAppSceneID checks scene against get_constant app_scenarios_array when available.
func (s AppService) validateAppSceneID(scene string) error {
	scene = strings.TrimSpace(scene)
	if scene == "" {
		return fmt.Errorf("scene is required (non-empty id from model constants app_scenarios_array)")
	}
	ids, err := s.appScenarioIDs()
	if err != nil {
		// Network/constants failure: emptiness already checked; do not block with opaque API errors.
		return nil
	}
	if len(ids) == 0 {
		return nil
	}
	if _, ok := ids[scene]; !ok {
		return fmt.Errorf(
			"scene %q is not a valid app_scenarios_array id; run: sensecraft-cli model constants",
			scene,
		)
	}
	return nil
}

func (s AppService) appScenarioIDs() (map[string]struct{}, error) {
	data, err := s.client.Get(enum.AIApiPathGetConstant, nil)
	if err != nil {
		if errors.Is(err, client.ErrSandboxMode) {
			data, _ = json.Marshal(map[string]any{
				"app_scenarios_array": []map[string]any{
					{"id": "1", "name": "Smart Camera"},
					{"id": "5", "name": "Other"},
				},
			})
		} else {
			return nil, err
		}
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	arr, _ := root["app_scenarios_array"].([]any)
	out := make(map[string]struct{}, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := stringFromMap(m, "id")
		if id != "" {
			out[id] = struct{}{}
		}
	}
	return out, nil
}
