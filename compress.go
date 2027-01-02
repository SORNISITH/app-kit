package appkit

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

// keepMost [Private]: bigger answers go out as they come.
const keepMost = 2 << 20

var packers = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(nil, 5); return w }}

// packed [Private]: keeps a text answer until it is complete.
type packed struct {
	gin.ResponseWriter
	body   bytes.Buffer
	direct bool // pictures, files, streams: not kept
}

// keeps [Private]: tells if the answer is a text that can be kept.
func (w *packed) keeps() bool {
	if w.direct {
		return false
	}
	h := w.Header()
	kind, _, _ := strings.Cut(h.Get("Content-Type"), ";")
	text := strings.HasPrefix(kind, "text/") && kind != "text/event-stream" || strings.HasSuffix(kind, "json") || strings.HasSuffix(kind, "javascript") || strings.HasSuffix(kind, "xml")
	w.direct = w.Status() != http.StatusOK || !text || h.Get("Content-Encoding") != "" || h.Get("Content-Disposition") != "" || w.body.Len() > keepMost
	return !w.direct
}

// release [Private]: sends what is kept without a change.
func (w *packed) release() {
	w.direct = true
	if w.body.Len() > 0 {
		_, _ = w.ResponseWriter.Write(w.body.Bytes())
		w.body.Reset()
	}
}

// Write [Public]: keeps a text, sends everything else.
func (w *packed) Write(data []byte) (int, error) {
	if w.keeps() {
		return w.body.Write(data)
	}
	w.release()
	return w.ResponseWriter.Write(data)
}

// WriteString [Public]: the same as Write.
func (w *packed) WriteString(text string) (int, error) { return w.Write([]byte(text)) }

// Written [Public]: tells if there is an answer.
func (w *packed) Written() bool { return w.body.Len() > 0 || w.ResponseWriter.Written() }

// Size [Public]: the size of the answer without compression.
func (w *packed) Size() int {
	if w.body.Len() > 0 {
		return w.body.Len()
	}
	return w.ResponseWriter.Size()
}

// Flush [Public]: a stream sends now.
func (w *packed) Flush() {
	w.release()
	w.ResponseWriter.Flush()
}

// compress [Private]: texts go out with gzip, and with an ETag: what the browser has already is not sent again.
func compress(c *gin.Context) {
	if c.Request.Method != http.MethodGet || c.GetHeader("Range") != "" || c.GetHeader("Upgrade") != "" {
		return
	}
	old := c.Writer
	w := &packed{ResponseWriter: old}
	c.Writer = w
	defer func() { c.Writer = old }() // after a panic the recovery answers
	c.Next()
	if w.direct || w.body.Len() == 0 {
		return
	}
	h, body := w.Header(), w.body.Bytes()
	h.Add("Vary", "Accept-Encoding")
	if h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "private, no-cache")
	}
	if !strings.Contains(h.Get("Cache-Control"), "no-store") {
		tag := fmt.Sprintf(`W/"%x"`, sha256.Sum256(body))[:28] + `"`
		h.Set("ETag", tag)
		if strings.Contains(c.GetHeader("If-None-Match"), tag) {
			h.Del("Content-Type")
			h.Del("Content-Length")
			old.WriteHeader(http.StatusNotModified)
			old.WriteHeaderNow()
			return
		}
	}
	if len(body) > 1000 && strings.Contains(c.GetHeader("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		h.Del("Content-Length")
		z := packers.Get().(*gzip.Writer)
		defer packers.Put(z)
		z.Reset(old)
		_, _ = z.Write(body)
		_ = z.Close()
		return
	}
	_, _ = old.Write(body)
}
