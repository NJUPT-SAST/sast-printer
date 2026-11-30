package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"goprint/config"

	"github.com/gin-gonic/gin"
)

func TestIPRateLimitRetryAfterMatchesBlockDuration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	resetIPRateLimiterForTest()
	t.Cleanup(resetIPRateLimiterForTest)

	router := gin.New()
	router.Use(IPRateLimit())
	router.GET("/limited", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	var resp *httptest.ResponseRecorder
	for i := 0; i <= ipMaxQPS; i++ {
		req := httptest.NewRequest(http.MethodGet, "/limited", nil)
		req.RemoteAddr = "192.0.2.10:12345"
		resp = httptest.NewRecorder()
		router.ServeHTTP(resp, req)
	}

	if resp.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d", resp.Code, http.StatusTooManyRequests)
	}
	want := strconv.Itoa(int(ipBlockDuration.Seconds()))
	if got := resp.Header().Get("Retry-After"); got != want {
		t.Fatalf("Retry-After = %q, want %q", got, want)
	}
}

func resetIPRateLimiterForTest() {
	ipRateLimiter.Lock()
	defer ipRateLimiter.Unlock()
	ipRateLimiter.items = map[string]*ipRateState{}
}

func TestIPRateLimitUsesConfiguredQPS(t *testing.T) {
	old := getConfig()
	SetConfig(&config.Config{Server: config.ServerConfig{RateLimitQPS: 2}})
	t.Cleanup(func() { SetConfig(old) })
	resetIPRateLimiterForTest()
	t.Cleanup(resetIPRateLimiterForTest)
	router := gin.New()
	router.Use(IPRateLimit())
	router.GET("/limited", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, want := range []int{204, 204, 429} {
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/limited", nil))
		if resp.Code != want {
			t.Fatalf("status = %d, want %d", resp.Code, want)
		}
	}
}
