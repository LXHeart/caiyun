package api

import (
	corehttp "caiyun/internal/core/http"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestKnowledgeCreationEventIsNotReplayedOnSameDayReuse(t *testing.T) {
	t.Setenv("CAIYUN_NATIVE_EVENT_REPORTING_ENABLED", "true")
	client := knowledgeEventFixtureClient(corehttp.WithTransport(mailRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(req.URL.Path, "/base/list") {
			t.Fatalf("reuse must not emit another creation event or create another library: %s", req.URL.Path)
		}
		name := taskKnowledgeBaseName(time.Now(), "101") + "-App"
		return mailTestResponse(req, 200, fmt.Sprintf(`{"code":"0000","data":{"baseList":[{"baseId":"today","name":%q,"baseType":1,"openLevel":0,"createBy":"fixture-user"}]}}`, name)), nil
	})))
	if err := NewCaiyunAPI(client).CreateFunAIKnowledgeBase(); err != nil {
		t.Fatal(err)
	}
}

func TestKnowledgeNewModuleEntryCreatesNewActionWithoutReplayingOldCreation(t *testing.T) {
	t.Setenv("CAIYUN_NATIVE_EVENT_REPORTING_ENABLED", "true")
	bases := map[string]map[string]interface{}{}
	creates, events := 0, 0
	client := knowledgeEventFixtureClient(corehttp.WithTransport(mailRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "dc.cmicapm.com" {
			events++
			return mailTestResponse(req, 200, `{"e":0,"web_id":"w"}`), nil
		}
		if strings.HasSuffix(req.URL.Path, "/base/list") {
			list := []map[string]interface{}{}
			for _, base := range bases {
				list = append(list, base)
			}
			body, _ := json.Marshal(map[string]interface{}{"code": "0000", "data": map[string]interface{}{"baseList": list}})
			return mailTestResponse(req, 200, string(body)), nil
		}
		if strings.HasSuffix(req.URL.Path, "/profilePhoto/list") {
			return mailTestResponse(req, 200, `{"code":"0000","data":[{"photoId":"default"}]}`), nil
		}
		if !strings.HasSuffix(req.URL.Path, "/base/create") {
			t.Fatal("unexpected scoped creation request")
		}
		var body map[string]interface{}
		_ = json.NewDecoder(req.Body).Decode(&body)
		name := body["name"].(string)
		if utf8.RuneCountInString(name) > 25 || bases[name] != nil {
			t.Fatal("scoped library name is invalid or duplicated")
		}
		creates++
		bases[name] = map[string]interface{}{"baseId": fmt.Sprint(creates), "name": name, "baseType": 1, "openLevel": 0, "createBy": "fixture-user"}
		return mailTestResponse(req, 200, fmt.Sprintf(`{"code":"0000","data":{"base":{"baseId":%q}}}`, fmt.Sprint(creates))), nil
	})))
	api := NewCaiyunAPI(client)
	for _, entries := range [][]string{{"main", "timed"}, {"timed", "main", " main "}, {"timed"}, {"timed"}} {
		if err := api.CreateFunAIKnowledgeBase(entries...); err != nil {
			t.Fatal(err)
		}
	}
	if creates != 2 || events != 0 {
		t.Fatalf("creates=%d events=%d", creates, events)
	}
}

func TestKnowledgeNativeReuseRequiresConfirmedCurrentOwner(t *testing.T) {
	t.Setenv("CAIYUN_NATIVE_EVENT_REPORTING_ENABLED", "true")
	for _, owner := range []string{"", "foreign-owner"} {
		t.Run(owner, func(t *testing.T) {
			client := knowledgeEventFixtureClient(corehttp.WithTransport(mailRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if !strings.HasSuffix(req.URL.Path, "/base/list") {
					t.Fatal("unconfirmed owner must not report or modify the library")
				}
				name := taskKnowledgeBaseName(time.Now(), "101") + "-App"
				return mailTestResponse(req, 200, fmt.Sprintf(`{"code":"0000","data":{"baseList":[{"baseId":"not-owned","name":%q,"baseType":1,"openLevel":0,"createBy":%q}]}}`, name, owner)), nil
			})))
			if err := NewCaiyunAPI(client).CreateFunAIKnowledgeBase(); err == nil {
				t.Fatal("unconfirmed ownership was accepted")
			}
		})
	}
}

func TestKnowledgeWithoutTelemetryStillRejectsCreationFailure(t *testing.T) {
	t.Setenv("CAIYUN_NATIVE_EVENT_REPORTING_ENABLED", "true")
	for _, reply := range []string{`{"code":"0000"}`, `{"code":"0000","success":false,"data":{"base":{"baseId":"bad"}}}`, `{"code":"1001"}`} {
		t.Run(reply, func(t *testing.T) {
			client := knowledgeEventFixtureClient(corehttp.WithTransport(mailRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Hostname() == "dc.cmicapm.com" {
					return mailTestResponse(req, 200, `{"e":0,"web_id":"w"}`), nil
				}
				if strings.HasSuffix(req.URL.Path, "/base/list") {
					return mailTestResponse(req, 200, `{"code":"0000","data":{"baseList":[]}}`), nil
				}
				if strings.HasSuffix(req.URL.Path, "/profilePhoto/list") {
					return mailTestResponse(req, 200, `{"code":"0000","data":[{"photoId":"official-default"}]}`), nil
				}
				if !strings.HasSuffix(req.URL.Path, "/base/create") {
					t.Fatal("unexpected create request")
				}
				return mailTestResponse(req, 200, reply), nil
			})))
			if err := NewCaiyunAPI(client).CreateFunAIKnowledgeBase(); err == nil {
				t.Fatal("event acknowledgement masked a failed creation")
			}
		})
	}
}

func knowledgeEventFixtureClient(options ...corehttp.ClientOption) *corehttp.Client {
	client := corehttp.NewClient(options...)
	client.SetMarketAccount("13800000000")
	client.SetAuth("fixture-basic")
	client.SetJWTToken("h." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":{"userDomainId":"fixture-user"}}`)) + ".s")
	return client
}
