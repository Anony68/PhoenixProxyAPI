package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	apimanageraccess "github.com/Anony68/PhoenixProxyAPI/internal/access/apimanager_access"
	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/interfaces"
	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
	"github.com/Anony68/PhoenixProxyAPI/internal/thinking"
	coreusage "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/usage"
	"github.com/MoeForge/moego/ojson"
)

// ComboModelExists reports whether name is already a registered model id.
func ComboModelExists(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, info := range registry.GetGlobalRegistry().GetAvailableModelInfos() {
		if info != nil && info.ID == name {
			return true
		}
	}
	return false
}

func applyComboResolve(ctx context.Context, modelName string, rawJSON []byte) (string, []byte, string, *interfaces.ErrorMessage) {
	model, body, credential, _, errMsg := applyComboResolveMode(ctx, modelName, rawJSON, true)
	return model, body, credential, errMsg
}

// applyComboResolveFull additionally returns the resolved combo so execution can enable
// cross-member failover metadata.
func applyComboResolveFull(ctx context.Context, modelName string, rawJSON []byte) (string, []byte, string, combo.Combo, *interfaces.ErrorMessage) {
	return applyComboResolveMode(ctx, modelName, rawJSON, true)
}

// applyComboPeek resolves a combo for a side request (token counting) without advancing the
// combo's rotation, so the count does not change which member serves the next real request.
func applyComboPeek(ctx context.Context, modelName string, rawJSON []byte) (string, []byte, string, *interfaces.ErrorMessage) {
	model, body, credential, _, errMsg := applyComboResolveMode(ctx, modelName, rawJSON, false)
	return model, body, credential, errMsg
}

func applyComboResolveMode(ctx context.Context, modelName string, rawJSON []byte, advance bool) (string, []byte, string, combo.Combo, *interfaces.ErrorMessage) {
	svc := combo.Current()
	if svc == nil {
		return modelName, rawJSON, "", combo.Combo{}, enforceModelACL(ctx, modelName)
	}
	resolve := svc.Resolve
	if !advance {
		resolve = svc.Peek
	}
	resolved, ok, err := resolve(ctx, modelName)
	if err != nil {
		return modelName, rawJSON, "", combo.Combo{}, &interfaces.ErrorMessage{
			StatusCode: http.StatusInternalServerError,
			Error:      fmt.Errorf("combo resolve: %w", err),
		}
	}
	if !ok {
		return modelName, rawJSON, "", combo.Combo{}, enforceModelACL(ctx, modelName)
	}
	if errMsg := enforceComboACL(ctx, resolved.ComboID); errMsg != nil {
		return modelName, rawJSON, "", combo.Combo{}, errMsg
	}
	if len(rawJSON) > 0 {
		doc := ojson.NewDoc(rawJSON)
		_ = doc.Set("model", resolved.Model)
		rawJSON = doc.Bytes()
	}
	return resolved.Model, rawJSON, resolved.Credential, combo.Combo{ID: resolved.ComboID, Name: resolved.ComboName, Options: resolved.Options}, nil
}

// requestKey returns the API Manager key that authenticated ctx; ok is false for other access providers.
func requestKey(ctx context.Context) (k apimanager.Key, ok bool, err error) {
	if coreusage.AccessProviderFromContext(ctx) != apimanageraccess.ProviderType {
		return k, false, nil
	}
	keyID := strings.TrimSpace(coreusage.APIKeyFromContext(ctx))
	apiSvc := apimanageraccess.Current()
	if keyID == "" || apiSvc == nil {
		return k, false, nil
	}
	k, err = apiSvc.Get(ctx, keyID)
	return k, err == nil, err
}

func enforceComboACL(ctx context.Context, comboID string) *interfaces.ErrorMessage {
	return enforceKeyACL(ctx, comboID, true)
}

// enforceModelACL rejects a non-combo model the request's API Manager key may not use.
func enforceModelACL(ctx context.Context, model string) *interfaces.ErrorMessage {
	return enforceKeyACL(ctx, thinking.ParseSuffix(strings.TrimSpace(model)).ModelName, false)
}

func enforceKeyACL(ctx context.Context, model string, isCombo bool) *interfaces.ErrorMessage {
	kind := "model"
	if isCombo {
		kind = "combo"
	}
	k, ok, err := requestKey(ctx)
	if err != nil {
		if errors.Is(err, apimanager.ErrNotFound) {
			return &interfaces.ErrorMessage{StatusCode: http.StatusForbidden, Error: fmt.Errorf("%s not allowed", kind)}
		}
		return &interfaces.ErrorMessage{StatusCode: http.StatusInternalServerError, Error: fmt.Errorf("%s acl: %w", kind, err)}
	}
	if ok && !apimanager.AllowModel(k, model, isCombo) {
		return &interfaces.ErrorMessage{StatusCode: http.StatusForbidden, Error: fmt.Errorf("%s not allowed", kind)}
	}
	return nil
}

// modelEntryID returns a catalog entry's model id ("id", or Gemini "name" without "models/").
func modelEntryID(m map[string]any) string {
	if id, _ := m["id"].(string); id != "" {
		return id
	}
	name, _ := m["name"].(string)
	return strings.TrimPrefix(name, "models/")
}

// FilterModelsForRequest drops catalog models the request's API Manager key may not use or list.
func FilterModelsForRequest(ctx context.Context, models []map[string]any) []map[string]any {
	k, ok, _ := requestKey(ctx)
	if !ok {
		return models
	}
	if k.CatalogScope == "combos" {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(models))
	for _, m := range models {
		if apimanager.AllowModel(k, modelEntryID(m), false) {
			out = append(out, m)
		}
	}
	return out
}

// ModelsForRequest filters models by the request's API Manager key and appends the enabled combos it may use.
func ModelsForRequest(ctx context.Context, models []map[string]any) []map[string]any {
	models = FilterModelsForRequest(ctx, models)
	svc := combo.Current()
	if svc == nil {
		return models
	}
	key, keyOK, _ := requestKey(ctx)
	if keyOK && key.CatalogScope == "models" {
		return models
	}
	list, err := svc.ListEnabled(ctx)
	if err != nil || len(list) == 0 {
		return models
	}
	seen := map[string]struct{}{}
	for _, m := range models {
		if id, _ := m["id"].(string); id != "" {
			seen[id] = struct{}{}
		}
	}
	for _, c := range list {
		if _, exists := seen[c.ID]; exists {
			continue
		}
		if keyOK && !apimanager.AllowModel(key, c.ID, true) {
			continue
		}
		entry := map[string]any{
			"id":           c.ID,
			"name":         c.Name,
			"display_name": c.Name,
			"object":       "model",
			"created":      c.CreatedAt.Unix(),
			"owned_by":     "combo",
		}
		// Any member may serve a request, so the combo advertises the smallest member limits.
		if ctxLen, maxOut := comboMemberLimits(c.Members); ctxLen > 0 {
			entry["context_length"] = ctxLen
			if maxOut > 0 {
				entry["max_completion_tokens"] = maxOut
			}
		}
		models = append(models, entry)
		seen[c.ID] = struct{}{}
	}
	return models
}

// comboMemberLimits returns the smallest known context length and completion limit across members.
func comboMemberLimits(members []combo.Member) (ctxLen, maxOut int) {
	for _, m := range members {
		info := registry.LookupModelInfo(thinking.ParseSuffix(strings.TrimSpace(m.Model)).ModelName)
		if info == nil {
			continue
		}
		if info.ContextLength > 0 && (ctxLen == 0 || info.ContextLength < ctxLen) {
			ctxLen = info.ContextLength
		}
		if info.MaxCompletionTokens > 0 && (maxOut == 0 || info.MaxCompletionTokens < maxOut) {
			maxOut = info.MaxCompletionTokens
		}
	}
	return ctxLen, maxOut
}
