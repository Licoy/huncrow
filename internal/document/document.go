// Package document decodes documents and loads, saves, and checks local files.
package document

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/fsutil"
)

const (
	defaultMaxSize      = 256 << 20
	defaultReadOnlyOver = 20 << 20
)

// Kind identifies the document's content.
type Kind uint8

const (
	Text Kind = iota
	Binary
	Image
	TooLarge
	Video
	Audio
)

// Encoding identifies the character encoding of a text document.
type Encoding string

const (
	UTF8     Encoding = "utf-8"
	UTF8BOM  Encoding = "utf-8-bom"
	UTF16LE  Encoding = "utf-16le"
	UTF16BE  Encoding = "utf-16be"
	GBK      Encoding = "gbk"
	GB18030  Encoding = "gb18030"
	Big5     Encoding = "big5"
	ShiftJIS Encoding = "shift_jis"
	Latin1   Encoding = "latin1"
)

// EOL identifies the line ending used on disk.
type EOL string

const (
	LF   EOL = "lf"
	CRLF EOL = "crlf"
)

// Indent describes the dominant indentation. Size zero means unknown.
type Indent struct {
	Tabs bool
	Size int
}

// Doc holds a loaded document. A Doc may only be mutated from one goroutine.
type Doc struct {
	Path     string
	Kind     Kind
	Text     string // LF-normalized for text documents.
	Data     []byte // Original bytes for images, nil for other kinds.
	Width    int    // Image width in pixels, zero if unknown.
	Height   int    // Image height in pixels, zero if unknown.
	Animated bool   // The image has multiple frames or declares animation.
	Encoding Encoding
	EOL      EOL
	Breaks   LineBreaks // The line separators on disk; saves use EOL.
	Indent   Indent
	ReadOnly bool
	Lossy    bool // Text contains substitutions for undecodable bytes.
	Stamp    Stamp
}

// LoadOptions controls text decoding and size limits for documents.
type LoadOptions struct {
	Context      context.Context // Optional cancellation context for workspace-scoped loads.
	Encoding     Encoding        // Empty to detect the encoding automatically.
	Fallback     Encoding        // Used if there is no BOM and the bytes are invalid UTF-8.
	MaxSize      int64           // Zero uses the 256 MiB default. Recognized disk media bypass this limit.
	ReadOnlyOver int64           // Zero uses the 20 MiB default.
	// TextOnly lets File.Load in a local workspace stop at the leading bytes
	// of a file that is not text, which then loads as Binary with no content
	// and no Sum. Other loads read the file whole and ignore it.
	TextOnly bool
	scan     *textScan
}

type textScan struct {
	mayMatchUTF8 func([]byte) bool
}

var (
	ErrConflict    = errors.New("document: file changed on disk")
	ErrUnsupported = errors.New("document: unsupported encoding")
	ErrNotText     = errors.New("document: not a text file")
	ErrReadOnly    = errors.New("document: read-only file")
	ErrLossy       = errors.New("document: reopen with an encoding that decodes the original bytes")
)

// Load identifies a regular file and decodes text when present.
// Recognized audio and video are read-only and carry no content bytes.
func Load(path string, o LoadOptions) (*Doc, error) {
	return loadFile(path, o, func(limit int64) (*os.File, fs.FileInfo, error) { return openDocument(path, limit) },
		func(mode fs.FileMode) (bool, error) { return readOnlyFile(path, mode) })
}

func loadFile(path string, o LoadOptions, open func(int64) (*os.File, fs.FileInfo, error), readOnlyCheck func(fs.FileMode) (bool, error)) (*Doc, error) {
	o, err := normalizeLoadOptions(o)
	if err != nil {
		return nil, err
	}
	data, info, kind, err := readDocument(path, o.MaxSize, open)
	if err != nil {
		return nil, err
	}
	stamp := metadataStamp(info)
	if kind == Video || kind == Audio {
		return &Doc{Path: path, Kind: kind, ReadOnly: true, Stamp: stamp}, nil
	}
	size := int64(len(data))
	if stamp.Size > o.MaxSize || size > o.MaxSize {
		return &Doc{Path: path, Kind: TooLarge, ReadOnly: true, Stamp: stamp}, nil
	}
	stamp.Size = size
	stamp.Sum = sha256.Sum256(data)
	readOnly := size > o.ReadOnlyOver
	if !readOnly {
		readOnly, err = readOnlyCheck(info.Mode())
		if err != nil {
			return nil, err
		}
	}
	doc, err := decodeDocument(path, data, o)
	if err != nil {
		return nil, err
	}
	stamp.lossy = doc.Lossy
	doc.Path, doc.Stamp, doc.ReadOnly = path, stamp, readOnly
	return doc, nil
}

// Decode identifies and decodes an in-memory document using the extension in name.
// Path and Stamp are zero values. Images retain an independent copy of data.
// Recognized audio and video have kind Binary.
func Decode(name string, data []byte, o LoadOptions) (*Doc, error) {
	o, err := normalizeLoadOptions(o)
	if err != nil {
		return nil, err
	}
	size := int64(len(data))
	if size > o.MaxSize {
		return &Doc{Kind: TooLarge, ReadOnly: true}, nil
	}
	if _, matches := mediaFormat(name); matches != nil && matches(data) {
		return &Doc{Kind: Binary, ReadOnly: size > o.ReadOnlyOver}, nil
	}
	doc, err := decodeDocument(name, data, o)
	if err != nil {
		return nil, err
	}
	doc.ReadOnly = size > o.ReadOnlyOver
	doc.Data = bytes.Clone(doc.Data)
	return doc, nil
}

func normalizeLoadOptions(o LoadOptions) (LoadOptions, error) {
	if o.MaxSize < 0 || o.ReadOnlyOver < 0 {
		return LoadOptions{}, fmt.Errorf("document: negative size limit (MaxSize %d, ReadOnlyOver %d)", o.MaxSize, o.ReadOnlyOver)
	}
	if o.MaxSize == 0 {
		o.MaxSize = defaultMaxSize
	}
	if o.ReadOnlyOver == 0 {
		o.ReadOnlyOver = defaultReadOnlyOver
	}
	return o, nil
}

func decodeDocument(name string, data []byte, o LoadOptions) (*Doc, error) {
	return decodeDocumentWithStyle(name, data, o, fsutil.LocalStyle())
}

func decodeDocumentWithStyle(name string, data []byte, o LoadOptions, style fsutil.PathStyle) (*Doc, error) {
	doc := &Doc{Kind: detectKindWithStyle(name, data, style)}
	ext := strings.ToLower(style.Ext(name))
	if doc.Kind == Text {
		if o.scan != nil && o.Encoding == "" {
			// A BOM or invalid UTF-8 can change the bytes interpreted as text.
			if bom, _ := detectBOM(data); bom == "" && utf8.Valid(data) {
				doc.Encoding = UTF8
				if o.scan.mayMatchUTF8 == nil || o.scan.mayMatchUTF8(data) {
					doc.Text = strings.ReplaceAll(string(data), "\r\n", "\n")
				}
				return doc, nil
			}
		}
		decoded, encoding, lossy, err := decodeText(data, o.Encoding, o.Fallback)
		if err != nil {
			return nil, err
		}
		doc.Encoding, doc.Lossy = encoding, lossy
		if o.scan != nil {
			doc.Text = strings.ReplaceAll(decoded, "\r\n", "\n")
		} else {
			doc.Text, doc.EOL, doc.Breaks = normalizeEOL(decoded)
			doc.Indent = detectIndent(doc.Text)
		}
	}
	if doc.Kind == Image {
		doc.Data = data
		doc.Width, doc.Height, doc.Animated = rasterMetadata(ext, data)
	}
	return doc, nil
}

func readDocument(path string, limit int64, open func(int64) (*os.File, fs.FileInfo, error)) (_ []byte, _ fs.FileInfo, _ Kind, err error) {
	kind, matches := mediaFormat(path)
	openLimit := limit
	if matches != nil {
		openLimit = math.MaxInt64
	}
	file, info, err := open(openLimit)
	if file == nil {
		return nil, info, Text, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if matches != nil {
		var header [mediaHeaderSize]byte
		n, err := file.ReadAt(header[:], 0)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, nil, Text, err
		}
		if matches(header[:n]) {
			return nil, info, kind, nil
		}
	}
	data, info, err := readLimited(file, info, limit)
	return data, info, Text, err
}

// openDocument skips opening files already known to exceed limit.
func openDocument(path string, limit int64) (*os.File, fs.FileInfo, error) {
	info, err := regularFileInfo(path)
	if err != nil || info.Size() > limit {
		return nil, info, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err = file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = &fs.PathError{Op: "open", Path: path, Err: ErrNotText}
	}
	if err != nil {
		return nil, nil, errors.Join(err, file.Close())
	}
	return file, info, nil
}

func readLimited(file *os.File, info fs.FileInfo, limit int64) ([]byte, fs.FileInfo, error) {
	if info.Size() > limit {
		return nil, info, nil
	}
	// Read one extra byte to detect growth past the limit after stat.
	readLimit := limit
	if limit < math.MaxInt64 {
		readLimit++
	}
	data, err := io.ReadAll(io.LimitReader(file, readLimit))
	if err == nil && int64(len(data)) > limit {
		info, err = file.Stat()
	}
	return data, info, err
}

func readOnlyFile(path string, mode fs.FileMode) (bool, error) {
	if mode.Perm()&0o222 == 0 {
		return true, nil
	}
	// Opening without create, truncate, or a write checks access without changing the bytes.
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if fsutil.WriteDenied(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, file.Close()
}
