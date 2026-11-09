package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"

	apimanageraccess "github.com/Anony68/PhoenixProxyAPI/internal/access/apimanager_access"
	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	sdkaccess "github.com/Anony68/PhoenixProxyAPI/sdk/access"
)

func TestAPIManagerCreateAuthRevoke(t *testing.T) {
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
		combo.Register(nil)
	})
	apimanageraccess.Register(svc)

	hashed, err := bcrypt.GenerateFromPassword([]byte("test-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		AuthDir: authDir,
		RemoteManagement: config.RemoteManagement{
			SecretKey: string(hashed),
		},
	}
	accessManager := sdkaccess.NewManager()
	accessManager.SetProviders(sdkaccess.RegisteredProviders())

	s := NewServer(cfg, nil, accessManager, authDir+"/config.yaml",
		WithLocalManagementPassword("test-password"),
		WithAPIManagerService(svc),
	)

	createReq := httptest.NewRequest(http.MethodPost, "/v0/management/api-manager/keys", bytes.NewBufferString(`{"name":"dev"}`))
	createReq.RemoteAddr = "127.0.0.1:1234"
	createReq.Header.Set("Authorization", "Bearer test-password")
	createReq.Header.Set("Content-Type", "application/json")
	createRec := httptest.NewRecorder()
	s.engine.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusOK && createRec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	secret, _ := created["secret"].(string)
	id, _ := created["id"].(string)
	if secret == "" || id == "" {
		t.Fatalf("expected secret+id once, got %#v", created)
	}

	modelsReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	modelsReq.Header.Set("Authorization", "Bearer "+secret)
	modelsRec := httptest.NewRecorder()
	s.engine.ServeHTTP(modelsRec, modelsReq)
	if modelsRec.Code == http.StatusUnauthorized {
		t.Fatalf("models auth failed before revoke: %s", modelsRec.Body.String())
	}

	revokeReq := httptest.NewRequest(http.MethodPost, "/v0/management/api-manager/keys/"+id+"/revoke", nil)
	revokeReq.RemoteAddr = "127.0.0.1:1234"
	revokeReq.Header.Set("Authorization", "Bearer test-password")
	revokeRec := httptest.NewRecorder()
	s.engine.ServeHTTP(revokeRec, revokeReq)
	if revokeRec.Code != http.StatusOK && revokeRec.Code != http.StatusNoContent {
		t.Fatalf("revoke status=%d body=%s", revokeRec.Code, revokeRec.Body.String())
	}

	afterReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	afterReq.Header.Set("Authorization", "Bearer "+secret)
	afterRec := httptest.NewRecorder()
	s.engine.ServeHTTP(afterRec, afterReq)
	if afterRec.Code != http.StatusUnauthorized {
		t.Fatalf("after revoke status=%d want 401 body=%s", afterRec.Code, afterRec.Body.String())
	}
}

func TestAPIManagerRegisterCleanupRestoresConfigAPIKeyAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	authDir := t.TempDir()

	svc, err := apimanager.OpenDefault(ctx, authDir, nil)
	if err != nil {
		t.Fatalf("OpenDefault: %v", err)
	}
	t.Cleanup(func() {
		apimanageraccess.Register(nil)
		apimanageraccess.SetQuota(nil)
		combo.Register(nil)
	})
	if _, _, err := svc.Create(ctx, apimanager.CreateInput{Name: "pollute"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	apimanageraccess.Register(svc)

	polluted := newTestServer(t)
	polluteReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	polluteReq.Header.Set("Authorization", "Bearer test-key")
	polluteRec := httptest.NewRecorder()
	polluted.engine.ServeHTTP(polluteRec, polluteReq)
	if polluteRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected sticky Current() to suppress YAML keys: status=%d body=%s", polluteRec.Code, polluteRec.Body.String())
	}

	apimanageraccess.Register(nil)
	apimanageraccess.SetQuota(nil)

	clean := newTestServer(t)
	cleanReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	cleanReq.Header.Set("Authorization", "Bearer test-key")
	cleanRec := httptest.NewRecorder()
	clean.engine.ServeHTTP(cleanRec, cleanReq)
	if cleanRec.Code == http.StatusUnauthorized {
		t.Fatalf("after Register(nil) config key still rejected: body=%s", cleanRec.Body.String())
	}
}

func TestComboCRUDAndDryRun(t *testing.T) {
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
		combo.Register(nil)
	})

	hashed, err := bcrypt.GenerateFromPassword([]byte("test-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		AuthDir: authDir,
		RemoteManagement: config.RemoteManagement{
			SecretKey: string(hashed),
		},
	}
	accessManager := sdkaccess.NewManager()
	accessManager.SetProviders(sdkaccess.RegisteredProviders())
	s := NewServer(cfg, nil, accessManager, authDir+"/config.yaml",
		WithLocalManagementPassword("test-password"),
		WithAPIManagerService(svc),
	)

	body := `{"name":"coding-pool","strategy":"weighted","members":[{"model":"gpt-5.1","weight":3},{"model":"claude","weight":1}]}`
	createReq := httptest.NewRequest(http.MethodPost, "/v0/management/api-manager/combos", bytes.NewBufferString(body))
	createReq.RemoteAddr = "127.0.0.1:1234"
	createReq.Header.Set("Authorization", "Bearer test-password")
	createReq.Header.Set("Content-Type", "application/json")
	createRec := httptest.NewRecorder()
	s.engine.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create combo status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	id, _ := created["id"].(string)
	if id == "" || created["strategy"] != "weighted" {
		t.Fatalf("unexpected create payload %#v", created)
	}

	dryReq := httptest.NewRequest(http.MethodPost, "/v0/management/api-manager/combos/"+id+"/dry-run", nil)
	dryReq.RemoteAddr = "127.0.0.1:1234"
	dryReq.Header.Set("Authorization", "Bearer test-password")
	dryRec := httptest.NewRecorder()
	s.engine.ServeHTTP(dryRec, dryReq)
	if dryRec.Code != http.StatusOK {
		t.Fatalf("dry-run status=%d body=%s", dryRec.Code, dryRec.Body.String())
	}
	var dry map[string]any
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dry); err != nil {
		t.Fatal(err)
	}
	if dry["combo_name"] != "coding-pool" || dry["model"] == "" {
		t.Fatalf("dry-run payload %#v", dry)
	}

	resolved, ok, err := combo.Current().Resolve(ctx, "coding-pool")
	if err != nil || !ok || resolved.Model == "" {
		t.Fatalf("resolve bare: %+v ok=%v err=%v", resolved, ok, err)
	}
	resolved2, ok, err := combo.Current().Resolve(ctx, "combo/coding-pool")
	if err != nil || !ok || resolved2.Model == "" {
		t.Fatalf("resolve prefix: %+v ok=%v err=%v", resolved2, ok, err)
	}
}
