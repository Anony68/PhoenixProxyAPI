package combo

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type Service struct {
	store    Store
	resolver *Resolver

	mu    sync.RWMutex
	cache []Combo
	dirty bool
}

func NewService(store Store, exists ModelExistsFunc) *Service {
	r := NewResolver(store, exists)
	return &Service{store: store, resolver: r, dirty: true}
}

func (s *Service) Resolver() *Resolver {
	if s == nil {
		return nil
	}
	return s.resolver
}

func (s *Service) Create(ctx context.Context, in CreateInput) (Combo, []string, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Combo{}, nil, fmt.Errorf("%w: name required", ErrInvalidInput)
	}
	if len(in.Members) == 0 {
		return Combo{}, nil, fmt.Errorf("%w: members required", ErrInvalidInput)
	}
	strategy := CanonicalStrategy(in.Strategy)
	if strategy == "" {
		return Combo{}, nil, fmt.Errorf("%w: strategy required", ErrInvalidInput)
	}
	switch strategy {
	case StrategyPriority, StrategyRoundRobin, StrategyWeighted, StrategyFillFirst, StrategyLeastUsed, StrategyCostOptimized:
	default:
		return Combo{}, nil, fmt.Errorf("%w: unknown strategy %q", ErrInvalidInput, in.Strategy)
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := time.Now().UTC()
	c := Combo{
		ID:        uuid.NewString(),
		Name:      name,
		Strategy:  strategy,
		Enabled:   enabled,
		Members:   append([]Member(nil), in.Members...),
		Options:   in.Options,
		CreatedAt: now,
		UpdatedAt: now,
	}
	var warnings []string
	if s.resolver != nil && s.resolver.ModelExists(name) {
		warnings = append(warnings, WarningNameShadowsModel)
	}
	if err := s.store.Create(ctx, c); err != nil {
		return Combo{}, nil, err
	}
	s.invalidate()
	return c, warnings, nil
}

func (s *Service) Get(ctx context.Context, id string) (Combo, error) {
	return s.store.Get(ctx, id)
}

func (s *Service) GetByName(ctx context.Context, name string) (Combo, error) {
	return s.store.GetByName(ctx, name)
}

func (s *Service) List(ctx context.Context) ([]Combo, error) {
	s.mu.RLock()
	if !s.dirty && s.cache != nil {
		out := append([]Combo(nil), s.cache...)
		s.mu.RUnlock()
		return out, nil
	}
	s.mu.RUnlock()

	list, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cache = append([]Combo(nil), list...)
	s.dirty = false
	s.mu.Unlock()
	return list, nil
}

func (s *Service) ListEnabled(ctx context.Context) ([]Combo, error) {
	list, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Combo, 0, len(list))
	for _, c := range list {
		if c.Enabled {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *Service) Update(ctx context.Context, id string, in UpdateInput) (Combo, []string, error) {
	c, err := s.store.Get(ctx, id)
	if err != nil {
		return Combo{}, nil, err
	}
	var warnings []string
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return Combo{}, nil, fmt.Errorf("%w: name required", ErrInvalidInput)
		}
		c.Name = name
		if s.resolver != nil && s.resolver.ModelExists(name) {
			warnings = append(warnings, WarningNameShadowsModel)
		}
	}
	if in.Strategy != nil {
		strategy := CanonicalStrategy(*in.Strategy)
		switch strategy {
		case StrategyPriority, StrategyRoundRobin, StrategyWeighted, StrategyFillFirst, StrategyLeastUsed, StrategyCostOptimized:
			c.Strategy = strategy
		default:
			return Combo{}, nil, fmt.Errorf("%w: unknown strategy %q", ErrInvalidInput, *in.Strategy)
		}
	}
	if in.Enabled != nil {
		c.Enabled = *in.Enabled
	}
	if in.Members != nil {
		if len(*in.Members) == 0 {
			return Combo{}, nil, fmt.Errorf("%w: members required", ErrInvalidInput)
		}
		c.Members = append([]Member(nil), (*in.Members)...)
	}
	if in.Options != nil {
		c.Options = *in.Options
	}
	c.UpdatedAt = time.Now().UTC()
	if err := s.store.Update(ctx, c); err != nil {
		return Combo{}, nil, err
	}
	s.invalidate()
	return c, warnings, nil
}

func (s *Service) Delete(ctx context.Context, id string) error {
	if err := s.store.Delete(ctx, id); err != nil {
		return err
	}
	s.invalidate()
	return nil
}

func (s *Service) Resolve(ctx context.Context, model string) (Resolved, bool, error) {
	if s == nil || s.resolver == nil {
		return Resolved{}, false, nil
	}
	return s.resolver.Resolve(ctx, model)
}

// Peek resolves a combo name without advancing its rotation state.
func (s *Service) Peek(ctx context.Context, model string) (Resolved, bool, error) {
	if s == nil || s.resolver == nil {
		return Resolved{}, false, nil
	}
	return s.resolver.Peek(ctx, model)
}

func (s *Service) DryRun(ctx context.Context, id string) (Resolved, error) {
	if s == nil || s.resolver == nil {
		return Resolved{}, ErrNotFound
	}
	return s.resolver.DryRun(ctx, id)
}

func (s *Service) invalidate() {
	s.mu.Lock()
	s.dirty = true
	s.cache = nil
	s.mu.Unlock()
}
