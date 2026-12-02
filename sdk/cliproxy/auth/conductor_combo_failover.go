package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
	"github.com/Anony68/PhoenixProxyAPI/internal/thinking"
	"github.com/Anony68/PhoenixProxyAPI/internal/util"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	"github.com/MoeForge/moego/ojson"
)

// comboFailoverName returns the combo name that allows cross-member failover for this request.
func comboFailoverName(opts cliproxyexecutor.Options) string {
	if len(opts.Metadata) == 0 {
		return ""
	}
	name, _ := opts.Metadata[cliproxyexecutor.ComboFailoverMetadataKey].(string)
	return strings.TrimSpace(name)
}

func comboSkipCooldown(opts cliproxyexecutor.Options) bool {
	if len(opts.Metadata) == 0 {
		return false
	}
	skip, _ := opts.Metadata[cliproxyexecutor.ComboSkipCooldownMetadataKey].(bool)
	return skip
}

// comboFailoverMembers returns the members of the request's combo, or nil when the request is
// not combo-routed or Home mode owns routing.
func (m *Manager) comboFailoverMembers(ctx context.Context, opts cliproxyexecutor.Options) []combo.Member {
	name := comboFailoverName(opts)
	if name == "" || m.HomeEnabled() {
		return nil
	}
	svc := combo.Current()
	if svc == nil {
		return nil
	}
	c, ok, err := svc.Resolver().Members(ctx, name)
	if err != nil || !ok {
		return nil
	}
	return c.Members
}

// hasAvailableAuthForMember reports whether the credential pinned to this combo member, or any
// matching credential if the member is unpinned, can serve the model right now.
func (m *Manager) hasAvailableAuthForMember(ctx context.Context, member combo.Member) bool {
	model := strings.TrimSpace(member.Model)
	pinned := strings.TrimSpace(member.Credential)
	if model == "" {
		return true
	}
	providers := util.GetProviderName(thinking.ParseSuffix(model).ModelName)
	if len(providers) == 0 {
		return true
	}
	providerSet := make(map[string]struct{}, len(providers))
	for _, p := range providers {
		providerSet[strings.ToLower(strings.TrimSpace(p))] = struct{}{}
	}
	now := time.Now()
	registryRef := registry.GetGlobalRegistry()
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, candidate := range m.auths {
		if candidate == nil || candidate.Disabled || (pinned != "" && candidate.ID != pinned) {
			continue
		}
		providerKey := executorKeyFromAuth(candidate)
		if len(providerSet) > 0 {
			if _, ok := providerSet[strings.ToLower(providerKey)]; !ok {
				continue
			}
		}
		if _, ok := m.executorLocked(providerKey); !ok {
			continue
		}
		if !m.authSupportsRouteModel(registryRef, candidate, model) {
			continue
		}
		checkModel := m.selectionModelForAuth(candidate, model)
		// Disabled, unauthorized and expired credentials are as unusable as cooled-down ones.
		if blocked, _, _ := isAuthBlockedForModelForRequest(ctx, candidate, checkModel, now); !blocked {
			return true
		}
	}
	return false
}

// filterComboCooldownMembers drops members whose credentials are all disabled or in cooldown. An empty
// result falls back to the full member list so a fully cooled-down combo still reports the
// original error instead of "no members".
func (m *Manager) filterComboCooldownMembers(ctx context.Context, c combo.Combo) []combo.Member {
	if len(c.Members) == 0 {
		return c.Members
	}
	out := make([]combo.Member, 0, len(c.Members))
	for _, member := range c.Members {
		if m.hasAvailableAuthForMember(ctx, member) {
			out = append(out, member)
		}
	}
	if len(out) == 0 {
		logEntryWithRequestID(ctx).Warnf("combo %s: all %d members in cooldown, keeping full member list", c.Name, len(c.Members))
	}
	return out
}

// withComboFailover rewrites the request to the next untried combo member after a failure.
// triedModels prevents loops; skipCooldown filters cooled-down members. It returns false when
// no member is left, so the caller returns the original error.
func (m *Manager) withComboFailover(ctx context.Context, req *cliproxyexecutor.Request, opts cliproxyexecutor.Options, triedModels map[string]struct{}) (cliproxyexecutor.Options, bool) {
	members := m.comboFailoverMembers(ctx, opts)
	if len(members) == 0 {
		return opts, false
	}
	if comboSkipCooldown(opts) {
		c, ok, err := combo.Current().Resolver().Members(ctx, comboFailoverName(opts))
		if err == nil && ok {
			members = m.filterComboCooldownMembers(ctx, combo.Combo{Name: c.Name, Members: members})
			if len(members) == 0 {
				members = c.Members
			}
		}
	}
	current := strings.TrimSpace(thinking.ParseSuffix(req.Model).ModelName)
	if current == "" {
		current = strings.TrimSpace(req.Model)
	}
	triedModels[current] = struct{}{}
	for _, member := range members {
		candidate := strings.TrimSpace(member.Model)
		base := strings.TrimSpace(thinking.ParseSuffix(candidate).ModelName)
		if base == "" {
			base = candidate
		}
		if _, tried := triedModels[base]; tried {
			continue
		}
		if len(util.GetProviderName(base)) == 0 {
			continue
		}
		nextOpts := opts
		nextOpts.Metadata = cloneRequestMetadata(opts.Metadata)
		if strings.TrimSpace(member.Credential) != "" {
			nextOpts.Metadata[cliproxyexecutor.PinnedAuthMetadataKey] = member.Credential
		} else {
			delete(nextOpts.Metadata, cliproxyexecutor.PinnedAuthMetadataKey)
		}
		nextOpts.OriginalRequest = rewriteRequestModel(nextOpts.OriginalRequest, candidate)
		req.Payload = rewriteRequestModel(req.Payload, candidate)
		req.Model = candidate
		logEntryWithRequestID(ctx).Warnf("combo %s: failover %s -> %s", comboFailoverName(opts), current, base)
		return nextOpts, true
	}
	return opts, false
}

// isComboFailoverError limits failover to availability and transient upstream failures. Client
// request faults (400) and auth-selection terminal errors are returned unchanged.
func isComboFailoverError(err error) bool {
	if err == nil {
		return false
	}
	if isRequestTerminatedError(err) || isRequestStopError(err) || isRequestInvalidError(err) {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	status := statusCodeFromError(err)
	if status == 0 {
		return isTransientTransportError(err)
	}
	switch status {
	case http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// rewriteRequestModel replaces the model field in a JSON request body, preserving the rest.
func rewriteRequestModel(raw []byte, model string) []byte {
	if len(raw) == 0 {
		return raw
	}
	doc := ojson.NewDoc(raw)
	if errSet := doc.Set("model", model); errSet != nil {
		return raw
	}
	return doc.Bytes()
}

// comboFailoverNameClear disables further failover after every member was tried.
func comboFailoverNameClear(opts *cliproxyexecutor.Options) {
	if opts.Metadata == nil {
		return
	}
	opts.Metadata = cloneRequestMetadata(opts.Metadata)
	delete(opts.Metadata, cliproxyexecutor.ComboFailoverMetadataKey)
}

// ComboMemberFilter returns a resolver member filter that drops cooled-down members when the
// combo enables skip_cooldown. Pass nil manager to disable filtering.
func (m *Manager) ComboMemberFilter() combo.MemberFilter {
	if m == nil {
		return nil
	}
	return func(ctx context.Context, c combo.Combo) []combo.Member {
		if !c.Options.SkipCooldown {
			return c.Members
		}
		return m.filterComboCooldownMembers(ctx, c)
	}
}
