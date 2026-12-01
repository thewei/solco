package agentcatalog

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCachedModelsDoesNotCacheCancelledResult(t *testing.T) {
	key := "test-cancelled-" + t.Name()
	t.Cleanup(func() {
		modelMu.Lock()
		delete(modelCache, key)
		modelMu.Unlock()
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	calls := 0
	got := cachedModels(ctx, key, func(context.Context) []Model {
		calls++
		return nil
	})
	if len(got) != 0 || calls != 1 {
		t.Fatalf("cancelled call = (%v, calls=%d), want (empty, 1)", got, calls)
	}

	// Subsequent healthy call must not hit a cached empty entry.
	got2 := cachedModels(context.Background(), key, func(context.Context) []Model {
		calls++
		return []Model{{ID: "provider/model-a", Window: 200000}}
	})
	if len(got2) != 1 || got2[0].ID != "provider/model-a" || calls != 2 {
		t.Fatalf("recovery call = (%v, calls=%d), want (1 model, 2)", got2, calls)
	}
}

func TestCachedModelsShortTTLEmptyAndSingleflight(t *testing.T) {
	key := "test-empty-sf-" + t.Name()
	t.Cleanup(func() {
		modelMu.Lock()
		delete(modelCache, key)
		modelMu.Unlock()
	})

	// Empty non-cancelled result uses short TTL (<= emptyModelCacheTTL).
	_ = cachedModels(context.Background(), key, func(context.Context) []Model { return nil })
	modelMu.Lock()
	entry, ok := modelCache[key]
	modelMu.Unlock()
	if !ok || entry.ttl != emptyModelCacheTTL {
		t.Fatalf("empty cache entry = (%+v, ok=%v), want ttl=%v", entry, ok, emptyModelCacheTTL)
	}

	// Expire it and verify concurrent callers coalesce via singleflight.
	modelMu.Lock()
	delete(modelCache, key)
	modelMu.Unlock()

	var calls atomic.Int32
	gate := make(chan struct{})
	var wg sync.WaitGroup
	results := make([][]Model, 4)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = cachedModels(context.Background(), key, func(context.Context) []Model {
				calls.Add(1)
				<-gate
				return []Model{{ID: "provider/model-b", Window: 128000}}
			})
		}(i)
	}
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("concurrent calls = %d, want 1 (singleflight)", calls.Load())
	}
	for i, res := range results {
		if len(res) != 1 || res[0].ID != "provider/model-b" {
			t.Fatalf("results[%d] = %+v", i, res)
		}
	}
}
