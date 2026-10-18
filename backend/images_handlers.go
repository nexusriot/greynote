package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
)

// maxImageBytes is both the advertised limit and the hard cap on the request
// body. Checking header.Size alone is too late: by then Go has already spooled
// the whole upload, however large, into memory and a temp file.
const maxImageBytes = 5 * 1024 * 1024

// storedImageName is the shape Upload generates: a random base64url token and a
// short extension. Serving anything else is refused rather than handed to the
// file server.
var storedImageName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}\.[A-Za-z0-9]{1,8}$`)

type ImagesHandlers struct {
	Dir string
}

func NewImagesHandlers(dir string) *ImagesHandlers {
	return &ImagesHandlers{Dir: dir}
}

// POST /api/images (authenticated) — upload an image, return its public URL
func (h *ImagesHandlers) Upload(c *gin.Context) {
	// A little headroom over the file itself for the multipart framing.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxImageBytes+64*1024)

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		if isBodyTooLarge(err) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "file too large (max 5 MB)"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "no file provided"})
		return
	}
	defer file.Close()

	if header.Size > maxImageBytes {
		c.JSON(http.StatusBadRequest, gin.H{"error": "file too large (max 5 MB)"})
		return
	}

	// Detect content type from actual bytes (not client-supplied header)
	buf := make([]byte, 512)
	n, _ := file.Read(buf)
	ct := http.DetectContentType(buf[:n])
	if !strings.HasPrefix(ct, "image/") || ct == "image/svg+xml" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "only JPEG/PNG/GIF/WebP images are allowed"})
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "seek error"})
		return
	}

	ext := mimeToExt(ct)
	name, err := randomTokenURLSafe(16)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "token error"})
		return
	}
	filename := name + ext

	dst, err := os.Create(filepath.Join(h.Dir, filename))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save error"})
		return
	}
	defer dst.Close()

	// Bounded even though header.Size was checked: the two come from different
	// places, and a half-written file is cheaper to refuse than to serve.
	if _, err := io.Copy(dst, io.LimitReader(file, maxImageBytes)); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "write error"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"url": "/api/images/" + filename})
}

// GET /api/images/:filename (public) — serve a stored image
func (h *ImagesHandlers) Serve(c *gin.Context) {
	// filepath.Base prevents path traversal (e.g. "../../etc/passwd"); the
	// pattern then limits what is served to names Upload could have produced,
	// so "." or a name pointing at a directory never reaches the file server.
	filename := filepath.Base(c.Param("filename"))
	if !storedImageName.MatchString(filename) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	c.File(filepath.Join(h.Dir, filename))
}

// isBodyTooLarge reports whether an error came from MaxBytesReader.
func isBodyTooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

func mimeToExt(ct string) string {
	switch ct {
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ".jpg"
	}
}
