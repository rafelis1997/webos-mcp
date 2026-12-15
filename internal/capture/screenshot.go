package capture

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"

	"webos-mcp/internal/luna"
)

type Result struct {
	JPEG           []byte
	Width          int
	Height         int
	LikelyDRMBlank bool
}

// Screenshot captures the webOS compositor output and fast-downscales it to maxWidth (default 960)
// using direct YCbCr pixel indexing so ARM TVs finish in ~200-400ms instead of >1.5s.
func Screenshot(ctx context.Context, l *luna.Client, maxWidth, quality int) (*Result, error) {
	if maxWidth <= 0 || maxWidth > 1920 {
		maxWidth = 960
	}
	if quality <= 0 || quality > 95 {
		quality = 68
	}

	b := make([]byte, 6)
	_, _ = rand.Read(b)
	tmpPath := filepath.Join("/tmp", "webos-mcp-"+hex.EncodeToString(b)+".jpg")
	defer os.Remove(tmpPath)

	// Prefer executeOneShot DISPLAY first: it captures the final composited display
	// (hardware video plane + HDMI + UI together), hardware-scaled by the TV SoC.
	// captureCompositorOutput only sees the UI plane (black punch-hole over video).
	_, err := l.Call(ctx, "luna://com.webos.service.capture/executeOneShot", map[string]any{
		"path":   tmpPath,
		"method": "DISPLAY",
		"format": "JPG",
		"width":  maxWidth,
		"height": maxWidth * 9 / 16,
	})
	if err != nil {
		_, err2 := l.Call(ctx, "luna://com.webos.surfacemanager/captureCompositorOutput", map[string]any{
			"output": tmpPath,
			"format": "JPG",
		})
		if err2 != nil {
			return nil, fmt.Errorf("display capture failed: %v (compositor fallback: %v)", err, err2)
		}
	}

	raw, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, fmt.Errorf("read captured screenshot: %w", err)
	}

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return &Result{JPEG: raw}, nil
	}

	bounds := img.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= maxWidth {
		return &Result{
			JPEG:           raw,
			Width:          srcW,
			Height:         srcH,
			LikelyDRMBlank: isLikelyBlankFrame(img),
		}, nil
	}

	dstW := maxWidth
	dstH := srcH * dstW / srcW
	// Keep even dimensions for YCbCr 4:2:0 subsampling
	dstW &^= 1
	dstH &^= 1

	var resized image.Image
	if ycc, ok := img.(*image.YCbCr); ok && ycc.SubsampleRatio == image.YCbCrSubsampleRatio420 {
		resized = resizeYCbCr420Fast(ycc, dstW, dstH)
	} else {
		resized = resizeNearestRGBA(img, dstW, dstH)
	}

	var out bytes.Buffer
	if err := jpeg.Encode(&out, resized, &jpeg.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("encode resized jpeg: %w", err)
	}
	return &Result{
		JPEG:           out.Bytes(),
		Width:          dstW,
		Height:         dstH,
		LikelyDRMBlank: isLikelyBlankFrame(resized),
	}, nil
}

// isLikelyBlankFrame quickly samples luma across the captured frame to detect
// near-black HDCP/DRM compositor captures in <1ms.
func isLikelyBlankFrame(img image.Image) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 16 || h < 16 {
		return false
	}
	stepX := w / 24
	if stepX < 1 {
		stepX = 1
	}
	stepY := h / 16
	if stepY < 1 {
		stepY = 1
	}
	var sum uint64
	var count uint64
	var maxLuma uint32

	if ycc, ok := img.(*image.YCbCr); ok {
		for y := b.Min.Y; y < b.Max.Y; y += stepY {
			row := (y - ycc.Rect.Min.Y) * ycc.YStride
			for x := b.Min.X; x < b.Max.X; x += stepX {
				yv := uint32(ycc.Y[row+(x-ycc.Rect.Min.X)])
				sum += uint64(yv)
				if yv > maxLuma {
					maxLuma = yv
				}
				count++
			}
		}
	} else {
		for y := b.Min.Y; y < b.Max.Y; y += stepY {
			for x := b.Min.X; x < b.Max.X; x += stepX {
				r, g, bl, _ := img.At(x, y).RGBA()
				yv := ((r*299 + g*587 + bl*114) / 1000) >> 8
				sum += uint64(yv)
				if yv > maxLuma {
					maxLuma = yv
				}
				count++
			}
		}
	}
	if count == 0 {
		return false
	}
	avg := sum / count
	return avg <= 6 && maxLuma <= 20
}

// resizeYCbCr420Fast downscales a 4:2:0 JPEG directly in YCbCr space without RGB conversion
// or per-pixel interface boxing (~10x faster on ARM).
func resizeYCbCr420Fast(src *image.YCbCr, dstW, dstH int) *image.YCbCr {
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	dst := image.NewYCbCr(image.Rect(0, 0, dstW, dstH), image.YCbCrSubsampleRatio420)

	// Scale Luma (Y)
	for y := 0; y < dstH; y++ {
		sy := sb.Min.Y + (y*srcH)/dstH
		srcRow := (sy - src.Rect.Min.Y) * src.YStride
		dstRow := y * dst.YStride
		for x := 0; x < dstW; x++ {
			sx := sb.Min.X + (x*srcW)/dstW
			dst.Y[dstRow+x] = src.Y[srcRow+(sx-src.Rect.Min.X)]
		}
	}

	// Scale Chroma (Cb, Cr) at half resolution
	cDstW, cDstH := dstW/2, dstH/2
	cSrcW, cSrcH := srcW/2, srcH/2
	for cy := 0; cy < cDstH; cy++ {
		scy := (sb.Min.Y / 2) + (cy*cSrcH)/cDstH
		srcRow := (scy - src.Rect.Min.Y/2) * src.CStride
		dstRow := cy * dst.CStride
		for cx := 0; cx < cDstW; cx++ {
			scx := (sb.Min.X / 2) + (cx*cSrcW)/cDstW
			si := srcRow + (scx - src.Rect.Min.X/2)
			di := dstRow + cx
			dst.Cb[di] = src.Cb[si]
			dst.Cr[di] = src.Cr[si]
		}
	}
	return dst
}

func resizeNearestRGBA(src image.Image, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		sy := sb.Min.Y + (y*srcH)/dstH
		for x := 0; x < dstW; x++ {
			sx := sb.Min.X + (x*srcW)/dstW
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}
