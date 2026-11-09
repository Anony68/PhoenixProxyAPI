package config

import "testing"

func TestDefaultAuthDirIsPhoenixProxy(t *testing.T) {
	if DefaultAuthDir != "~/.phoenix-proxy" {
		t.Fatalf("DefaultAuthDir = %q, want ~/.phoenix-proxy", DefaultAuthDir)
	}
}
