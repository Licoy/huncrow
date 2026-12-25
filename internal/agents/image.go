package agents

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	_ "image/gif"  // DecodeConfig
	_ "image/jpeg" // DecodeConfig
	_ "image/png"  // DecodeConfig
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/acp"
)

// MaxImageBytes is the size of the largest image a prompt carries.
const MaxImageBytes = 10 << 20

var (
	// ErrImageTooLarge indicates an image over MaxImageBytes.
	ErrImageTooLarge = errors.New("agents: image is too large")
	// ErrImageFormat indicates data that is not a PNG, JPEG, GIF or WebP image.
	ErrImageFormat = errors.New("agents: unsupported image format")
	// ErrImageUnsupported indicates an image for an agent that takes none.
	ErrImageUnsupported = errors.New("agents: agent does not accept images")
)

var imageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// Image is a picture attached to a prompt. It must not be modified.
type Image struct {
	Name          string // Base name of the file, empty for a pasted image.
	MimeType      string
	Data          []byte
	Width, Height int // Zero when unknown, as for WebP.
}

// NewImage checks that data is an image agents accept.
func NewImage(name string, data []byte) (*Image, error) {
	if len(data) > MaxImageBytes {
		return nil, ErrImageTooLarge
	}
	img := &Image{Name: name, MimeType: http.DetectContentType(data), Data: data}
	if !slices.Contains(imageTypes, img.MimeType) {
		return nil, ErrImageFormat
	}
	if config, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		img.Width, img.Height = config.Width, config.Height
	}
	return img, nil
}

// ReadImage reads the local image at path, telling by its extension first
// whether it is worth opening.
func ReadImage(path string) (*Image, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
	default:
		return nil, ErrImageFormat
	}
	if info, err := os.Stat(path); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, ErrImageFormat
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxImageBytes+1))
	if err != nil {
		return nil, err
	}
	return NewImage(filepath.Base(path), data)
}

// imageBlock sends the picture itself to an agent that takes images, and
// links its file for one that does not.
func imageBlock(ref Ref, supported bool) (acp.ContentBlock, error) {
	switch {
	case supported && ref.Image != nil:
		block := acp.ContentBlock{
			Type: "image", MimeType: ref.Image.MimeType, Data: base64.StdEncoding.EncodeToString(ref.Image.Data),
		}
		if ref.Path != "" {
			block.URI = acp.ResourceLinkBlock(ref.Path).URI
		}
		return block, nil
	case ref.Path != "":
		return acp.ResourceLinkBlock(ref.Path), nil
	default:
		return acp.ContentBlock{}, ErrImageUnsupported
	}
}
