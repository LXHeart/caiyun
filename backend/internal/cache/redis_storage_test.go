package cache

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-redis/redis/v8"
)

func TestRedisStorageAtomicReservationSurvivesNewWrapper(t *testing.T) {
	bin, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server required for isolated storage integration")
	}
	dir, err := os.MkdirTemp("", "caiyun-redis-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	// macOS temporary paths can exceed the Unix socket pathname limit.
	if len(dir) > 60 {
		os.RemoveAll(dir)
		dir, err = os.MkdirTemp("/tmp", "caiyun-redis-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
	}
	socket := filepath.Join(dir, "redis.sock")
	cmd := exec.Command(bin, "--port", "0", "--unixsocket", socket, "--unixsocketperm", "700", "--save", "", "--appendonly", "no")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: socket, DialTimeout: time.Second})
	defer client.Close()
	ctx := context.Background()
	for n := 0; n < 60; n++ {
		if client.Ping(ctx).Err() == nil {
			break
		}
		if n == 59 {
			t.Fatal("fixture Redis did not start")
		}
		time.Sleep(25 * time.Millisecond)
	}
	cache := &RedisCache{client: client, ctx: ctx, operationTimeout: time.Second}
	first := NewRedisStorage(cache, "fixture-task")
	const value = `{"version":1,"result":{"dynamic_id":"fake"}}`
	var winners atomic.Int32
	var wg sync.WaitGroup
	for n := 0; n < 12; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := first.SetIfAbsent("account:1:receipt", value)
			if err != nil {
				t.Error(err)
			}
			if ok {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("reservation winners=%d", winners.Load())
	}
	second := NewRedisStorage(cache, "fixture-task")
	if got, err := second.Get("account:1:receipt"); err != nil || got != value {
		t.Fatalf("JSON string round trip failed: %v", err)
	}
	if ok, err := second.SetIfAbsent("account:1:receipt", "overwrite"); err != nil || ok {
		t.Fatal("restart overwrote reservation")
	}
	if err := second.Set("account:1:receipt", "completed"); err != nil {
		t.Fatal(err)
	}
	if got, err := first.Get("account:1:receipt"); err != nil || got != "completed" {
		t.Fatal("checkpoint not shared")
	}
	if ok, err := first.SetIfAbsent("account:2:receipt", value); err != nil || !ok {
		t.Fatal("accounts not isolated")
	}
	ttl := client.TTL(ctx, "fixture-task:account:1:receipt").Val()
	if ttl < 23*time.Hour || ttl > 24*time.Hour {
		t.Fatalf("unexpected receipt TTL %s", ttl)
	}
}
