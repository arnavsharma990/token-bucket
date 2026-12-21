package service

import (
	"context"
	"testing"
	"time"

	tokenbucket "github.com/arnavsharma990/token-bucket"
)

// casOnlyStore exposes only the Store interface (no Mutator fast path) and
// loses every compare-and-swap.
type casOnlyStore struct {
	inner *tokenbucket.MemoryStore
}

func (s casOnlyStore) Load(ctx context.Context, key string) (tokenbucket.State, bool, error) {
	return s.inner.Load(ctx, key)
}

func (s casOnlyStore) CompareAndSwap(context.Context, string, tokenbucket.State, bool, tokenbucket.State, time.Duration) (bool, error) {
	return false, nil
}

func (s casOnlyStore) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}

func TestLimiterSurfacesContention(t *testing.T) {
	base := tokenbucket.NewMemoryStore(tokenbucket.WithMemoryJanitorInterval(0))
	defer base.Close()

	limiter, err := tokenbucket.New(casOnlyStore{inner: base},
		tokenbucket.Config{Capacity: 1, RefillRate: 1}, tokenbucket.WithMaxRetries(2))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := limiter.Allow(context.Background(), "k"); err != tokenbucket.ErrContention {
		t.Fatalf("err = %v, want ErrContention", err)
	}
}
