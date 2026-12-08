package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// NineGridStorage is account-scoped in production. SetIfAbsent must be atomic
// across workers; a reservation remains after an ambiguous write or process exit.
type NineGridStorage interface {
	Get(string) (string, error)
	Set(string, string) error
	Delete(string) error
	SetIfAbsent(string, string) (bool, error)
}

var ErrNineGridNeedsReview = errors.New("九宫格已有执行记录，结果待复查；为避免重复上传，本日不再自动创建")

type nineGridReceipt struct {
	Version int             `json:"version"`
	Owner   string          `json:"owner"`
	Day     string          `json:"day"`
	Result  *NineGridResult `json:"result,omitempty"`
}

// Unsupported stores fail before network writes instead of silently dropping
// the reservation. The default memory store is only a per-instance fallback.
func (api *CaiyunAPI) SetNineGridStorage(store interface{}) {
	api.nineGridStore, _ = store.(NineGridStorage)
}

func (api *CaiyunAPI) completeNineGridTask(wait func(time.Duration)) (*NineGridResult, error) {
	return api.completeNineGridTaskAt(wait, time.Now())
}

func (api *CaiyunAPI) completeNineGridTaskAt(wait func(time.Duration), now time.Time) (*NineGridResult, error) {
	uid := strings.TrimSpace(api.client.GetUserDomainID())
	if uid == "" {
		return nil, fmt.Errorf("九宫格缺少账号上下文")
	}
	if api.nineGridStore == nil {
		return nil, fmt.Errorf("九宫格缺少支持原子预约的任务存储，未创建作品")
	}
	owner := fmt.Sprintf("%x", sha256.Sum256([]byte(uid)))
	day := now.In(time.FixedZone("CST", 8*3600)).Format("20060102")
	key := "ninegrid:v1:" + owner + ":" + day
	receipt := nineGridReceipt{Version: 1, Owner: owner, Day: day}
	initial, _ := json.Marshal(receipt)
	reserved, err := api.nineGridStore.SetIfAbsent(key, string(initial))
	if err != nil {
		return nil, fmt.Errorf("九宫格执行记录不可用，未创建作品: %w", err)
	}
	if !reserved {
		raw, err := api.nineGridStore.Get(key)
		if err != nil {
			return nil, fmt.Errorf("九宫格执行记录读取失败，未重复创建: %w", err)
		}
		if json.Unmarshal([]byte(raw), &receipt) != nil || receipt.Version != 1 || receipt.Owner != owner || receipt.Day != day {
			return nil, fmt.Errorf("九宫格执行记录校验失败，未重复创建")
		}
		result := receipt.Result
		if result == nil || len(result.FileIDs) != 11 || result.DynamicID == "" {
			return result, ErrNineGridNeedsReview
		}
		result.Reused = true
		if err := api.VerifyNineGridResult(result); err != nil {
			return result, fmt.Errorf("九宫格已有作品复查失败，未重复创建: %w", err)
		}
		return result, nil
	}
	checkpoint := func(result *NineGridResult) error {
		receipt.Result = result
		data, err := json.Marshal(receipt)
		if err == nil {
			err = api.nineGridStore.Set(key, string(data))
		}
		if err != nil {
			return fmt.Errorf("九宫格执行记录保存失败，停止后续创建: %w", err)
		}
		return nil
	}
	started := false
	result, actionErr := api.createNineGridTask(wait, func() { started = true }, checkpoint)
	if !started {
		// Permission failures happened before any cloud mutation, so retrying the
		// read-only preflight is safe. A failed delete leaves the reservation intact.
		if err := api.nineGridStore.Delete(key); err != nil {
			actionErr = errors.Join(actionErr, fmt.Errorf("清理未执行预约失败: %w", err))
		}
		return result, actionErr
	}
	return result, errors.Join(actionErr, checkpoint(result))
}

type nineGridMemoryStorage struct {
	mu     sync.Mutex
	values map[string]string
}

func newNineGridMemoryStorage() *nineGridMemoryStorage {
	return &nineGridMemoryStorage{values: map[string]string{}}
}
func (s *nineGridMemoryStorage) Get(k string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.values[k], nil
}
func (s *nineGridMemoryStorage) Set(k, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[k] = v
	return nil
}
func (s *nineGridMemoryStorage) Delete(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, k)
	return nil
}
func (s *nineGridMemoryStorage) SetIfAbsent(k, v string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.values[k]; ok {
		return false, nil
	}
	s.values[k] = v
	return true, nil
}
