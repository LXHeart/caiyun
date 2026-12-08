//go:build cgo

package services

import (
	"caiyun/internal/models"
	"context"
	"fmt"
	"testing"
	"time"
)

func TestRecentOperationsIsolatedBoundedAndActiveFirst(t *testing.T) {
	svc, _, db := newOperationServiceTest(t)
	for i := 0; i < 25; i++ {
		row := &models.Operation{ID: fmt.Sprint(i), UserID: 7, IdempotencyKey: fmt.Sprint(i), OperationType: models.OperationTypeAccountTask, Status: models.OperationSucceeded, CreatedAt: time.Now().Add(time.Duration(i) * time.Minute)}
		if i == 0 {
			row.Status = models.OperationRunning
		}
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, uid := range []uint{0, 8} {
		if err := db.Create(&models.Operation{ID: fmt.Sprintf("other-%d", uid), UserID: uid, Status: models.OperationRunning}).Error; err != nil {
			t.Fatal(err)
		}
	}
	items, err := svc.RecentForUser(context.Background(), 7)
	if err != nil || len(items) != 20 || items[0].ID != "0" || items[1].ID != "24" {
		t.Fatalf("recent ordering/count: %v %#v", err, items)
	}
	for _, item := range items {
		if item.UserID != 7 {
			t.Fatal("cross-user operation leaked")
		}
	}
	if _, err := svc.RecentForUser(context.Background(), 0); err == nil {
		t.Fatal("public access to system operations")
	}
	empty, err := svc.RecentForUser(context.Background(), 99)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatal("empty list must be nonnil")
	}
}
