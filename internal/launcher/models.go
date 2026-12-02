package launcher

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	claudemodels "github.com/Anony68/PhoenixProxyAPI/internal/client/claude/models"
	"github.com/MoeForge/moego/ojson"
)

// aliasPin is the proxy model a Claude Code alias (opus, sonnet, haiku, fable) runs on.
type aliasPin struct {
	Alias string
	Model string
	Name  string
}

// proxyModel is one /v1/models entry as Claude Code sees it.
type proxyModel struct {
	ID    string // real id, e.g. coding-medium
	Name  string
	Combo bool
}

// apiClient fails fast when the server is unreachable; bodies are small JSON documents.
func apiClient() *http.Client {
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
		Proxy:       http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
	}}
}

func getJSON(baseURL, key, path string, header map[string]string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := apiClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", path, resp.Status)
	}
	return body, nil
}

// fetchAliasPins reads the server's claude-code-router.model-aliases.
func fetchAliasPins(baseURL, key string) ([]aliasPin, error) {
	body, err := getJSON(baseURL, key, "/v1/launcher/config", nil)
	if err != nil {
		return nil, err
	}
	var pins []aliasPin
	ojson.GetBytes(body, "model_aliases").ForEach(func(alias, v ojson.Result) bool {
		if model := v.Get("model").String(); model != "" {
			pins = append(pins, aliasPin{Alias: alias.String(), Model: model, Name: v.Get("name").String()})
		}
		return true
	})
	sort.Slice(pins, func(i, j int) bool { return pins[i].Alias < pins[j].Alias })
	return pins, nil
}

// fetchModels lists the models and combos the key may use, combos first.
func fetchModels(baseURL, key string) ([]proxyModel, error) {
	body, err := getJSON(baseURL, key, "/v1/models", map[string]string{"Anthropic-Version": "2023-06-01"})
	if err != nil {
		return nil, err
	}
	var out []proxyModel
	ojson.GetBytes(body, "data").ForEach(func(_, m ojson.Result) bool {
		id := claudemodels.ResolveClaudeModelIDPrefix(m.Get("id").String())
		if id != "" {
			out = append(out, proxyModel{ID: id, Name: m.Get("display_name").String(), Combo: m.Get("owned_by").String() == "combo"})
		}
		return true
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Combo && !out[j].Combo })
	return out, nil
}

// pinEnv returns the inline settings env that points each alias at its proxy model. Non-Claude
// ids are cloaked because Claude Code ignores model ids without "claude"; the server decodes them.
func pinEnv(pins []aliasPin) map[string]string {
	env := map[string]string{}
	for _, p := range pins {
		prefix := "ANTHROPIC_DEFAULT_" + strings.ToUpper(p.Alias) + "_MODEL"
		env[prefix] = claudemodels.EnsureClaudeModelIDPrefix(p.Model)
		env[prefix+"_NAME"] = firstNonEmpty(p.Name, p.Model)
		env[prefix+"_DESCRIPTION"] = "PhoenixProxy " + p.Model
	}
	return env
}
