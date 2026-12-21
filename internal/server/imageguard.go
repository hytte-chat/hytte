package server

import (
	"context"
	"encoding/binary"
	"errors"
	"time"
)

// M-7: images uploaded to the server (avatars, custom emoji, logo) are
// decoded in memory. A few hundred KB can describe gigabytes of pixels, so
// every decode is checked against a pixel budget before it starts, GIF
// frames are counted from their descriptors without decoding, and only a
// few decodes run at once.

const (
	// maxDecodePixels caps one still image (16 MP: phone photos up to
	// 4000×4000 still work).
	maxDecodePixels = 16 << 20
	// maxGIFTotalArea caps the summed area of all GIF frames.
	maxGIFTotalArea = 32 << 20
	// imageDecodeSlots bounds concurrent decodes server-wide.
	imageDecodeSlots = 4
)

var (
	errImageTooManyPixels = errors.New("image is too large (max 16 megapixels)")
	errGIFTooLarge        = errors.New("animated GIF is too large")
	errBadGIF             = errors.New("malformed GIF")
	decodeSlots           = make(chan struct{}, imageDecodeSlots)
)

// decodeSlot waits up to decodeWait for a decode slot.
func decodeSlot() (func(), error) {
	ctx, cancel := context.WithTimeout(context.Background(), decodeWait)
	defer cancel()
	release, err := acquireDecode(ctx)
	if err != nil {
		return nil, errServerBusy
	}
	return release, nil
}

const decodeWait = 20 * time.Second

var errServerBusy = errors.New("the server is busy processing images — try again shortly")

// acquireDecode waits for a decode slot (or ctx). Call the returned func
// when the decode is done.
func acquireDecode(ctx context.Context) (func(), error) {
	select {
	case decodeSlots <- struct{}{}:
		return func() { <-decodeSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// checkPixels rejects images whose header describes too many pixels.
func checkPixels(w, h int) error {
	if w < 1 || h < 1 || int64(w)*int64(h) > maxDecodePixels {
		return errImageTooManyPixels
	}
	return nil
}

// gifFrameBudget walks a GIF's blocks without decoding pixels and fails if
// it has more than maxFrames frames or more than maxArea pixels in total.
func gifFrameBudget(data []byte, maxFrames, maxArea int) error {
	if len(data) < 13 {
		return errBadGIF
	}
	p := 13
	if flags := data[10]; flags&0x80 != 0 {
		p += 3 << ((flags & 7) + 1)
	}
	skipSub := func() error {
		for {
			if p >= len(data) {
				return errBadGIF
			}
			n := int(data[p])
			p++
			if n == 0 {
				return nil
			}
			p += n
		}
	}
	frames, area := 0, 0
	for p < len(data) {
		switch data[p] {
		case 0x21: // extension
			p += 2
			if err := skipSub(); err != nil {
				return err
			}
		case 0x2c: // image descriptor
			if p+10 > len(data) {
				return errBadGIF
			}
			w := int(binary.LittleEndian.Uint16(data[p+5:]))
			h := int(binary.LittleEndian.Uint16(data[p+7:]))
			flags := data[p+9]
			p += 10
			if flags&0x80 != 0 {
				p += 3 << ((flags & 7) + 1)
			}
			p++ // LZW minimum code size
			if err := skipSub(); err != nil {
				return err
			}
			frames++
			area += w * h
			if frames > maxFrames || area > maxArea {
				return errGIFTooLarge
			}
		case 0x3b: // trailer
			return nil
		default:
			return errBadGIF
		}
	}
	return nil
}
