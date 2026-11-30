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
					{"record_id":"not-yours","fields":{"job_id":"17","printer_id":"queue-a","user":[{"id":"ou_other"}]}},
					{"record_id":"owned","fields":{"job_id":"17","printer_id":"queue-a","user":[{"id":"ou_owner"}]}}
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
	if err != nil || len(jobs) != 1 || jobs[0]["job_id"] != "17" {
		t.Fatalf("filtered history = %+v, err=%v", jobs, err)
	}
}
