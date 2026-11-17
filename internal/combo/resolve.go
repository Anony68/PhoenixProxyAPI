package combo

import (
	"context"
	"math/rand"
	"strings"
	"sync"
)

type ModelExistsFunc func(name string) bool

type Resolver struct {
	store   Store
	counter Counter
	pricer  Pricer
	rand    RandFloat64
	exists  ModelExistsFunc

	mu     sync.Mutex
	states map[string]*PickState
}

func NewResolver(store Store, exists ModelExistsFunc) *Resolver {
	return &Resolver{
		store:  store,
		exists: exists,
		rand:   rand.Float64,
		states: map[string]*PickState{},
	}
}

func (r *Resolver) SetCounter(c Counter) {
	if r == nil {
		return
	}
	r.counter = c
}

func (r *Resolver) SetPricer(p Pricer) {
	if r == nil {
		return
	}
	r.pricer = p
}

func (r *Resolver) SetRand(fn RandFloat64) {
	if r == nil {
		return
	}
	r.rand = fn
}

func (r *Resolver) Resolve(ctx context.Context, model string) (Resolved, bool, error) {
	if r == nil || r.store == nil {
		return Resolved{}, false, nil
	}
	name := strings.TrimSpace(model)
	if name == "" {
		return Resolved{}, false, nil
	}
	if strings.HasPrefix(name, "combo/") || strings.HasPrefix(name, "phoenix/") {
		name = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(name, "combo/"), "phoenix/"))
		if name == "" {
			return Resolved{}, false, nil
		}
		return r.resolveEnabledByName(ctx, name)
	}
	got, ok, err := r.resolveEnabledByName(ctx, name)
	if err != nil || ok {
		return got, ok, err
	}
	return Resolved{}, false, nil
}

func (r *Resolver) resolveEnabledByName(ctx context.Context, name string) (Resolved, bool, error) {
	c, err := r.store.GetByName(ctx, name)
	if err != nil {
		if err == ErrNotFound {
			return Resolved{}, false, nil
		}
		return Resolved{}, false, err
	}
	if !c.Enabled {
		return Resolved{}, false, nil
	}
	state := r.stateFor(c.ID)
	member, err := Pick(c.Strategy, c.Members, c.Options, state, PickDeps{
		Counter: r.counter,
		Pricer:  r.pricer,
		Rand:    r.rand,
	})
	if err != nil {
		return Resolved{}, false, err
	}
	return Resolved{
		Model:      member.Model,
		Credential: member.Credential,
		ComboName:  c.Name,
	}, true, nil
}

func (r *Resolver) DryRun(ctx context.Context, id string) (Resolved, error) {
	c, err := r.store.Get(ctx, id)
	if err != nil {
		return Resolved{}, err
	}
	state := r.stateFor(c.ID)
	// Dry-run must not advance sticky/rr state.
	stateCopy := *state
	member, err := Pick(c.Strategy, c.Members, c.Options, &stateCopy, PickDeps{
		Counter: r.counter,
		Pricer:  r.pricer,
		Rand:    r.rand,
	})
	if err != nil {
		return Resolved{}, err
	}
	return Resolved{
		Model:      member.Model,
		Credential: member.Credential,
		ComboName:  c.Name,
	}, nil
}

func (r *Resolver) stateFor(id string) *PickState {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.states[id]
	if !ok {
		st = &PickState{}
		r.states[id] = st
	}
	return st
}

func (r *Resolver) ModelExists(name string) bool {
	if r == nil || r.exists == nil {
		return false
	}
	return r.exists(name)
}
