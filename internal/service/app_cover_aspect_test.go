package service

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writePNG(t *testing.T, path string, width, height int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, color.RGBA{R: 20, G: 40, B: 60, A: 255})
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestValidateAppCoverAspectAcceptsFourByThree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cover.png")
	writePNG(t, path, 1200, 900)
	if err := validateAppCoverAspect(path); err != nil {
		t.Fatal(err)
	}
	// 同为 4:3 的其他尺寸也允许，产品只要求比例，失败时再要求重出 1200×900。
	small := filepath.Join(t.TempDir(), "small.png")
	writePNG(t, small, 800, 600)
	if err := validateAppCoverAspect(small); err != nil {
		t.Fatal(err)
	}
}

func TestValidateAppCoverAspectRejectsWideCover(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wide.png")
	// 缺陷现场封面就是 1200×630，详情页会裁掉左右文字。
	writePNG(t, path, 1200, 630)
	err := validateAppCoverAspect(path)
	if err == nil {
		t.Fatal("expected non-4:3 cover rejection")
	}
	msg := err.Error()
	for _, want := range []string{"4:3", "1200x630", "1200x900"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q missing %q", msg, want)
		}
	}
}

func TestUploadFileRejectsNonCoverAspectBeforeSandbox(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wide.png")
	writePNG(t, path, 1200, 630)
	s := FileService{sandbox: true}
	_, err := s.UploadFile(FileUploadParams{
		Path:                  path,
		FileType:              FileTypeImage,
		RequireAppCoverAspect: true,
	})
	if err == nil || !strings.Contains(err.Error(), "4:3") {
		t.Fatalf("expected cover aspect rejection, got %v", err)
	}
}

func TestUploadFileAllowsFourByThreeCoverInSandbox(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cover.png")
	writePNG(t, path, 1200, 900)
	s := FileService{sandbox: true}
	res, err := s.UploadFile(FileUploadParams{
		Path:                  path,
		FileType:              FileTypeImage,
		RequireAppCoverAspect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.FileURL == "" {
		t.Fatal("expected sandbox file_url")
	}
}

func TestUploadFileSkipsAspectCheckForModelImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.png")
	writePNG(t, path, 1200, 630)
	s := FileService{sandbox: true}
	// 模型示例图不是应用封面，不能按 4:3 拦截。
	if _, err := s.UploadFile(FileUploadParams{Path: path, FileType: FileTypeImage}); err != nil {
		t.Fatal(err)
	}
}

func TestWebPPixelSizeReadsVP8XCanvas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cover.webp")
	// 最小 VP8X 头：画布 1200×900，用来确认 WebP 封面也能读出比例。
	header := make([]byte, 30)
	copy(header[0:4], "RIFF")
	copy(header[8:12], "WEBP")
	copy(header[12:16], "VP8X")
	widthMinusOne := 1199
	heightMinusOne := 899
	header[24] = byte(widthMinusOne)
	header[25] = byte(widthMinusOne >> 8)
	header[26] = byte(widthMinusOne >> 16)
	header[27] = byte(heightMinusOne)
	header[28] = byte(heightMinusOne >> 8)
	header[29] = byte(heightMinusOne >> 16)
	if err := os.WriteFile(path, header, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateAppCoverAspect(path); err != nil {
		t.Fatal(err)
	}
}
