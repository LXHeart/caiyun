package api

import (
	corehttp "caiyun/internal/core/http"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

type brokenNineGridStore struct {
	*nineGridMemoryStorage
	reserveErr, loadErr, saveErr bool
}

func (s *brokenNineGridStore) SetIfAbsent(k, v string) (bool, error) {
	if s.reserveErr {
		return false, errors.New("offline")
	}
	return s.nineGridMemoryStorage.SetIfAbsent(k, v)
}
func (s *brokenNineGridStore) Get(k string) (string, error) {
	if s.loadErr {
		return "", errors.New("offline")
	}
	return s.nineGridMemoryStorage.Get(k)
}
func (s *brokenNineGridStore) Set(k, v string) error {
	if s.saveErr {
		return errors.New("offline")
	}
	return s.nineGridMemoryStorage.Set(k, v)
}
func TestNineGridReceiptFailureNeverStartsNetwork(t *testing.T) {
	for _, mode := range []string{"reserve", "load", "malformed", "wrong-owner", "wrong-day", "partial", "unsupported"} {
		t.Run(mode, func(t *testing.T) {
			client := knowledgeEventFixtureClient(corehttp.WithTransport(mailRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Fatal("invalid receipt must not touch network")
				return nil, nil
			})))
			store := &brokenNineGridStore{nineGridMemoryStorage: newNineGridMemoryStorage()}
			job := NewCaiyunAPI(client)
			job.SetNineGridStorage(store)
			// Seed through the production reservation path with a preflight that cannot mutate.
			now := time.Date(2026, 12, 8, 0, 1, 0, 0, time.UTC)
			if mode == "reserve" {
				store.reserveErr = true
			} else if mode == "unsupported" {
				job.SetNineGridStorage(struct{}{})
			} else {
				seedClient := knowledgeEventFixtureClient(corehttp.WithTransport(mailRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					return mailTestResponse(req, 200, `{"code":"0","data":{"authStatus":1}}`), nil
				})))
				seed := NewCaiyunAPI(seedClient)
				seed.SetNineGridStorage(store)
				// A failed folder receipt leaves a reservation, no external server is called.
				_, _ = seed.completeNineGridTaskAt(func(time.Duration) {}, now)
				for k, v := range store.values {
					switch mode {
					case "load":
						store.loadErr = true
					case "malformed":
						store.values[k] = "{broken"
					case "wrong-owner", "wrong-day":
						var receipt nineGridReceipt
						_ = json.Unmarshal([]byte(v), &receipt)
						if mode == "wrong-owner" {
							receipt.Owner = "another-account"
						} else {
							receipt.Day = "19990101"
						}
						raw, _ := json.Marshal(receipt)
						store.values[k] = string(raw)
					}
				}
			}
			if _, err := job.completeNineGridTaskAt(func(time.Duration) {}, now); err == nil {
				t.Fatal("invalid state was accepted")
			}
		})
	}
}
func TestNineGridReadOnlyPreflightCanRetry(t *testing.T) {
	calls := 0
	client := knowledgeEventFixtureClient(corehttp.WithTransport(mailRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if !strings.HasSuffix(req.URL.Path, "/accredit/get") {
			t.Fatal("permission failure must not create files")
		}
		return mailTestResponse(req, 200, `{"code":"0","data":{"authStatus":0}}`), nil
	})))
	store := newNineGridMemoryStorage()
	for i := 0; i < 2; i++ {
		job := NewCaiyunAPI(client)
		job.SetNineGridStorage(store)
		if _, err := job.CompleteNineGridTask(); err == nil {
			t.Fatal("permission not checked")
		}
	}
	if calls != 2 || len(store.values) != 0 {
		t.Fatal("read-only failure was left permanently reserved")
	}
}
func TestNineGridCheckpointFailureStopsAfterFirstUpload(t *testing.T) {
	creates := 0
	client := knowledgeEventFixtureClient(corehttp.WithTransport(mailRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/accredit/get") {
			return mailTestResponse(req, 200, `{"code":"0","data":{"authStatus":1}}`), nil
		}
		if req.URL.Path != "/hcy/file/create" {
			t.Fatal("checkpoint failure continued later operations")
		}
		var body map[string]interface{}
		_ = json.NewDecoder(req.Body).Decode(&body)
		if body["type"] == "folder" {
			return mailTestResponse(req, 200, `{"code":"0000","data":{"fileId":"folder"}}`), nil
		}
		creates++
		return mailTestResponse(req, 200, `{"code":"0000","data":{"fileId":"saved","rapidUpload":true}}`), nil
	})))
	store := &brokenNineGridStore{nineGridMemoryStorage: newNineGridMemoryStorage(), saveErr: true}
	for i := 0; i < 2; i++ {
		job := NewCaiyunAPI(client)
		job.SetNineGridStorage(store)
		if _, err := job.CompleteNineGridTask(); err == nil {
			t.Fatal("storage failure hidden")
		}
	}
	if creates != 1 {
		t.Fatalf("uploads=%d", creates)
	}
}
