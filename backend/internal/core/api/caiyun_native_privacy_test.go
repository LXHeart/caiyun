package api

import (
	corehttp "caiyun/internal/core/http"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestKnowledgeCreationNeverReportsIdentity(t *testing.T) {
	for _, setting := range []string{"", "false", "true"} {
		t.Run(setting, func(t *testing.T) {
			t.Setenv("CAIYUN_NATIVE_EVENT_REPORTING_ENABLED", setting)
			calls := 0
			client := knowledgeEventFixtureClient(corehttp.WithTransport(mailRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Hostname() != "ai.yun.139.com" {
					t.Fatal("unexpected identity destination")
				}
				var body map[string]interface{}
				if json.NewDecoder(req.Body).Decode(&body) != nil {
					t.Fatal("invalid payload")
				}
				if body["user_unique_id"] != nil || body["events"] != nil {
					t.Fatal("telemetry payload in business request")
				}
				switch {
				case strings.HasSuffix(req.URL.Path, "/base/list"):
					return mailTestResponse(req, 200, `{"code":"0000","data":{"baseList":[]}}`), nil
				case strings.HasSuffix(req.URL.Path, "/profilePhoto/list"):
					return mailTestResponse(req, 200, `{"code":"0000","data":[{"photoId":"default"}]}`), nil
				case strings.HasSuffix(req.URL.Path, "/base/create"):
					if body["openLevel"] != float64(0) {
						t.Fatal("library is not private")
					}
					return mailTestResponse(req, 200, `{"code":"0000","data":{"base":{"baseId":"created"}}}`), nil
				}
				t.Fatal("unexpected operation")
				return nil, nil
			})))
			if err := NewCaiyunAPI(client).CreateFunAIKnowledgeBase("main", "timed"); err != nil || calls != 3 {
				t.Fatalf("calls=%d error=%v", calls, err)
			}
		})
	}
}
