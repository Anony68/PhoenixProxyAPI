package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	apimanageraccess "github.com/Anony68/PhoenixProxyAPI/internal/access/apimanager_access"
	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/interfaces"
	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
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
	svc := combo.Current()
	if svc == nil {
		return modelName, rawJSON, "", nil
	}
	resolved, ok, err := svc.Resolve(ctx, modelName)
	if err != nil {
		return modelName, rawJSON, "", &interfaces.ErrorMessage{
			StatusCode: http.StatusInternalServerError,
			Error:      fmt.Errorf("combo resolve: %w", err),
		}
	}
	if !ok {
		return modelName, rawJSON, "", nil
	}
	if errMsg := enforceComboACL(ctx, resolved.ComboName); errMsg != nil {
		return modelName, rawJSON, "", errMsg
	}
	if len(rawJSON) > 0 {
		doc := ojson.NewDoc(rawJSON)
		_ = doc.Set("model", resolved.Model)
		rawJSON = doc.Bytes()
	}
	return resolved.Model, rawJSON, resolved.Credential, nil
}

func enforceComboACL(ctx context.Context, comboName string) *interfaces.ErrorMessage {
	if coreusage.AccessProviderFromContext(ctx) != apimanageraccess.ProviderType {
		return nil
	}
	keyID := strings.TrimSpace(coreusage.APIKeyFromContext(ctx))
	if keyID == "" {
		return nil
	}
	apiSvc := apimanageraccess.Current()
	if apiSvc == nil {
		return nil
	}
	k, err := apiSvc.Get(ctx, keyID)
	if err != nil {
		if err == apimanager.ErrNotFound {
			return &interfaces.ErrorMessage{
				StatusCode: http.StatusForbidden,
				Error:      fmt.Errorf("combo not allowed"),
			}
		}
		return &interfaces.ErrorMessage{
			StatusCode: http.StatusInternalServerError,
			Error:      fmt.Errorf("combo acl: %w", err),
		}
	}
	if !apimanager.AllowModel(k, comboName, true) {
		return &interfaces.ErrorMessage{
			StatusCode: http.StatusForbidden,
			Error:      fmt.Errorf("combo not allowed"),
		}
	}
	return nil
}

// AppendEnabledCombosToModels adds enabled combos as virtual OpenAI model entries.
func AppendEnabledCombosToModels(ctx context.Context, models []map[string]any) []map[string]any {
	svc := combo.Current()
	if svc == nil {
		return models
	}
	list, err := svc.ListEnabled(ctx)
	if err != nil || len(list) == 0 {
		return models
	}
	apiSvc := apimanageraccess.Current()
	checkACL := coreusage.AccessProviderFromContext(ctx) == apimanageraccess.ProviderType && apiSvc != nil
	var key apimanager.Key
	var keyOK bool
	if checkACL {
		if keyID := strings.TrimSpace(coreusage.APIKeyFromContext(ctx)); keyID != "" {
			if k, err := apiSvc.Get(ctx, keyID); err == nil {
				key = k
				keyOK = true
			}
		}
	}
	seen := map[string]struct{}{}
	for _, m := range models {
		if id, _ := m["id"].(string); id != "" {
			seen[id] = struct{}{}
		}
	}
	for _, c := range list {
		if _, exists := seen[c.Name]; exists {
			continue
		}
		if keyOK && !apimanager.AllowModel(key, c.Name, true) {
			continue
		}
		models = append(models, map[string]any{
			"id":       c.Name,
			"object":   "model",
			"created":  c.CreatedAt.Unix(),
			"owned_by": "combo",
		})
		seen[c.Name] = struct{}{}
	}
	return models
}
