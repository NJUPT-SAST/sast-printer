package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkbitable "github.com/larksuite/oapi-sdk-go/v3/service/bitable/v1"
)

func TestBitableSearchChecksOwnershipAndFiltersHistory(t *testing.T) {
	owner := feishuUserInfo{OpenID: "ou_owner"}
	store := bitableJobStore{
		appToken: "app", tableID: "table", timeout: time.Second,
		client: lark.NewClient("ownership-test", "test", lark.WithHttpClient(&http.Client{Transport: sessionTestTransport(func(r *http.Request) (*http.Response, error) {
			body := `{"code":0,"tenant_access_token":"fake-tenant","expire":7200}`
			if strings.HasSuffix(r.URL.Path, "/records/search") {
				var search larkbitable.SearchAppTableRecordReqBody
				if err := json.NewDecoder(r.Body).Decode(&search); err != nil {
					t.Fatal(err)
				}
				conditions := search.Filter.Conditions
				switch *conditions[0].FieldName {
				case bitableFieldJobID:
					if *conditions[0].Operator != "is" || conditions[0].Value[0] != "17" {
						t.Fatalf("unexpected job lookup filter: %+v", conditions[0])
					}
				case bitableFieldUser:
					if len(conditions) != 2 || conditions[0].Value[0] != owner.OpenID || conditions[1].Value[0] != "queue-a" ||
						len(search.Sort) != 1 || !*search.Sort[0].Desc {
						t.Fatal("history search did not filter by owner and printer or sort newest first")
					}
				default:
					t.Fatal("unknown job filter")
				}
				body = `{"code":0,"data":{"has_more":false,"items":[
					{"record_id":"not-yours","fields":{"job_id":[{"text":"17","type":"text"}],"printer_id":[{"text":"queue-a","type":"text"}],"file_name":[{"text":"other.pdf","type":"text"}],"status":[{"text":"completed","type":"text"}],"user":[{"id":"ou_other","name":"Other"}]}},
					{"record_id":"owned","fields":{"job_id":[{"text":"17","type":"text"}],"printer_id":[{"text":"queue-a","type":"text"}],"file_name":[{"text":"mine.pdf","type":"text"}],"status":[{"text":"completed","type":"text"}],"user":[{"id":"ou_owner","name":"Owner"}]}}
				]}}`
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})})),
	}
	owned, err := store.findOwnedJob(context.Background(), owner, "17")
	if err != nil || owned == nil || *owned.RecordId != "owned" {
		t.Fatalf("owned record = %+v, err=%v", owned, err)
	}
	missing, err := store.findOwnedJob(context.Background(), feishuUserInfo{OpenID: "ou_missing"}, "17")
	if err != nil || missing != nil {
		t.Fatalf("unowned lookup returned %+v, err=%v", missing, err)
	}
	jobs, err := store.ListJobsByUser(context.Background(), owner, "queue-a", 10)
	if err != nil || len(jobs) != 1 || jobs[0]["job_id"] != "17" || jobs[0]["file_name"] != "mine.pdf" || jobs[0]["status"] != "completed" {
		t.Fatalf("filtered history = %+v, err=%v", jobs, err)
	}
}

func TestActiveWarningForPrinterParsesSearchRichTextAndExcludesSelf(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	futureExpire := now.Add(5 * time.Minute).UnixMilli()
	store := bitableJobStore{
		appToken: "app", tableID: "table", timeout: time.Second,
		client: lark.NewClient("warning-test", "test", lark.WithHttpClient(&http.Client{Transport: sessionTestTransport(func(r *http.Request) (*http.Response, error) {
			body := `{"code":0,"tenant_access_token":"fake-tenant","expire":7200}`
			if strings.HasSuffix(r.URL.Path, "/records/search") {
				body = `{"code":0,"data":{"has_more":false,"items":[
					{"record_id":"rec_self_manual","fields":{
						"job_id":[{"text":"101","type":"text"}],
						"printer_id":[{"text":"sast-printer","type":"text"}],
						"file_name":[{"text":"self.pdf","type":"text"}],
						"status":[{"text":"pending_manual_continue","type":"text"}],
						"duplex_hook":[{"text":"/manual-duplex-hooks/tok1/continue","type":"text"}],
						"duplex_expire_at":` + jsonInt64(futureExpire) + `,
						"submitted_at":` + jsonInt64(now.Add(-2*time.Minute).UnixMilli()) + `,
						"user":[{"id":"ou_alice","name":"Alice"}]
					}},
					{"record_id":"rec_other_printing","fields":{
						"job_id":[{"text":"102","type":"text"}],
						"printer_id":[{"text":"sast-printer","type":"text"}],
						"file_name":[{"text":"other.pdf","type":"text"}],
						"status":[{"text":"pending","type":"text"}],
						"submitted_at":` + jsonInt64(now.Add(-1*time.Minute).UnixMilli()) + `,
						"user":[{"id":"ou_bob","name":"Bob"}]
					}}
				]}}`
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})})),
	}

	// A third user sees Alice's manual duplex warning (manual_duplex takes precedence over printing).
	w, err := store.ActiveWarningForPrinter(context.Background(), "sast-printer", "ou_charlie", now)
	if err != nil {
		t.Fatalf("ActiveWarningForPrinter error: %v", err)
	}
	if w == nil || w.Type != "manual_duplex" || w.JobID != "101" || w.UserName != "Alice" {
		t.Fatalf("warning for Charlie = %+v, want Alice manual_duplex job 101", w)
	}

	// Alice excludes her own manual duplex job and sees Bob's printing job instead.
	wSelf, err := store.ActiveWarningForPrinter(context.Background(), "sast-printer", "ou_alice", now)
	if err != nil {
		t.Fatalf("ActiveWarningForPrinter(self) error: %v", err)
	}
	if wSelf == nil || wSelf.Type != "printing" || wSelf.JobID != "102" || wSelf.UserName != "Bob" {
		t.Fatalf("warning for Alice = %+v, want Bob printing job 102", wSelf)
	}

	// Bob excludes his own printing job and sees Alice's manual duplex job.
	wBob, err := store.ActiveWarningForPrinter(context.Background(), "sast-printer", "ou_bob", now)
	if err != nil {
		t.Fatalf("ActiveWarningForPrinter(bob) error: %v", err)
	}
	if wBob == nil || wBob.Type != "manual_duplex" || wBob.JobID != "101" {
		t.Fatalf("warning for Bob = %+v, want Alice manual_duplex job 101", wBob)
	}
}

func TestActiveWarningForPrinterReturnsNilWhenOnlyOwnJobActive(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	store := bitableJobStore{
		appToken: "app", tableID: "table", timeout: time.Second,
		client: lark.NewClient("warning-self-only", "test", lark.WithHttpClient(&http.Client{Transport: sessionTestTransport(func(r *http.Request) (*http.Response, error) {
			body := `{"code":0,"tenant_access_token":"fake-tenant","expire":7200}`
			if strings.HasSuffix(r.URL.Path, "/records/search") {
				body = `{"code":0,"data":{"has_more":false,"items":[
					{"record_id":"rec_self","fields":{
						"job_id":[{"text":"201","type":"text"}],
						"printer_id":[{"text":"sast-printer","type":"text"}],
						"status":[{"text":"pending","type":"text"}],
						"submitted_at":` + jsonInt64(now.Add(-30*time.Second).UnixMilli()) + `,
						"user":[{"id":"ou_alice","name":"Alice"}]
					}}
				]}}`
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})})),
	}

	w, err := store.ActiveWarningForPrinter(context.Background(), "sast-printer", "ou_alice", now)
	if err != nil {
		t.Fatalf("ActiveWarningForPrinter error: %v", err)
	}
	if w != nil {
		t.Fatalf("expected nil warning when only own job is active, got %+v", w)
	}
}

func jsonInt64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
