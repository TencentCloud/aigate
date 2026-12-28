//
//
// Tencent is pleased to support the open source community by making Tencent Cloud AIGate available.
//
// Copyright (C) 2026 Tencent.
// All rights reserved.
//
// If you have downloaded a copy of the Tencent Cloud AIGate source code from Tencent,
// please note that Tencent Cloud AIGate source code is licensed under the Apache 2.0 License,
// A copy of the Apache 2.0 License is included in this file.
//
//

// Package imagex 在把内联图片发给上游之前做兼容性规整。
//
// 背景：Anthropic Messages API 名义上支持 WebP，但实际对部分 WebP（大尺寸、无损编码、
// 带 ICC 色彩配置）会不稳定地返回 400 "Could not process image"。图片一旦进入会话历史，
// 后续每轮请求都会重新带上它，于是整个会话持续失败。网关在转发前把 WebP 转成 PNG/JPEG，
// 并把超出上游尺寸/体积限制的图片等比缩小，从根上避开这类失败。
//
// 规整失败（解码不了、动图等）时原样返回输入，绝不因为预处理让本来能成功的请求失败。
package imagex

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/jpeg"
	"image/png"
	"sync"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

const (
	// MaxDimension 是 Anthropic 接受的单边最大像素数。
	MaxDimension = 8000
	// MaxEncodedBytes 是 Anthropic 单张 base64 图片的体积上限（5 MB）。
	MaxEncodedBytes = 5 * 1024 * 1024
	// jpegQuality 是 PNG 超限后回退 JPEG 时的质量。
	jpegQuality = 85
	// cacheEntries 限制转换结果缓存条数：同一张图会随会话历史反复出现，缓存可避免每轮重复解码。
	cacheEntries = 128
)

// Result 是规整后的图片；Changed 为 false 时 MediaType/Data 与输入一致。
type Result struct {
	MediaType string
	Data      string // base64（StdEncoding）
	Changed   bool
}

type cache struct {
	mu    sync.Mutex
	order [][32]byte
	items map[[32]byte]Result
}

var resultCache = &cache{items: make(map[[32]byte]Result)}

func (c *cache) get(k [32]byte) (Result, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.items[k]
	return r, ok
}

func (c *cache) put(k [32]byte, r Result) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[k]; ok {
		return
	}
	if len(c.order) >= cacheEntries {
		delete(c.items, c.order[0])
		c.order = c.order[1:]
	}
	c.order = append(c.order, k)
	c.items[k] = r
}

// SniffType 按文件头识别图片类型；不认识的返回空串。
func SniffType(b []byte) string {
	switch {
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png"
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "image/jpeg"
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return "image/gif"
	case len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

// NormalizeBase64 规整一张 base64 图片，供 Anthropic 上游使用。
// mediaType 是调用方声明的类型（可能不准），实际类型按字节嗅探。
func NormalizeBase64(mediaType, data string) Result {
	orig := Result{MediaType: mediaType, Data: data}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return orig
	}
	key := sha256.Sum256(raw)
	if r, ok := resultCache.get(key); ok {
		if !r.Changed {
			return orig
		}
		return r
	}
	r := normalize(raw)
	resultCache.put(key, r)
	if !r.Changed {
		return orig
	}
	return r
}

func normalize(raw []byte) Result {
	kind := SniffType(raw)
	needsTranscode := kind == "image/webp"
	if !needsTranscode && len(raw) <= MaxEncodedBytes*3/4 {
		// 先只读尺寸，避免为常见的小 PNG/JPEG 做整图解码。
		cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil || (cfg.Width <= MaxDimension && cfg.Height <= MaxDimension) {
			return Result{}
		}
	}
	if kind == "image/gif" {
		// GIF 可能是动图，重编码会丢帧；交给上游自行处理。
		return Result{}
	}

	var img image.Image
	var err error
	switch kind {
	case "image/webp":
		img, err = decodeWebP(raw)
	case "image/png":
		img, err = png.Decode(bytes.NewReader(raw))
	case "image/jpeg":
		img, err = jpeg.Decode(bytes.NewReader(raw))
	default:
		return Result{}
	}
	if err != nil {
		return Result{}
	}
	img = fitWithin(img, MaxDimension)

	if kind != "image/jpeg" {
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err == nil && base64.StdEncoding.EncodedLen(buf.Len()) <= MaxEncodedBytes {
			return Result{MediaType: "image/png", Data: base64.StdEncoding.EncodeToString(buf.Bytes()), Changed: true}
		}
	}
	// PNG 超限（或原图本来就是 JPEG）：用 JPEG，必要时继续缩小直到满足体积上限。
	for limit := MaxDimension; limit >= 256; limit = limit * 3 / 4 {
		scaled := fitWithin(img, limit)
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, flatten(scaled), &jpeg.Options{Quality: jpegQuality}); err != nil {
			return Result{}
		}
		if base64.StdEncoding.EncodedLen(buf.Len()) <= MaxEncodedBytes {
			return Result{MediaType: "image/jpeg", Data: base64.StdEncoding.EncodeToString(buf.Bytes()), Changed: true}
		}
	}
	return Result{}
}

// decodeWebP 解码 WebP。x/image/webp 会拒绝「VP8X 扩展头声明了 alpha、负载却是无损 VP8L」
// 的文件（VP8L 自带 alpha，libwebp 与浏览器都接受），而截图工具导出的带 ICC 无损 WebP
// 正是这种结构。失败时取出裸 VP8L 码流，重新包成简单格式 WebP 再解码（ICC 等元数据随之丢弃）。
func decodeWebP(raw []byte) (image.Image, error) {
	img, err := webp.Decode(bytes.NewReader(raw))
	if err == nil {
		return img, nil
	}
	if vp8l := findRIFFChunk(raw, "VP8L"); vp8l != nil {
		if img, err2 := webp.Decode(bytes.NewReader(wrapWebPChunk("VP8L", vp8l))); err2 == nil {
			return img, nil
		}
	}
	return nil, err
}

// findRIFFChunk 在 WebP 文件里查找指定 FourCC 的块，返回块数据；找不到或结构损坏返回 nil。
func findRIFFChunk(raw []byte, fourCC string) []byte {
	if len(raw) < 12 || string(raw[:4]) != "RIFF" || string(raw[8:12]) != "WEBP" {
		return nil
	}
	for i := 12; i+8 <= len(raw); {
		n := int(binary.LittleEndian.Uint32(raw[i+4 : i+8]))
		if n < 0 || i+8+n > len(raw) {
			return nil
		}
		if string(raw[i:i+4]) == fourCC {
			return raw[i+8 : i+8+n]
		}
		i += 8 + n + n&1
	}
	return nil
}

// wrapWebPChunk 把单个码流块包成最简 WebP 文件。
func wrapWebPChunk(fourCC string, data []byte) []byte {
	pad := len(data) & 1
	out := make([]byte, 0, 20+len(data)+pad)
	out = append(out, "RIFF"...)
	out = binary.LittleEndian.AppendUint32(out, uint32(4+8+len(data)+pad))
	out = append(out, "WEBP"...)
	out = append(out, fourCC...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(data)))
	out = append(out, data...)
	if pad == 1 {
		out = append(out, 0)
	}
	return out
}

// fitWithin 把图片等比缩小到长边不超过 limit；本来就满足时原样返回。
func fitWithin(img image.Image, limit int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= limit && h <= limit {
		return img
	}
	if w >= h {
		h = max(1, h*limit/w)
		w = limit
	} else {
		w = max(1, w*limit/h)
		h = limit
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}

// flatten 把带透明通道的图片铺到白底上，JPEG 没有透明通道。
func flatten(img image.Image) image.Image {
	b := img.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, image.White, image.Point{}, draw.Src)
	draw.Draw(dst, b, img, b.Min, draw.Over)
	return dst
}
