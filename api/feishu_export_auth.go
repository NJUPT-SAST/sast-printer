package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"goprint/config"

	"github.com/gin-gonic/gin"
	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
)

func newFeishuUserExportClient(cfg *config.Config) (*lark.Client, error) {
	// The SDK's automatic token retry does not rotate a caller-supplied token.
	return newFeishuClient(cfg, lark.WithEnableTokenCache(false), lark.WithHttpClient(feishuExportHTTPClient{http.DefaultClient}))
}

type feishuExportHTTPClient struct{ larkcore.HttpClient }

func (client feishuExportHTTPClient) Do(req *http.Request) (*http.Response, error) {
	resp, err := client.HttpClient.Do(req)
	if err != nil {
		return resp, err
	}
	// The SDK drops the HTTP status when the error body is not JSON.
	if resp.StatusCode >= 400 && !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		_ = resp.Body.Close()
		return nil, &feishuExportAPIError{
			operation: req.Method + " " + req.URL.Path,
			status:    resp.StatusCode,
			requestID: resp.Header.Get(larkcore.HttpHeaderKeyLogId),
		}
	}
	return resp, nil
}

type feishuExportAccess struct {
	token   string
	refresh func() (string, error)
}

func userFeishuExportAccess(c *gin.Context, cfg *config.Config, token string) *feishuExportAccess {
	return &feishuExportAccess{
		token: token,
		refresh: func() (string, error) {
			return refreshFeishuSessionAccess(c, cfg)
		},
	}
}

// The export owns one refresh attempt. Retrying here keeps its existing ticket
// and never replays submission to CUPS.
func callFeishuExport[T any](access *feishuExportAccess, call func(...larkcore.RequestOptionFunc) (T, error)) (T, error) {
	if access.token == "" {
		return call()
	}

	result, err := call(larkcore.WithUserAccessToken(access.token))
	if !isRejectedFeishuUserToken(err) {
		return result, err
	}
	invalidateFeishuToken(access.token)
	if access.refresh == nil {
		return result, errSessionExpired
	}

	refresh := access.refresh
	access.refresh = nil
	token, err := refresh()
	if err != nil {
		return result, fmt.Errorf("refresh Feishu session for export: %w", err)
	}
	access.token = token
	result, err = call(larkcore.WithUserAccessToken(token))
	if isRejectedFeishuUserToken(err) {
		invalidateFeishuToken(token)
		return result, errSessionExpired
	}
	return result, err
}

type feishuExportAPIError struct {
	operation string
	status    int
	code      int
	message   string
	requestID string
}

func (e *feishuExportAPIError) Error() string {
	return fmt.Sprintf("%s: Feishu HTTP %d code=%d msg=%s request_id=%s", e.operation, e.status, e.code, e.message, e.requestID)
}

func isRejectedFeishuUserToken(err error) bool {
	var apiErr *feishuExportAPIError
	return errors.As(err, &apiErr) && feishuUserTokenRejected(apiErr.status, apiErr.code, apiErr.message)
}

func feishuUserTokenRejected(status, code int, message string) bool {
	switch code {
	case 99991663, 99991664: // invalid tenant or app access token
		return false
	case 99991668, 99991671: // invalid user access token or invalid access token
		return true
	}
	if status == http.StatusUnauthorized {
		return true
	}
	message = strings.ToLower(strings.ReplaceAll(message, "_", " "))
	return (strings.Contains(message, "access token") && strings.Contains(message, "expired")) ||
		strings.Contains(message, "用户访问凭证已过期")
}

func feishuExportResponseError(operation string, resp *larkcore.ApiResp, codeError larkcore.CodeError, callErr error) error {
	if resp.StatusCode/100 == 2 && codeError.Code == 0 {
		return callErr
	}
	return &feishuExportAPIError{operation, resp.StatusCode, codeError.Code, codeError.Msg, resp.RequestId()}
}

func feishuDownloadError(resp *larkcore.ApiResp, codeError larkcore.CodeError, callErr error) error {
	// The SDK treats every HTTP 200 download as a file, including Feishu's
	// JSON error envelope. Catch that before writing it to a PDF.
	if resp.StatusCode == http.StatusOK && strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(resp.RawBody, &codeError); err != nil || codeError.Code == 0 {
			return fmt.Errorf("Feishu export download returned JSON instead of a PDF")
		}
	}
	return feishuExportResponseError("download export", resp, codeError, callErr)
}

func writeFeishuExportError(c *gin.Context, err error) {
	status := feishuExportHTTPStatus(err)
	code := "feishu_export_failed"
	if errors.Is(err, errSessionExpired) {
		ClearSession(c)
		code = "feishu_session_expired"
	}
	c.JSON(status, gin.H{
		"error":      "failed to export feishu document",
		"error_code": code,
		"details":    err.Error(),
	})
}
