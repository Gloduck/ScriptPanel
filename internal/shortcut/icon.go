package shortcut

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"

	"scriptpanel/internal/engine"
	"time"

	"github.com/fyne-io/image/ico"
	"github.com/fyne-io/oksvg"
	"github.com/srwiley/rasterx"
	"golang.org/x/image/draw"
)

const maxIconBytes = 4 << 20

// LoadIcon 返回可预览的透明 PNG。远程图标只发匿名 HTTPS 请求，与 GitHub 认证完全独立。
func LoadIcon(ctx context.Context, spec string) ([]byte, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var data []byte
	if strings.HasPrefix(spec, "<") {
		if len(spec) > maxIconBytes {
			return nil, errors.New("SVG icon is too large")
		}
		data = []byte(spec)
	} else {
		u, err := url.Parse(spec)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return nil, errors.New("icon must be an HTTPS URL or inline SVG")
		}
		req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
		if err != nil {
			return nil, errors.New("invalid icon URL")
		}
		client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 8 || next.URL.Scheme != "https" || next.URL.User != nil {
				return errors.New("invalid icon redirect")
			}
			return nil
		}}
		res, err := client.Do(req)
		if err != nil {
			return nil, errors.New("could not download icon")
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return nil, fmt.Errorf("icon request returned HTTP %d", res.StatusCode)
		}
		data, err = io.ReadAll(io.LimitReader(res.Body, maxIconBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxIconBytes {
			return nil, errors.New("icon is too large")
		}
	}
	return renderIcon(data)
}

func renderIcon(data []byte) (out []byte, err error) {
	// SVG 和 ICO 解码器对某些畸形图形会 panic；图标失败不能中断整个 GUI。
	defer func() {
		if recover() != nil {
			out = nil
			err = engine.TraceError(errors.New("invalid icon data"))
		}
	}()
	const size = 256
	canvas := image.NewRGBA(image.Rect(0, 0, size, size))
	if bytes.HasPrefix(data, []byte{0, 0, 1, 0}) {
		src, err := decodeICO(data)
		if err != nil {
			return nil, err
		}
		bounds := src.Bounds()
		w, h := float64(bounds.Dx()), float64(bounds.Dy())
		scale := size / math.Max(w, h)
		dx, dy := max(1, int(w*scale)), max(1, int(h*scale))
		box := image.Rect(0, 0, dx, dy).Add(image.Pt((size-dx)/2, (size-dy)/2))
		draw.CatmullRom.Scale(canvas, box, src, bounds, draw.Src, nil)
	} else {
		dec := xml.NewDecoder(bytes.NewReader(data))
		var start xml.StartElement
		for {
			token, err := dec.Token()
			if err != nil {
				return nil, errors.New("invalid SVG icon")
			}
			if el, ok := token.(xml.StartElement); ok {
				start = el
				break
			}
		}
		if start.Name.Local != "svg" {
			return nil, errors.New("icon must be SVG or ICO")
		}
		icon, err := oksvg.ReadIconStream(bytes.NewReader(data))
		if err != nil {
			return nil, engine.WithDiagnostic(err, "invalid SVG icon")
		}
		w, h := icon.ViewBox.W, icon.ViewBox.H
		if !(w > 0 && h > 0) || math.IsInf(w, 0) || math.IsInf(h, 0) {
			return nil, errors.New("invalid SVG icon dimensions")
		}
		scale := size / math.Max(w, h)
		icon.SetTarget((size-w*scale)/2, (size-h*scale)/2, w*scale, h*scale)
		icon.Draw(rasterx.NewDasher(size, size, rasterx.NewScannerGV(size, size, canvas, canvas.Bounds())), 1)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, canvas); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeICO(data []byte) (image.Image, error) {
	invalid := errors.New("invalid ICO icon")
	if len(data) < 6 {
		return nil, invalid
	}
	n := int(binary.LittleEndian.Uint16(data[4:6]))
	if n == 0 || n > (len(data)-6)/16 {
		return nil, invalid
	}
	// ICO 目录给出每帧的真实偏移；只解码最大的一帧，并在分配前检查图像尺寸。
	var best, pixels []byte
	var area int
	for i := 0; i < n; i++ {
		frame := data[6+i*16 : 6+(i+1)*16]
		length := int64(binary.LittleEndian.Uint32(frame[8:]))
		offset := int64(binary.LittleEndian.Uint32(frame[12:]))
		if length < 8 || offset < int64(6+16*n) || offset+length > int64(len(data)) {
			return nil, invalid
		}
		w, h := int(frame[0]), int(frame[1])
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		if w*h > area {
			area = w * h
			best = frame
			pixels = data[offset : offset+length]
		}
	}
	if bytes.HasPrefix(pixels, []byte("\x89PNG\r\n\x1a\n")) {
		cfg, err := png.DecodeConfig(bytes.NewReader(pixels))
		if err != nil || cfg.Width > 256 || cfg.Height > 256 {
			return nil, invalid
		}
		return png.Decode(bytes.NewReader(pixels))
	}
	if len(pixels) < 40 || binary.LittleEndian.Uint32(pixels) < 40 {
		return nil, invalid
	}
	w, h := binary.LittleEndian.Uint32(pixels[4:]), binary.LittleEndian.Uint32(pixels[8:])
	if w == 0 || w > 256 || h == 0 || h > 512 {
		return nil, invalid
	}
	header := make([]byte, 22, 22+len(pixels))
	copy(header, []byte{0, 0, 1, 0, 1, 0})
	copy(header[6:], best)
	binary.LittleEndian.PutUint32(header[18:], 22)
	return ico.Decode(bytes.NewReader(append(header, pixels...)))
}
