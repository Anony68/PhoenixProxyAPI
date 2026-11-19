package combo

import (
	"context"
	"testing"
	"time"
)

func TestPickStrategies(t *testing.T) {
	members := []Member{
		{Model: "a", Weight: 0, Priority: 20, Credential: "cred-a"},
		{Model: "b", Weight: 2, Priority: 10, Credential: "cred-b"},
		{Model: "c", Weight: 1, Priority: 30, Credential: "cred-c"},
	}
	tests := []struct {
		name     string
		strategy string
		opts     Options
		state    *PickState
		counter  Counter
		pricer   Pricer
		rand     RandFloat64
		want     string
	}{
		{
			name:     "priority ascending",
			strategy: StrategyPriority,
			want:     "b",
		},
		{
			name:     "round-robin first",
			strategy: StrategyRoundRobin,
			state:    &PickState{},
			want:     "a",
		},
		{
			name:     "round-robin second",
			strategy: StrategyRoundRobin,
			state:    &PickState{RRIndex: 1},
			want:     "b",
		},
		{
			name:     "weighted excludes zero",
			strategy: StrategyWeighted,
			rand:     func() float64 { return 0 },
			want:     "b",
		},
		{
			name:     "failover alias fill-first",
			strategy: StrategyFailover,
			want:     "a",
		},
		{
			name:     "fill-first first member",
			strategy: StrategyFillFirst,
			want:     "a",
		},
		{
			name:     "least-used",
			strategy: StrategyLeastUsed,
			counter:  mapCounter{"a": 5, "b": 1, "c": 9},
			want:     "b",
		},
		{
			name:     "cost-optimized missing last",
			strategy: StrategyCostOptimized,
			pricer:   mapPricer{"a": {0.02, true}, "c": {0.01, true}},
			want:     "c",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Pick(tc.strategy, members, tc.opts, tc.state, PickDeps{
				Counter: tc.counter,
				Pricer:  tc.pricer,
				Rand:    tc.rand,
			})
			if err != nil {
				t.Fatalf("Pick: %v", err)
			}
			if got.Model != tc.want {
				t.Fatalf("model = %q, want %q", got.Model, tc.want)
			}
		})
	}
}

func TestCanonicalStrategy(t *testing.T) {
	if CanonicalStrategy("failover") != StrategyFillFirst {
		t.Fatalf("failover should canonicalize to fill-first")
	}
	if CanonicalStrategy("FILL-FIRST") != StrategyFillFirst {
		t.Fatalf("FILL-FIRST should canonicalize")
	}
}

func TestResolveOrder(t *testing.T) {
	now := time.Now().UTC()
	store := NewMemoryStore()
	_ = store.Create(context.Background(), Combo{
		ID: "1", Name: "coding-pool", Strategy: StrategyWeighted, Enabled: true,
		Members:   []Member{{Model: "gpt-5.1", Weight: 3}, {Model: "claude", Weight: 1}},
		CreatedAt: now, UpdatedAt: now,
	})
	r := NewResolver(store, nil)
	r.SetRand(func() float64 { return 0 })

	got, ok, err := r.Resolve(context.Background(), "coding-pool")
	if err != nil || !ok || got.Model != "gpt-5.1" || got.ComboName != "coding-pool" {
		t.Fatalf("bare name: got=%+v ok=%v err=%v", got, ok, err)
	}
	got, ok, err = r.Resolve(context.Background(), "combo/coding-pool")
	if err != nil || !ok || got.Model != "gpt-5.1" {
		t.Fatalf("prefix: got=%+v ok=%v err=%v", got, ok, err)
	}
	got, ok, err = r.Resolve(context.Background(), "phoenix/coding-pool")
	if err != nil || !ok || got.Model != "gpt-5.1" {
		t.Fatalf("phoenix prefix: got=%+v ok=%v err=%v", got, ok, err)
	}
	_, ok, err = r.Resolve(context.Background(), "plain-model")
	if err != nil || ok {
		t.Fatalf("fallthrough want ok=false, got ok=%v err=%v", ok, err)
	}
}

type mapCounter map[string]int64

func (m mapCounter) Count(model string) int64 { return m[model] }

type priceEntry struct {
	v  float64
	ok bool
}

type mapPricer map[string]priceEntry

func (m mapPricer) PricePer1k(model string) (float64, bool) {
	e, ok := m[model]
	if !ok {
		return 0, false
	}
	return e.v, e.ok
}

// Peek resolves like Resolve but must not advance round-robin, so a token count before a turn
// does not change which member serves the turn.
func TestPeekDoesNotAdvanceRoundRobin(t *testing.T) {
	now := time.Now().UTC()
	store := NewMemoryStore()
	_ = store.Create(context.Background(), Combo{
		ID: "rr", Name: "pool", Strategy: StrategyRoundRobin, Enabled: true,
		Members:   []Member{{Model: "a"}, {Model: "b"}},
		CreatedAt: now, UpdatedAt: now,
	})
	r := NewResolver(store, nil)
	ctx := context.Background()
	first, _, _ := r.Peek(ctx, "pool")
	again, ok, err := r.Peek(ctx, "phoenix/pool")
	if err != nil || !ok || again.Model != first.Model {
		t.Fatalf("peek moved: first=%q again=%q ok=%v err=%v", first.Model, again.Model, ok, err)
	}
	got1, _, _ := r.Resolve(ctx, "pool")
	got2, _, _ := r.Resolve(ctx, "pool")
	if got1.Model != first.Model || got2.Model == got1.Model {
		t.Fatalf("resolve after peek: %q then %q, peek saw %q", got1.Model, got2.Model, first.Model)
	}
	if _, ok, _ := r.Peek(ctx, "plain-model"); ok {
		t.Fatal("non-combo name must not resolve")
	}
}
