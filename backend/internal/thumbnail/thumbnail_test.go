package thumbnail

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestDetectorAllowlistAndSpoofProtection(t *testing.T) {
	// Pre-download allowlist skips archives, executables, and videos
	if got := IsEligibleHint("application/zip", "backup.zip"); got != KindNone {
		t.Fatalf("expected KindNone for .zip, got %q", got)
	}
	if got := IsEligibleHint("video/mp4", "clip.mp4"); got != KindNone {
		t.Fatalf("expected KindNone for .mp4, got %q", got)
	}
	if got := IsEligibleHint("application/octet-stream", "report.docx"); got != KindWord {
		t.Fatalf("expected KindWord via extension fallback when browser sends octet-stream, got %q", got)
	}
	if got := IsEligibleHint("application/pdf", "invoice"); got != KindPDF {
		t.Fatalf("expected KindPDF via MIME even without extension, got %q", got)
	}

	// Spoofed executable renamed to photo.jpg must be rejected by magic-byte detection
	fakeJPG := []byte("MZ\x90\x00\x03\x00\x00\x00fake-exe-binary")
	if got := DetectContent(fakeJPG, "image/jpeg", "photo.jpg"); got != KindNone {
		t.Fatalf("expected KindNone for spoofed jpg, got %q", got)
	}

	// Generic ZIP renamed to report.docx must be rejected because it lacks word/document.xml
	genericZip := buildTestZip(t, map[string]string{"readme.txt": "not a word doc"})
	if got := DetectContent(genericZip, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "report.docx"); got != KindNone {
		t.Fatalf("expected KindNone for generic zip renamed to .docx, got %q", got)
	}

	// Binary data with NUL bytes renamed to notes.txt must be rejected
	if got := DetectContent([]byte("hello\x00world"), "text/plain", "notes.txt"); got != KindNone {
		t.Fatalf("expected KindNone for binary file renamed to .txt, got %q", got)
	}
}

func TestRenderImageThumbnailDownscalesAndPreservesAspect(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1200, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 1200; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 30, G: 144, B: 255, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, src); err != nil {
		t.Fatalf("encoding test png: %v", err)
	}

	if got := DetectContent(pngBuf.Bytes(), "image/png", "banner.png"); got != KindImage {
		t.Fatalf("expected KindImage, got %q", got)
	}

	thumbBytes, err := Render(KindImage, pngBuf.Bytes(), "banner.png")
	if err != nil {
		t.Fatalf("Render(KindImage) failed: %v", err)
	}

	decoded, err := jpeg.Decode(bytes.NewReader(thumbBytes))
	if err != nil {
		t.Fatalf("decoding rendered JPEG thumbnail: %v", err)
	}
	b := decoded.Bounds()
	if b.Dx() != 400 || b.Dy() != 200 {
		t.Fatalf("expected 400x200 thumbnail preserving 2:1 aspect ratio, got %dx%d", b.Dx(), b.Dy())
	}
}

func TestRenderWordPDFExcelAndTextThumbnails(t *testing.T) {
	docxBytes := buildTestZip(t, map[string]string{
		"word/document.xml": `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Quarterly CloudDrive Report</w:t></w:r></w:p></w:body></w:document>`,
	})
	if got := DetectContent(docxBytes, "application/octet-stream", "q4.docx"); got != KindWord {
		t.Fatalf("expected KindWord, got %q", got)
	}
	docxThumb, err := Render(KindWord, docxBytes, "q4.docx")
	if err != nil {
		t.Fatalf("Render(KindWord) failed: %v", err)
	}
	assertValidJPEGCard(t, docxThumb)

	pdfBytes := []byte("%PDF-1.7\n1 0 obj << /Type /Page >> endobj\n2 0 obj << /Title (Architecture Spec) >> endobj\n(CloudDrive PDF Summary) Tj\n")
	if got := DetectContent(pdfBytes, "application/pdf", "spec.pdf"); got != KindPDF {
		t.Fatalf("expected KindPDF, got %q", got)
	}
	pdfThumb, err := Render(KindPDF, pdfBytes, "spec.pdf")
	if err != nil {
		t.Fatalf("Render(KindPDF) failed: %v", err)
	}
	assertValidJPEGCard(t, pdfThumb)

	xlsxBytes := buildTestZip(t, map[string]string{
		"xl/workbook.xml":      `<workbook/>`,
		"xl/sharedStrings.xml": `<sst><si><t>Month</t></si><si><t>Revenue</t></si><si><t>Growth</t></si></sst>`,
	})
	if got := DetectContent(xlsxBytes, "application/octet-stream", "metrics.xlsx"); got != KindExcel {
		t.Fatalf("expected KindExcel, got %q", got)
	}
	xlsxThumb, err := Render(KindExcel, xlsxBytes, "metrics.xlsx")
	if err != nil {
		t.Fatalf("Render(KindExcel) failed: %v", err)
	}
	assertValidJPEGCard(t, xlsxThumb)

	textBytes := []byte("# CloudDrive Notes\nDirect S3 uploads + SQS thumbnails.")
	if got := DetectContent(textBytes, "text/markdown", "README.md"); got != KindText {
		t.Fatalf("expected KindText, got %q", got)
	}
	textThumb, err := Render(KindText, textBytes, "README.md")
	if err != nil {
		t.Fatalf("Render(KindText) failed: %v", err)
	}
	assertValidJPEGCard(t, textThumb)
}

func assertValidJPEGCard(t *testing.T, data []byte) {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("expected valid JPEG card thumbnail, got error: %v", err)
	}
	if img.Bounds().Dx() != docThumbWidth || img.Bounds().Dy() != docThumbHeight {
		t.Fatalf("expected %dx%d card, got %dx%d", docThumbWidth, docThumbHeight, img.Bounds().Dx(), img.Bounds().Dy())
	}
}

func buildTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("creating zip entry %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("writing zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("closing zip: %v", err)
	}
	return buf.Bytes()
}
