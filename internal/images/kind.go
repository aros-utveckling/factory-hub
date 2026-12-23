package images

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // register GIF for image.DecodeConfig
	_ "image/jpeg" // register JPEG for image.DecodeConfig
	_ "image/png"  // register PNG for image.DecodeConfig
)

// ErrNotImage is returned by Detect when the content is not one of the
// accepted kinds. The error text is meant for the human.
var ErrNotImage = errors.New("not a PNG, JPEG, WebP or GIF image")

// Kind says what a file is, decided from its content only.
type Kind struct {
	Name        string // "png", "jpeg", "webp" or "gif"
	Ext         string // ".png", ".jpg", ".webp" or ".gif"
	ContentType string
	Width       int
	Height      int
}

// Detect decides the kind of a file from its bytes. The file's name is never
// used. Files with a width or height of 0 are refused.
func Detect(data []byte) (Kind, error) {
	if len(data) == 0 {
		return Kind{}, fmt.Errorf("%w: the file is empty", ErrNotImage)
	}
	var k Kind
	if len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		w, h, err := webpSize(data)
		if err != nil {
			return Kind{}, err
		}
		k = Kind{Name: "webp", Ext: ".webp", ContentType: "image/webp", Width: w, Height: h}
	} else {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return Kind{}, ErrNotImage
		}
		k = Kind{Width: cfg.Width, Height: cfg.Height}
		switch format {
		case "png":
			k.Name, k.Ext, k.ContentType = "png", ".png", "image/png"
		case "jpeg":
			k.Name, k.Ext, k.ContentType = "jpeg", ".jpg", "image/jpeg"
		case "gif":
			k.Name, k.Ext, k.ContentType = "gif", ".gif", "image/gif"
		default:
			return Kind{}, ErrNotImage
		}
	}
	if k.Width <= 0 || k.Height <= 0 {
		return Kind{}, fmt.Errorf("%w: the picture has no width or height", ErrNotImage)
	}
	return k, nil
}

var errBadWebP = fmt.Errorf("%w: the WebP header is broken", ErrNotImage)

// webpSize reads width and height from a RIFF/WEBP file by hand, for the
// three forms: lossy (VP8), lossless (VP8L) and extended (VP8X).
func webpSize(d []byte) (int, int, error) {
	if int64(binary.LittleEndian.Uint32(d[4:8]))+8 > int64(len(d)) {
		return 0, 0, errBadWebP
	}
	if len(d) < 30 {
		return 0, 0, errBadWebP
	}
	switch string(d[12:16]) {
	case "VP8 ":
		if d[23] != 0x9d || d[24] != 0x01 || d[25] != 0x2a {
			return 0, 0, errBadWebP
		}
		w := int(binary.LittleEndian.Uint16(d[26:28]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(d[28:30]) & 0x3fff)
		return w, h, nil
	case "VP8L":
		if d[20] != 0x2f {
			return 0, 0, errBadWebP
		}
		bits := binary.LittleEndian.Uint32(d[21:25])
		return int(bits&0x3fff) + 1, int((bits>>14)&0x3fff) + 1, nil
	case "VP8X":
		w := int(d[24]) | int(d[25])<<8 | int(d[26])<<16
		h := int(d[27]) | int(d[28])<<8 | int(d[29])<<16
		return w + 1, h + 1, nil
	}
	return 0, 0, errBadWebP
}
