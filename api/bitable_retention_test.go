package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
)

func TestPruneJobHistoryCollectsAllPagesBeforeDeleting(t *testing.T) {
	cutoff := time.Date(2026, 9, 1, 3, 0, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	calls := 0
	failedPage := true
	store := bitableJobStore{
		appToken: "app", tableID: "table", timeout: time.Second,
		client: lark.NewClient("retention-test", "test", lark.WithHttpClient(&http.Client{Transport: sessionTestTransport(func(r *http.Request) (*http.Response, error) {
			body := ""
			switch {
			case strings.HasSuffix(r.URL.Path, "/tenant_access_token/internal"):
				body = `{"code":0,"tenant_access_token":"fake-tenant","expire":7200}`
			case strings.HasSuffix(r.URL.Path, "/records/search"):
				calls++
				if r.URL.Query().Get("page_token") != "" {
					if failedPage {
						body = `{"code":1,"msg":"unavailable"}`
					} else {
						body = fmt.Sprintf(`{"code":0,"data":{"has_more":false,"items":[{"record_id":"old-2","fields":{"job_id":"2","submitted_at":%d}},{"record_id":"undated","fields":{"job_id":"3"}}]}}`, cutoff.Add(-time.Millisecond).UnixMilli())
					}
				} else {
					body = fmt.Sprintf(`{"code":0,"data":{"has_more":true,"page_token":"next","items":[{"record_id":"old-1","fields":{"job_id":"1","submitted_at":%d}},{"record_id":"at-cutoff","fields":{"job_id":"4","submitted_at":%d}}]}}`, cutoff.Add(-time.Hour).UnixMilli(), cutoff.UnixMilli())
				}
			case strings.HasSuffix(r.URL.Path, "/records/batch_delete"):
				var req struct{ Records []string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Fatal(err)
				}
				if failedPage || calls != 4 || !reflect.DeepEqual(req.Records, []string{"old-1", "old-2"}) {
					t.Fatalf("unexpected deletion after %d searches: %v", calls, req.Records)
				}
				body = `{"code":0,"data":{"records":[{"record_id":"old-1","deleted":true},{"record_id":"old-2","deleted":true}]}}`
			default:
				t.Fatalf("unexpected Feishu endpoint: %s", r.URL.Path)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})})),
	}
	if deleted, err := store.pruneJobHistory(context.Background(), cutoff); deleted != 0 || err == nil {
		t.Fatalf("partial search deleted %d, error=%v", deleted, err)
	}
	failedPage = false
	if deleted, err := store.pruneJobHistory(context.Background(), cutoff); deleted != 2 || err != nil {
		t.Fatalf("complete search deleted %d, error=%v", deleted, err)
	}
}

func TestJobRetentionCalendarMonthEnd(t *testing.T) {
	now := time.Date(2026, 5, 31, 3, 0, 0, 0, time.UTC)
	want := time.Date(2026, 2, 28, 3, 0, 0, 0, time.UTC)
	if cutoff := jobRetentionCutoff(now); !cutoff.Equal(want) {
		t.Fatalf("cutoff = %v, want %v", cutoff, want)
	}
}
