package imgmeta

import (
	"bytes"
	"image"
	"image/png"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
)

const svgRasterSide = 256

func Normalize(b []byte) ([]byte, Info, bool) {
	if info, ok := Detect(b); ok {
		out, info := trim(b, info)
		return out, info, true
	}
	if !isSVG(b) {
		return nil, Info{}, false
	}
	out, w, h, ok := rasterizeSVG(b)
	if !ok {
		return nil, Info{}, false
	}
	out, info := trim(out, Info{MIME: "image/png", Width: w, Height: h, Vector: true})
	return out, info, true
}

func isSVG(b []byte) bool {
	head := bytes.ToLower(b[:min(len(b), 1024)])
	return bytes.Contains(head, []byte("<svg"))
}

func rasterizeSVG(b []byte) (out []byte, w, h int, ok bool) {
	defer func() {
		if recover() != nil {
			out, ok = nil, false
		}
	}()

	icon, err := oksvg.ReadIconStream(bytes.NewReader(b), oksvg.IgnoreErrorMode)
	if err != nil || icon.ViewBox.W <= 0 || icon.ViewBox.H <= 0 {
		return nil, 0, 0, false
	}
	scale := svgRasterSide / max(icon.ViewBox.W, icon.ViewBox.H)
	w, h = max(1, int(icon.ViewBox.W*scale+0.5)), max(1, int(icon.ViewBox.H*scale+0.5))

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	icon.SetTarget(0, 0, float64(w), float64(h))
	scanner := rasterx.NewScannerGV(w, h, img, img.Bounds())
	icon.Draw(rasterx.NewDasher(w, h, scanner), 1)

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, 0, 0, false
	}
	return buf.Bytes(), w, h, true
}
