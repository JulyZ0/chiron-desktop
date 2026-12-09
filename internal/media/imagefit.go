// Package media 是 python-engine/app/media 的 Go 对等实现。
//
// 目前只覆盖 image_fit.py：图像尺寸策略与格式嗅探。
// 存储部分（store.py / s3_store.py）已由 internal/storage 覆盖，不在此包重复。
package media

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // 注册 WebP 解码器
)

// 与 image_fit.py:6 的常量逐字一致。
const (
	// MaxDim 是单边的最大像素数。超过就缩放——多数视觉模型的输入上限在 1568 附近。
	MaxDim = 1568
	// MaxImageBytes 是接受的原始文件上限。
	MaxImageBytes = 10 * 1024 * 1024
	// MaxDecodePixels 是**解码**上限。超过它的图不缩反而直接拒：
	// 缩放在解码后发生，而 50M 像素的解码本身就会吃掉几百 MB 内存。
	MaxDecodePixels = 50_000_000
	// JPEGQuality 是有损重编码的质量。
	JPEGQuality = 85
)

// Format 是一种被接受的图像格式。
type Format struct {
	MIME  string
	Ext   string
	Label string
}

// Accepted 是允许的输入格式，顺序与源实现一致。
var Accepted = []Format{
	{MIME: "image/png", Ext: ".png", Label: "PNG"},
	{MIME: "image/jpeg", Ext: ".jpg", Label: "JPEG"},
	{MIME: "image/gif", Ext: ".gif", Label: "GIF"},
	{MIME: "image/webp", Ext: ".webp", Label: "WebP"},
}

// ErrUnfit 表示这张图「装不下」——格式不认、解码失败、或像素数超限。
// 对应 image_fit.py:24 的 ImageUnfit。
var ErrUnfit = errors.New("image unfit")

// SniffMIME 用魔数判断格式，不看扩展名也不信 Content-Type。
//
// 对应 image_fit.py:28。上传者的 Content-Type 几乎总是错的（或故意写错），
// 魔数是唯一可靠的判据。
func SniffMIME(raw []byte) string {
	if bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		return "image/png"
	}
	if len(raw) >= 3 && bytes.Equal(raw[:3], []byte{0xff, 0xd8, 0xff}) {
		return "image/jpeg"
	}
	if len(raw) >= 4 && bytes.Equal(raw[:4], []byte("GIF8")) {
		return "image/gif"
	}
	if len(raw) >= 12 && bytes.Equal(raw[:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	return ""
}

// SniffLabel 返回格式的可读名（PNG/JPEG/GIF/WebP），认不出时为空。
func SniffLabel(raw []byte) string {
	mime := SniffMIME(raw)
	for _, format := range Accepted {
		if format.MIME == mime {
			return format.Label
		}
	}
	return ""
}

// ExtFor 返回 MIME 对应的扩展名，不支持时为空。
func ExtFor(mime string) string {
	normalized := strings.ToLower(strings.TrimSpace(mime))
	for _, format := range Accepted {
		if format.MIME == normalized {
			return format.Ext
		}
	}
	return ""
}

// IsAccepted 表示该 MIME 是否被支持。
func IsAccepted(mime string) bool {
	return ExtFor(mime) != ""
}

// acceptedLabels 供错误信息列出可选格式。
func acceptedLabels() string {
	labels := make([]string, 0, len(Accepted))
	for _, format := range Accepted {
		labels = append(labels, format.Label)
	}
	return strings.Join(labels, "/")
}

// Fit 把图像缩到 MaxDim 以内。
//
// 对应 image_fit.py:49。四条路径：
//  1. 格式不认 → ErrUnfit
//  2. 已经在 MaxDim 内 → **原样返回**（不重编码，避免无谓的有损损失）
//  3. 像素数超过 MaxDecodePixels → ErrUnfit（不缩，直接拒）
//  4. 需要缩放 → PNG/GIF 保无损走 PNG，其余（JPEG/WebP）走 JPEG
//
// 第 2 条容易写错：很多人会无脑重编码，结果每次调用都在掉质量。
func Fit(raw []byte, mime string) ([]byte, string, error) {
	if !IsAccepted(mime) {
		label := mime
		if label == "" {
			label = "unknown"
		}
		return nil, "", fmt.Errorf("%w: no decoder for %s; accepted: %s", ErrUnfit, label, acceptedLabels())
	}

	decoded, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", fmt.Errorf("%w: the bytes do not decode as %s: %v", ErrUnfit, mime, err)
	}
	// 解码出来的实际格式才算数：魔数是 png 但内容是别的，这里会失败。
	_ = format

	bounds := decoded.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width < 1 || height < 1 {
		return nil, "", fmt.Errorf("%w: image declares no pixels", ErrUnfit)
	}
	if width <= MaxDim && height <= MaxDim {
		return raw, mime, nil
	}
	if int64(width)*int64(height) > MaxDecodePixels {
		return nil, "", fmt.Errorf(
			"%w: %dx%d is past the %d-pixel decode limit, so it cannot be downscaled - shrink it first",
			ErrUnfit, width, height, MaxDecodePixels,
		)
	}

	keepLossless := mime == "image/png" || mime == "image/gif"
	targetWidth, targetHeight := scaled(width, height)

	canvas := image.NewRGBA(image.Rect(0, 0, targetWidth, targetHeight))
	if keepLossless {
		// 保无损：用 RGBA 画布，避免透明通道信息丢失。
		draw.CatmullRom.Scale(canvas, canvas.Bounds(), decoded, bounds, draw.Over, nil)
		var buffer bytes.Buffer
		encoder := png.Encoder{CompressionLevel: png.BestCompression}
		if err := encoder.Encode(&buffer, canvas); err != nil {
			return nil, "", fmt.Errorf("%w: re-encode as PNG: %v", ErrUnfit, err)
		}
		return buffer.Bytes(), "image/png", nil
	}

	// 有损：转成 RGB 再编码，避免 JPEG 把 alpha 当成黑色。
	rgb := image.NewRGBA(image.Rect(0, 0, targetWidth, targetHeight))
	draw.CatmullRom.Scale(rgb, rgb.Bounds(), decoded, bounds, draw.Over, nil)
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, rgb, &jpeg.Options{Quality: JPEGQuality}); err != nil {
		return nil, "", fmt.Errorf("%w: re-encode as JPEG: %v", ErrUnfit, err)
	}
	return buffer.Bytes(), "image/jpeg", nil
}

// scaled 按比例把长边缩到 MaxDim。对应 image_fit.py:63 的 _scaled。
//
// 短边至少留 1 像素：极端长条图（10000×2）算出来会是 0，那样得到的是空图。
func scaled(width, height int) (int, int) {
	if width >= height {
		return MaxDim, maxInt(height*MaxDim/width, 1)
	}
	return maxInt(width*MaxDim/height, 1), MaxDim
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// 编译期确认标准库解码器已注册（PNG/JPEG/GIF 由各自包的 init 完成）。
var (
	_ = gif.Decode
	_ = jpeg.Decode
	_ = png.Decode
)
