package appkit

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestCompress(t *testing.T) {
	gin.SetMode(gin.TestMode)
	long := strings.Repeat("hello ", 1000)
	r := gin.New()
	r.Use(gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, _ any) { c.AbortWithStatus(500) }), compress)
	r.GET("/page", func(c *gin.Context) { c.Data(200, "text/html", []byte(long)) })
	r.GET("/own", func(c *gin.Context) { c.Header("Cache-Control", "no-store"); c.String(200, long) })
	r.GET("/picture", func(c *gin.Context) { c.Data(200, "image/png", []byte(long)) })
	r.GET("/none", func(c *gin.Context) { c.String(404, long) })
	r.GET("/empty", func(c *gin.Context) { c.Status(204) })
	r.GET("/panic", func(c *gin.Context) { c.String(200, "half"); panic("x") })
	r.GET("/live", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString("data: 1\n\n")
		c.Writer.Flush()
	})
	get := func(path, tag string) *httptest.ResponseRecorder {
		q, w := httptest.NewRequest(http.MethodGet, path, nil), httptest.NewRecorder()
		q.Header.Set("Accept-Encoding", "gzip, br")
		q.Header.Set("If-None-Match", tag)
		r.ServeHTTP(w, q)
		return w
	}
	page := get("/page", "")
	z, err := gzip.NewReader(page.Body)
	if err != nil {
		t.Fatal(err)
	}
	if text, err := io.ReadAll(z); err != nil || string(text) != long || page.Header().Get("Cache-Control") != "private, no-cache" {
		t.Error(err, len(text), page.Header())
	}
	if again := get("/page", page.Header().Get("ETag")); again.Code != 304 || again.Body.Len() != 0 {
		t.Error(again.Code, again.Body.Len())
	}
	if own := get("/own", ""); own.Header().Get("ETag") != "" || own.Header().Get("Content-Encoding") != "gzip" {
		t.Error(own.Header())
	}
	for path, code := range map[string]int{"/picture": 200, "/none": 404, "/empty": 204, "/panic": 500, "/live": 200} {
		if w := get(path, ""); w.Code != code || w.Header().Get("Content-Encoding") != "" || code == 500 && w.Body.Len() > 0 || path == "/live" && w.Body.String() != "data: 1\n\n" {
			t.Error(path, w.Code, w.Header())
		}
	}
}
