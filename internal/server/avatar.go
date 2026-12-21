package server

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	avatarSize     = 256
	maxAvatarBytes = 8 << 20 // 8 MiB upload cap
	maxAvatarDim   = 8192    // guard against decompression bombs
)

var (
	errAvatarTooLarge = errors.New("image is too large (max 8 MB)")
	errBadAvatar      = errors.New("unsupported image: use PNG, JPEG, WebP or GIF")
)

// encodeAvatar decodes a PNG, JPEG, WebP or GIF image, center-crops it to a
// square, resizes it to 256x256 with Catmull-Rom filtering, and re-encodes it
// from a fresh pixel buffer so all EXIF/XMP/ICC metadata is stripped.
func encodeAvatar(r io.Reader) (data []byte, ext string, err error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxAvatarBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(raw) > maxAvatarBytes {
		return nil, "", errAvatarTooLarge
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return nil, "", errBadAvatar
	}
	if cfg.Width > maxAvatarDim || cfg.Height > maxAvatarDim {
		return nil, "", errors.New("image dimensions must be at most 8192×8192")
	}
	if err := checkPixels(cfg.Width, cfg.Height); err != nil {
		return nil, "", err
	}
	release, err := decodeSlot()
	if err != nil {
		return nil, "", err
	}
	defer release()
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", errBadAvatar
	}

	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	side := min(w, h)
	x0 := b.Min.X + (w-side)/2
	y0 := b.Min.Y + (h-side)/2
	crop := image.Rect(x0, y0, x0+side, y0+side)

	dst := image.NewRGBA(image.Rect(0, 0, avatarSize, avatarSize))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, draw.Src, nil)

	var out bytes.Buffer
	if dst.Opaque() {
		if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 88}); err != nil {
			return nil, "", err
		}
		return out.Bytes(), ".jpg", nil
	}
	if err := png.Encode(&out, dst); err != nil {
		return nil, "", err
	}
	return out.Bytes(), ".png", nil
}
