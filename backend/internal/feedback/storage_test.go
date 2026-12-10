package feedback

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateImage(t *testing.T) {
	for _, format := range []string{"png", "jpg"} {
		var b bytes.Buffer
		im := image.NewRGBA(image.Rect(0, 0, 2, 3))
		if format == "png" {
			_ = png.Encode(&b, im)
		} else {
			_ = jpeg.Encode(&b, im, nil)
		}
		file, err := ValidateImage(bytes.NewReader(b.Bytes()))
		if err != nil || !ValidStorageKey(file.StorageKey) || !strings.HasSuffix(file.StorageKey, "."+format) || file.SizeBytes != len(b.Bytes()) {
			t.Fatalf("%s: %+v %v", format, file, err)
		}
	}
	webp, _ := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	if _, err := ValidateImage(bytes.NewReader(webp)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{[]byte("<svg/>"), []byte("GIF89a"), []byte("\x89PNG\r\n\x1a\ncorrupt"), bytes.Repeat([]byte("x"), MaxAttachmentBytes+1)} {
		if _, err := ValidateImage(bytes.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid image")
		}
	}
	var huge bytes.Buffer
	_ = png.Encode(&huge, image.NewGray(image.Rect(0, 0, 10001, 1)))
	if _, err := ValidateImage(&huge); err == nil {
		t.Fatal("accepted excessive dimensions")
	}
}

func TestStorageAtomicBudgetAndPaths(t *testing.T) {
	dir := t.TempDir()
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1, 1)))
	file, err := ValidateImage(&b)
	if err != nil {
		t.Fatal(err)
	}
	s := NewStorage(dir)
	release, err := s.Reserve(int64(file.SizeBytes))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Write(7, []ValidatedAttachment{file}); err != nil {
		t.Fatal(err)
	}
	release()
	path, err := AttachmentPath(dir, 7, file.StorageKey)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, file.Data) {
		t.Fatal(err)
	}
	for _, key := range []string{"../x.png", strings.Repeat("A", 32) + ".png", strings.Repeat("a", 32) + ".gif"} {
		if _, err := AttachmentPath(dir, 7, key); err == nil {
			t.Fatal(key)
		}
	}
	if err := RemoveFeedbackDir(dir, 0); err == nil {
		t.Fatal("invalid id accepted")
	}
	if err := RemoveFeedbackDir(dir, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "feedback_attachments"), 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "feedback_attachments", "budget"))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(MaxStorageBytes); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := s.Reserve(1); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("budget: %v", err)
	}
	if release, err := s.Reserve(0); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
}
