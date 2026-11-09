package apimanager

import "testing"

func TestACLAllowlistAndComboStar(t *testing.T) {
	k := Key{ModelAccessMode: "allowlist", AllowedModels: []string{"gpt-4o"}, AllowedCombos: []string{"*"}}
	if !AllowModel(k, "gpt-4o", false) || AllowModel(k, "other", false) {
		t.Fatal("model ACL")
	}
	if !AllowModel(k, "coding-pool", true) {
		t.Fatal("combo *")
	}
}

func TestAllowEndpointEmptyMeansAll(t *testing.T) {
	k := Key{}
	if !AllowEndpoint(k, "/v1/models") {
		t.Fatal("empty endpoints should allow all")
	}
	k.AllowedEndpoints = []string{"/v1/chat/completions"}
	if !AllowEndpoint(k, "/v1/chat/completions") {
		t.Fatal("exact match")
	}
	if !AllowEndpoint(k, "/v1/chat/completions/extra") {
		t.Fatal("prefix match")
	}
	if AllowEndpoint(k, "/v1/models") {
		t.Fatal("should deny other path")
	}
}
