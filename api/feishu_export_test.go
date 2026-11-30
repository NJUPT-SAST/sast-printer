package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestFeishuPreviewRefreshesRejectedToken(t *testing.T) {
	for _, tc := range []struct {
		name          string
		rejectedStep  string
		rejectStatus  int
		rejectType    string
		rejectBody    string
		refreshStatus int
		refreshBody   string
		rejectAgain   bool
		wantStatus    int
		wantRefreshes int
	}{
		{
			name: "wiki lookup", rejectedStep: "wiki", rejectStatus: 200, rejectType: "application/json",
			rejectBody: `{"code":99991671,"msg":"invalid access token"}`, wantStatus: 200, wantRefreshes: 1,
		},
		{
			name: "create", rejectedStep: "create", rejectStatus: 200, rejectType: "application/json",
			rejectBody: `{"code":99991671,"msg":"invalid access token"}`, wantStatus: 200, wantRefreshes: 1,
		},
		{
			name: "poll with plain HTTP 401", rejectedStep: "poll", rejectStatus: 401, rejectType: "text/plain",
			rejectBody: "Unauthorized", wantStatus: 200, wantRefreshes: 1,
		},
		{
			name: "download returns JSON with HTTP 200", rejectedStep: "download", rejectStatus: 200, rejectType: "application/json",
			rejectBody: `{"code":99991671,"msg":"invalid access token"}`, wantStatus: 200, wantRefreshes: 1,
		},
		{
			name: "renewed token still rejected", rejectedStep: "poll", rejectStatus: 200, rejectType: "application/json",
			rejectBody: `{"code":99991671,"msg":"invalid access token"}`, rejectAgain: true, wantStatus: 401, wantRefreshes: 1,
		},
		{
			name: "document permissions", rejectedStep: "poll", rejectStatus: 200, rejectType: "application/json",
			rejectBody: `{"code":1069902,"msg":"permission denied"}`, wantStatus: 403,
		},
		{
			name: "refresh expired", rejectedStep: "create", rejectStatus: 200, rejectType: "application/json",
			rejectBody: `{"code":99991671,"msg":"invalid access token"}`, refreshStatus: 400,
			refreshBody: `{"code":20037,"error":"invalid_grant"}`, wantStatus: 401, wantRefreshes: 1,
		},
		{
			name: "refresh temporarily unavailable", rejectedStep: "poll", rejectStatus: 401, rejectType: "text/plain",
			rejectBody: "Unauthorized", refreshStatus: 503, wantStatus: 503, wantRefreshes: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testSessionAuthConfig(false)
			cfg.Auth.Feishu.TokenURL = "https://oauth.test/token"
			cfg.Printing.TempDir = t.TempDir()
			cfg.Printing.MaxUploadBytes = 1 << 20
			cfg.Printing.MaxCopies = 10
			oldCfg := getConfig()
			SetConfig(cfg)
			t.Cleanup(func() { SetConfig(oldCfg) })

			source := filepath.Join(cfg.Printing.TempDir, "source.pdf")
			if err := createBlankPDF(source, 1); err != nil {
				t.Fatal(err)
			}
			pdf, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}

			oldToken := "old-" + strings.ReplaceAll(tc.name, " ", "-")
			newToken := "renewed"
			user := feishuUserInfo{OpenID: "ou_preview"}
			cacheFeishuTokenForTest(oldToken, user)
			t.Cleanup(func() { clearFeishuTokenCacheForTest(oldToken) })

			jsonResponse := func(status int, contentType string, body string) *http.Response {
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(body))}
			}
			refreshes, acceptedCreates := 0, 0
			attempts := map[string]int{}
			oldClient := http.DefaultClient
			t.Cleanup(func() { http.DefaultClient = oldClient })
			http.DefaultClient = &http.Client{Transport: sessionTestTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "oauth.test" {
					var payload map[string]string
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil ||
						payload["grant_type"] != "refresh_token" || payload["refresh_token"] != "refresh:"+tc.name {
						t.Fatal("unexpected refresh request")
					}
					refreshes++
					if tc.refreshStatus != 0 {
						return jsonResponse(tc.refreshStatus, "application/json", tc.refreshBody), nil
					}
					return jsonResponse(200, "application/json", `{"code":0,"access_token":"renewed","refresh_token":"rotated","expires_in":3600}`), nil
				}

				step := ""
				switch {
				case strings.HasSuffix(r.URL.Path, "/spaces/get_node"):
					step = "wiki"
				case strings.HasSuffix(r.URL.Path, "/export_tasks") && r.Method == http.MethodPost:
					step = "create"
				case strings.HasSuffix(r.URL.Path, "/export_tasks/ticket"):
					step = "poll"
				case strings.HasSuffix(r.URL.Path, "/file/file/download"):
					step = "download"
				default:
					t.Fatalf("unexpected export request %s %s", r.Method, r.URL)
				}
				attempts[step]++
				expectedToken := oldToken
				if refreshes > 0 {
					expectedToken = newToken
				}
				if r.Header.Get("Authorization") != "Bearer "+expectedToken {
					t.Fatalf("%s used the wrong access token", step)
				}
				if step == tc.rejectedStep && (attempts[step] == 1 || tc.rejectAgain) {
					return jsonResponse(tc.rejectStatus, tc.rejectType, tc.rejectBody), nil
				}
				switch step {
				case "wiki":
					return jsonResponse(200, "application/json", `{"code":0,"data":{"node":{"obj_token":"test","obj_type":"docx","title":"Wiki fixture"}}}`), nil
				case "create":
					acceptedCreates++
					return jsonResponse(200, "application/json", `{"code":0,"data":{"ticket":"ticket"}}`), nil
				case "poll":
					return jsonResponse(200, "application/json", `{"code":0,"data":{"result":{"job_status":0,"file_token":"file"}}}`), nil
				default:
					return &http.Response{
						StatusCode: 200, Header: http.Header{"Content-Type": {"application/pdf"}},
						Body: io.NopCloser(bytes.NewReader(pdf)),
					}, nil
				}
			})}

			router := gin.New()
			router.Use(SetupSessionMiddleware(cfg))
			router.POST("/login", func(c *gin.Context) {
				if err := saveLoginSession(c, user, feishuSessionTokens{
					AccessToken: oldToken, RefreshToken: "refresh:" + tc.name, ExpiresIn: 3600,
				}, true); err != nil {
					t.Fatal(err)
				}
				c.Status(http.StatusNoContent)
			})
			router.POST("/api/jobs/preview/feishu", SessionAuthRequired(), PreviewFeishuDocument)
			router.POST("/api/jobs/feishu", SessionAuthRequired(), SubmitFeishuPrintJob)
			login := httptest.NewRecorder()
			router.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/login", nil))
			link := "https://example.feishu.cn/docx/test"
			if tc.rejectedStep == "wiki" {
				link = "https://example.feishu.cn/wiki/test"
			}
			req := httptest.NewRequest(http.MethodPost, "/api/jobs/preview/feishu",
				strings.NewReader(`{"url":"`+link+`"}`))
			req.AddCookie(login.Result().Cookies()[0])
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)

			if response.Code != tc.wantStatus || refreshes != tc.wantRefreshes {
				t.Fatalf("status=%d refreshes=%d, want %d/%d, body=%q", response.Code, refreshes, tc.wantStatus, tc.wantRefreshes, response.Body.Bytes())
			}
			if tc.wantStatus == 200 {
				if acceptedCreates != 1 || attempts[tc.rejectedStep] != 2 || !bytes.Equal(response.Body.Bytes(), pdf) ||
					len(response.Result().Cookies()) != 1 {
					t.Fatalf("did not resume original export with fresh session: creates=%d attempts=%v", acceptedCreates, attempts)
				}
			}
			if tc.name == "create" {
				id := response.Header().Get(feishuPreviewHeader)
				if id == "" {
					t.Fatal("preview response did not include its ID")
				}
				cacheFeishuTokenForTest(newToken, user)
				defer clearFeishuTokenCacheForTest(newToken)
				print := httptest.NewRequest(http.MethodPost, "/api/jobs/feishu",
					strings.NewReader(`{"url":"`+link+`","preview_id":"`+id+`","printer_id":"missing-test-printer"}`))
				print.AddCookie(response.Result().Cookies()[0])
				result := httptest.NewRecorder()
				router.ServeHTTP(result, print)
				// Reaching printer validation proves that the retained PDF passed the print path.
				if result.Code != http.StatusNotFound || acceptedCreates != 1 || attempts["download"] != 1 {
					t.Fatalf("print did not reuse preview: status=%d calls=%v body=%s", result.Code, attempts, result.Body)
				}
			}
			if tc.wantStatus == 503 && len(response.Result().Cookies()) != 0 {
				t.Fatal("transient refresh failure changed the browser session")
			}
		})
	}
}
