// Package feedback implements private screenshot storage and bounded notifications.
package feedback

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"

	_ "golang.org/x/image/webp"
)

const MaxAttachmentBytes = 5 << 20
const MaxStorageBytes int64 = 512 << 20

var ErrAttachmentTooLarge = errors.New("单张截图不能超过 5MB")
var ErrInvalidAttachment = errors.New("仅支持 PNG、JPEG、WebP 格式图片")
var ErrStorageFull = errors.New("附件存储空间已满，请去掉截图后重试或联系管理员")
var storageKeyPattern = regexp.MustCompile(`^[0-9a-f]{32}\.(png|jpg|webp)$`)

type ValidatedAttachment struct {
	StorageKey  string
	ContentType string
	SizeBytes   int
	Data        []byte
}

func ValidateImage(r io.Reader) (ValidatedAttachment, error) {
	var out ValidatedAttachment
	b, err := io.ReadAll(io.LimitReader(r, MaxAttachmentBytes+1))
	if err != nil {
		return out, err
	}
	if len(b) > MaxAttachmentBytes {
		return out, ErrAttachmentTooLarge
	}
	mime := http.DetectContentType(b)
	ext := ""
	switch {
	case mime == "image/png" && bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		ext = "png"
	case mime == "image/jpeg" && bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}):
		ext = "jpg"
	case mime == "image/webp" && len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		ext = "webp"
	default:
		return out, ErrInvalidAttachment
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 10000 || cfg.Height > 10000 || int64(cfg.Width)*int64(cfg.Height) > 25000000 {
		return out, ErrInvalidAttachment
	}
	key := make([]byte, 16)
	if _, err = rand.Read(key); err != nil {
		return out, err
	}
	return ValidatedAttachment{StorageKey: hex.EncodeToString(key) + "." + ext, ContentType: mime, SizeBytes: len(b), Data: b}, nil
}

func ValidStorageKey(key string) bool { return storageKeyPattern.MatchString(key) }
func AttachmentPath(baseDir string, id int, key string) (string, error) {
	if id <= 0 || !ValidStorageKey(key) {
		return "", errors.New("invalid feedback attachment path")
	}
	return filepath.Join(baseDir, "feedback_attachments", strconv.Itoa(id), key), nil
}
func RemoveFeedbackDir(baseDir string, id int) error {
	if id <= 0 {
		return errors.New("invalid feedback id")
	}
	return os.RemoveAll(filepath.Join(baseDir, "feedback_attachments", strconv.Itoa(id)))
}

type Storage struct {
	baseDir  string
	mu       sync.Mutex
	reserved int64
}

func NewStorage(baseDir string) *Storage { return &Storage{baseDir: baseDir} }

// Reserve includes all in-flight uploads in the budget. Release only after the
// enclosing transaction commits or rolls back, including on client disconnect.
func (s *Storage) Reserve(size int64) (func(), error) {
	if size == 0 {
		return func() {}, nil
	}
	if size < 0 {
		return nil, ErrStorageFull
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var used int64
	err := filepath.WalkDir(filepath.Join(s.baseDir, "feedback_attachments"), func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !d.IsDir() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			used += info.Size()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if used+s.reserved+size > MaxStorageBytes {
		return nil, ErrStorageFull
	}
	s.reserved += size
	var once sync.Once
	return func() { once.Do(func() { s.mu.Lock(); s.reserved -= size; s.mu.Unlock() }) }, nil
}

func (s *Storage) Write(id int, files []ValidatedAttachment) error {
	for _, file := range files {
		path, err := AttachmentPath(s.baseDir, id, file.StorageKey)
		if err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err = writeAtomic(path, file.Data); err != nil {
			return err
		}
	}
	return nil
}
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".upload-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	_, writeErr := f.Write(data)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if writeErr != nil {
		return fmt.Errorf("write feedback attachment: %w", writeErr)
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(name, path)
}
