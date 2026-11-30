package api

import (
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"goprint/config"

	"github.com/gin-gonic/gin"
)

const (
	ipMaxQPS         = config.DefaultRateLimitQPS
	ipWindowDuration = time.Second
	ipBlockDuration  = 10 * time.Second
)

type ipRateState struct {
	windowStart  time.Time
	count        int
	blockedUntil time.Time
}

var ipRateLimiter = struct {
	sync.Mutex
	items     map[string]*ipRateState
	lastSweep time.Time
}{
	items: map[string]*ipRateState{},
}

// IPRateLimit applies the configured per-IP request limit.
func IPRateLimit() gin.HandlerFunc {
	limit := ipMaxQPS
	if cfg := getConfig(); cfg != nil && cfg.Server.RateLimitQPS > 0 {
		limit = cfg.Server.RateLimitQPS
	}
	return func(c *gin.Context) {
		now := time.Now()
		ip := c.ClientIP()

		blocked, shouldBlockNow := checkAndUpdateIPRate(ip, now, limit)
		if blocked || shouldBlockNow {
			c.Header("Retry-After", strconv.Itoa(int(ipBlockDuration.Seconds())))
			if shouldBlockNow {
				log.Printf("[ratelimit] block ip=%s reason=qps_exceeded threshold=%d window=%s", ip, limit, ipWindowDuration)
			} else {
				log.Printf("[ratelimit] reject blocked ip=%s", ip)
			}
			c.JSON(http.StatusTooManyRequests, gin.H{
				"error": "too many requests",
			})
			c.Abort()
			return
		}

		c.Next()
	}
}

func checkAndUpdateIPRate(ip string, now time.Time, limit int) (alreadyBlocked bool, newlyBlocked bool) {
	ipRateLimiter.Lock()
	defer ipRateLimiter.Unlock()

	if now.Sub(ipRateLimiter.lastSweep) >= time.Minute {
		for address, entry := range ipRateLimiter.items {
			if !now.Before(entry.blockedUntil) && now.Sub(entry.windowStart) >= time.Minute {
				delete(ipRateLimiter.items, address)
			}
		}
		ipRateLimiter.lastSweep = now
	}

	state, ok := ipRateLimiter.items[ip]
	if !ok {
		ipRateLimiter.items[ip] = &ipRateState{windowStart: now, count: 1}
		return false, false
	}

	if now.Before(state.blockedUntil) {
		return true, false
	}

	if now.Sub(state.windowStart) >= ipWindowDuration {
		state.windowStart = now
		state.count = 0
	}

	state.count++
	if state.count > limit {
		state.blockedUntil = now.Add(ipBlockDuration)
		return false, true
	}

	return false, false
}
