//go:build windows

package main

// 屏幕截图（GDI BitBlt），只用于探测时的像素取证。

import (
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	gdi32            = windows.NewLazySystemDLL("gdi32.dll")
	pGetDC           = user32.NewProc("GetDC")
	pReleaseDC       = user32.NewProc("ReleaseDC")
	pCreateCompatDC  = gdi32.NewProc("CreateCompatibleDC")
	pCreateCompatBmp = gdi32.NewProc("CreateCompatibleBitmap")
	pSelectObject    = gdi32.NewProc("SelectObject")
	pBitBlt          = gdi32.NewProc("BitBlt")
	pGetDIBits       = gdi32.NewProc("GetDIBits")
	pDeleteObject    = gdi32.NewProc("DeleteObject")
	pDeleteDC        = gdi32.NewProc("DeleteDC")
)

const (
	srccopy = 0x00CC0020
)

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [3]uint32
}

// captureScreenRect 抓取屏幕上一块矩形区域，写 PNG。
func captureScreenRect(path string, r rect) error {
	w := int(r.Right - r.Left)
	h := int(r.Bottom - r.Top)
	if w <= 0 || h <= 0 {
		return fmt.Errorf("bad rect %dx%d", w, h)
	}
	screenDC, _, _ := pGetDC.Call(0)
	if screenDC == 0 {
		return errors.New("GetDC failed")
	}
	defer pReleaseDC.Call(0, screenDC)

	memDC, _, _ := pCreateCompatDC.Call(screenDC)
	if memDC == 0 {
		return errors.New("CreateCompatibleDC failed")
	}
	defer pDeleteDC.Call(memDC)

	bmp, _, _ := pCreateCompatBmp.Call(screenDC, uintptr(w), uintptr(h))
	if bmp == 0 {
		return errors.New("CreateCompatibleBitmap failed")
	}
	defer pDeleteObject.Call(bmp)

	old, _, _ := pSelectObject.Call(memDC, bmp)
	defer pSelectObject.Call(memDC, old)

	ok, _, err := pBitBlt.Call(memDC, 0, 0, uintptr(w), uintptr(h),
		screenDC, uintptr(r.Left), uintptr(r.Top), srccopy)
	if ok == 0 {
		return fmt.Errorf("BitBlt failed: %v", err)
	}

	buf := make([]byte, w*h*4)
	bi := bitmapInfo{}
	bi.Header.BiSize = uint32(unsafe.Sizeof(bi.Header))
	bi.Header.BiWidth = int32(w)
	bi.Header.BiHeight = int32(-h) // top-down
	bi.Header.BiPlanes = 1
	bi.Header.BiBitCount = 32
	bi.Header.BiCompression = 0 // BI_RGB
	n, _, err := pGetDIBits.Call(memDC, bmp, 0, uintptr(h),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bi)), 0)
	if n == 0 {
		return fmt.Errorf("GetDIBits failed: %v", err)
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		b, g, r2 := buf[i*4], buf[i*4+1], buf[i*4+2]
		img.Pix[i*4] = r2
		img.Pix[i*4+1] = g
		img.Pix[i*4+2] = b
		img.Pix[i*4+3] = 0xFF
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// summarize 给出「这张图是不是一片纯色」的粗略指标，用来判断 WebView2 有没有真的画出来。
func summarize(img image.Image) string {
	b := img.Bounds()
	colors := map[uint32]int{}
	var minR, maxR, minG, maxG, minB, maxB uint32 = 255, 0, 255, 0, 255, 0
	for y := b.Min.Y; y < b.Max.Y; y += 2 {
		for x := b.Min.X; x < b.Max.X; x += 2 {
			r, g, bl, _ := img.At(x, y).RGBA()
			key := (r>>8)<<16 | (g>>8)<<8 | (bl >> 8)
			colors[key]++
			if v := r >> 8; v < minR {
				minR = v
			} else if v > maxR {
				maxR = v
			}
			if v := g >> 8; v < minG {
				minG = v
			} else if v > maxG {
				maxG = v
			}
			if v := bl >> 8; v < minB {
				minB = v
			} else if v > maxB {
				maxB = v
			}
		}
	}
	return fmt.Sprintf("distinct_colors=%d r=[%d,%d] g=[%d,%d] b=[%d,%d]",
		len(colors), minR, maxR, minG, maxG, minB, maxB)
}
