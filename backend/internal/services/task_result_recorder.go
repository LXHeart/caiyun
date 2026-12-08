package services

import (
	"context"
	"fmt"
	"time"

	"caiyun/internal/models"
	"caiyun/internal/repository"
)

type taskResultRecorder struct {
	repo    *repository.TaskLogRepository
	account *models.Account
	rows    []*models.TaskLog
	errors  []string
}

func newTaskResultRecorder(repo *repository.TaskLogRepository, account *models.Account) *taskResultRecorder {
	return &taskResultRecorder{repo: repo, account: account}
}

func (r *taskResultRecorder) Record(result TaskResult) bool {
	if result.Status == "skipped" {
		r.rows = append(r.rows, nil)
		return false
	}
	entry := &models.TaskLog{UserID: r.account.UserID, AccountID: r.account.ID,
		TaskType: result.TaskType, Status: result.Status, Message: result.Message,
		CloudGained: result.CloudGained, MiguNotesGained: result.MiguNotesGained, ExecutionTime: result.ExecutionTime}
	// Save already completed work even if the task context was just canceled.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.repo.WithContext(ctx).Create(entry); err != nil {
		r.rows = append(r.rows, nil)
		r.errors = append(r.errors, fmt.Sprintf("task_log:%s:%v", result.TaskType, err))
		return false
	}
	r.rows = append(r.rows, entry)
	return true
}

func (r *taskResultRecorder) AssignCloudGain(results []TaskResult, total int) {
	if total <= 0 {
		return
	}
	for _, result := range results {
		if result.CloudGained > 0 {
			return
		}
	}
	for _, code := range []string{"receive", "signin"} {
		for i, result := range results {
			if result.TaskType != code || result.Status != "success" {
				continue
			}
			results[i].CloudGained = total
			if i >= len(r.rows) || r.rows[i] == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := r.repo.WithContext(ctx).UpdateCloudGainedByID(r.rows[i].ID, r.account.UserID, r.account.ID, total)
			cancel()
			if err != nil {
				r.errors = append(r.errors, fmt.Sprintf("task_log_update:%s:%v", code, err))
			}
			return
		}
	}
}
