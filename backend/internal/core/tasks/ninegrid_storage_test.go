package tasks

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"caiyun/internal/core/api"
)

func TestNineGridAllFourTaskEntriesUseSharedReceipt(t *testing.T) {
	reads := 0
	var ids []string
	for i := 0; i < 11; i++ {
		ids = append(ids, fmt.Sprintf("fixture-%d", i))
	}
	job := taskStepTestJob(t, func(req *http.Request) string {
		reads++
		switch req.URL.Path {
		case "/hcy/file/batchGet":
			var files []map[string]interface{}
			for _, id := range ids {
				files = append(files, map[string]interface{}{"srcFile": map[string]interface{}{"fileId": id, "size": 123}})
			}
			data, _ := json.Marshal(map[string]interface{}{"code": "0000", "data": map[string]interface{}{"batchFileResults": files}})
			return string(data)
		case "/hcy/file/getAuditResult":
			return `{"code":"0000","data":{"contentAuditResult":{"status":2}}}`
		case "/api/dynamic/chat/list":
			return `{"code":"0000","data":{"list":[{"dynamicId":"saved","title":"朋友圈9图","fileCount":10}]}}`
		default:
			t.Fatal("reused artwork must not create, upload or report telemetry")
			return ""
		}
	})
	job.client.SetJWTToken("h." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":{"userDomainId":"fixture-user"}}`)) + ".s")
	base := NewMemoryStore()
	store := NewScopedStorage(base, "account:1")
	owner := fmt.Sprintf("%x", sha256.Sum256([]byte("fixture-user")))
	day := time.Now().In(time.FixedZone("CST", 8*3600)).Format("20060102")
	receipt, _ := json.Marshal(map[string]interface{}{"version": 1, "owner": owner, "day": day, "result": api.NineGridResult{DynamicID: "saved", FileIDs: ids}})
	if err := store.Set("ninegrid:v1:"+owner+":"+day, string(receipt)); err != nil {
		t.Fatal(err)
	}
	apis := []*api.CaiyunAPI{
		NewFunAITask(job.client, job.logger).SetStorage(store).api,
		NewMakeWishTask(job.client, job.logger).SetStorage(store).api,
		NewTaskListTask(job.client, job.logger).SetStorage(store).api,
		NewAIStoreTask(job.client, job.logger).SetStorage(store).api,
	}
	for _, client := range apis {
		result, err := client.CompleteNineGridTask()
		if err != nil || !result.Reused || !result.DynamicVerified {
			t.Fatalf("receipt not reused: %v", err)
		}
	}
	if reads != 12 {
		t.Fatalf("expected only three verification reads per entry, got %d", reads)
	}
}

func TestReceiptStorageReservesAtomicallyAndScopesAccounts(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		t.Run(kind, func(t *testing.T) {
			var base Storage = NewMemoryStore()
			if kind == "file" {
				base = NewFileStore(t.TempDir(), nil)
			}
			first := NewScopedStorage(base, "account:1").(api.NineGridStorage)
			second := NewScopedStorage(base, "account:1").(api.NineGridStorage)
			var wins atomic.Int32
			var wg sync.WaitGroup
			for i := 0; i < 10; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					ok, err := first.SetIfAbsent("receipt", "started")
					if err != nil {
						t.Error(err)
					}
					if ok {
						wins.Add(1)
					}
				}()
			}
			wg.Wait()
			if wins.Load() != 1 {
				t.Fatalf("winners=%d", wins.Load())
			}
			if ok, err := second.SetIfAbsent("receipt", "repeat"); err != nil || ok {
				t.Fatal("new wrapper overwrote receipt")
			}
			if err := first.Set("receipt", "complete"); err != nil {
				t.Fatal(err)
			}
			if value, err := second.Get("receipt"); err != nil || value != "complete" {
				t.Fatal("lost completed state")
			}
			other := NewScopedStorage(base, "account:2").(api.NineGridStorage)
			if ok, err := other.SetIfAbsent("receipt", "other"); err != nil || !ok {
				t.Fatal("account scopes overlap")
			}
		})
	}
}
