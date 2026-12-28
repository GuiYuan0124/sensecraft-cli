package service

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeMuseToken 运行时拼出一个形态完整的 Muse token（mgst_ + 43 个 base64url 字符），
// 不把 token 形态的字面量写进仓库，避免被各类秘钥扫描误报。
func fakeMuseToken() string {
	return "mgst_" + strings.Repeat("Zq-_", 11)[:43]
}

// stubFirmwareFetcher 替换固件下载函数，测试结束自动还原。返回的计数器记录下载次数。
func stubFirmwareFetcher(t *testing.T, data []byte, err error) *int {
	t.Helper()
	calls := 0
	old := firmwareFetcher
	firmwareFetcher = func(string) ([]byte, error) {
		calls++
		return data, err
	}
	t.Cleanup(func() { firmwareFetcher = old })
	return &calls
}

func TestDetectFirmwareLeak(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"干净固件", []byte("\x00\x01hello world\x00fw v1\x02"), firmwareLeakNone},
		// 固件自己做格式校验会带短前缀，那不是凭证，不能误报。
		{"只有 mgst_ 前缀", []byte("\x00mgst_\x00>sdk_token=\x00"), firmwareLeakNone},
		{"完整 Muse token", []byte("\x00\x00" + fakeMuseToken() + "\x00"), firmwareLeakMuseToken},
		// 宽口径形态：真实 Muse 固件里就有（X25519 公开测试向量、HTTP 头常量），只提醒不阻断。
		{"长十六进制串", []byte("\x00" + strings.Repeat("ab12", 16) + "\x00"), firmwareLeakWeak},
		{"Bearer 常量", []byte("\x00Bearer hatch_refresh\x00"), firmwareLeakWeak},
		// mbedTLS 解析器自带的 PEM 头常量，不是私钥，不能命中任何规则。
		{"只有 PEM 头", []byte("\x00-----BEGIN EC PRIVATE KEY-----\x00-----END EC PRIVATE KEY-----\x00"), firmwareLeakNone},
		{"带正文的 PEM 私钥", []byte("\x00-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("MIIEvQIBADANBgkqhkiG9w0B", 4) + "\x00"), firmwareLeakStrong},
		{"sk- 密钥", []byte("\x00sk-" + strings.Repeat("a1B2", 8) + "\x00"), firmwareLeakStrong},
	}
	for _, c := range cases {
		if got := detectFirmwareLeak(c.data); got != c.want {
			t.Errorf("%s: 期望 %q，实际 %q", c.name, c.want, got)
		}
	}
}

// 错误信息要给出 Muse 的正确做法，但绝不能回显命中的 token。
func TestRejectFirmwareSecretLeakMessageNeverEchoesSecret(t *testing.T) {
	token := fakeMuseToken()
	err := rejectFirmwareSecretLeak("firmware muse-gadget.bin", []byte("\x00"+token+"\x00"), true)
	if err == nil {
		t.Fatal("含完整 token 的固件应被拒绝")
	}
	msg := err.Error()
	if strings.Contains(msg, token) || strings.Contains(msg, token[5:20]) {
		t.Fatalf("错误信息泄露了 token：%s", msg)
	}
	for _, want := range []string{"sdkconfig.sdk_token", "CONFIG_GADGET_SDK_TOKEN", "precheck_fields"} {
		if !strings.Contains(msg, want) {
			t.Errorf("错误信息缺少 %q：%s", want, msg)
		}
	}
}

// 宽口径形态不阻断（否则干净的 Muse 固件会被全部挡掉），高置信形态必须阻断。
func TestRejectFirmwareSecretLeakBlocksOnlyHighConfidence(t *testing.T) {
	weak := []byte("\x00" + strings.Repeat("ab12", 16) + "\x00Bearer hatch_refresh\x00")
	if err := rejectFirmwareSecretLeak("firmware muse-gadget.bin", weak, true); err != nil {
		t.Fatalf("宽口径形态不应阻断：%v", err)
	}
	strong := []byte("\x00sk-" + strings.Repeat("a1B2", 8) + "\x00")
	if err := rejectFirmwareSecretLeak("firmware app.bin", strong, false); err == nil {
		t.Fatal("sk- 密钥必须阻断")
	}
}

func TestScanLocalFirmware(t *testing.T) {
	dir := t.TempDir()
	clean := filepath.Join(dir, "clean.bin")
	leaky := filepath.Join(dir, "muse-gadget.bin")
	if err := os.WriteFile(clean, []byte("\x00firmware\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leaky, []byte("\x00"+fakeMuseToken()+"\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := scanLocalFirmware(clean, 10, true); err != nil {
		t.Fatalf("干净固件不应被拒绝：%v", err)
	}
	if err := scanLocalFirmware(leaky, 70, true); err == nil {
		t.Fatal("含 token 的固件应被拒绝")
	}
	if err := scanLocalFirmware(clean, maxFirmwareScanBytes+1, false); err == nil {
		t.Fatal("超过扫描上限的固件必须拒绝，不能放行未检查的镜像")
	}
}

// file upload --type 4 必须在发出任何请求之前拦住带 token 的固件。
func TestUploadFirmwareRejectsLeakBeforeAnyRequest(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = w.Write([]byte(`{"code":"0","data":{}}`))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "muse-gadget.bin")
	// 内容需要够大，才能通过“合并镜像过小”等前置检查之外的路径；这里只关心扫描结果。
	content := append([]byte("\x00"), []byte(fakeMuseToken())...)
	content = append(content, make([]byte, 1024)...)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := uploadService(srv).UploadFile(FileUploadParams{Path: path, FileType: FileTypeFirmware, DeviceID: "113991315"})
	if err == nil || !strings.Contains(err.Error(), "plaintext secret-like content") {
		t.Fatalf("应因固件含明文 token 被拒绝，实际：%v", err)
	}
	if strings.Contains(err.Error(), fakeMuseToken()) {
		t.Fatal("错误信息泄露了 token")
	}
	if requests != 0 {
		t.Fatalf("被拒绝的固件不应产生任何网络请求，实际 %d 次", requests)
	}
}

func museCreateBody(t *testing.T) string {
	t.Helper()
	body := map[string]any{"app_name": "Muse Watcher", "deployment": map[string]any{"blocks": []any{museWatcherBlock()}}}
	encoded, _ := json.Marshal(body)
	path := filepath.Join(t.TempDir(), "payload.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// create / update 在发任何写请求前扫描 firmware_url：命中秘钥或下载失败都必须拒绝，且不能留下空壳应用。
func TestCreateAndUpdateRejectUnsafeFirmware(t *testing.T) {
	cases := []struct {
		name    string
		data    []byte
		fetch   error
		wantErr string
	}{
		{"固件含 Muse token", []byte("\x00" + fakeMuseToken() + "\x00"), nil, "plaintext secret-like content"},
		{"固件下载失败", nil, errors.New("connection refused"), "cannot download firmware_url"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stubFirmwareFetcher(t, c.data, c.fetch)
			posts := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					posts++
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"app_id": "12345", "be_public": 0}})
			}))
			defer srv.Close()
			s := appServiceForTest(t, srv)
			path := museCreateBody(t)
			if _, err := s.CreateApp(AppCreateParams{FromJSON: path}); err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("create 应拒绝（%s），实际：%v", c.wantErr, err)
			}
			if _, err := s.UpdateApp(AppUpdateParams{AppID: "12345", FromJSON: path, Yes: true}); err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("update 应拒绝（%s），实际：%v", c.wantErr, err)
			}
			if posts != 0 {
				t.Fatalf("被拒绝的固件不能产生写请求或空壳应用，实际 POST %d 次", posts)
			}
		})
	}
}

// 同一个 firmware_url 出现多次只下载一次；create 先扫描后再写入，也不能重复下载。
func TestCreateScansFirmwareOnlyOnce(t *testing.T) {
	calls := stubFirmwareFetcher(t, []byte("clean"), nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"app_id": "12345", "be_public": 0}})
	}))
	defer srv.Close()
	if _, err := appServiceForTest(t, srv).CreateApp(AppCreateParams{FromJSON: museCreateBody(t)}); err != nil {
		t.Fatal(err)
	}
	if *calls != 1 {
		t.Fatalf("固件应只下载一次，实际 %d 次", *calls)
	}
}

// 只改文案的 update 没有 flash-firmware 块，不应触发任何下载。
func TestUpdateWithoutFirmwareBlockSkipsScan(t *testing.T) {
	calls := stubFirmwareFetcher(t, nil, errors.New("不应被调用"))
	body := map[string]any{"deployment": map[string]any{"blocks": []any{
		map[string]any{"id": "intro", "type": "paragraph", "content": "hello"},
	}}}
	if err := (AppService{}).rejectFirmwareLeaksInBody(body); err != nil {
		t.Fatal(err)
	}
	if *calls != 0 {
		t.Fatalf("没有固件块不应下载，实际 %d 次", *calls)
	}
}

// 沙盒模式不走真实网络，扫描必须跳过（否则沙盒演示会因下载失败而不可用）。
func TestRejectFirmwareLeaksInBodySkipsSandbox(t *testing.T) {
	calls := stubFirmwareFetcher(t, nil, errors.New("不应被调用"))
	body := toolBlockBody(museWatcherBlock())
	if err := (AppService{sandbox: true}).rejectFirmwareLeaksInBody(body); err != nil {
		t.Fatalf("沙盒模式应跳过固件扫描：%v", err)
	}
	if *calls != 0 {
		t.Fatalf("沙盒模式不应下载固件，实际 %d 次", *calls)
	}
}

// 下载失败的错误会进终端和日志，不能带出可能含签名参数的完整 URL。
func TestFetchFirmwareForScanErrorOmitsURL(t *testing.T) {
	_, err := fetchFirmwareForScan("https://127.0.0.1:1/fw.bin?Signature=TOPSECRETSIG")
	if err == nil {
		t.Fatal("连接不存在的地址应失败")
	}
	if strings.Contains(err.Error(), "TOPSECRETSIG") {
		t.Fatalf("错误信息泄露了 URL 签名参数：%v", err)
	}
	if _, err := fetchFirmwareForScan("http://example.com/fw.bin"); err == nil {
		t.Fatal("非 https 地址应被拒绝")
	}
}
