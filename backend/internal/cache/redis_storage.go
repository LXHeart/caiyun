package cache

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/go-redis/redis/v8"
)

// RedisStorage Redis存储实现（实现tasks.Storage接口）
type RedisStorage struct {
	cache  *RedisCache
	prefix string
}

// NewRedisStorage 创建Redis存储
func NewRedisStorage(cache *RedisCache, prefix string) *RedisStorage {
	return &RedisStorage{
		cache:  cache,
		prefix: prefix,
	}
}

// Get 获取值
func (rs *RedisStorage) Get(key string) (string, error) {
	var value string
	fullKey := rs.getKey(key)
	if err := rs.cache.Get(fullKey, &value); err != nil {
		if errors.Is(err, redis.Nil) {
			return "", nil
		}
		return "", fmt.Errorf("读取任务存储失败: %w", err)
	}
	return value, nil
}

// Set 设置值
func (rs *RedisStorage) Set(key, value string) error {
	fullKey := rs.getKey(key)
	// 设置24小时过期时间
	return rs.cache.Set(fullKey, value, 24*time.Hour)
}

// SetIfAbsent uses the same JSON string encoding as Set/Get. A full-day TTL
// retains ambiguous attempts across worker restarts and concurrent task runs.
func (rs *RedisStorage) SetIfAbsent(key, value string) (bool, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return false, err
	}
	return rs.cache.SetNX(rs.getKey(key), string(data), 24*time.Hour)
}

// Delete 删除值
func (rs *RedisStorage) Delete(key string) error {
	fullKey := rs.getKey(key)
	return rs.cache.Del(fullKey)
}

// getKey 获取完整键名
func (rs *RedisStorage) getKey(key string) string {
	return fmt.Sprintf("%s:%s", rs.prefix, key)
}
