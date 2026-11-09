package apimanager

import "strings"

func AllowModel(k Key, model string, isCombo bool) bool {
	if isCombo {
		for _, c := range k.AllowedCombos {
			if c == "*" || c == model {
				return true
			}
		}
		return false
	}
	switch k.ModelAccessMode {
	case "", "all":
		return true
	case "allowlist":
		for _, m := range k.AllowedModels {
			if m == model {
				return true
			}
		}
		return false
	case "blocklist":
		for _, m := range k.BlockedModels {
			if m == model {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func AllowEndpoint(k Key, path string) bool {
	if len(k.AllowedEndpoints) == 0 {
		return true
	}
	for _, ep := range k.AllowedEndpoints {
		if path == ep || strings.HasPrefix(path, ep+"/") {
			return true
		}
	}
	return false
}
