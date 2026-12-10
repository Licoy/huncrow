package document

// LineBreaks identifies the line separators a text document uses on disk.
type LineBreaks uint8

const (
	BreaksNone  LineBreaks = iota // No line separators.
	BreaksLF                      // Only LF.
	BreaksCRLF                    // Only CRLF.
	BreaksMixed                   // Both LF and CRLF.
)

func lineBreaks(crlf, lf int) LineBreaks {
	switch {
	case crlf > 0 && lf > 0:
		return BreaksMixed
	case crlf > 0:
		return BreaksCRLF
	case lf > 0:
		return BreaksLF
	}
	return BreaksNone
}

// Breaks returns the line separators a save with e writes in text that has
// any.
func (e EOL) Breaks() LineBreaks {
	if e == CRLF {
		return BreaksCRLF
	}
	return BreaksLF
}

// TextFormat is how a text document is stored: its encoding, which tells
// its byte-order mark too, and its line separators.
type TextFormat struct {
	Encoding Encoding
	Breaks   LineBreaks
}

// Format returns how d is stored, and false if d is not text or its text
// has substitutions for undecodable bytes, which the bytes cannot be told
// from. An empty encoding reads as UTF-8.
func (d *Doc) Format() (TextFormat, bool) {
	if d == nil || d.Kind != Text || d.Lossy {
		return TextFormat{}, false
	}
	enc := d.Encoding
	if enc == "" {
		enc = UTF8
	}
	return TextFormat{Encoding: enc, Breaks: d.Breaks}, true
}

// FormatChange tells how two versions of a text document with the same text
// are stored differently.
type FormatChange struct {
	Old, New TextFormat
	// EOL tells that the line separators differ; Encoding, that the
	// encoding or byte-order mark does.
	EOL, Encoding bool
}

// Changed reports whether the formats differ.
func (c FormatChange) Changed() bool { return c.EOL || c.Encoding }

// CompareFormats compares the formats of two versions whose decoded text is
// the same. bytesDiffer tells that their bytes are known to differ, which
// with the same encoding leaves only the line separators to differ, as
// between two texts both with mixed separators.
func CompareFormats(old, new TextFormat, bytesDiffer bool) FormatChange {
	enc := old.Encoding
	if enc == "" {
		enc = UTF8
	}
	next := new.Encoding
	if next == "" {
		next = UTF8
	}
	change := FormatChange{Old: old, New: new, Encoding: enc != next}
	change.EOL = old.Breaks != new.Breaks || bytesDiffer && !change.Encoding
	return change
}
