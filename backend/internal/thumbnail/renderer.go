package thumbnail

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"regexp"
	"strings"
)

const (
	maxImageWidth   = 10000
	maxImageHeight  = 10000
	maxImagePixels  = 40_000_000 // 40 MP decompression-bomb guard
	maxThumbDim     = 400
	docThumbWidth   = 400
	docThumbHeight  = 300
	jpegQuality     = 82
	maxXMLReadBytes = 2 * 1024 * 1024
)

var (
	ErrUnsupportedFile = errors.New("file type is not eligible for thumbnail generation")
	ErrImageTooLarge   = errors.New("image dimensions exceed safe processing limits")
)

// Render generates a JPEG thumbnail for the given file bytes and detected kind.
func Render(kind Kind, data []byte, fileName string) ([]byte, error) {
	switch kind {
	case KindImage:
		return renderImageThumbnail(data)
	case KindWord:
		lines := extractDOCXLines(data)
		return renderDocumentCard("DOCX", fileName, "", lines, color.RGBA{R: 37, G: 99, B: 235, A: 255})
	case KindPDF:
		meta, lines := extractPDFSummary(data)
		return renderDocumentCard("PDF", fileName, meta, lines, color.RGBA{R: 220, G: 38, B: 38, A: 255})
	case KindExcel:
		lines := extractXLSXLines(data)
		return renderDocumentCard("XLSX", fileName, "", lines, color.RGBA{R: 5, G: 150, B: 105, A: 255})
	case KindPowerPoint:
		lines := extractPPTXLines(data)
		return renderDocumentCard("PPTX", fileName, "", lines, color.RGBA{R: 234, G: 88, B: 12, A: 255})
	case KindText:
		lines := extractTextLines(data)
		return renderDocumentCard("TEXT", fileName, "", lines, color.RGBA{R: 71, G: 85, B: 105, A: 255})
	default:
		return nil, ErrUnsupportedFile
	}
}

func renderImageThumbnail(data []byte) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decoding image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > maxImageWidth || cfg.Height > maxImageHeight ||
		int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, ErrImageTooLarge
	}

	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decoding image: %w", err)
	}

	bounds := src.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	dstW, dstH := fitWithin(srcW, srcH, maxThumbDim, maxThumbDim)

	dst := resizeBilinearOpaque(src, dstW, dstH)

	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, fmt.Errorf("encoding jpeg thumbnail: %w", err)
	}
	return out.Bytes(), nil
}

func fitWithin(w, h, maxW, maxH int) (int, int) {
	if w <= maxW && h <= maxH {
		return w, h
	}
	scaleW := float64(maxW) / float64(w)
	scaleH := float64(maxH) / float64(h)
	scale := math.Min(scaleW, scaleH)
	nw := int(math.Round(float64(w) * scale))
	nh := int(math.Round(float64(h) * scale))
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	return nw, nh
}

// resizeBilinearOpaque downscales src into an opaque white-backed RGBA image
// using area-averaged sampling when shrinking significantly, producing clean
// anti-aliased thumbnails without external imaging dependencies.
func resizeBilinearOpaque(src image.Image, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	srcW := sb.Dx()
	srcH := sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))

	scaleX := float64(srcW) / float64(dstW)
	scaleY := float64(srcH) / float64(dstH)

	for dy := 0; dy < dstH; dy++ {
		sy0 := sb.Min.Y + int(float64(dy)*scaleY)
		sy1 := sb.Min.Y + int(math.Ceil(float64(dy+1)*scaleY))
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		if sy1 > sb.Max.Y {
			sy1 = sb.Max.Y
		}

		for dx := 0; dx < dstW; dx++ {
			sx0 := sb.Min.X + int(float64(dx)*scaleX)
			sx1 := sb.Min.X + int(math.Ceil(float64(dx+1)*scaleX))
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			if sx1 > sb.Max.X {
				sx1 = sb.Max.X
			}

			var rSum, gSum, bSum, count uint64
			for py := sy0; py < sy1; py++ {
				for px := sx0; px < sx1; px++ {
					r, g, b, a := src.At(px, py).RGBA()
					// Alpha-composite onto white background so transparent PNGs look crisp in JPEG.
					if a < 0xFFFF {
						inv := 0xFFFF - a
						r += inv
						g += inv
						b += inv
					}
					rSum += uint64(r >> 8)
					gSum += uint64(g >> 8)
					bSum += uint64(b >> 8)
					count++
				}
			}
			if count == 0 {
				count = 1
			}
			dst.SetRGBA(dx, dy, color.RGBA{
				R: uint8(rSum / count),
				G: uint8(gSum / count),
				B: uint8(bSum / count),
				A: 255,
			})
		}
	}
	return dst
}

func renderDocumentCard(badge, fileName, subtitle string, lines []string, accent color.RGBA) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, docThumbWidth, docThumbHeight))

	// Soft workspace canvas background
	fillRect(img, 0, 0, docThumbWidth, docThumbHeight, color.RGBA{R: 241, G: 245, B: 249, A: 255})

	// Miniature page sheet with subtle border
	pageX, pageY, pageW, pageH := 24, 18, docThumbWidth-48, docThumbHeight-36
	fillRect(img, pageX+2, pageY+3, pageW, pageH, color.RGBA{R: 226, G: 232, B: 240, A: 255})
	fillRect(img, pageX, pageY, pageW, pageH, color.RGBA{R: 255, G: 255, B: 255, A: 255})

	// Colored top accent bar
	fillRect(img, pageX, pageY, pageW, 6, accent)

	// Format badge pill
	badgeW := len(badge)*12 + 18
	fillRect(img, pageX+16, pageY+18, badgeW, 24, accent)
	drawText(img, pageX+25, pageY+23, 2, badge, color.RGBA{R: 255, G: 255, B: 255, A: 255}, badgeW-12)

	if subtitle != "" {
		drawText(img, pageX+16+badgeW+12, pageY+27, 1, toASCII(subtitle), color.RGBA{R: 100, G: 116, B: 139, A: 255}, pageW-badgeW-44)
	}

	// File title
	drawText(img, pageX+16, pageY+54, 1, toASCII(fileName), color.RGBA{R: 15, G: 23, B: 42, A: 255}, pageW-32)
	fillRect(img, pageX+16, pageY+68, pageW-32, 1, color.RGBA{R: 226, G: 232, B: 240, A: 255})

	// Rendered extracted text lines (or skeleton lines if document text is compressed/empty)
	textColor := color.RGBA{R: 51, G: 65, B: 85, A: 255}
	lineY := pageY + 80
	rendered := 0
	for _, rawLine := range lines {
		wrapped := wrapASCII(toASCII(rawLine), 52)
		for _, wLine := range wrapped {
			if lineY > pageY+pageH-20 {
				break
			}
			drawText(img, pageX+16, lineY, 1, wLine, textColor, pageW-32)
			lineY += 14
			rendered++
		}
		if lineY > pageY+pageH-20 {
			break
		}
	}

	if rendered == 0 {
		barColor := color.RGBA{R: 226, G: 232, B: 240, A: 255}
		widths := []int{pageW - 48, pageW - 80, pageW - 36, pageW - 110, pageW - 60, pageW - 130}
		for i, w := range widths {
			y := pageY + 84 + i*22
			if y > pageY+pageH-24 {
				break
			}
			fillRect(img, pageX+16, y, w, 8, barColor)
		}
	}

	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, fmt.Errorf("encoding document thumbnail: %w", err)
	}
	return out.Bytes(), nil
}

func extractDOCXLines(data []byte) []string {
	xmlData, ok := readZipEntry(data, "word/document.xml")
	if !ok {
		return nil
	}
	dec := xml.NewDecoder(bytes.NewReader(xmlData))
	var lines []string
	var para strings.Builder
	inText := false

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "t" {
				inText = true
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inText = false
			} else if t.Name.Local == "p" {
				if s := strings.TrimSpace(para.String()); s != "" {
					lines = append(lines, s)
					if len(lines) >= 12 {
						return lines
					}
				}
				para.Reset()
			}
		case xml.CharData:
			if inText {
				para.Write(t)
			}
		}
	}
	if s := strings.TrimSpace(para.String()); s != "" && len(lines) < 12 {
		lines = append(lines, s)
	}
	return lines
}

func extractXLSXLines(data []byte) []string {
	xmlData, ok := readZipEntry(data, "xl/sharedStrings.xml")
	if !ok {
		return nil
	}
	dec := xml.NewDecoder(bytes.NewReader(xmlData))
	var cells []string
	var cur strings.Builder
	inText := false

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "t" {
				inText = true
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inText = false
			} else if t.Name.Local == "si" {
				if s := strings.TrimSpace(cur.String()); s != "" {
					cells = append(cells, s)
					if len(cells) >= 24 {
						break
					}
				}
				cur.Reset()
			}
		case xml.CharData:
			if inText {
				cur.Write(t)
			}
		}
	}

	var rows []string
	for i := 0; i < len(cells); i += 3 {
		end := min(i+3, len(cells))
		rows = append(rows, strings.Join(cells[i:end], "  |  "))
	}
	return rows
}

func extractPPTXLines(data []byte) []string {
	xmlData, ok := readZipEntry(data, "ppt/slides/slide1.xml")
	if !ok {
		return nil
	}
	dec := xml.NewDecoder(bytes.NewReader(xmlData))
	var lines []string
	var para strings.Builder
	inText := false

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "t" {
				inText = true
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inText = false
			} else if t.Name.Local == "p" {
				if s := strings.TrimSpace(para.String()); s != "" {
					lines = append(lines, s)
					if len(lines) >= 10 {
						return lines
					}
				}
				para.Reset()
			}
		case xml.CharData:
			if inText {
				para.Write(t)
			}
		}
	}
	return lines
}

var (
	pdfPageRegex  = regexp.MustCompile(`/Type\s*/Page\b`)
	pdfTitleRegex = regexp.MustCompile(`/Title\s*\(([^()]{1,120})\)`)
	pdfTextRegex  = regexp.MustCompile(`\(([A-Za-z0-9 ,.;:!?'"/@#%&()_\-]{4,120})\)\s*Tj`)
)

func extractPDFSummary(data []byte) (string, []string) {
	sample := data
	if len(sample) > 512*1024 {
		sample = sample[:512*1024]
	}
	pageCount := len(pdfPageRegex.FindAll(sample, -1))
	subtitle := ""
	if pageCount == 1 {
		subtitle = "1 page"
	} else if pageCount > 1 {
		subtitle = fmt.Sprintf("%d pages", pageCount)
	}

	var lines []string
	if m := pdfTitleRegex.FindSubmatch(sample); len(m) == 2 {
		if title := strings.TrimSpace(string(m[1])); title != "" {
			lines = append(lines, title)
		}
	}
	for _, m := range pdfTextRegex.FindAllSubmatch(sample, 10) {
		if len(m) == 2 {
			if s := strings.TrimSpace(string(m[1])); s != "" {
				lines = append(lines, s)
			}
		}
	}
	return subtitle, lines
}

func extractTextLines(data []byte) []string {
	sample := data
	if len(sample) > 4096 {
		sample = sample[:4096]
	}
	rawLines := strings.Split(strings.ReplaceAll(string(sample), "\r\n", "\n"), "\n")
	var out []string
	for _, l := range rawLines {
		trimmed := strings.TrimRight(l, " \t")
		if trimmed == "" && len(out) == 0 {
			continue
		}
		out = append(out, trimmed)
		if len(out) >= 12 {
			break
		}
	}
	return out
}

func readZipEntry(data []byte, target string) ([]byte, bool) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, false
	}
	for _, f := range zr.File {
		if f.Name != target {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, false
		}
		defer rc.Close()
		out, err := io.ReadAll(io.LimitReader(rc, maxXMLReadBytes))
		if err != nil {
			return nil, false
		}
		return out, true
	}
	return nil, false
}

func toASCII(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 32 && r <= 126 {
			b.WriteRune(r)
		} else if r == '\t' {
			b.WriteString("  ")
		} else if r > 126 {
			b.WriteByte(' ')
		}
	}
	return strings.TrimSpace(b.String())
}

func wrapASCII(s string, maxChars int) []string {
	if s == "" {
		return nil
	}
	if len(s) <= maxChars {
		return []string{s}
	}
	var out []string
	rest := s
	for len(rest) > maxChars {
		cut := strings.LastIndexByte(rest[:maxChars], ' ')
		if cut <= maxChars/3 {
			cut = maxChars
		}
		out = append(out, strings.TrimSpace(rest[:cut]))
		rest = strings.TrimSpace(rest[cut:])
	}
	if rest != "" {
		out = append(out, rest)
	}
	return out
}
