package api

import (
	"net/http"

	gingzip "github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

// ResponseCompression keeps streaming routes outside the gzip writer, whose
// underlying Flush does not flush compressed application frames.
func ResponseCompression() gin.HandlerFunc {
	compress := gingzip.Gzip(
		gingzip.DefaultCompression,
		gingzip.WithExcludedExtensions([]string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".mp4", ".mp3", ".woff", ".woff2"}),
		gingzip.WithExcludedPathsRegexs([]string{
			// Preserve ResponseController access and avoid double-compressing archives.
			"^/api/admin/backups/download/[^/]+$",
			"^/api/(admin/)?feedback/[0-9]+/attachments/[0-9]+$",
			// Streaming and JSON summaries share this path (?stream=1).
			"/api/articles/.*/summary$",
			"/api/articles/.*/summary/stream",
			"/api/media/youtube/.*",
			"^/api/eink/.*",
		}),
	)
	return func(c *gin.Context) {
		original := c.Writer
		// gin-contrib/gzip v1 closes an empty gzip stream even on 304. Keep
		// those footer bytes off bodyless responses, including cache hits.
		c.Writer = &bodylessCompressionWriter{ResponseWriter: original, head: c.Request.Method == http.MethodHead}
		defer func() { c.Writer = original }()
		compress(c)
		if bodylessStatus(original.Status()) || c.Request.Method == http.MethodHead {
			c.Header("Content-Encoding", "")
			c.Header("Content-Length", "")
		}
	}
}

func bodylessStatus(status int) bool {
	return status < 200 || status == http.StatusNoContent || status == http.StatusNotModified
}

type bodylessCompressionWriter struct {
	gin.ResponseWriter
	head bool
}

func (w *bodylessCompressionWriter) Write(data []byte) (int, error) {
	if w.head || bodylessStatus(w.Status()) {
		return len(data), nil
	}
	return w.ResponseWriter.Write(data)
}
