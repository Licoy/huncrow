package agents

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
)

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReadImage(t *testing.T) {
	dir, data := t.TempDir(), testPNG(t, 4, 3)
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	img, err := ReadImage(write("shot.PNG", data))
	if err != nil || img.Name != "shot.PNG" || img.MimeType != "image/png" || img.Width != 4 || img.Height != 3 || !bytes.Equal(img.Data, data) {
		t.Fatalf("image = %+v, %v", img, err)
	}
	if img, err := ReadImage(write("photo.webp", []byte("RIFF\x10\x00\x00\x00WEBPVP8 "))); err != nil || img.MimeType != "image/webp" || img.Width != 0 {
		t.Fatalf("webp = %+v, %v", img, err)
	}
	folder := filepath.Join(dir, "folder.png")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]error{
		write("text.png", []byte("not a picture")):                      ErrImageFormat,
		write("picture.txt", data):                                      ErrImageFormat,
		write("huge.png", append(data, make([]byte, MaxImageBytes)...)): ErrImageTooLarge,
		folder:                           ErrImageFormat,
		filepath.Join(dir, "absent.png"): os.ErrNotExist,
	} {
		if _, err := ReadImage(path); !errors.Is(err, want) {
			t.Errorf("ReadImage(%s) error = %v, want %v", filepath.Base(path), err, want)
		}
	}
}

func TestBlocksImages(t *testing.T) {
	img, err := NewImage("", testPNG(t, 2, 2))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "shot.png")
	pasted, file := Ref{Kind: RefImage, Image: img}, Ref{Kind: RefImage, Path: path, Image: img}
	caps := acp.PromptCapabilities{Image: true}

	blocks, err := Blocks([]Ref{pasted, file}, caps, nil)
	if err != nil || len(blocks) != 2 {
		t.Fatalf("blocks = %+v, %v", blocks, err)
	}
	for i, uri := range []string{"", acp.ResourceLinkBlock(path).URI} {
		data, err := base64.StdEncoding.DecodeString(blocks[i].Data)
		if err != nil || blocks[i].Type != "image" || blocks[i].MimeType != "image/png" || blocks[i].URI != uri || !bytes.Equal(data, img.Data) {
			t.Errorf("block %d = %+v, %v", i, blocks[i], err)
		}
	}

	// An agent without images gets a link to a file, but a pasted image fails.
	blocks, err = Blocks([]Ref{file}, acp.PromptCapabilities{}, nil)
	if err != nil || len(blocks) != 1 || blocks[0].Type != "resource_link" {
		t.Fatalf("linked image = %+v, %v", blocks, err)
	}
	if _, err := Blocks([]Ref{pasted}, acp.PromptCapabilities{}, nil); !errors.Is(err, ErrImageUnsupported) {
		t.Fatalf("pasted image error = %v, want ErrImageUnsupported", err)
	}
}
