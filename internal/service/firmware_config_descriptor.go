package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
)

// 固件内嵌的“应用配置描述”（新写入方式）。
//
// 背景：新写入方式下，固件通过 codecraft_config 在串口上跟 Hub 握手（config.info → config.set），
// 应用要哪些参数（含 Muse 的 sdk_token）由应用目录里的 app-config.json 声明，构建时被编进固件镜像。
// 平台侧的 post_flash_config / precheck_fields 必须与镜像里的这份描述一致，否则 Hub 握手时校验
// app_id 不符会失败。所以 CLI 直接从镜像读，而不是写死（写死 muse-gadget 会与真实 app_id 不一致）。
//
// 格式与 codecraft-ai-hardware/platforms/esp-idf/config_schema.rs 的 from_image 保持一致：
// 镜像里恰好出现一次 "CODECRAFT_CONFIG_V2\n"，其后是以 NUL 结尾的 JSON（上限 32768 字节）。
const firmwareConfigLogPrefix = "[firmware_config_descriptor]"

var (
	configDescriptorMarker = []byte("CODECRAFT_CONFIG_V2\n")
	configAppIDRE          = regexp.MustCompile(`^[A-Za-z0-9._-]{1,96}$`)
)

const maxConfigDescriptorBytes = 32768

// firmwareConfigDescriptor 是从镜像里解析出的应用配置描述。
type firmwareConfigDescriptor struct {
	AppID          string
	SchemaVersion  int
	BaudRate       int
	PrecheckFields []any
}

// parseFirmwareConfigDescriptor 从固件镜像里解析应用配置描述。
//
// 返回值：镜像里没有描述时返回 (nil, nil)——说明这份固件没有接入新写入方式；
// 描述存在但不合法（出现多次、没结尾、字段不合规）时返回错误，因为无法确定固件到底接受什么参数。
// 不记录也不返回描述里的字段内容，只记录是否找到及 app_id。
func parseFirmwareConfigDescriptor(data []byte) (*firmwareConfigDescriptor, error) {
	start := bytes.Index(data, configDescriptorMarker)
	if start < 0 {
		return nil, nil
	}
	if bytes.Index(data[start+len(configDescriptorMarker):], configDescriptorMarker) >= 0 {
		return nil, fmt.Errorf("firmware embeds more than one application configuration descriptor, cannot tell which one the device uses")
	}
	body := data[start+len(configDescriptorMarker):]
	end := bytes.IndexByte(body, 0)
	if end < 0 || end > maxConfigDescriptorBytes {
		return nil, fmt.Errorf("firmware application configuration descriptor is unterminated or larger than %d bytes", maxConfigDescriptorBytes)
	}
	var envelope struct {
		BaudRate int `json:"baud_rate"`
		Schema   struct {
			AppID          string `json:"app_id"`
			SchemaVersion  int    `json:"schema_version"`
			PrecheckFields []any  `json:"precheck_fields"`
		} `json:"schema"`
	}
	if err := json.Unmarshal(body[:end], &envelope); err != nil {
		return nil, fmt.Errorf("firmware application configuration descriptor is not valid JSON: %w", err)
	}
	d := &firmwareConfigDescriptor{
		AppID:          envelope.Schema.AppID,
		SchemaVersion:  envelope.Schema.SchemaVersion,
		BaudRate:       envelope.BaudRate,
		PrecheckFields: envelope.Schema.PrecheckFields,
	}
	if !configAppIDRE.MatchString(d.AppID) || d.SchemaVersion < 1 || d.SchemaVersion > 65535 ||
		d.BaudRate < 9600 || d.BaudRate > 921600 || d.PrecheckFields == nil {
		return nil, fmt.Errorf("firmware application configuration descriptor has an invalid app_id, schema_version, baud_rate or precheck_fields")
	}
	log.Printf("%s 解析到固件内嵌配置描述 app_id=%s schema_version=%d 字段数=%d", firmwareConfigLogPrefix, d.AppID, d.SchemaVersion, len(d.PrecheckFields))
	return d, nil
}

// declaresSecretRequiredField 判断描述里是否声明了指定 key，且为必填密钥。
func (d *firmwareConfigDescriptor) declaresSecretRequiredField(key string) bool {
	for _, raw := range d.PrecheckFields {
		f, _ := raw.(map[string]any)
		if stringFromMap(f, "key") == key {
			return f["secret"] == true && f["required"] == true
		}
	}
	return false
}

// applyMuseConfigDescriptor 用固件内嵌的描述补齐/校验 Muse 烧录块（新写入方式）。
//
// 规则：
//   - 镜像里没有描述：固件还没接入新写入方式，不改动块（Hub 无 post_flash_config 时走旧的 >sdk_token= 写入），只记日志；
//   - 描述里没把 sdk_token 声明为必填密钥：固件不会接收 token，拒绝，否则用户填了也写不进设备；
//   - 块上没有 post_flash_config：按描述补 serial-json-v2（与 codecraft firmware merge 一致）；
//   - 块上已有 post_flash_config：app_id / schema_version 必须与描述一致，不一致拒绝（Hub 握手会校验身份）；
//   - 块的 precheck_fields 缺少描述里的字段：按 key 补上（不覆盖已有字段），这样除 token 外的自定义参数也能在弹窗里收集。
func applyMuseConfigDescriptor(label string, data []byte, cfg map[string]any) error {
	d, err := parseFirmwareConfigDescriptor(data)
	if err != nil {
		log.Printf("%s %s 配置描述不合法: %v", firmwareConfigLogPrefix, label, err)
		return fmt.Errorf("%s: %w", label, err)
	}
	if d == nil {
		log.Printf("%s %s 固件未内嵌配置描述，保持旧的 >sdk_token= 写入方式", firmwareConfigLogPrefix, label)
		return nil
	}
	if !d.declaresSecretRequiredField(museSdkTokenKey) {
		return fmt.Errorf("%s: the firmware's embedded app-config does not declare sdk_token as a required secret field, so the token the user types in Hub cannot be written to the device. Declare sdk_token (type string, secret true, required true, no default) in the Muse project's app-config.json and rebuild", label)
	}
	if raw, present := cfg["post_flash_config"]; present && raw != nil {
		pfc, _ := raw.(map[string]any)
		version, _ := intFromAny(pfc["schema_version"])
		if stringFromMap(pfc, "app_id") != d.AppID || version != d.SchemaVersion {
			log.Printf("%s %s post_flash_config 与固件描述不一致 块 app_id=%s 固件 app_id=%s", firmwareConfigLogPrefix, label, stringFromMap(pfc, "app_id"), d.AppID)
			return fmt.Errorf("%s: post_flash_config (app_id %q, schema_version %d) does not match the firmware's embedded app-config (app_id %q, schema_version %d); Hub's handshake would fail. Remove post_flash_config to let the CLI fill it from the firmware", label, stringFromMap(pfc, "app_id"), version, d.AppID, d.SchemaVersion)
		}
	} else {
		cfg["post_flash_config"] = map[string]any{
			"protocol":       "serial-json-v2",
			"app_id":         d.AppID,
			"schema_version": d.SchemaVersion,
			"baud_rate":      d.BaudRate,
		}
		log.Printf("%s %s 已按固件描述补 post_flash_config app_id=%s", firmwareConfigLogPrefix, label, d.AppID)
	}
	mergeMissingPrecheckFields(cfg, d.PrecheckFields)
	return nil
}

// mergeMissingPrecheckFields 把固件声明的、块上还没有的字段按 key 补进 precheck_fields。
func mergeMissingPrecheckFields(cfg map[string]any, fields []any) {
	existing, _ := cfg["precheck_fields"].([]any)
	have := map[string]bool{}
	for _, raw := range existing {
		f, _ := raw.(map[string]any)
		have[stringFromMap(f, "key")] = true
	}
	for _, raw := range fields {
		f, _ := raw.(map[string]any)
		key := stringFromMap(f, "key")
		if key == "" || have[key] {
			continue
		}
		existing = append(existing, f)
		have[key] = true
	}
	cfg["precheck_fields"] = existing
}
