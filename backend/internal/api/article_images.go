package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/bytedance/rss-pal/internal/pdfextract"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/gin-gonic/gin"
)

// AccessCheck verifies that the caller in c is allowed to read articleID.
// Returns (true, nil) when allowed, (false, nil) when denied, or
// (false, err) on infrastructure errors. Implemented as a func type so
// tests can inject simple stubs without spinning up the full auth stack.
type AccessCheck func(c *gin.Context, articleID int) (allowed bool, err error)

// ArticleImageHandler serves PDF-extracted image assets stored under
// baseDir/article_images/<articleID>/<idx>.<ext>. Authorization is
// delegated to an AccessCheck so the handler stays decoupled from the
// repository layer and is trivially testable.
type ArticleImageHandler struct {
	baseDir string
	access  AccessCheck
}

// NewArticleImageHandler wires the handler with the image base directory
// (typically cfg.Backup.Dir, matching what pdfextract.WriteImages uses
// when persisting images) and an access-check function.
func NewArticleImageHandler(baseDir string, access AccessCheck) *ArticleImageHandler {
	return &ArticleImageHandler{baseDir: baseDir, access: access}
}

// Serve responds to GET /api/articles/:id/images/:idx where :idx is
// e.g. "3.png" or "0.jpg". Prevents shared/browser cache persistence,
// emits an ETag (first 16 hex chars of SHA-256), and honors
// If-None-Match with 304.
//
// The on-disk layout is resolved via pdfextract.ImagePath so writers
// (pdfextract.WriteImages) and readers (this handler) can never drift.
func (h *ArticleImageHandler) Serve(c *gin.Context) {
	idStr := c.Param("id")
	idxStr := c.Param("idx")
	articleID, err := strconv.Atoi(idStr)
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}

	allowed, err := h.access(c, articleID)
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	if !allowed {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	h.serve(c, articleID, idxStr, "private, no-store")
}

func (h *ArticleImageHandler) serve(c *gin.Context, articleID int, idxStr string, cacheControl string) {
	// idxStr looks like "3.png" — split into numeric index + extension.
	// LastIndex(".") with dot > 0 also rejects ".png" (empty index).
	dot := strings.LastIndex(idxStr, ".")
	if dot <= 0 || dot == len(idxStr)-1 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	idx, err := strconv.Atoi(idxStr[:dot])
	if err != nil || idx < 0 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	ext := strings.ToLower(idxStr[dot+1:])
	contentType := "application/octet-stream"
	switch ext {
	case "png":
		contentType = "image/png"
	case "jpg", "jpeg":
		contentType = "image/jpeg"
	default:
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}

	path := pdfextract.ImagePath(h.baseDir, articleID, idx, ext)
	body, err := os.ReadFile(path)
	if err != nil {
		// "File missing" is the common, expected case (image truly absent
		// or wrong idx) and gets a silent 404. Permission/I-O errors are
		// operational red flags worth a log line so the next pair of eyes
		// can spot misconfigured BACKUP_DIR or disk problems.
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("article-image: read %s: %v", path, err)
		}
		c.AbortWithStatus(http.StatusNotFound)
		return
	}

	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	c.Header("Cache-Control", cacheControl)
	c.Header("ETag", etag)
	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		return
	}

	c.Data(http.StatusOK, contentType, body)
}

// ArticleImageAccess checks article visibility in the authenticated request's
// RLS transaction. The route must use AuthMiddleware and RLSTxMiddleware.
func ArticleImageAccess(articles *repository.ArticleRepository) AccessCheck {
	return func(c *gin.Context, articleID int) (bool, error) {
		userID := getUserID(c)
		if userID <= 0 {
			return false, nil
		}
		_, err := articles.WithCtx(c).GetByID(articleID, userID)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
}

// ArticleImageCacheControl must precede authentication so rejected requests to
// the formerly public image URL cannot be cached either.
func ArticleImageCacheControl() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.FullPath() == "/api/articles/:id/images/:idx" || c.FullPath() == "/api/feedback/:id/attachments/:attachment_id" || c.FullPath() == "/api/admin/feedback/:id/attachments/:attachment_id" {
			c.Header("Cache-Control", "private, no-store")
			c.Header("Vary", "Authorization")
		}
		c.Next()
	}
}
