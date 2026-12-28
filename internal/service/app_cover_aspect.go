package service

import (
	"encoding/binary"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
)

// 应用封面展示框是 4:3。宽高必须满足 width*3 == height*4，例如 1200×900、800×600。
const (
	appCoverAspectW = 4
	appCoverAspectH = 3
	// 产品要求：比例不对时拒绝上传，并让调用方重新生成这个尺寸。
	appCoverRegenWidth  = 1200
	appCoverRegenHeight = 900
)

// validateAppCoverAspect 读取本地封面像素尺寸，不是 4:3 就拒绝。
// 不裁切原图：产品要求拒绝并重新生成 1200×900。
func validateAppCoverAspect(path string) error {
	width, height, err := imagePixelSize(path)
	if err != nil {
		return fmt.Errorf("cannot read app cover size: %w; regenerate a %dx%d 4:3 cover", err, appCoverRegenWidth, appCoverRegenHeight)
	}
	if width <= 0 || height <= 0 {
		return fmt.Errorf("app cover size is invalid (%dx%d); regenerate a %dx%d 4:3 cover", width, height, appCoverRegenWidth, appCoverRegenHeight)
	}
	if width*appCoverAspectH != height*appCoverAspectW {
		return fmt.Errorf(
			"app cover must be 4:3, got %dx%d; regenerate a %dx%d cover and upload again",
			width, height, appCoverRegenWidth, appCoverRegenHeight,
		)
	}
	return nil
}

// imagePixelSize 读取 JPG/PNG/GIF 以及 WebP 的宽高。标准库不解码 WebP，所以单独读文件头。
func imagePixelSize(path string) (int, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()

	if strings.EqualFold(filepath.Ext(path), ".webp") {
		return webpPixelSize(f)
	}
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0, err
	}
	return cfg.Width, cfg.Height, nil
}

// webpPixelSize 解析 RIFF WebP 的 VP8 / VP8L / VP8X 宽高，不引入额外依赖。
func webpPixelSize(f *os.File) (int, int, error) {
	header := make([]byte, 30)
	n, err := f.Read(header)
	if err != nil {
		return 0, 0, err
	}
	if n < 30 || string(header[0:4]) != "RIFF" || string(header[8:12]) != "WEBP" {
		return 0, 0, fmt.Errorf("not a webp image")
	}
	switch string(header[12:16]) {
	case "VP8X":
		// VP8X 画布宽高是 24 位小端，存的是实际尺寸减 1。
		width := 1 + (int(header[24]) | int(header[25])<<8 | int(header[26])<<16)
		height := 1 + (int(header[27]) | int(header[28])<<8 | int(header[29])<<16)
		return width, height, nil
	case "VP8L":
		if n < 25 || header[20] != 0x2f {
			return 0, 0, fmt.Errorf("invalid webp lossless header")
		}
		bits := binary.LittleEndian.Uint32(header[21:25])
		width := int(bits&0x3fff) + 1
		height := int((bits>>14)&0x3fff) + 1
		return width, height, nil
	case "VP8 ":
		// 有损帧：起始码 9d 01 2a 之后是 14 位宽高。
		if n < 30 || header[23] != 0x9d || header[24] != 0x01 || header[25] != 0x2a {
			return 0, 0, fmt.Errorf("invalid webp lossy header")
		}
		width := int(binary.LittleEndian.Uint16(header[26:28]) & 0x3fff)
		height := int(binary.LittleEndian.Uint16(header[28:30]) & 0x3fff)
		return width, height, nil
	default:
		return 0, 0, fmt.Errorf("unsupported webp chunk %q", string(header[12:16]))
	}
}
