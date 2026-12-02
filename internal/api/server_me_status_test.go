package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	apimanageraccess "github.com/Anony68/PhoenixProxyAPI/internal/access/apimanager_access"
	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
	sdkaccess "github.com/Anony68/PhoenixProxyAPI/sdk/access"
)

func TestMeStatusReportsOwnKeyOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	authDir := t.TempDir()
	ctx := context.Background()
	svc, err := apimanager.OpenDefault(ctx, authDir, nil)
	if err != nil {
		t.Fatalf("OpenDefault: %v", err)
	}
	t.Cleanup(func() {
		apimanageraccess.Register(nil)
		apimanageraccess.SetQuota(nil)
		sdkaccess.ClearExclusiveProvider()
		combo.Register(nil)
	})
	rpd := 10
	daily := 2.0
	mine, secret, err := svc.Create(ctx, apimanager.CreateInput{Name: "mine", MaxRequestsPerDay: &rpd, UsageLimitEnabled: true, DailyUsageLimitUSD: &daily})
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := svc.Create(ctx, apimanager.CreateInput{Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := usage.New(svc.DB())
	now := time.Now().UTC()
	if err := rec.AddAt(ctx, mine.ID, usage.UsageSample{OK: true, TokensIn: 100, TokensOut: 50, CostUSD: 0.5}, now); err != nil {
		t.Fatal(err)
	}
	if err := rec.AddAt(ctx, other.ID, usage.UsageSample{OK: true, TokensIn: 9999, CostUSD: 9}, now); err != nil {
		t.Fatal(err)
	}

	accessManager := sdkaccess.NewManager()
	s := NewServer(&config.Config{AuthDir: authDir}, nil, accessManager, authDir+"/config.yaml", WithAPIManagerService(svc))
	accessManager.SetProviders(sdkaccess.RegisteredProviders())

	req := httptest.NewRequest(http.MethodGet, "/v1/me/status", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	w := httptest.NewRecorder()
	s.engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, secret) || strings.Contains(body, other.ID) {
		t.Fatalf("response leaks a secret or another key: %s", body)
	}
	var got struct {
		APIKey struct{ ID string } `json:"apiKey"`
		Usage  struct {
			Daily struct {
				CostUSD  float64 `json:"costUsd"`
				Requests int64   `json:"requests"`
				Tokens   struct{ Total int64 }
			} `json:"daily"`
		} `json:"usage"`
		Limits []struct {
			ID        string
			Used      float64
			Remaining float64
		} `json:"limits"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.APIKey.ID != mine.ID || got.Usage.Daily.Requests != 1 || got.Usage.Daily.CostUSD != 0.5 || got.Usage.Daily.Tokens.Total != 150 {
		t.Fatalf("status = %+v", got)
	}
	if len(got.Limits) != 2 || got.Limits[0].ID != "requests:daily" || got.Limits[0].Remaining != 9 || got.Limits[1].ID != "usage_limit:daily" || got.Limits[1].Used != 0.5 {
		t.Fatalf("limits = %+v", got.Limits)
	}

	anon := httptest.NewRecorder()
	s.engine.ServeHTTP(anon, httptest.NewRequest(http.MethodGet, "/v1/me/status", nil))
	if anon.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", anon.Code)
	}
}
