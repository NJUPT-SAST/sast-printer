package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"goprint/config"
)

func browserOAuthTokens(ctx context.Context, cfg *config.Config, fields map[string]string) (feishuSessionTokens, error) {
	endpoint := strings.TrimSpace(cfg.Auth.Feishu.TokenURL)
	if endpoint == "" {
		endpoint = "https://open.feishu.cn/open-apis/authen/v2/oauth/token"
	}
	fields["client_id"] = cfg.Auth.Feishu.AppID
	fields["client_secret"] = cfg.Auth.Feishu.AppSecret
	body, err := json.Marshal(fields)
	if err != nil {
		return feishuSessionTokens{}, err
	}
	response := struct {
		feishuSessionTokens
		Code  int    `json:"code"`
		Error string `json:"error"`
	}{}
	status, err := feishuAuthRequest(ctx, cfg, http.MethodPost, endpoint, "", bytes.NewReader(body), &response)
	if err != nil {
		return feishuSessionTokens{}, err
	}
	if status == http.StatusUnauthorized || response.Error == "invalid_grant" ||
		(response.Code == 20026 || response.Code == 20037 || response.Code == 20073) {
		return feishuSessionTokens{}, errSessionExpired
	}
	if status/100 != 2 || response.Code != 0 || response.Error != "" || response.AccessToken == "" {
		return feishuSessionTokens{}, fmt.Errorf("Feishu OAuth token request failed (HTTP %d, code %d)", status, response.Code)
	}
	return response.feishuSessionTokens, nil
}

func requestFeishuRefresh(ctx context.Context, cfg *config.Config, refresh string, oauthV2 bool) (feishuSessionTokens, error) {
	if oauthV2 {
		return browserOAuthTokens(ctx, cfg, map[string]string{"grant_type": "refresh_token", "refresh_token": refresh})
	}
	sdk, err := newFeishuSDKClient(cfg)
	if err != nil {
		return feishuSessionTokens{}, err
	}
	resp, err := sdk.refreshAccessToken(ctx, refresh)
	if err != nil {
		return feishuSessionTokens{}, err
	}
	if resp != nil && resp.Success() && resp.Data != nil && resp.Data.AccessToken != "" {
		t := resp.Data
		return feishuSessionTokens{t.AccessToken, t.RefreshToken, t.ExpiresIn, t.RefreshExpiresIn}, nil
	}
	if resp != nil && (resp.Code == 20026 || resp.Code == 20037 || resp.Code == 20073 ||
		(resp.ApiResp != nil && resp.StatusCode == http.StatusUnauthorized)) {
		return feishuSessionTokens{}, errSessionExpired
	}
	if resp == nil {
		return feishuSessionTokens{}, fmt.Errorf("empty Feishu refresh response")
	}
	return feishuSessionTokens{}, fmt.Errorf("Feishu refresh failed (code %d)", resp.Code)
}

func feishuAuthRequest(ctx context.Context, cfg *config.Config, method, url, token string, body io.Reader, response any) (int, error) {
	timeout, err := time.ParseDuration(cfg.Auth.Feishu.RequestTimeout)
	if err != nil || timeout <= 0 {
		timeout = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
		return resp.StatusCode, fmt.Errorf("Feishu auth service returned HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return resp.StatusCode, nil
	}
	return resp.StatusCode, json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(response)
}
