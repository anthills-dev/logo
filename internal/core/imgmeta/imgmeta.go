package imgmeta

import (
	"bytes"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"

	ico "github.com/sergeymakinen/go-ico"
	_ "golang.org/x/image/webp"
)

type Info struct {
	MIME   string
	Width  int
	Height int
	Vector bool
}

func decodeImage(r io.Reader) (image.Config, error) {
	cfg, _, err := image.DecodeConfig(r)
	return cfg, err
}

var decoders = map[string]func(io.Reader) (image.Config, error){
	"image/png":    decodeImage,
	"image/jpeg":   decodeImage,
	"image/gif":    decodeImage,
	"image/webp":   decodeImage,
	"image/x-icon": ico.DecodeConfig,
}

func Detect(b []byte) (Info, bool) {
	mime := http.DetectContentType(b)
	decode, ok := decoders[mime]
	if !ok {
		return Info{}, false
	}
	cfg, err := decode(bytes.NewReader(b))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return Info{}, false
	}
	return Info{MIME: mime, Width: cfg.Width, Height: cfg.Height}, true
}
