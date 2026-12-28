package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sensecraft-cloud-terminal/internal/enum"
)

// fakeDescriptorFirmware 拼一个带应用配置描述的假固件：前后各有无关字节，描述以 NUL 结尾。
func fakeDescriptorFirmware(schema map[string]any) []byte {
	envelope, _ := json.Marshal(map[string]any{"flash_baud_rate": 460800, "baud_rate": 115200, "schema": schema})
	out := []byte("\x00\x01fake-esp-image\x00")
	out = append(out, configDescriptorMarker...)
	out = append(out, envelope...)
	out = append(out, 0)
	return append(out, []byte("tail\x00")...)
}

func museTokenSchema() map[string]any {
	return map[string]any{
		"app_id":         "muse-demo",
		"schema_version": 2,
		"precheck_fields": []any{
			map[string]any{"key": "sdk_token", "name": "Muse Gadget SDK token", "type": "string", "secret": true, "required": true},
			map[string]any{"key": "city", "name": "City", "type": "string", "required": true},
		},
	}
}

func TestParseFirmwareConfigDescriptor(t *testing.T) {
	// 没有描述：说明固件没接入新写入方式，不是错误。
	if d, err := parseFirmwareConfigDescriptor([]byte("plain firmware")); d != nil || err != nil {
		t.Fatalf("没有描述应返回 nil,nil，实际 %v %v", d, err)
	}
	d, err := parseFirmwareConfigDescriptor(fakeDescriptorFirmware(museTokenSchema()))
	if err != nil || d == nil {
		t.Fatalf("合法描述应解析成功：%v", err)
	}
	if d.AppID != "muse-demo" || d.SchemaVersion != 2 || d.BaudRate != 115200 || len(d.PrecheckFields) != 2 {
		t.Fatalf("解析结果不对：%+v", d)
	}
	if !d.declaresSecretRequiredField("sdk_token") || d.declaresSecretRequiredField("city") {
		t.Fatal("sdk_token 应为必填密钥，city 不是密钥")
	}

	twice := append(fakeDescriptorFirmware(museTokenSchema()), fakeDescriptorFirmware(museTokenSchema())...)
	if _, err := parseFirmwareConfigDescriptor(twice); err == nil {
		t.Fatal("描述出现多次应报错")
	}
	unterminated := append([]byte{}, configDescriptorMarker...)
	unterminated = append(unterminated, []byte(`{"schema":`)...)
	if _, err := parseFirmwareConfigDescriptor(unterminated); err == nil {
		t.Fatal("没有结尾的描述应报错")
	}
	bad := fakeDescriptorFirmware(map[string]any{"app_id": "bad id!", "schema_version": 1, "precheck_fields": []any{}})
	if _, err := parseFirmwareConfigDescriptor(bad); err == nil {
		t.Fatal("非法 app_id 应报错")
	}
}

// museFirmwareApp 用给定固件字节和可选的块修改函数，跑一遍 create，返回平台收到的 flash 块配置与 POST 次数。
func museFirmwareApp(t *testing.T, firmware []byte, mutate func(cfg map[string]any)) (cfg map[string]any, posts int, err error) {
	t.Helper()
	stubFirmwareFetcher(t, firmware, nil)
	var written map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
		}
		if r.URL.Path == enum.AIApiPathAppUpdate {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			written = body
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"app_id": "12345", "be_public": 0}})
	}))
	defer srv.Close()
	block := museWatcherBlock()
	if mutate != nil {
		mutate(block["config"].(map[string]any))
	}
	body := map[string]any{"app_name": "Muse Demo", "deployment": map[string]any{"blocks": []any{block}}}
	encoded, _ := json.Marshal(body)
	path := filepath.Join(t.TempDir(), "payload.json")
	if werr := os.WriteFile(path, encoded, 0o600); werr != nil {
		t.Fatal(werr)
	}
	_, err = appServiceForTest(t, srv).CreateApp(AppCreateParams{FromJSON: path})
	if written != nil {
		cfg = written["deployment"].(map[string]any)["blocks"].([]any)[0].(map[string]any)["config"].(map[string]any)
	}
	return cfg, posts, err
}

// 新写入方式：固件内嵌了 app-config，平台收到的块要带上与之一致的 post_flash_config，并包含固件声明的全部字段。
func TestMuseFirmwareWithDescriptorFillsNewWritePath(t *testing.T) {
	cfg, _, err := museFirmwareApp(t, fakeDescriptorFirmware(museTokenSchema()), nil)
	if err != nil {
		t.Fatal(err)
	}
	pfc, _ := cfg["post_flash_config"].(map[string]any)
	if pfc["protocol"] != "serial-json-v2" || pfc["app_id"] != "muse-demo" || pfc["schema_version"] != float64(2) || pfc["baud_rate"] != float64(115200) {
		t.Fatalf("post_flash_config 应来自固件描述，实际 %#v", pfc)
	}
	if _, n := findPrecheckField(t, cfg, "sdk_token"); n != 1 {
		t.Fatalf("sdk_token 应只声明一次，实际 %d", n)
	}
	if city, n := findPrecheckField(t, cfg, "city"); n != 1 || city["required"] != true {
		t.Fatalf("固件声明的 city 应被补进弹窗字段，实际 n=%d %#v", n, city)
	}
}

// 固件没接入新写入方式：保持旧的 >sdk_token= 路径，不能凭空编造 post_flash_config。
func TestMuseFirmwareWithoutDescriptorKeepsLegacyPath(t *testing.T) {
	cfg, _, err := museFirmwareApp(t, []byte("\x00plain muse firmware\x00"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, present := cfg["post_flash_config"]; present {
		t.Fatalf("没有固件描述时不应有 post_flash_config，实际 %#v", cfg["post_flash_config"])
	}
	if _, n := findPrecheckField(t, cfg, "sdk_token"); n != 1 {
		t.Fatal("旧路径也必须声明 sdk_token，Hub 才会出输入框")
	}
}

// 固件描述里没有必填密钥 sdk_token：用户填的 token 写不进设备，必须拒绝且不产生写请求。
func TestMuseFirmwareDescriptorWithoutSdkTokenRejected(t *testing.T) {
	schema := map[string]any{"app_id": "muse-demo", "schema_version": 1, "precheck_fields": []any{
		map[string]any{"key": "city", "name": "City", "type": "string", "required": true},
	}}
	_, posts, err := museFirmwareApp(t, fakeDescriptorFirmware(schema), nil)
	if err == nil || !strings.Contains(err.Error(), "does not declare sdk_token") {
		t.Fatalf("应因固件未声明 sdk_token 拒绝，实际：%v", err)
	}
	if posts != 0 {
		t.Fatalf("被拒绝时不能产生写请求，实际 %d", posts)
	}
}

// 块上手写的 post_flash_config 与固件 app_id 不一致：Hub 握手会校验身份，必须拒绝。
func TestMuseFirmwareDescriptorMismatchRejected(t *testing.T) {
	_, posts, err := museFirmwareApp(t, fakeDescriptorFirmware(museTokenSchema()), func(cfg map[string]any) {
		cfg["post_flash_config"] = map[string]any{"protocol": "serial-json-v1", "app_id": "muse-gadget", "schema_version": 1, "baud_rate": 115200}
	})
	if err == nil || !strings.Contains(err.Error(), "does not match the firmware's embedded app-config") {
		t.Fatalf("应因 post_flash_config 与固件不一致拒绝，实际：%v", err)
	}
	if posts != 0 {
		t.Fatalf("被拒绝时不能产生写请求，实际 %d", posts)
	}
	// 一致时放行并保留作者写的值。
	cfg, _, err := museFirmwareApp(t, fakeDescriptorFirmware(museTokenSchema()), func(cfg map[string]any) {
		cfg["post_flash_config"] = map[string]any{"protocol": "serial-json-v2", "app_id": "muse-demo", "schema_version": 2, "baud_rate": 115200}
	})
	if err != nil {
		t.Fatalf("一致的 post_flash_config 应放行：%v", err)
	}
	if cfg["post_flash_config"].(map[string]any)["app_id"] != "muse-demo" {
		t.Fatal("一致时应保留原 post_flash_config")
	}
}

// 非 Muse 的普通固件即使带描述，也不走 Muse 的补齐逻辑（它们由 firmware import-release 处理）。
func TestNonMuseBlockIgnoresDescriptor(t *testing.T) {
	cfg := map[string]any{"muse_gadget": false, "firmware_url": "https://example.invalid/fw.bin", "firmware_name": "fw.bin"}
	body := map[string]any{"deployment": map[string]any{"blocks": []any{
		map[string]any{"id": "f", "type": "flash-firmware", "config": cfg},
	}}}
	stubFirmwareFetcher(t, fakeDescriptorFirmware(museTokenSchema()), nil)
	if err := (AppService{}).rejectFirmwareLeaksInBody(body); err != nil {
		t.Fatal(err)
	}
	if _, present := cfg["post_flash_config"]; present {
		t.Fatal("非 Muse 块不应被补 post_flash_config")
	}
}
