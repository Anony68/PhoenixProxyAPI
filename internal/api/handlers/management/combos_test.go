package management

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	sqlitestore "github.com/Anony68/PhoenixProxyAPI/internal/store/sqlite"
	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
	"github.com/gin-gonic/gin"
)

func TestListCombosIncludesUsageTotals(t *testing.T) {
	ctx := context.Background()
	db, err := sqlitestore.Open(filepath.Join(t.TempDir(), "combos.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlitestore.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}

	comboSvc := combo.NewService(combo.NewMemoryStore(), nil)
	created, _, err := comboSvc.Create(ctx, combo.CreateInput{
		Name:     "coding-pool",
		Strategy: combo.StrategyPriority,
		Members:  []combo.Member{{Model: "gpt-test"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	recorder, _ := usage.New(db)
	if err := recorder.AddCombo(ctx, created.ID, usage.UsageSample{OK: true, TokensIn: 12, TokensOut: 6, CostUSD: 0.04}); err != nil {
		t.Fatal(err)
	}
	if err := recorder.AddCombo(ctx, created.ID, usage.UsageSample{OK: false, TokensIn: 3, TokensOut: 1}); err != nil {
		t.Fatal(err)
	}

	h := &Handler{}
	h.SetComboService(comboSvc)
	h.SetAPIManagerUsage(recorder)
	response := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(response)
	ginCtx.Request = httptest.NewRequest(http.MethodGet, "/v8/management/api-manager/combos", nil)
	h.ListCombos(ginCtx)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
	}
	var body struct {
		Combos []struct {
			ID    string                `json:"id"`
			Usage usage.ComboUsageStats `json:"usage"`
		} `json:"combos"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Combos) != 1 || body.Combos[0].ID != created.ID {
		t.Fatalf("combos = %+v", body.Combos)
	}
	got := body.Combos[0].Usage
	if got.RequestsOK != 1 || got.RequestsErr != 1 || got.TokensIn != 15 || got.TokensOut != 7 || got.CostUSD != 0.04 {
		t.Fatalf("usage = %+v", got)
	}
	if len(got.RecentRequests) != 1 || got.RecentRequests[0].Success != 1 || got.RecentRequests[0].Failed != 1 {
		t.Fatalf("recent requests = %+v", got.RecentRequests)
	}
}
