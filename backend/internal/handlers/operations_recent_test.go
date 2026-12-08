//go:build cgo

package handlers

import (
	"caiyun/internal/models"
	"caiyun/internal/repository"
	"caiyun/internal/services"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecentOperationsAuthenticatedSafeProjection(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.Operation{}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []models.Operation{
		{ID: "own", UserID: 7, Status: models.OperationFailed, OperationType: models.OperationTypeAccountTask, Payload: "fixture-private-payload", ExecutionToken: "fixture-private-token", IdempotencyKey: "fixture-private-key", ErrorSummary: "fixture-private-upstream"},
		{ID: "other-user", UserID: 8, Status: models.OperationRunning},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	h := NewOperationHandler(services.NewOperationService(repository.NewOperationRepository(db), nil))
	for _, signedIn := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/api/v1/operations", nil)
		if signedIn {
			c.Set("user_id", uint(7))
		}
		h.Recent(c)
		if !signedIn {
			if w.Code != 401 {
				t.Fatal("anonymous access allowed")
			}
			continue
		}
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("invalid response/cache policy")
		}
		if strings.Contains(w.Body.String(), "fixture-private") || strings.Contains(w.Body.String(), "other-user") {
			t.Fatal("private operation data leaked")
		}
		var response struct {
			Data struct {
				Operations []OperationResponse `json:"operations"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Data.Operations) != 1 || response.Data.Operations[0].ID != "own" {
			t.Fatal("invalid operation envelope")
		}
	}
}
