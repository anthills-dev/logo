package imgmeta

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"

	ico "github.com/sergeymakinen/go-ico"
)

const (
	borderUniformity = 0.98
	colorTolerance   = 24
	alphaTransparent = 16
	minMargin        = 0.04
	minContentArea   = 0.10
)

func trim(b []byte, info Info) ([]byte, Info) {
	if info.MIME == "image/gif" {
		return b, info
	}
	img, err := decodeFull(b, info.MIME)
	if err != nil {
		return b, info
	}
	src := toNRGBA(img)
	bg, ok := borderColor(src)
	if !ok {
		return b, info
	}
	box, ok := contentBox(src, bg)
	if !ok {
		return b, info
	}

	w, h := src.Rect.Dx(), src.Rect.Dy()
	cw, ch := canvasSize(w, h, box.Dx(), box.Dy())
	dst := image.NewNRGBA(image.Rect(0, 0, cw, ch))
	if bg.A >= alphaTransparent {
		draw.Draw(dst, dst.Rect, image.NewUniform(bg), image.Point{}, draw.Src)
	}
	off := image.Pt((cw-box.Dx())/2, (ch-box.Dy())/2)
	draw.Draw(dst, image.Rectangle{Min: off, Max: off.Add(box.Size())}, src, box.Min, draw.Src)

	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return b, info
	}
	return buf.Bytes(), Info{MIME: "image/png", Width: cw, Height: ch, Vector: info.Vector}
}

func decodeFull(b []byte, mime string) (image.Image, error) {
	if mime == "image/x-icon" {
		return ico.Decode(bytes.NewReader(b))
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	return img, err
}

func toNRGBA(img image.Image) *image.NRGBA {
	r := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Rect, img, r.Min, draw.Src)
	return out
}

func borderColor(img *image.NRGBA) (color.NRGBA, bool) {
	r := img.Rect
	var border []color.NRGBA
	for x := r.Min.X; x < r.Max.X; x++ {
		border = append(border, img.NRGBAAt(x, r.Min.Y), img.NRGBAAt(x, r.Max.Y-1))
	}
	for y := r.Min.Y + 1; y < r.Max.Y-1; y++ {
		border = append(border, img.NRGBAAt(r.Min.X, y), img.NRGBAAt(r.Max.X-1, y))
	}

	corners := []color.NRGBA{
		img.NRGBAAt(r.Min.X, r.Min.Y), img.NRGBAAt(r.Max.X-1, r.Min.Y),
		img.NRGBAAt(r.Min.X, r.Max.Y-1), img.NRGBAAt(r.Max.X-1, r.Max.Y-1),
	}
	var best color.NRGBA
	bestN := -1
	for _, c := range corners {
		n := 0
		for _, p := range border {
			if same(p, c) {
				n++
			}
		}
		if n > bestN {
			best, bestN = c, n
		}
	}
	return best, float64(bestN) >= borderUniformity*float64(len(border))
}

func contentBox(img *image.NRGBA, bg color.NRGBA) (image.Rectangle, bool) {
	r := img.Rect
	minX, minY, maxX, maxY := r.Max.X, r.Max.Y, r.Min.X-1, r.Min.Y-1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if same(img.NRGBAAt(x, y), bg) {
				continue
			}
			minX, maxX = min(minX, x), max(maxX, x)
			minY, maxY = min(minY, y), max(maxY, y)
		}
	}
	if maxX < minX {
		return image.Rectangle{}, false
	}
	box := image.Rect(minX, minY, maxX+1, maxY+1)

	w, h := float64(r.Dx()), float64(r.Dy())
	if float64(box.Dx()*box.Dy()) < minContentArea*w*h {
		return image.Rectangle{}, false
	}
	margins := []float64{
		float64(box.Min.X-r.Min.X) / w, float64(r.Max.X-box.Max.X) / w,
		float64(box.Min.Y-r.Min.Y) / h, float64(r.Max.Y-box.Max.Y) / h,
	}
	for _, m := range margins {
		if m >= minMargin {
			return box, true
		}
	}
	return image.Rectangle{}, false
}

func canvasSize(w, h, bw, bh int) (int, int) {
	if bw*h >= bh*w {
		return bw, max(bh, (bw*h+w/2)/w)
	}
	return max(bw, (bh*w+h/2)/h), bh
}

func same(a, b color.NRGBA) bool {
	if b.A < alphaTransparent {
		return a.A < alphaTransparent
	}
	return near(a.R, b.R) && near(a.G, b.G) && near(a.B, b.B) && near(a.A, b.A)
}

func near(a, b uint8) bool {
	d := int(a) - int(b)
	return d <= colorTolerance && d >= -colorTolerance
}
