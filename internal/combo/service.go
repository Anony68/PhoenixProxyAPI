package combo

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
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
	if err := validateCredentialStrategy(in.Options.CredentialStrategy); err != nil {
		return Combo{}, nil, err
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = Slugify(name)
	}
	if !validComboID.MatchString(id) {
		return Combo{}, nil, fmt.Errorf("%w: id %q must be lowercase letters, digits, '.', '_' or '-'", ErrInvalidInput, id)
	}
	now := time.Now().UTC()
	c := Combo{
		ID:        id,
		Name:      name,
		Strategy:  strategy,
		Enabled:   enabled,
		Members:   append([]Member(nil), in.Members...),
		Options:   in.Options,
		CreatedAt: now,
		UpdatedAt: now,
	}
	var warnings []string
	if s.resolver != nil && s.resolver.ModelExists(id) {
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

// Lookup finds a combo by id, then by display name.
func (s *Service) Lookup(ctx context.Context, key string) (Combo, error) {
	return lookup(ctx, s.store, key)
}

var (
	validComboID   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	comboSlugStrip = regexp.MustCompile(`[^a-z0-9.]+`)
)

// Slugify turns a display name such as "Coding Medium (Cursor)" into "coding-medium-cursor".
func Slugify(name string) string {
	return strings.Trim(comboSlugStrip.ReplaceAllString(strings.ToLower(name), "-"), "-.")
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
	newID := c.ID
	if in.ID != nil {
		newID = strings.TrimSpace(*in.ID)
		if !validComboID.MatchString(newID) {
			return Combo{}, nil, fmt.Errorf("%w: id %q must be lowercase letters, digits, '.', '_' or '-'", ErrInvalidInput, newID)
		}
	}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return Combo{}, nil, fmt.Errorf("%w: name required", ErrInvalidInput)
		}
		c.Name = name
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
		if err := validateCredentialStrategy(in.Options.CredentialStrategy); err != nil {
			return Combo{}, nil, err
		}
		c.Options = *in.Options
	}
	// Rename only after every other field validated, so a rejected update changes nothing.
	if newID != c.ID {
		if err := s.store.Rename(ctx, c.ID, newID); err != nil {
			return Combo{}, nil, err
		}
		if s.resolver != nil {
			s.resolver.renameState(c.ID, newID)
			if s.resolver.ModelExists(newID) {
				warnings = append(warnings, WarningNameShadowsModel)
			}
		}
		s.invalidate()
		c.ID = newID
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

func validateCredentialStrategy(s string) error {
	switch s {
	case "", CredentialStrategyRoundRobin, CredentialStrategyFillFirst, CredentialStrategyMostQuota, CredentialStrategyWeighted:
		return nil
	}
	return fmt.Errorf("%w: unknown credential_strategy %q", ErrInvalidInput, s)
}
