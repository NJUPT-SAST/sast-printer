package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/gob"
	"errors"
	"fmt"
	"goprint/config"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

const (
	sessionName              = "goprint_session"
	sessionKeyUser           = "user"
	sessionKeyToken          = "token"
	sessionKeyRefreshToken   = "refresh_token"
	sessionKeyAccessExpires  = "access_token_expires_at"
	sessionKeyRefreshExpires = "refresh_token_expires_at"
	sessionKeyOAuthV2        = "oauth_v2"
)

var fallbackSessionSecret = randomSessionSecret()

func init() {
	// Register types for gob encoding/decoding in cookie sessions
	gob.Register(feishuUserInfo{})
}

// SetupSessionMiddleware configures session store and returns middleware
func SetupSessionMiddleware(cfg *config.Config) gin.HandlerFunc {
	hashKey, blockKey := sessionCookieKeys(cfg)
	store := cookie.NewStore(hashKey, blockKey)

	store.Options(sessionCookieOptions(cfg, sessionMaxAge(cfg)))

	return sessions.Sessions(sessionName, store)
}

func sessionCookieOptions(cfg *config.Config, maxAge int) sessions.Options {
	return sessions.Options{
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   sessionCookieSecure(cfg),
		SameSite: http.SameSiteLaxMode,
	}
}

func sessionCookieKeys(cfg *config.Config) ([]byte, []byte) {
	secret := fallbackSessionSecret
	if cfg != nil {
		if configured := strings.TrimSpace(cfg.Auth.Session.Secret); configured != "" {
			secret = configured
		}
	}

	hashKey := sha256.Sum256([]byte("goprint session hash key\n" + secret))
	blockKey := sha256.Sum256([]byte("goprint session block key\n" + secret))
	return hashKey[:], blockKey[:]
}

func randomSessionSecret() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("failed to generate fallback session secret: %v", err))
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func sessionMaxAge(cfg *config.Config) int {
	if cfg != nil && cfg.Auth.Session.MaxAgeSeconds > 0 {
		return cfg.Auth.Session.MaxAgeSeconds
	}
	return 86400 * 7
}

func sessionCookieSecure(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	if cfg.Auth.Session.Secure != nil {
		return *cfg.Auth.Session.Secure
	}
	return cfg.Auth.Enabled
}

// SessionAuthRequired validates session-based authentication.
func SessionAuthRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg, err := requireConfig()
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if !cfg.Auth.Enabled {
			c.Next()
			return
		}

		_, user, token, err := resolveFeishuSession(c, cfg)
		if err != nil {
			if errors.Is(err, errSessionExpired) {
				ClearSession(c)
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "session expired"})
			} else {
				log.Printf("[auth][session] Feishu validation unavailable: %v", err)
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Feishu session validation unavailable"})
			}
			return
		}
		c.Set("auth_provider", "feishu")
		c.Set("auth_user", user)
		c.Set("auth_token", token)
		c.Next()
	}
}

var errSessionExpired = errors.New("session expired")

type feishuSessionTokens struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	ExpiresIn        int64  `json:"expires_in"`
	RefreshExpiresIn int64  `json:"refresh_token_expires_in"`
}

// SetSession creates a legacy session for a validated access token.
func SetSession(c *gin.Context, user feishuUserInfo, token string) error {
	return SetSessionWithTokens(c, user, token, "", 0, 0)
}

func SetSessionWithTokens(c *gin.Context, user feishuUserInfo, token, refresh string, accessExpiresIn, refreshExpiresIn int64) error {
	return saveLoginSession(c, user, feishuSessionTokens{token, refresh, accessExpiresIn, refreshExpiresIn}, false)
}

func saveLoginSession(c *gin.Context, user feishuUserInfo, tokens feishuSessionTokens, oauthV2 bool) error {
	session := sessions.Default(c)
	session.Clear()
	session.Set(sessionKeyUser, user)
	session.Set(sessionKeyOAuthV2, oauthV2)
	storeSessionTokens(session, tokens)
	return session.Save()
}

func storeSessionTokens(session sessions.Session, tokens feishuSessionTokens) {
	now := time.Now().Unix()
	session.Set(sessionKeyToken, tokens.AccessToken)
	session.Delete(sessionKeyAccessExpires)
	if tokens.ExpiresIn > 0 {
		session.Set(sessionKeyAccessExpires, now+tokens.ExpiresIn)
	}
	if tokens.RefreshToken != "" {
		old, _ := session.Get(sessionKeyRefreshToken).(string)
		session.Set(sessionKeyRefreshToken, tokens.RefreshToken)
		if tokens.RefreshToken != old {
			session.Delete(sessionKeyRefreshExpires)
		}
		if tokens.RefreshExpiresIn > 0 {
			session.Set(sessionKeyRefreshExpires, now+tokens.RefreshExpiresIn)
		}
	}
}

func sessionValueExpired(session sessions.Session, key string) bool {
	expires, _ := session.Get(key).(int64)
	return expires > 0 && time.Now().Unix() >= expires
}

// Return the signed-cookie identity separately so CheckSession can keep the SPA
// signed in during a temporary Feishu outage without granting API access.
func resolveFeishuSession(c *gin.Context, cfg *config.Config) (feishuUserInfo, feishuUserInfo, string, error) {
	session := sessions.Default(c)
	user, _ := session.Get(sessionKeyUser).(feishuUserInfo)
	token, _ := session.Get(sessionKeyToken).(string)
	if user == (feishuUserInfo{}) || strings.TrimSpace(token) == "" {
		return user, feishuUserInfo{}, "", errSessionExpired
	}

	if !sessionValueExpired(session, sessionKeyAccessExpires) {
		fresh, err := validateFeishuToken(token, cfg)
		if err == nil {
			return user, fresh, token, nil
		}
		if !errors.Is(err, errSessionExpired) {
			return user, feishuUserInfo{}, "", err
		}
	}

	token, err := refreshFeishuSessionAccess(c, cfg)
	return user, user, token, err
}

func refreshFeishuSessionAccess(c *gin.Context, cfg *config.Config) (string, error) {
	session := sessions.Default(c)
	refresh, _ := session.Get(sessionKeyRefreshToken).(string)
	if strings.TrimSpace(refresh) == "" || sessionValueExpired(session, sessionKeyRefreshExpires) {
		return "", errSessionExpired
	}

	oauthV2, _ := session.Get(sessionKeyOAuthV2).(bool)
	tokens, err := refreshFeishuSession(c.Request.Context(), cfg, refresh, oauthV2)
	if err != nil {
		return "", err
	}
	storeSessionTokens(session, tokens)
	if err := session.Save(); err != nil {
		return "", err
	}
	c.Set("auth_token", tokens.AccessToken)
	return tokens.AccessToken, nil
}

type sessionRefresh struct {
	done   chan struct{}
	tokens feishuSessionTokens
	err    error
}

var sessionRefreshes = struct {
	sync.Mutex
	items map[[32]byte]*sessionRefresh
}{items: make(map[[32]byte]*sessionRefresh)}

func refreshFeishuSession(ctx context.Context, cfg *config.Config, token string, oauthV2 bool) (feishuSessionTokens, error) {
	key := sha256.Sum256([]byte(cfg.Auth.Feishu.AppID + "\n" + token))
	sessionRefreshes.Lock()
	if pending := sessionRefreshes.items[key]; pending != nil {
		sessionRefreshes.Unlock()
		select {
		case <-ctx.Done():
			return feishuSessionTokens{}, ctx.Err()
		case <-pending.done:
			return pending.tokens, pending.err
		}
	}
	pending := &sessionRefresh{done: make(chan struct{})}
	sessionRefreshes.items[key] = pending
	sessionRefreshes.Unlock()

	// A cancelled browser request must not consume a rotating token for other requests.
	pending.tokens, pending.err = requestFeishuRefresh(context.WithoutCancel(ctx), cfg, token, oauthV2)
	close(pending.done)
	remove := func() {
		sessionRefreshes.Lock()
		delete(sessionRefreshes.items, key)
		sessionRefreshes.Unlock()
	}
	if pending.err != nil {
		remove()
	} else {
		// Requests already sent with the previous cookie can reuse the rotated token.
		time.AfterFunc(time.Minute, remove)
	}
	return pending.tokens, pending.err
}

func ClearSession(c *gin.Context) {
	session := sessions.Default(c)
	session.Clear()
	session.Options(sessionCookieOptions(getConfig(), -1))
	if err := session.Save(); err != nil {
		log.Printf("[auth][session] failed to clear cookie: %v", err)
	}
}

// CheckSession verifies if a valid session exists.
func CheckSession(c *gin.Context) {
	cfg, err := requireConfig()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if !cfg.Auth.Enabled {
		c.JSON(http.StatusOK, gin.H{"authenticated": false, "reason": "auth disabled"})
		return
	}

	stored, user, _, err := resolveFeishuSession(c, cfg)
	if errors.Is(err, errSessionExpired) {
		ClearSession(c)
		c.JSON(http.StatusUnauthorized, gin.H{"authenticated": false, "reason": "session expired"})
		return
	}
	if err != nil {
		log.Printf("[auth][session] Feishu validation unavailable: %v", err)
		user = stored
	}

	c.JSON(http.StatusOK, gin.H{
		"authenticated": true,
		"user": gin.H{
			"open_id":    user.OpenID,
			"user_id":    user.UserID,
			"name":       user.Name,
			"avatar_url": user.Avatar,
		},
	})
}
