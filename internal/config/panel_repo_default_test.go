package config

import "testing"

func TestDefaultPanelGitHubRepositoryIsPhoenixProxy(t *testing.T) {
	want := "https://github.com/Anony68/PhoenixProxy-Management-Center"
	if DefaultPanelGitHubRepository != want {
		t.Fatalf("DefaultPanelGitHubRepository = %q, want %q", DefaultPanelGitHubRepository, want)
	}
}
