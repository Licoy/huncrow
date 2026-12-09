package document

import (
	"bytes"
	"encoding/binary"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"

	_ "golang.org/x/image/tiff"
)

// The caller has already matched the file signature for ext.
func rasterMetadata(ext string, data []byte) (width, height int, animated bool) {
	switch ext {
	case ".webp":
		return webPMetadata(data)
	case ".bmp":
		width, height = bmpDimensions(data)
	case ".ico", ".cur":
		width, height = icoDimensions(data)
	default:
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err == nil && cfg.Width > 0 && cfg.Height > 0 {
			width, height = cfg.Width, cfg.Height
		}
	}
	switch ext {
	case ".gif":
		animated = gifAnimated(data)
	case ".png", ".apng":
		animated = pngAnimated(data)
	}
	return width, height, animated
}

func webPMetadata(data []byte) (int, int, bool) {
	if len(data) < 20 {
		return 0, 0, false
	}
	end := 8 + uint64(binary.LittleEndian.Uint32(data[4:8]))
	if end > uint64(len(data)) || end%2 != 0 {
		return 0, 0, false
	}
	for offset := uint64(12); offset+8 <= end; {
		kind := string(data[offset : offset+4])
		size := uint64(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		start := offset + 8
		next := start + size + size%2
		if next > end || (size%2 != 0 && data[next-1] != 0) {
			return 0, 0, false
		}
		switch kind {
		case "VP8 ", "VP8L", "VP8X":
			return webPChunkMetadata(kind, data[start:start+size])
		}
		offset = next
	}
	return 0, 0, false
}

func webPChunkMetadata(kind string, chunk []byte) (int, int, bool) {
	switch kind {
	case "VP8 ":
		if len(chunk) < 10 || chunk[0]&1 != 0 || string(chunk[3:6]) != "\x9d\x01\x2a" {
			return 0, 0, false
		}
		width := int(binary.LittleEndian.Uint16(chunk[6:8]) & 0x3fff)
		height := int(binary.LittleEndian.Uint16(chunk[8:10]) & 0x3fff)
		if width > 0 && height > 0 {
			return width, height, false
		}
	case "VP8L":
		if len(chunk) < 5 || chunk[0] != 0x2f || chunk[4]>>5 != 0 {
			return 0, 0, false
		}
		packed := binary.LittleEndian.Uint32(chunk[1:5])
		return int(packed&0x3fff) + 1, int((packed>>14)&0x3fff) + 1, false
	case "VP8X":
		if len(chunk) < 10 {
			return 0, 0, false
		}
		width := int(binary.LittleEndian.Uint32(chunk[3:7])>>8) + 1
		height := int(binary.LittleEndian.Uint32(chunk[6:10])>>8) + 1
		if uint64(width)*uint64(height) <= math.MaxUint32 {
			return width, height, chunk[0]&(1<<1) != 0
		}
	}
	return 0, 0, false
}

func bmpDimensions(data []byte) (int, int) {
	const fileHeaderSize = 14
	const infoHeaderSize = 40
	if len(data) < fileHeaderSize+infoHeaderSize {
		return 0, 0
	}
	dib := data[fileHeaderSize:]
	size := binary.LittleEndian.Uint32(dib[:4])
	if size < infoHeaderSize || uint64(size) > uint64(len(dib)) {
		return 0, 0
	}
	width := int32(binary.LittleEndian.Uint32(dib[4:8]))
	height := int64(int32(binary.LittleEndian.Uint32(dib[8:12])))
	if height < 0 {
		height = -height
	}
	if width <= 0 || height == 0 || height > math.MaxInt {
		return 0, 0
	}
	return int(width), int(height)
}

func icoDimensions(data []byte) (int, int) {
	const headerSize = 6
	const entrySize = 16
	if len(data) < headerSize+entrySize {
		return 0, 0
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if count == 0 || count > (len(data)-headerSize)/entrySize {
		return 0, 0
	}
	width, height := int(data[6]), int(data[7])
	if width == 0 {
		width = 256
	}
	if height == 0 {
		height = 256
	}
	return width, height
}
