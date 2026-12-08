//go:build cgo

package services

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"caiyun/internal/core/api"
	corehttp "caiyun/internal/core/http"
	"caiyun/internal/core/logger"
	"caiyun/internal/models"
	"caiyun/internal/repository"
)

func TestTaskResultsPersistBeforeNextTaskStarts(t *testing.T) {
	_, _, db := newOperationServiceTest(t)
	if err := db.AutoMigrate(&models.TaskLog{}); err != nil {
		t.Fatal(err)
	}
	recorder := newTaskResultRecorder(repository.NewTaskLogRepository(db), &models.Account{ID: 11, UserID: 7})
	previous := defaultTaskCatalog
	t.Cleanup(func() { defaultTaskCatalog = previous })
	defaultTaskCatalog = &TaskCatalog{definitions: map[string]TaskDefinition{
		"first": {Code: "first", execute: func(*TaskRunner) *TaskResult {
			return &TaskResult{TaskType: "first", Status: "success", Message: "finished"}
		}},
		"second": {Code: "second", execute: func(*TaskRunner) *TaskResult {
			var rows []models.TaskLog
			if err := db.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].TaskType != "first" {
				t.Fatalf("completed task unavailable while next starts: %v %#v", err, rows)
			}
			return &TaskResult{TaskType: "second", Status: "pending", Message: "requires official condition"}
		}},
	}, aliases: map[string]string{}}
	client := corehttp.NewClient(corehttp.WithTransport(miguRunnerTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Request: req, Body: io.NopCloser(strings.NewReader(`{"code":0,"result":{"total":100,"receiveList":[]}}`))}, nil
	})))
	runner := &TaskRunner{api: api.NewCaiyunAPI(client), logger: logger.NewLogger(logger.LevelError), onResult: func(result TaskResult) { recorder.Record(result) }}
	results := runner.RunSelectedContext(context.Background(), []string{"first", "second"})
	var count int64
	db.Model(&models.TaskLog{}).Count(&count)
	if len(results) != 2 || count != 2 || len(recorder.errors) != 0 {
		t.Fatalf("results=%d saved=%d errors=%v", len(results), count, recorder.errors)
	}
}

func TestTaskRecorderReconcilesExactRowAndPreservesStatuses(t *testing.T) {
	_, _, db := newOperationServiceTest(t)
	if err := db.AutoMigrate(&models.TaskLog{}); err != nil {
		t.Fatal(err)
	}
	repo := repository.NewTaskLogRepository(db)
	r := newTaskResultRecorder(repo, &models.Account{ID: 11, UserID: 7})
	results := []TaskResult{{TaskType: "skip", Status: "skipped"}, {TaskType: "signin", Status: "success"}, {TaskType: "waiting", Status: "pending"}, {TaskType: "broken", Status: "failed"}, {TaskType: "receive", Status: "success"}}
	for _, result := range results {
		r.Record(result)
	}
	other := &models.TaskLog{UserID: 7, AccountID: 11, TaskType: "signin", Status: "success"}
	if err := repo.Create(other); err != nil {
		t.Fatal(err)
	}
	r.AssignCloudGain(results, 25)
	var rows []models.TaskLog
	db.Order("id ASC").Find(&rows)
	if len(rows) != 5 || rows[0].CloudGained != 0 || rows[1].Status != "pending" || rows[2].Status != "failed" || rows[3].CloudGained != 25 || rows[4].CloudGained != 0 || results[4].CloudGained != 25 {
		t.Fatalf("wrong reconciliation: %#v", rows)
	}
	if err := repo.UpdateCloudGainedByID(other.ID, 8, 11, 99); err == nil {
		t.Fatal("updated another owner's row")
	}
}

func TestTaskRecorderExplicitGainAndPersistenceFailure(t *testing.T) {
	_, _, db := newOperationServiceTest(t)
	if err := db.AutoMigrate(&models.TaskLog{}); err != nil {
		t.Fatal(err)
	}
	r := newTaskResultRecorder(repository.NewTaskLogRepository(db), &models.Account{ID: 11, UserID: 7})
	results := []TaskResult{{TaskType: "signin", Status: "success", CloudGained: 3}, {TaskType: "receive", Status: "success"}}
	for _, item := range results {
		r.Record(item)
	}
	r.AssignCloudGain(results, 15)
	if results[0].CloudGained != 3 || results[1].CloudGained != 0 {
		t.Fatal("overwrote explicit gains")
	}
	if err := db.Migrator().DropTable(&models.TaskLog{}); err != nil {
		t.Fatal(err)
	}
	if r.Record(TaskResult{TaskType: "broken", Status: "failed"}) || len(r.errors) != 1 {
		t.Fatal("lost persistence failure")
	}
}
