package combo

import (
	"context"
	"math/rand"
	"strings"
	"sync"
)

type ModelExistsFunc func(name string) bool

// MemberFilter drops unavailable combo members before picking. Returning an empty slice makes
// resolution fall back to the unfiltered member list so behavior matches the pre-filter code.
type MemberFilter func(ctx context.Context, combo Combo) []Member

type Resolver struct {
	store   Store
	counter Counter
	pricer  Pricer
	rand    RandFloat64
	exists  ModelExistsFunc
	filter  MemberFilter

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

func (r *Resolver) SetMemberFilter(f MemberFilter) {
	if r == nil {
		return
	}
	r.filter = f
}

// Members returns the combo's members without advancing rotation state, or ok=false when name
// is not an enabled combo. Used by the conductor for cross-member failover.
func (r *Resolver) Members(ctx context.Context, name string) (Combo, bool, error) {
	if r == nil || r.store == nil {
		return Combo{}, false, nil
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Combo{}, false, nil
	}
	c, err := lookup(ctx, r.store, name)
	if err != nil {
		if err == ErrNotFound {
			return Combo{}, false, nil
		}
		return Combo{}, false, err
	}
	if !c.Enabled {
		return Combo{}, false, nil
	}
	return c, true, nil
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
		return r.resolveEnabledByName(ctx, name, true)
	}
	got, ok, err := r.resolveEnabledByName(ctx, name, true)
	if err != nil || ok {
		return got, ok, err
	}
	return Resolved{}, false, nil
}

// Peek resolves a combo name like Resolve without advancing sticky or round-robin state. Side
// requests such as token counting use it so they do not shift which member serves the next turn.
func (r *Resolver) Peek(ctx context.Context, model string) (Resolved, bool, error) {
	if r == nil || r.store == nil {
		return Resolved{}, false, nil
	}
	name := strings.TrimSpace(model)
	name = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(name, "combo/"), "phoenix/"))
	if name == "" {
		return Resolved{}, false, nil
	}
	return r.resolveEnabledByName(ctx, name, false)
}

func (r *Resolver) resolveEnabledByName(ctx context.Context, name string, advance bool) (Resolved, bool, error) {
	c, err := lookup(ctx, r.store, name)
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
	if !advance {
		stateCopy := *state
		state = &stateCopy
	}
	members := c.Members
	if r.filter != nil {
		if filtered := r.filter(ctx, c); len(filtered) > 0 {
			members = filtered
		}
	}
	member, err := Pick(c.Strategy, members, c.Options, state, PickDeps{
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
		ComboID:    c.ID,
		ComboName:  c.Name,
		Options:    c.Options,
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
		ComboID:    c.ID,
		ComboName:  c.Name,
	}, nil
}

// renameState keeps sticky and round-robin progress when a combo id changes.
func (r *Resolver) renameState(oldID, newID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st, ok := r.states[oldID]; ok {
		delete(r.states, oldID)
		r.states[newID] = st
	}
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

// lookup finds a combo by its id (the model id clients request) and falls back to its display
// name so clients configured before combos had slug ids keep working.
func lookup(ctx context.Context, store Store, key string) (Combo, error) {
	c, err := store.Get(ctx, key)
	if err == ErrNotFound {
		return store.GetByName(ctx, key)
	}
	return c, err
}
