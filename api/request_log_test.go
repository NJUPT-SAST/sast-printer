package api

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRequestLogAddsUniqueIDForFailures(t *testing.T) {
	router := gin.New()
	router.Use(requestLog(), gin.Recovery())
	router.GET("/test/:id", func(c *gin.Context) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "offline"})
	})
	var previous string
	for range 2 {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/test/value?private=1", nil)
		req.Header.Set(requestIDHeader, "untrusted")
		router.ServeHTTP(w, req)
		id := w.Header().Get(requestIDHeader)
		if w.Code != 503 || !regexp.MustCompile("^[a-f0-9]{32}$").MatchString(id) || id == previous {
			t.Fatalf("unexpected status or ID: %d %q", w.Code, id)
		}
		previous = id
	}
}
