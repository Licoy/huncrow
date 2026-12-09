package document

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckSVG(t *testing.T) {
	deep := func(n int) string {
		return "<svg>" + strings.Repeat("<g>", n-1) + strings.Repeat("</g>", n-1) + "</svg>"
	}
	many := func(n int) string { return "<svg>" + strings.Repeat("<rect/>", n-1) + "</svg>" }
	styles := func(n int) string { return "<svg><style>" + strings.Repeat("rect{fill:red}", n) + "</style></svg>" }
	for _, tt := range []struct {
		name string
		src  string
		want error
	}{
		{"simple", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle r="10"/></svg>`, nil},
		{"latin1 declaration", "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><svg><title>caf\xe9</title></svg>", nil},
		{"other declaration read as UTF-8", `<?xml version="1.0" encoding="UTF-16"?><svg><title>測試</title></svg>`, nil},
		{"depth at limit", deep(SVGMaxDepth), nil},
		{"depth over limit", deep(SVGMaxDepth + 1), ErrSVGTooComplex},
		{"elements at limit", many(SVGMaxElements), nil},
		{"elements over limit", many(SVGMaxElements + 1), ErrSVGTooComplex},
		{"style blocks at limit", styles(SVGMaxStyleBlocks), nil},
		{"style blocks over limit", styles(SVGMaxStyleBlocks + 1), ErrSVGTooComplex},
		{"braces outside style", "<svg><text>" + strings.Repeat("{", SVGMaxStyleBlocks+1) + "</text></svg>", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := CheckSVG([]byte(tt.src)); !errors.Is(err, tt.want) {
				t.Errorf("CheckSVG = %v, want %v", err, tt.want)
			}
		})
	}
	for _, src := range []string{`<svg><rect`, `<svg></g>`} {
		if err := CheckSVG([]byte(src)); err == nil || errors.Is(err, ErrSVGTooComplex) {
			t.Errorf("CheckSVG(%q) = %v, want an XML error", src, err)
		}
	}
}
