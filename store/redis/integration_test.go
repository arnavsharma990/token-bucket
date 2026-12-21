package redis

import (
	"context"
	"os"
	"testing"
	"time"

	tokenbucket "github.com/arnavsharma990/token-bucket"
)

// TestIntegrationRealRedis runs the store against a real Redis when
// TB_REDIS_ADDR is set, e.g.:
//
//	TB_REDIS_ADDR=127.0.0.1:6379 go test ./store/redis/ -run Integration -v
//
// It verifies the Lua CAS script on an actual server, which the RESP fake
// cannot do.
func TestIntegrationRealRedis(t *testing.T) {
	addr := os.Getenv("TB_REDIS_ADDR")
	if addr == "" {
		t.Skip("TB_REDIS_ADDR not set; skipping real Redis integration test")
	}
	store := NewStore(StoreConfig{
		Addr:   addr,
		Prefix: "tokenbucket-it-" + time.Now().Format("150405.000") + ":",
	})
	defer store.Close()
	ctx := context.Background()

	if err := store.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	limiter, err := tokenbucket.New(store, tokenbucket.Config{Capacity: 5, RefillRate: 1},
		tokenbucket.WithMaxRetries(100))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for i := 0; i < 5; i++ {
		if res, err := limiter.Allow(ctx, "user:1"); err != nil || !res.Allowed {
			t.Fatalf("request %d = %+v, %v", i, res, err)
		}
	}
	if res, _ := limiter.Allow(ctx, "user:1"); res.Allowed {
		t.Fatal("6th request allowed")
	}
	time.Sleep(1100 * time.Millisecond)
	if res, _ := limiter.Allow(ctx, "user:1"); !res.Allowed {
		t.Fatal("request after refill denied")
	}
	if err := limiter.Reset(ctx, "user:1"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
}
