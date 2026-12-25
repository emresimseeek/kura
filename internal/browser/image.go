package browser

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
)

const (
	// MaxScreenshotEdge is the maximum width or height of a browser_look image.
	MaxScreenshotEdge = 1568
	// MaxScreenshotBytes is the maximum encoded size of a browser_look image.
	MaxScreenshotBytes = 400 << 10
	// MaxUploadImageBytes is the hard cap for uploaded screenshots on runner and server.
	MaxUploadImageBytes = 2 << 20
	// MaxUploadImageDim is the hard cap on width or height for decoded uploads.
	MaxUploadImageDim = 4096
	// maxShotPixels bounds what FitImage decodes, four bytes of memory for each pixel.
	maxShotPixels = 32 << 20
)

var (
	errImageEmpty   = errors.New("image is empty")
	errImageTooBig  = errors.New("image exceeds size limit")
	errImageType    = errors.New("image must be PNG or JPEG")
	errImageInvalid = errors.New("image data could not be decoded")
	errImageDims    = errors.New("image dimensions are out of bounds")
)

// CheckImage validates by content (not extension or header) that data is a valid
// PNG or JPEG within maxBytes and maxDim.
func CheckImage(data []byte, maxBytes, maxDim int) (mime string, w, h int, err error) {
	if len(data) == 0 {
		return "", 0, 0, errImageEmpty
	}
	if maxBytes > 0 && len(data) > maxBytes {
		return "", 0, 0, errImageTooBig
	}
	mime = http.DetectContentType(data)
	if mime != "image/png" && mime != "image/jpeg" {
		return "", 0, 0, errImageType
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", 0, 0, errImageInvalid
	}
	if (mime == "image/png" && format != "png") || (mime == "image/jpeg" && format != "jpeg") {
		return "", 0, 0, errImageType
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || (maxDim > 0 && (cfg.Width > maxDim || cfg.Height > maxDim)) {
		return "", 0, 0, errImageDims
	}
	return mime, cfg.Width, cfg.Height, nil
}

// FitImage decodes a PNG or JPEG image, resizes it so its long edge is at most
// maxEdge pixels, and encodes it within maxBytes. When format is "png" and the
// compressed PNG still exceeds maxBytes after modest downscaling, it falls back
// to JPEG so the byte cap is always respected.
func FitImage(data []byte, format string, maxEdge, maxBytes int) (out []byte, mime string, w, h int, err error) {
	if maxEdge <= 0 {
		maxEdge = MaxScreenshotEdge
	}
	if maxBytes <= 0 {
		maxBytes = MaxScreenshotBytes
	}
	inMIME, inW, inH, err := CheckImage(data, MaxUploadImageBytes*6, 16384)
	if err != nil {
		return nil, "", 0, 0, err
	}
	if inW*inH > maxShotPixels {
		return nil, "", 0, 0, errImageDims
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", 0, 0, fmt.Errorf("%w: %v", errImageInvalid, err)
	}
	if format != "png" && format != "jpeg" {
		if inMIME == "image/png" {
			format = "png"
		} else {
			format = "jpeg"
		}
	}
	return encodeFit(img, format, maxEdge, maxBytes)
}

func encodeFit(img image.Image, format string, maxEdge, maxBytes int) (out []byte, mime string, w, h int, err error) {
	cur := resizeMaxEdge(img, maxEdge)
	if format == "png" {
		for range 4 {
			b, e := encodePNG(cur)
			if e != nil {
				return nil, "", 0, 0, e
			}
			if len(b) <= maxBytes {
				bd := cur.Bounds()
				return b, "image/png", bd.Dx(), bd.Dy(), nil
			}
			bd := cur.Bounds()
			nextEdge := int(float64(max(bd.Dx(), bd.Dy())) * 0.78)
			if nextEdge < 240 {
				break
			}
			cur = resizeMaxEdge(img, nextEdge)
		}
		// Fall back to JPEG if PNG cannot fit within maxBytes.
		cur = resizeMaxEdge(img, maxEdge)
	}

	qualities := []int{85, 72, 60, 48, 36}
	edge := max(cur.Bounds().Dx(), cur.Bounds().Dy())
	for range 6 {
		for _, q := range qualities {
			b, e := encodeJPEG(cur, q)
			if e != nil {
				return nil, "", 0, 0, e
			}
			if len(b) <= maxBytes {
				bd := cur.Bounds()
				return b, "image/jpeg", bd.Dx(), bd.Dy(), nil
			}
		}
		edge = int(float64(edge) * 0.78)
		if edge < 160 {
			break
		}
		cur = resizeMaxEdge(img, edge)
	}
	b, e := encodeJPEG(cur, 28)
	if e != nil {
		return nil, "", 0, 0, e
	}
	if len(b) > maxBytes {
		return nil, "", 0, 0, errImageTooBig
	}
	bd := cur.Bounds()
	return b, "image/jpeg", bd.Dx(), bd.Dy(), nil
}

// SideBySide composites two PNG/JPEG images horizontally on a calm neutral
// background with a small gutter, fitting within maxEdge and maxBytes.
func SideBySide(leftData, rightData []byte, maxEdge, maxBytes int) (out []byte, mime string, w, h int, err error) {
	if maxEdge <= 0 {
		maxEdge = MaxScreenshotEdge
	}
	if maxBytes <= 0 {
		maxBytes = MaxScreenshotBytes
	}
	if _, _, _, err := CheckImage(leftData, MaxUploadImageBytes, MaxUploadImageDim); err != nil {
		return nil, "", 0, 0, fmt.Errorf("first image: %w", err)
	}
	if _, _, _, err := CheckImage(rightData, MaxUploadImageBytes, MaxUploadImageDim); err != nil {
		return nil, "", 0, 0, fmt.Errorf("second image: %w", err)
	}
	leftImg, _, err := image.Decode(bytes.NewReader(leftData))
	if err != nil {
		return nil, "", 0, 0, fmt.Errorf("first image: %w", err)
	}
	rightImg, _, err := image.Decode(bytes.NewReader(rightData))
	if err != nil {
		return nil, "", 0, 0, fmt.Errorf("second image: %w", err)
	}
	lb, rb := leftImg.Bounds(), rightImg.Bounds()
	targetH := max(lb.Dy(), rb.Dy())
	if targetH > maxEdge {
		targetH = maxEdge
	}
	lw := max(1, int(math.Round(float64(lb.Dx())*float64(targetH)/float64(lb.Dy()))))
	rw := max(1, int(math.Round(float64(rb.Dx())*float64(targetH)/float64(rb.Dy()))))
	const gutter = 12
	totalW := lw + gutter + rw
	if totalW > maxEdge {
		scale := float64(maxEdge-gutter) / float64(lw+rw)
		lw = max(1, int(math.Floor(float64(lw)*scale)))
		rw = max(1, int(math.Floor(float64(rw)*scale)))
		lh := max(1, int(math.Round(float64(lb.Dy())*float64(lw)/float64(lb.Dx()))))
		rh := max(1, int(math.Round(float64(rb.Dy())*float64(rw)/float64(rb.Dx()))))
		targetH = max(lh, rh)
		totalW = lw + gutter + rw
	}
	lh := max(1, int(math.Round(float64(lb.Dy())*float64(lw)/float64(lb.Dx()))))
	rh := max(1, int(math.Round(float64(rb.Dy())*float64(rw)/float64(rb.Dx()))))
	leftScaled := resizeBilinear(leftImg, lw, lh)
	rightScaled := resizeBilinear(rightImg, rw, rh)

	canvas := image.NewRGBA(image.Rect(0, 0, totalW, targetH))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.RGBA{R: 241, G: 241, B: 239, A: 255}}, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(0, 0, lw, lh), leftScaled, leftScaled.Bounds().Min, draw.Over)
	draw.Draw(canvas, image.Rect(lw+gutter, 0, lw+gutter+rw, rh), rightScaled, rightScaled.Bounds().Min, draw.Over)
	return encodeFit(canvas, "jpeg", maxEdge, maxBytes)
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encodeJPEG(img image.Image, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func resizeMaxEdge(img image.Image, maxEdge int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || (w <= maxEdge && h <= maxEdge) {
		return img
	}
	var nw, nh int
	if w >= h {
		nw = maxEdge
		nh = max(1, int(math.Round(float64(h)*float64(maxEdge)/float64(w))))
	} else {
		nh = maxEdge
		nw = max(1, int(math.Round(float64(w)*float64(maxEdge)/float64(h))))
	}
	return resizeBilinear(img, nw, nh)
}

// resizeBilinear scales src to (dstW, dstH) using pure-Go bilinear interpolation.
func resizeBilinear(src image.Image, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw == dstW && sh == dstH {
		out := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
		draw.Draw(out, out.Bounds(), src, sb.Min, draw.Src)
		return out
	}
	rgba := image.NewRGBA(image.Rect(0, 0, sw, sh))
	draw.Draw(rgba, rgba.Bounds(), src, sb.Min, draw.Src)
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))

	xRatio := float64(sw) / float64(dstW)
	yRatio := float64(sh) / float64(dstH)
	for y := 0; y < dstH; y++ {
		fy := (float64(y)+0.5)*yRatio - 0.5
		if fy < 0 {
			fy = 0
		}
		y0 := int(fy)
		y1 := min(y0+1, sh-1)
		wy := fy - float64(y0)
		wy0 := 1.0 - wy
		for x := 0; x < dstW; x++ {
			fx := (float64(x)+0.5)*xRatio - 0.5
			if fx < 0 {
				fx = 0
			}
			x0 := int(fx)
			x1 := min(x0+1, sw-1)
			wx := fx - float64(x0)
			wx0 := 1.0 - wx

			i00 := rgba.PixOffset(x0, y0)
			i10 := rgba.PixOffset(x1, y0)
			i01 := rgba.PixOffset(x0, y1)
			i11 := rgba.PixOffset(x1, y1)
			di := dst.PixOffset(x, y)

			for c := 0; c < 4; c++ {
				top := float64(rgba.Pix[i00+c])*wx0 + float64(rgba.Pix[i10+c])*wx
				bot := float64(rgba.Pix[i01+c])*wx0 + float64(rgba.Pix[i11+c])*wx
				v := top*wy0 + bot*wy + 0.5
				if v < 0 {
					v = 0
				} else if v > 255 {
					v = 255
				}
				dst.Pix[di+c] = uint8(v)
			}
		}
	}
	return dst
}
