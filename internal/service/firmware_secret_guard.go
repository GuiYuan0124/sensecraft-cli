package service

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// 固件秘钥泄露的强制检查。
//
// 为什么强制：秘钥一旦被编进固件，任何拿到固件的人都能读出来（Muse 的 SDK token 同理），
// 所以必须在 file upload / app create / app update 这三个入口拦住，而不是只靠可选的 app precheck。
// 为什么只是兜底：字符串规则只认已知形态，会漏；完整判断仍以 app precheck 返回的 ai_prompt 为准。
const firmwareGuardLogPrefix = "[firmware_secret_guard]"

// maxFirmwareScanBytes 是单个固件允许扫描的上限（D1001 整包约 14MB，留足余量）。
// 超过上限无法保证扫描完整，宁可拒绝也不放行未检查的固件。
const maxFirmwareScanBytes = 64 << 20

// 泄露类型，只用于选择提示语，绝不携带命中的原文。
const (
	firmwareLeakNone      = ""
	firmwareLeakMuseToken = "muse_sdk_token"
	firmwareLeakStrong    = "high_confidence_secret"
	firmwareLeakWeak      = "generic_secret_shape"
)

// museFullTokenRE 匹配完整的 Muse SDK token：mgst_ 后接 43 个 base64url 字符。
// 固件自己做格式校验时会带短前缀 "mgst_"，那不是凭证，所以这里必须要求完整长度，避免误报。
var museFullTokenRE = regexp.MustCompile(`mgst_[A-Za-z0-9_-]{43}`)

// strongSecretRE 是强制阻断用的高置信形态：OpenAI/DeepSeek 一类 sk- 密钥，以及带正文的 PEM 私钥。
// 只认 PEM 头不够：mbedTLS 的解析器本身就带 "-----BEGIN EC PRIVATE KEY-----" 常量，真实 Muse 固件里就有。
var strongSecretRE = regexp.MustCompile(`sk-[A-Za-z0-9_-]{20,}|-----BEGIN [A-Z ]*PRIVATE KEY-----\n[A-Za-z0-9+/=]{60,}`)

// firmwareFetcher 下载固件内容用于扫描。测试里替换它，避免真的走网络。
var firmwareFetcher = fetchFirmwareForScan

// firmwarePrintableText 从二进制里抽出连续的可打印 ASCII 串（以换行分隔）。
// 只在可打印串上跑正则，避免把整份二进制当文本导致大量误报。
func firmwarePrintableText(data []byte) string {
	var printable strings.Builder
	run := 0
	for _, b := range data {
		if b >= 32 && b < 127 {
			printable.WriteByte(b)
			run++
			continue
		}
		if run > 0 {
			printable.WriteByte('\n')
		}
		run = 0
	}
	return printable.String()
}

// firmwareLooksLikeSecret 是 app precheck --bin 用的宽口径判断：任何已知秘钥形态都算。
// 宽口径在真实固件上会误报（如 Muse 自检用的 X25519 公开测试向量是 64 位 hex），
// 所以只用于自检提示，强制阻断用 detectFirmwareLeak 的高置信结果。
func firmwareLooksLikeSecret(data []byte) bool {
	text := firmwarePrintableText(data)
	return museFullTokenRE.MatchString(text) || strongSecretRE.MatchString(text) || textLooksLikeSecret(text)
}

// detectFirmwareLeak 返回泄露类型；没有命中时返回空串。不返回也不记录命中的内容。
// MuseToken / Strong 需要阻断；Weak 只是宽口径命中，交给 app precheck 与 ai_prompt 判断。
func detectFirmwareLeak(data []byte) string {
	text := firmwarePrintableText(data)
	switch {
	case museFullTokenRE.MatchString(text):
		return firmwareLeakMuseToken
	case strongSecretRE.MatchString(text):
		return firmwareLeakStrong
	case textLooksLikeSecret(text):
		return firmwareLeakWeak
	}
	return firmwareLeakNone
}

// rejectFirmwareSecretLeak 在固件含明文秘钥时返回错误，错误和日志都不包含秘钥原文。
//
// 参数 label 说明固件来源（文件名或块位置），用于定位；museGadget 为 true 或命中 Muse token 形态时，
// 会额外说明 SDK token 不能编译进固件，应由用户在 Hub 烧录弹窗里填写。
func rejectFirmwareSecretLeak(label string, data []byte, museGadget bool) error {
	kind := detectFirmwareLeak(data)
	if kind == firmwareLeakNone {
		return nil
	}
	if kind == firmwareLeakWeak {
		// 宽口径形态（bearer、长 hex、key= 赋值）在正常固件里也常见，强制阻断会把干净固件全挡掉；
		// 这里只提醒，是否真的是秘钥由 app precheck --bin 返回的 ai_prompt 判断。
		log.Printf("%s 提醒：固件含宽口径秘钥形态，未阻断，请运行 app precheck --bin 并按 ai_prompt 自查 label=%s size=%d", firmwareGuardLogPrefix, label, len(data))
		return nil
	}
	log.Printf("%s 拒绝：固件含疑似明文秘钥 label=%s kind=%s size=%d", firmwareGuardLogPrefix, label, kind, len(data))
	if kind == firmwareLeakMuseToken || museGadget {
		return fmt.Errorf(
			"%s contains plaintext secret-like content (a Muse SDK token must never be compiled into firmware, including via sdkconfig.sdk_token / CONFIG_GADGET_SDK_TOKEN). "+
				"Rebuild muse-gadget.bin without the token, declare sdk_token in config.precheck_fields (secret: true, required: true, no value) so the user types it in the Hub flash dialog, then retry",
			label,
		)
	}
	return fmt.Errorf(
		"%s contains plaintext secret-like content. Rebuild the firmware without the secret, declare it in config.precheck_fields "+
			"(secret: true, no default) so the user supplies it at flash time, then retry. Run `sensecraft-cli app precheck --manifest <manifest> --bin <firmware>` and follow its ai_prompt",
		label,
	)
}

// scanLocalFirmware 读取本地固件并检查秘钥泄露，供 file upload --type 4 使用。
func scanLocalFirmware(path string, size int64, museGadget bool) error {
	if size > maxFirmwareScanBytes {
		log.Printf("%s 固件过大无法扫描 path=%s size=%d", firmwareGuardLogPrefix, filepath.Base(path), size)
		return fmt.Errorf("firmware %s is %d bytes, larger than the %d byte secret-scan limit; refusing to upload an unchecked image", filepath.Base(path), size, maxFirmwareScanBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		log.Printf("%s 读取本地固件失败 path=%s: %v", firmwareGuardLogPrefix, filepath.Base(path), err)
		return fmt.Errorf("read firmware for secret scan: %w", err)
	}
	return rejectFirmwareSecretLeak("firmware "+filepath.Base(path), data, museGadget)
}

// fetchFirmwareForScan 通过 https 下载固件内容，最多读取 maxFirmwareScanBytes 字节。
func fetchFirmwareForScan(rawURL string) ([]byte, error) {
	if err := requireHTTPSURL(rawURL); err != nil {
		return nil, err
	}
	started := time.Now()
	resp, err := externalHTTPClient(10 * time.Minute).Get(rawURL)
	if err != nil {
		// *url.Error 的文本带完整 URL（可能含签名参数），错误会进日志和终端，所以只保留底层原因。
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFirmwareScanBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFirmwareScanBytes {
		return nil, fmt.Errorf("firmware is larger than the %d byte secret-scan limit", maxFirmwareScanBytes)
	}
	log.Printf("%s 已下载固件用于扫描 size=%d 耗时=%s", firmwareGuardLogPrefix, len(data), time.Since(started).Round(time.Millisecond))
	return data, nil
}

// rejectFirmwareLeaksInBody 检查请求体里每个 flash-firmware 块的 firmware_url 指向的固件。
//
// 做两件事（共用同一次下载）：
//  1. 强制检查固件里没有明文秘钥；
//  2. Muse 块：按固件内嵌的应用配置描述补齐/校验 post_flash_config 与 precheck_fields（新写入方式）。
//
// 只检查本次请求带上的块：只改文案的更新不会触发下载。沙盒模式不走真实网络，直接跳过。
// 下载失败按“无法确认安全”处理并拒绝，因为放行未检查的固件会让强制检查形同虚设。
// 同一个 URL 在一次请求里只下载、只扫描一次。
func (s AppService) rejectFirmwareLeaksInBody(body map[string]any) error {
	if s.sandbox {
		return nil
	}
	dep, _ := body["deployment"].(map[string]any)
	blocks, _ := dep["blocks"].([]any)
	type fetched struct {
		data []byte
		err  error
	}
	downloads := map[string]fetched{}
	scanned := map[string]error{}
	for i, raw := range blocks {
		block, _ := raw.(map[string]any)
		if stringFromMap(block, "type") != "flash-firmware" {
			continue
		}
		cfg, _ := block["config"].(map[string]any)
		firmwareURL := strings.TrimSpace(stringFromMap(cfg, "firmware_url"))
		if firmwareURL == "" {
			continue
		}
		label := fmt.Sprintf("deployment.blocks[%d] firmware", i)
		museGadget := flashBlockIsMuse(cfg)
		dl, seen := downloads[firmwareURL]
		if !seen {
			data, err := firmwareFetcher(firmwareURL)
			dl = fetched{data: data, err: err}
			downloads[firmwareURL] = dl
		}
		if dl.err != nil {
			log.Printf("%s 下载固件用于扫描失败 label=%s: %v", firmwareGuardLogPrefix, label, dl.err)
			return fmt.Errorf("%s: cannot download firmware_url to scan it for plaintext secrets (%v). Fix the URL or network and retry; unchecked firmware is not accepted", label, dl.err)
		}
		result, done := scanned[firmwareURL]
		if !done {
			result = rejectFirmwareSecretLeak(label, dl.data, museGadget)
			scanned[firmwareURL] = result
		}
		if result != nil {
			return result
		}
		if museGadget {
			if err := applyMuseConfigDescriptor(label, dl.data, cfg); err != nil {
				return err
			}
		}
	}
	return nil
}

// flashBlockIsMuse 判断烧录块是否声明了 Muse（容忍字符串/数字形态，与其他读路径一致）。
func flashBlockIsMuse(cfg map[string]any) bool {
	switch v := cfg["muse_gadget"].(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1"
	case float64:
		return v != 0
	}
	return false
}
