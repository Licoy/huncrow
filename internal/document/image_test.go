package document

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
)

type imageFixture struct {
	name          string
	raw           string
	width, height int
}

func TestLoadStandardRasterMetadata(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 23, 17))
	encodeJPEG := func(w io.Writer, img image.Image) error { return jpeg.Encode(w, img, nil) }
	for _, tt := range []struct {
		name   string
		encode func(io.Writer, image.Image) error
	}{
		{"valid.PNG", png.Encode},
		{"valid.apng", png.Encode},
		{"valid.jpeg", encodeJPEG},
		{"valid.jfif", encodeJPEG},
		{"valid.pjpeg", encodeJPEG},
		{"valid.pjp", encodeJPEG},
		{"valid.GIF", func(w io.Writer, img image.Image) error { return gif.Encode(w, img, nil) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var data bytes.Buffer
			if err := tt.encode(&data, img); err != nil {
				t.Fatal(err)
			}
			loadImageFixture(t, imageFixture{tt.name, data.String(), 23, 17})
		})
	}
	for _, tt := range []imageFixture{
		{"short.png", "\x89PNG\r\n\x1a\n", 0, 0},
		{"short.jpg", "\xff\xd8\xff", 0, 0},
		{"short.gif", "GIF89a", 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) { loadImageFixture(t, tt) })
	}
}

func TestLoadTIFFAndCURMetadata(t *testing.T) {
	littleEndian := tiffFixture(binary.LittleEndian, "II*\x00")
	cursor := "\x00\x00\x02\x00\x01\x00\x18\x00" + strings.Repeat("\x00", 14)
	for _, fixture := range []imageFixture{
		{"little-endian.tif", littleEndian, 23, 17},
		{"big-endian.TIFF", tiffFixture(binary.BigEndian, "MM\x00*"), 23, 17},
		{"truncated.tiff", littleEndian[:20], 0, 0},
		{"single-entry.cur", cursor, 24, 256},
		{"truncated.cur", cursor[:len(cursor)-1], 0, 0},
	} {
		t.Run(fixture.name, func(t *testing.T) { loadImageFixture(t, fixture) })
	}
}

func TestLoadRejectsMismatchedNewImageSignatures(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"wrong.apng", "GIF89a\x00"},
		{"wrong.jfif", "\xff\xd8\x00"},
		{"wrong.pjpeg", "\xff\xd8\x00"},
		{"wrong.pjp", "\xff\xd8\x00"},
		{"wrong.tif", "II*\x01"},
		{"wrong.tiff", "MM\x01*"},
		{"icon.cur", "\x00\x00\x01\x00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFixture(t, tc.name, tc.raw)
			doc, err := Load(path, LoadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if doc.Kind == Image {
				t.Errorf("Load accepted invalid %s signature", tc.name)
			}
			assertDecodeMatchesLoad(t, path, tc.raw, LoadOptions{}, doc)
		})
	}
}

func TestLoadWebPMetadata(t *testing.T) {
	const lossyKey = "\x10\x00\x00\x9d\x01\x2a\x2c\xc1\x11\x40"
	const width, height = 301, 427
	lossless := binary.LittleEndian.AppendUint32([]byte{0x2f}, (width-1)|((height-1)<<14)|(1<<28))
	const extendedCanvas = "\xc0\x01\x02\x03\x03\x02\x01\x04\x01\x00"
	validLossless := webPFixture("VP8L", string(lossless))
	validExtended := webPFixture("VP8X", extendedCanvas)
	prefixed := []byte(webPFixture("JUNK", "a") + validExtended[12:])
	binary.LittleEndian.PutUint32(prefixed[4:8], uint32(len(prefixed)-8))
	for _, tt := range []imageFixture{
		{"lossy.webp", webPFixture("VP8 ", lossyKey), 300, 17},
		{"lossless.webp", validLossless, width, height},
		{"extended.webp", validExtended, 0x10204, 0x105},
		{"prefixed.webp", string(prefixed), 0x10204, 0x105},
		{"truncated-riff.webp", validLossless[:len(validLossless)-1], 0, 0},
		{"bad-riff-size.webp", "RIFF\x04\x00\x00\x00" + validExtended[8:], 0, 0},
		{"bad-chunk-size.webp", validExtended[:16] + "\xff\xff\xff\xff" + validExtended[20:], 0, 0},
		{"bad-chunk-padding.webp", validLossless[:len(validLossless)-1] + "\x01", 0, 0},
		{"bad-vp8-key-code.webp", webPFixture("VP8 ", lossyKey[:3]+"XXX"+lossyKey[6:]), 0, 0},
		{"bad-vp8-frame-type.webp", webPFixture("VP8 ", "\x11"+lossyKey[1:]), 0, 0},
		{"bad-vp8l-version.webp", webPFixture("VP8L", string(lossless[:4])+string(lossless[4]|0x20)), 0, 0},
		{"bad-vp8l-signature.webp", webPFixture("VP8L", "\x00"+string(lossless[1:])), 0, 0},
		{"short-vp8x.webp", webPFixture("VP8X", extendedCanvas[:9]), 0, 0},
		{"oversize-vp8x.webp", webPFixture("VP8X", "\x00\x00\x00\x00\xff\xff\xff\xff\xff\xff"), 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) { assertImageAnimation(t, tt, false) })
	}
}

func TestLoadBMPAndICOMetadata(t *testing.T) {
	icon := make([]byte, 6+2*16)
	copy(icon, "\x00\x00\x01\x00\x02\x00\x00\x20")
	copy(icon[22:], "\x40\x00")
	minHeightWidth, minHeight := 0, 0
	if strconv.IntSize == 64 {
		absMin := int64(1) << 31
		minHeightWidth, minHeight = 70000, int(absMin)
	}
	for _, tt := range []imageFixture{
		{"bottom-up.bmp", bmpFixture(70000, 42), 70000, 42},
		{"top-down.bmp", bmpFixture(70000, -42), 70000, 42},
		{"min-height.bmp", bmpFixture(70000, math.MinInt32), minHeightWidth, minHeight},
		{"short.bmp", bmpFixture(70000, 42)[:26], 0, 0},
		{"invalid-width.bmp", bmpFixture(-1, 42), 0, 0},
		{"invalid-dib-size.bmp", bmpFixture(70000, 42)[:14] + "\x0c\x00\x00\x00" + bmpFixture(70000, 42)[18:], 0, 0},
		{"first-frame.ico", string(icon), 256, 32},
		{"zero-height.ico", string(icon[:4]) + "\x01\x00" + string(icon[22:]), 64, 256},
		{"short.ico", string(icon[:21]), 0, 0},
		{"incomplete-directory.ico", string(icon[:22]), 0, 0},
		{"empty-directory.ico", string(icon[:4]) + "\x00\x00" + string(icon[6:]), 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) { loadImageFixture(t, tt) })
	}
}

func TestLoadSVGAsText(t *testing.T) {
	const text = "<?xml version=\"1.0\" encoding=\"UTF-16\"?>\r\n<svg height=\"23\" width=\"12\"><title>測試</title></svg>\r\n"
	data := []byte{0xff, 0xfe}
	for _, unit := range utf16.Encode([]rune(text)) {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}
	path := writeFixture(t, "utf16.svg", string(data))
	doc, err := Load(path, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != Text || doc.Data != nil || doc.Width != 0 || doc.Height != 0 {
		t.Errorf("Load = kind %v, data %d bytes, size %dx%d, want text", doc.Kind, len(doc.Data), doc.Width, doc.Height)
	}
	want := strings.ReplaceAll(text, "\r\n", "\n")
	if doc.Text != want || doc.Encoding != UTF16LE || doc.EOL != CRLF {
		t.Errorf("Load = (%q, %q, %q), want (%q, %q, %q)", doc.Text, doc.Encoding, doc.EOL, want, UTF16LE, CRLF)
	}
}

func TestLoadImageDataSizeLimit(t *testing.T) {
	raw := bmpFixture(12, 23)
	path := writeFixture(t, "limited.bmp", raw)
	doc, err := Load(path, LoadOptions{MaxSize: int64(len(raw)) - 1})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != TooLarge || doc.Data != nil || doc.Width != 0 || doc.Height != 0 || !doc.ReadOnly {
		t.Errorf("Load over MaxSize = %+v", doc)
	}
	doc, err = Load(path, LoadOptions{MaxSize: int64(len(raw)), ReadOnlyOver: 1})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != Image || string(doc.Data) != raw || doc.Width != 12 || doc.Height != 23 || !doc.ReadOnly {
		t.Errorf("Load at MaxSize = %+v", doc)
	}
}

func TestDecodeOwnsImageData(t *testing.T) {
	raw := bmpFixture(12, 23)
	data := []byte(raw)
	doc, err := Decode("icon.bmp", data, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != raw || string(doc.Data) != raw {
		t.Fatalf("Decode left input %q and retained %q, want %q", data, doc.Data, raw)
	}
	data[0] = '!'
	if string(doc.Data) != raw {
		t.Errorf("changing input changed decoded image bytes to %q", doc.Data)
	}
	doc.Data[1] = '!'
	if string(data[1:]) != raw[1:] {
		t.Errorf("changing decoded image bytes changed input to %q", data)
	}
}

func loadImageFixture(t *testing.T, fixture imageFixture) *Doc {
	t.Helper()
	path := writeFixture(t, fixture.name, fixture.raw)
	doc, err := Load(path, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != Image || doc.Width != fixture.width || doc.Height != fixture.height {
		t.Errorf("Load = kind %v, size %dx%d, want image %dx%d", doc.Kind, doc.Width, doc.Height, fixture.width, fixture.height)
	}
	if doc.Data == nil || string(doc.Data) != fixture.raw {
		t.Errorf("Load returned different image bytes for %s", fixture.name)
	}
	assertDecodeMatchesLoad(t, path, fixture.raw, LoadOptions{}, doc)
	return doc
}

func webPFixture(kind, payload string) string {
	padding := len(payload) % 2
	data := binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(12+len(payload)+padding))
	data = append(data, "WEBP"+kind...)
	data = binary.LittleEndian.AppendUint32(data, uint32(len(payload)))
	data = append(data, payload...)
	if padding != 0 {
		data = append(data, 0)
	}
	return string(data)
}

func bmpFixture(width, height int32) string {
	data := make([]byte, 54)
	copy(data, "BM")
	binary.LittleEndian.PutUint32(data[2:6], uint32(len(data)))
	binary.LittleEndian.PutUint32(data[10:14], 54)
	binary.LittleEndian.PutUint32(data[14:18], 40)
	binary.LittleEndian.PutUint32(data[18:22], uint32(width))
	binary.LittleEndian.PutUint32(data[22:26], uint32(height))
	binary.LittleEndian.PutUint16(data[26:28], 1)
	binary.LittleEndian.PutUint16(data[28:30], 32)
	return string(data)
}

func tiffFixture(order binary.AppendByteOrder, header string) string {
	data := order.AppendUint32([]byte(header), 8) // First IFD offset.
	data = order.AppendUint16(data, 2)            // Number of IFD entries.
	for i, dimension := range []uint32{23, 17} {
		data = order.AppendUint16(data, uint16(256+i)) // ImageWidth, ImageLength.
		data = order.AppendUint16(data, 4)             // LONG.
		data = order.AppendUint32(data, 1)             // Value count.
		data = order.AppendUint32(data, dimension)
	}
	return string(order.AppendUint32(data, 0)) // No next IFD.
}
