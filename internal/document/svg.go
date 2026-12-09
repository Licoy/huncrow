package document

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

// Limits of CheckSVG on the SVGs a preview draws. MyGo v0.10.0 only
// resolves in-document references, but nested drawing groups can each need
// a layer as large as the picture, and every rule of a style sheet applies
// to every element.
const (
	SVGMaxDepth       = 32
	SVGMaxElements    = 8192
	SVGMaxStyleBlocks = 512
)

// ErrSVGTooComplex reports an SVG over the limits of CheckSVG.
var ErrSVGTooComplex = errors.New("document: SVG too complex to preview")

// CheckSVG reports whether an SVG is simple enough to preview: at most 32
// elements deep, 8192 elements, and 512 rule blocks in its style elements.
// It returns ErrSVGTooComplex when it is over a limit, or the XML error of
// a document in error.
func CheckSVG(data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.CharsetReader = svgCharset
	depth, elements, styleDepth, blocks := 0, 0, 0, 0
	for {
		token, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch node := token.(type) {
		case xml.StartElement:
			depth++
			elements++
			if depth > SVGMaxDepth || elements > SVGMaxElements {
				return ErrSVGTooComplex
			}
			if styleDepth == 0 && node.Name.Local == "style" {
				styleDepth = depth
			}
		case xml.EndElement:
			if styleDepth == depth {
				styleDepth = 0
			}
			depth--
		case xml.CharData:
			if styleDepth > 0 {
				blocks += bytes.Count(node, []byte("{"))
				if blocks > SVGMaxStyleBlocks {
					return ErrSVGTooComplex
				}
			}
		}
	}
}

func svgCharset(label string, r io.Reader) (io.Reader, error) {
	// Match MyGo v0.10.0's handling of legacy SVG XML declarations. Other
	// labels are read as UTF-8, as text an editor already decoded is.
	switch strings.ToLower(label) {
	case "iso-8859-1", "latin1", "latin-1", "windows-1252", "cp1252":
		return charmap.ISO8859_1.NewDecoder().Reader(r), nil
	default:
		return r, nil
	}
}
