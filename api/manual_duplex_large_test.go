package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-pdf/fpdf"
	pdfapi "github.com/pdfcpu/pdfcpu/pkg/api"
	"goprint/config"
)

func TestPrepareManualDuplexFilesLargePDF(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping large PDF test in short mode")
	}

	dir := t.TempDir()
	cfg := testManualDuplexConfig()
	cfg.Printing.TempDir = dir
	old := getConfig()
	SetConfig(cfg)
	t.Cleanup(func() { SetConfig(old) })

	const totalPages = 160
	source := filepath.Join(dir, "large-160p.pdf")

	// Build a >20 MiB, 160-page PDF where each page has a distinct JPEG image
	// and a unique page width (400 + pageNumber) so we can verify exact page order.
	pdf := fpdf.New("P", "pt", "A4", "")
	pdf.SetCompression(false)

	const imgW, imgH = 480, 300
	pix := make([]byte, imgW*imgH*4)
	img := &image.NRGBA{
		Pix:    pix,
		Stride: imgW * 4,
		Rect:   image.Rect(0, 0, imgW, imgH),
	}

	var imgBuf bytes.Buffer
	for p := 1; p <= totalPages; p++ {
		if _, err := rand.Read(pix); err != nil {
			t.Fatal(err)
		}
		imgBuf.Reset()
		if err := jpeg.Encode(&imgBuf, img, &jpeg.Options{Quality: 95}); err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("img-%03d", p)
		pdf.RegisterImageOptionsReader(name, fpdf.ImageOptions{ImageType: "JPG"}, bytes.NewReader(imgBuf.Bytes()))
		pdf.AddPageFormat("P", fpdf.SizeType{Wd: float64(400 + p), Ht: 600})
		pdf.ImageOptions(name, 20, 20, 300, 180, false, fpdf.ImageOptions{ImageType: "JPG"}, 0, "")
	}
	if err := pdf.OutputFileAndClose(source); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	sizeMiB := float64(info.Size()) / (1024 * 1024)
	t.Logf("generated source PDF: pages=%d size=%.2f MiB", totalPages, sizeMiB)
	if info.Size() < 20*1024*1024 {
		t.Fatalf("expected source PDF >= 20 MiB, got %.2f MiB", sizeMiB)
	}

	printerCfg := config.PrinterConfig{
		ID:         "test-printer",
		DuplexMode: "manual",
		FirstPass:  "odd",
		LongEdge: config.DuplexEdgeConfig{
			ReverseFirstPass:  true,
			ReverseSecondPass: false,
		},
	}

	start := time.Now()
	firstPass, secondPass, cleanup, err := prepareManualDuplexFiles(source, printerCfg, "long-edge")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("prepareManualDuplexFiles failed after %s: %v", elapsed, err)
	}
	defer cleanup()
	defer os.Remove(secondPass)

	t.Logf("prepareManualDuplexFiles completed in %s", elapsed)

	firstDims, err := pdfapi.PageDimsFile(context.Background(), firstPass)
	if err != nil {
		t.Fatalf("read firstPass dims: %v", err)
	}
	secondDims, err := pdfapi.PageDimsFile(context.Background(), secondPass)
	if err != nil {
		t.Fatalf("read secondPass dims: %v", err)
	}

	if len(firstDims) != totalPages/2 || len(secondDims) != totalPages/2 {
		t.Fatalf("unexpected page counts: first=%d second=%d want=%d each", len(firstDims), len(secondDims), totalPages/2)
	}

	// Verify exact page order: first pass is odd pages reversed (159, 157, ..., 1)
	for i, d := range firstDims {
		wantPage := totalPages - 1 - 2*i
		if int(d.Width) != 400+wantPage {
			t.Fatalf("firstPass page %d: got width=%.0f want=%d", i+1, d.Width, 400+wantPage)
		}
	}
	// Second pass is even pages ascending (2, 4, ..., 160)
	for i, d := range secondDims {
		wantPage := 2 * (i + 1)
		if int(d.Width) != 400+wantPage {
			t.Fatalf("secondPass page %d: got width=%.0f want=%d", i+1, d.Width, 400+wantPage)
		}
	}
}
