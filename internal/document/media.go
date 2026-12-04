package document

import (
	"bytes"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

const mediaHeaderSize = 12 // RIFF and its format identifier.

func mediaFormat(path string) (Kind, func([]byte) bool) {
	return mediaFormatWithStyle(path, fsutil.LocalStyle())
}

func mediaFormatWithStyle(path string, style fsutil.PathStyle) (Kind, func([]byte) bool) {
	switch strings.ToLower(style.Ext(path)) {
	case ".mp4", ".m4v", ".3gp":
		return Video, hasFTYP
	case ".mov":
		return Video, hasMOV
	case ".webm", ".mkv":
		return Video, func(data []byte) bool { return bytes.HasPrefix(data, []byte("\x1a\x45\xdf\xa3")) }
	case ".avi":
		return Video, func(data []byte) bool { return hasRIFFType(data, "AVI ") }
	case ".ogv":
		return Video, hasOgg
	case ".mp3":
		return Audio, func(data []byte) bool {
			return hasID3(data) || len(data) >= 2 && data[0] == 0xff && data[1]&0xe0 == 0xe0
		}
	case ".wav":
		return Audio, func(data []byte) bool { return hasRIFFType(data, "WAVE") }
	case ".ogg", ".oga":
		return Audio, hasOgg
	case ".flac":
		return Audio, func(data []byte) bool { return bytes.HasPrefix(data, []byte("fLaC")) || hasID3(data) }
	case ".m4a", ".m4b":
		return Audio, hasFTYP
	case ".aac":
		return Audio, func(data []byte) bool {
			return hasID3(data) || len(data) >= 2 && data[0] == 0xff && data[1]&0xf6 == 0xf0
		}
	default:
		return Text, nil
	}
}

func hasFTYP(data []byte) bool {
	return len(data) >= 8 && string(data[4:8]) == "ftyp"
}

func hasMOV(data []byte) bool {
	if len(data) < 8 {
		return false
	}
	switch string(data[4:8]) {
	case "ftyp", "moov", "mdat", "wide", "free", "skip":
		return true
	default:
		return false
	}
}

func hasRIFFType(data []byte, format string) bool {
	return len(data) >= mediaHeaderSize && string(data[:4]) == "RIFF" && string(data[8:12]) == format
}

func hasOgg(data []byte) bool {
	return bytes.HasPrefix(data, []byte("OggS"))
}

func hasID3(data []byte) bool {
	return bytes.HasPrefix(data, []byte("ID3"))
}
