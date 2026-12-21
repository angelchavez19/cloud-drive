package thumbnail

import (
	"archive/zip"
	"bytes"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Kind identifies the thumbnail-eligible file category.
type Kind string

const (
	KindNone       Kind = ""
	KindImage      Kind = "image"
	KindPDF        Kind = "pdf"
	KindWord       Kind = "word"
	KindExcel      Kind = "excel"
	KindPowerPoint Kind = "powerpoint"
	KindText       Kind = "text"
)

var allowedExtensions = map[string]Kind{
	// Images
	".jpg":  KindImage,
	".jpeg": KindImage,
	".png":  KindImage,
	".gif":  KindImage,

	// Documents
	".pdf":  KindPDF,
	".docx": KindWord,
	".xlsx": KindExcel,
	".pptx": KindPowerPoint,

	// Plain text, structured data, and source code
	".txt":  KindText,
	".md":   KindText,
	".csv":  KindText,
	".json": KindText,
	".yaml": KindText,
	".yml":  KindText,
	".xml":  KindText,
	".html": KindText,
	".css":  KindText,
	".js":   KindText,
	".jsx":  KindText,
	".ts":   KindText,
	".tsx":  KindText,
	".go":   KindText,
	".py":   KindText,
	".sql":  KindText,
	".log":  KindText,
	".sh":   KindText,
}

var allowedMIMEs = map[string]Kind{
	"image/jpeg": KindImage,
	"image/png":  KindImage,
	"image/gif":  KindImage,

	"application/pdf": KindPDF,

	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   KindWord,
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         KindExcel,
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": KindPowerPoint,

	"text/plain":             KindText,
	"text/markdown":          KindText,
	"text/csv":               KindText,
	"text/html":              KindText,
	"text/css":               KindText,
	"text/xml":               KindText,
	"application/json":       KindText,
	"application/xml":        KindText,
	"application/javascript": KindText,
	"text/javascript":        KindText,
}

// IsEligibleHint performs a fast pre-download allowlist check combining normalized
// MIME type and file extension. Unsupported formats (executables, archives, video,
// unknown binaries) return KindNone so the worker avoids unnecessary S3 GET calls.
func IsEligibleHint(mimeType, fileName string) Kind {
	mt := normalizeMIME(mimeType)
	if mt != "" && mt != "application/octet-stream" {
		if k, ok := allowedMIMEs[mt]; ok {
			return k
		}
		if strings.HasPrefix(mt, "text/") {
			return KindText
		}
	}

	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(fileName)))
	if k, ok := allowedExtensions[ext]; ok {
		return k
	}
	return KindNone
}

// DetectContent performs authoritative magic-byte and container inspection on the
// downloaded bytes. Spoofed extensions (e.g. a binary renamed to .jpg or .docx)
// return KindNone.
func DetectContent(data []byte, mimeHint, fileName string) Kind {
	if len(data) == 0 {
		return KindNone
	}

	// 1. Magic-byte detection for supported raster images
	if isJPEG(data) || isPNG(data) || isGIF(data) {
		return KindImage
	}

	// 2. Magic-byte detection for PDF (%PDF-)
	if len(data) >= 5 && bytes.Equal(data[:5], []byte("%PDF-")) {
		return KindPDF
	}

	// 3. OOXML container inspection (PK\x03\x04 ZIP + required Office XML manifest).
	// Generic .zip archives without Office manifests return KindNone.
	if len(data) >= 4 && bytes.Equal(data[:4], []byte{'P', 'K', 0x03, 0x04}) {
		return detectOOXMLKind(data)
	}

	// 4. Text/code formats require both an eligible text hint and valid non-binary UTF-8.
	if IsEligibleHint(mimeHint, fileName) == KindText && isSafeUTF8Text(data) {
		return KindText
	}

	return KindNone
}

func normalizeMIME(raw string) string {
	mt := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.IndexByte(mt, ';'); idx >= 0 {
		mt = strings.TrimSpace(mt[:idx])
	}
	return mt
}

func isJPEG(data []byte) bool {
	return len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF
}

func isPNG(data []byte) bool {
	return len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
}

func isGIF(data []byte) bool {
	return len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a")))
}

func detectOOXMLKind(data []byte) Kind {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return KindNone
	}
	for _, f := range zr.File {
		switch f.Name {
		case "word/document.xml":
			return KindWord
		case "xl/workbook.xml":
			return KindExcel
		case "ppt/presentation.xml":
			return KindPowerPoint
		}
	}
	return KindNone
}

func isSafeUTF8Text(data []byte) bool {
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	// Trim trailing partial UTF-8 rune caused by fixed sample slicing.
	for len(sample) > 0 && !utf8.Valid(sample) && len(sample) > len(data)-4 {
		sample = sample[:len(sample)-1]
	}
	if bytes.IndexByte(sample, 0x00) >= 0 {
		return false
	}
	return utf8.Valid(sample)
}
