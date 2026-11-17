package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
	"github.com/Anony68/PhoenixProxyAPI/internal/runtime/executor"
	"github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/gin-gonic/gin"
)

func TestComboModelAliasesExecuteMember(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstreamModels := make(chan string, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode upstream body: %v", err)
		}
		upstreamModels <- body.Model
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-test\",\"object\":\"response\",\"model\":\"gpt-5-codex\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\n"))
	}))
	defer upstream.Close()

	comboSvc := combo.NewService(combo.NewMemoryStore(), nil)
	_, _, err := comboSvc.Create(context.Background(), combo.CreateInput{
		Name:     "coding",
		Strategy: combo.StrategyPriority,
		Members:  []combo.Member{{Model: "gpt-5-codex"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	server := newTestServerWithOptions(t, WithComboService(comboSvc))
	t.Cleanup(func() { combo.Register(nil) })
	server.handlers.AuthManager.RegisterExecutor(executor.NewCodexExecutor(server.cfg))
	credential := &auth.Auth{
		ID:       "codex-combo-test",
		Provider: "codex",
		Status:   auth.StatusActive,
		Attributes: map[string]string{
			auth.AttributeAPIKey: "test-codex-key",
			"base_url":           upstream.URL,
		},
	}
	if _, err := server.handlers.AuthManager.Register(context.Background(), credential); err != nil {
		t.Fatal(err)
	}
	registry.GetGlobalRegistry().RegisterClient(credential.ID, credential.Provider, []*registry.ModelInfo{{ID: "gpt-5-codex"}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(credential.ID) })

	for _, alias := range []string{"phoenix/coding", "coding"} {
		t.Run(alias, func(t *testing.T) {
			response := httptest.NewRecorder()
			body := `{"model":"` + alias + `","input":"hello"}`
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
			request.Header.Set("Authorization", "Bearer test-key")
			request.Header.Set("Content-Type", "application/json")
			server.engine.ServeHTTP(response, request)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
			}
			if got := <-upstreamModels; got != "gpt-5-codex" {
				t.Fatalf("upstream model = %q want gpt-5-codex", got)
			}
		})
	}
}
