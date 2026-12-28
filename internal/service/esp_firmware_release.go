package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// EspFirmwareRelease is a codecraft firmware-release directory (firmware.bin + manifest.json).
type EspFirmwareRelease struct {
	Dir      string
	Manifest EspReleaseManifest
	BinPath  string
	BinSize  int64
	BinSHA   string
}

// EspReleaseManifest mirrors the hardware firmware-release schema we need for Hub projection.
type EspReleaseManifest struct {
	SchemaVersion   int                    `json:"schema_version"`
	Kind            string                 `json:"kind"`
	Target          string                 `json:"target"`
	Format          string                 `json:"format"`
	Purpose         string                 `json:"purpose"`
	Image           EspReleaseImage        `json:"image"`
	Layout          EspReleaseLayout       `json:"layout"`
	FlashBaudRate   int                    `json:"flash_baud_rate"`
	PrecheckFields  []map[string]any       `json:"precheck_fields"`
	PostFlashConfig map[string]any         `json:"post_flash_config"`
	Raw             map[string]any         `json:"-"`
}

type EspReleaseImage struct {
	File   string `json:"file"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type EspReleaseLayout struct {
	BaseAddress json.Number `json:"base_address"`
}

// LoadEspFirmwareRelease loads and verifies a release directory (exactly firmware.bin + manifest.json).
func LoadEspFirmwareRelease(dir string) (*EspFirmwareRelease, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, fmt.Errorf("firmware release path is required")
	}
	st, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("stat release dir: %w", err)
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("firmware release path must be a directory: %s", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read release dir: %w", err)
	}
	var names []string
	for _, e := range entries {
		if e.Name() == "." || e.Name() == ".." {
			continue
		}
		names = append(names, e.Name())
	}
	if len(names) != 2 {
		return nil, fmt.Errorf("firmware release dir must contain exactly firmware.bin and manifest.json (found %v)", names)
	}
	hasBin, hasManifest := false, false
	for _, n := range names {
		switch n {
		case "firmware.bin":
			hasBin = true
		case "manifest.json":
			hasManifest = true
		}
	}
	if !hasBin || !hasManifest {
		return nil, fmt.Errorf("firmware release dir must contain firmware.bin and manifest.json (found %v)", names)
	}

	manifestPath := filepath.Join(dir, "manifest.json")
	rawBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read manifest.json: %w", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(rawBytes, &raw); err != nil {
		return nil, fmt.Errorf("parse manifest.json: %w", err)
	}
	var man EspReleaseManifest
	if err := json.Unmarshal(rawBytes, &man); err != nil {
		return nil, fmt.Errorf("parse manifest.json fields: %w", err)
	}
	man.Raw = raw
	if strings.TrimSpace(man.Kind) != "firmware-release" {
		return nil, fmt.Errorf("manifest.kind must be firmware-release, got %q", man.Kind)
	}
	if man.SchemaVersion != 1 && man.SchemaVersion != 2 {
		return nil, fmt.Errorf("manifest.schema_version must be 1 or 2, got %d", man.SchemaVersion)
	}
	if strings.TrimSpace(man.Image.File) == "" {
		man.Image.File = "firmware.bin"
	}
	if man.Image.File != "firmware.bin" {
		return nil, fmt.Errorf("manifest.image.file must be firmware.bin, got %q", man.Image.File)
	}

	binPath := filepath.Join(dir, "firmware.bin")
	size, sha, err := hashFileSHA256(binPath)
	if err != nil {
		return nil, err
	}
	if size != man.Image.Size {
		return nil, fmt.Errorf("firmware.bin size %d does not match manifest.image.size %d (file replaced or truncated?)", size, man.Image.Size)
	}
	wantSHA := strings.ToLower(strings.TrimSpace(man.Image.SHA256))
	if wantSHA == "" || len(wantSHA) != 64 {
		return nil, fmt.Errorf("manifest.image.sha256 must be 64 hex chars")
	}
	if sha != wantSHA {
		return nil, fmt.Errorf("firmware.bin sha256 %s does not match manifest.image.sha256 %s", sha, wantSHA)
	}

	return &EspFirmwareRelease{
		Dir:      dir,
		Manifest: man,
		BinPath:  binPath,
		BinSize:  size,
		BinSHA:   sha,
	}, nil
}

func hashFileSHA256(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", fmt.Errorf("hash %s: %w", path, err)
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// FormatFlashAddressHex formats a base address as Hub flash_address (e.g. 0x0, 0x90000).
func FormatFlashAddressHex(addr uint64) string {
	return fmt.Sprintf("0x%X", addr)
}

// ParseLayoutBaseAddress reads layout.base_address as uint64.
func ParseLayoutBaseAddress(layout EspReleaseLayout) (uint64, error) {
	s := strings.TrimSpace(layout.BaseAddress.String())
	if s == "" {
		return 0, fmt.Errorf("manifest.layout.base_address is required")
	}
	// json.Number may be "0" or rarely hex if authored by hand
	if strings.HasPrefix(strings.ToLower(s), "0x") {
		v, err := strconv.ParseUint(s[2:], 16, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid layout.base_address %q: %w", s, err)
		}
		return v, nil
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid layout.base_address %q: %w", s, err)
	}
	return v, nil
}

// AssertReleaseAddressMatchesSKU ensures factory release address matches the Hub SKU policy.
func AssertReleaseAddressMatchesSKU(release *EspFirmwareRelease, deviceID string, materials []map[string]any) (string, error) {
	if release == nil {
		return "", fmt.Errorf("release is nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return "", fmt.Errorf("--device-id is required (Hub material SKU)")
	}
	base, err := ParseLayoutBaseAddress(release.Manifest.Layout)
	if err != nil {
		return "", err
	}
	addrHex := FormatFlashAddressHex(base)
	policy, ok := resolveFlashAddressPolicy(deviceID, materials)
	if !ok {
		// Unknown SKU: still accept if agent insists, but only when address is explicit 0x0 factory merge
		// for Hub draft; require agent to pass a known SKU for fixed boards.
		return addrHex, fmt.Errorf("unknown Hub device_id %s: cannot verify flash_address against board policy; use a known material SKU", deviceID)
	}
	if policy.fixed && !strings.EqualFold(policy.defaultAddress, addrHex) {
		return "", fmt.Errorf(
			"release layout.base_address %s is incompatible with device_id %s (requires %s). Example: do not import a 0x0 factory merge for E1001 (0x90000)",
			addrHex, deviceID, policy.defaultAddress,
		)
	}
	if !policy.fixed {
		// Dual-path boards: factory merge at 0x0 is OK; reject if release claims a different base than 0x0/0x10000 when mismatched to intent
		if !strings.EqualFold(addrHex, "0x0") && !strings.EqualFold(addrHex, policy.defaultAddress) && !strings.EqualFold(addrHex, "0x10000") {
			return "", fmt.Errorf("release layout.base_address %s is not a supported address for device_id %s", addrHex, deviceID)
		}
	}
	return addrHex, nil
}

// BuildFlashFirmwareBlockFromRelease projects a verified release into a Hub flash-firmware block config.
// firmwareURL/name/size come from type-4 upload (or dry-run placeholders).
func BuildFlashFirmwareBlockFromRelease(release *EspFirmwareRelease, deviceID, flashAddress, firmwareURL, firmwareName string, firmwareSize int64) (map[string]any, error) {
	if release == nil {
		return nil, fmt.Errorf("release is nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return nil, fmt.Errorf("device_id is required")
	}
	if flashAddress == "" {
		addr, err := ParseLayoutBaseAddress(release.Manifest.Layout)
		if err != nil {
			return nil, err
		}
		flashAddress = FormatFlashAddressHex(addr)
	}
	if firmwareName == "" {
		firmwareName = "firmware.bin"
	}
	if firmwareSize <= 0 {
		firmwareSize = release.BinSize
	}
	baud := release.Manifest.FlashBaudRate
	if baud <= 0 {
		baud = 115200
	}
	precheck := clonePrecheckFieldMaps(release.Manifest.PrecheckFields)
	// 官方服务固件缺键时直接失败，避免导入成普通固件后让用户手填官方参数。
	if err := AssertOfficialReleaseContract(precheck, release.BinPath); err != nil {
		return nil, err
	}
	RelaxOfficialAndWiFiRequired(precheck)
	cfg := map[string]any{
		"device_id":        deviceID,
		"flash_mode":       "bin",
		"flash_address":    flashAddress,
		"firmware_name":    firmwareName,
		"firmware_size":    strconv.FormatInt(firmwareSize, 10),
		"firmware_sha256":  release.BinSHA,
		"flash_baud_rate":  baud,
		"mcu_target":       strings.TrimSpace(release.Manifest.Target),
		"write_policy":     "full_image",
		"muse_gadget":      false,
		"full_flash":       false,
		"precheck_fields":  mapsToAnySlice(precheck),
	}
	// 官方应用必须带 sensecraft_capabilities，硬件 app-config 不能带这个字段，只能在 Hub 烧录块补上
	if caps := InferOfficialCapabilities(precheck, release.BinPath); len(caps) > 0 {
		cfg["sensecraft_capabilities"] = caps
	}
	if firmwareURL != "" {
		cfg["firmware_url"] = firmwareURL
	}
	// 有参数字段的固件必须带写参声明，否则 Hub 烧完只会写固件、设备停在等待配置。
	if len(precheck) > 0 && release.Manifest.PostFlashConfig == nil {
		return nil, fmt.Errorf("release manifest missing post_flash_config while precheck_fields is not empty")
	}
	if release.Manifest.PostFlashConfig != nil {
		if err := validatePostFlashConfig("release.manifest", release.Manifest.PostFlashConfig); err != nil {
			return nil, err
		}
		cfg["post_flash_config"] = cloneAnyMap(release.Manifest.PostFlashConfig)
	}
	// Watcher-style boards never erase-all; factory 0x0 merge on Sticky/Indicator may force full_flash when Muse off — leave false for generic ESP release unless SKU policy says otherwise.
	if shouldForceFullFlashWhenMuseOff(cfg, nil) {
		cfg["full_flash"] = true
	}
	return map[string]any{
		"type":   "flash-firmware",
		"title":  "Flash firmware",
		"config": cfg,
	}, nil
}

func clonePrecheckFields(fields []map[string]any) []any {
	return mapsToAnySlice(clonePrecheckFieldMaps(fields))
}

func clonePrecheckFieldMaps(fields []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(fields))
	for _, f := range fields {
		out = append(out, cloneAnyMap(f))
	}
	return out
}

func mapsToAnySlice(fields []map[string]any) []any {
	out := make([]any, 0, len(fields))
	for _, f := range fields {
		out = append(out, f)
	}
	return out
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
