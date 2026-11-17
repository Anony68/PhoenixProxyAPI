package config

import (
	"reflect"
	"testing"
)

func TestNormalizeOAuthExtraModels(t *testing.T) {
	got := NormalizeOAuthExtraModels(map[string][]string{" Codex ": {" gpt-5.6 ", "GPT-5.6", ""}, "": {"x"}, "claude": {" "}})
	want := map[string][]string{"codex": {"gpt-5.6"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
