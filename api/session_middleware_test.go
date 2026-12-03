package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"goprint/config"

	"github.com/gin-gonic/gin"
)

func TestSessionAuthRequiredSetsAuthTokenFromSession(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := testSessionAuthConfig(false)
	prevCfg := getConfig()
	SetConfig(cfg)
	defer SetConfig(prevCfg)

	token := "test-user-access-token"
	user := feishuUserInfo{OpenID: "ou_session_user", UserID: "u_session_user", Name: "Session User"}
	cacheFeishuTokenForTest(token, user)
	defer clearFeishuTokenCacheForTest(token)

	router := gin.New()
	router.Use(SetupSessionMiddleware(cfg))
	router.POST("/login", func(c *gin.Context) {
		if err := SetSession(c, user, token); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.Status(http.StatusNoContent)
	})
	router.GET("/protected", SessionAuthRequired(), func(c *gin.Context) {
		rawToken, tokenPresent := c.Get("auth_token")
		authUser, _ := currentAuthUser(c)
		c.JSON(http.StatusOK, gin.H{
			"token_present": tokenPresent,
			"token":         rawToken,
			"open_id":       authUser.OpenID,
		})
	})

	loginReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	loginResp := httptest.NewRecorder()
	router.ServeHTTP(loginResp, loginReq)
	if loginResp.Code != http.StatusNoContent {
		t.Fatalf("login status = %d, want %d body=%s", loginResp.Code, http.StatusNoContent, loginResp.Body.String())
	}
	cookies := loginResp.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("login did not set a session cookie")
	}

	protectedReq := httptest.NewRequest(http.MethodGet, "/protected", nil)
	for _, cookie := range cookies {
		protectedReq.AddCookie(cookie)
	}
	protectedResp := httptest.NewRecorder()
	router.ServeHTTP(protectedResp, protectedReq)
	if protectedResp.Code != http.StatusOK {
		t.Fatalf("protected status = %d, want %d body=%s", protectedResp.Code, http.StatusOK, protectedResp.Body.String())
	}

	var body struct {
		TokenPresent bool   `json:"token_present"`
		Token        string `json:"token"`
		OpenID       string `json:"open_id"`
	}
	if err := json.Unmarshal(protectedResp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode protected response: %v", err)
	}
	if !body.TokenPresent {
		t.Fatal("auth_token was not set in gin context")
	}
	if body.Token != token {
		t.Fatalf("auth_token = %q, want %q", body.Token, token)
	}
	if body.OpenID != user.OpenID {
		t.Fatalf("open_id = %q, want %q", body.OpenID, user.OpenID)
	}
}

func TestSessionMiddlewareHonorsSecureCookieConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := testSessionAuthConfig(true)
	router := gin.New()
	router.Use(SetupSessionMiddleware(cfg))
	router.POST("/login", func(c *gin.Context) {
		if err := SetSession(c, feishuUserInfo{OpenID: "ou_secure"}, "secure-token"); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.Status(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusNoContent {
		t.Fatalf("login status = %d, want %d body=%s", resp.Code, http.StatusNoContent, resp.Body.String())
	}

	setCookies := resp.Header().Values("Set-Cookie")
	if len(setCookies) == 0 {
		t.Fatal("login did not set a session cookie")
	}
	joinedCookies := strings.Join(setCookies, "\n")
	if !strings.Contains(joinedCookies, "Secure") {
		t.Fatalf("Set-Cookie header %q does not include Secure", joinedCookies)
	}
}

func testSessionAuthConfig(secure bool) *config.Config {
	secureCookie := secure
	return &config.Config{
		Auth: config.AuthConfig{
			Enabled: true,
			Session: config.SessionConfig{
				Secret:        "0123456789abcdef0123456789abcdef",
				Secure:        &secureCookie,
				MaxAgeSeconds: 3600,
			},
			Feishu: config.FeishuAuthConfig{
				AppID:         "cli_test",
				AppSecret:     "app_secret_test",
				TokenCacheTTL: "2m",
			},
		},
	}
}

func cacheFeishuTokenForTest(token string, user feishuUserInfo) {
	feishuTokenCache.Lock()
	defer feishuTokenCache.Unlock()
	feishuTokenCache.items[token] = cachedFeishuToken{
		User:      user,
		ExpiresAt: time.Now().Add(time.Hour),
	}
}

func clearFeishuTokenCacheForTest(token string) {
	feishuTokenCache.Lock()
	defer feishuTokenCache.Unlock()
	delete(feishuTokenCache.items, token)
}

type sessionTestTransport func(*http.Request) (*http.Response, error)

func (f sessionTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBrowserSessionRefreshAndOutage(t *testing.T) {
	cfg := testSessionAuthConfig(false)
	cfg.Auth.Feishu.TokenURL = "https://oauth.test/token"
	cfg.Auth.Feishu.UserInfoURL = "https://oauth.test/user"
	previous := getConfig()
	SetConfig(cfg)
	t.Cleanup(func() { SetConfig(previous) })

	oldClient := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = oldClient })
	refreshCalls := 0
	outage := false
	rejectAccess := false
	rejectRefresh := false
	http.DefaultClient = &http.Client{Transport: sessionTestTransport(func(r *http.Request) (*http.Response, error) {
		status := http.StatusOK
		body := `{"code":0,"data":{"open_id":"ou_browser"}}`
		switch r.URL.Path {
		case "/token":
			var fields map[string]string
			if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
				t.Fatal(err)
			}
			if fields["grant_type"] == "authorization_code" {
				if fields["redirect_uri"] != "https://app.test/callback" || fields["code_verifier"] != "proof" {
					t.Fatalf("OAuth exchange omitted redirect URI or PKCE verifier")
				}
				body = `{"code":0,"access_token":"first","refresh_token":"old-refresh","expires_in":900}`
			} else {
				refreshCalls++
				if rejectRefresh {
					if fields["refresh_token"] != "rotated" {
						t.Fatal("expected the rotated refresh token")
					}
					body = `{"code":99991669,"msg":"Invalid user refresh token"}`
					break
				}
				if fields["refresh_token"] != "old-refresh" {
					t.Fatal("wrong refresh token")
				}
				body = `{"code":0,"access_token":"new","refresh_token":"rotated","expires_in":900}`
			}
		case "/user":
			if outage {
				status = http.StatusServiceUnavailable
			} else if rejectAccess {
				body = `{"code":99991668,"msg":"Invalid user access token"}`
			}
		default:
			t.Fatalf("unexpected upstream path %s", r.URL.Path)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	t.Cleanup(func() {
		for _, token := range []string{"first", "new"} {
			clearFeishuTokenCacheForTest(token)
		}
	})

	r := gin.New()
	r.Use(SetupSessionMiddleware(cfg))
	r.POST("/login", ExchangeFeishuCode)
	r.GET("/session", CheckSession)
	r.GET("/protected", SessionAuthRequired(), func(c *gin.Context) {
		c.String(http.StatusOK, c.GetString("auth_token"))
	})
	request := func(method, route, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, route, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		r.ServeHTTP(response, req)
		return response
	}
	cookieFrom := func(response *httptest.ResponseRecorder, status int) *http.Cookie {
		t.Helper()
		cookies := response.Result().Cookies()
		if response.Code != status || len(cookies) != 1 {
			t.Fatalf("status = %d, want %d and session cookie, body=%s", response.Code, status, response.Body)
		}
		return cookies[0]
	}

	original := cookieFrom(request(http.MethodPost, "/login", `{"code":"login","redirect_uri":"https://app.test/callback","code_verifier":"proof"}`, nil), http.StatusOK)
	clearFeishuTokenCacheForTest("first")
	rejectAccess = true
	rotated := cookieFrom(request(http.MethodGet, "/session", "", original), http.StatusOK)
	late := request(http.MethodGet, "/protected", "", original)
	if late.Code != http.StatusOK || late.Body.String() != "new" || refreshCalls != 1 {
		t.Fatalf("old cookie after refresh: status=%d refresh attempts=%d", late.Code, refreshCalls)
	}

	clearFeishuTokenCacheForTest("new")
	outage = true
	if response := request(http.MethodGet, "/session", "", rotated); response.Code != http.StatusOK || len(response.Result().Cookies()) != 0 {
		t.Fatalf("outage should preserve the session cookie: %d %s", response.Code, response.Body)
	}
	if response := request(http.MethodGet, "/protected", "", rotated); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("outage should stop protected requests: %d %s", response.Code, response.Body)
	}

	outage = false
	rejectRefresh = true
	for _, route := range []string{"/session", "/protected"} {
		expired := cookieFrom(request(http.MethodGet, route, "", rotated), http.StatusUnauthorized)
		if expired.Name != sessionName || expired.Path != "/" || expired.MaxAge >= 0 {
			t.Fatalf("%s should delete the expired session cookie", route)
		}
	}
}
