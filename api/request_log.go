package api

import (
	"crypto/rand"
	"encoding/hex"
	"log"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const requestIDHeader = "X-Request-ID"

func requestLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		var id [16]byte
		_, _ = rand.Read(id[:])
		requestID := hex.EncodeToString(id[:])
		c.Header(requestIDHeader, requestID)
		c.Next()

		path := c.FullPath()
		if path == "" {
			if strings.HasPrefix(c.Request.URL.Path, "/api/") {
				path = "/api/unknown"
			} else {
				return
			}
		}
		log.Printf("[http] request_id=%s method=%s route=%s status=%d duration_ms=%d",
			requestID, c.Request.Method, path, c.Writer.Status(), time.Since(start).Milliseconds())
	}
}
