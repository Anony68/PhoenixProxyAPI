package cursor

// Live model catalog via aiserver.v1.AiService/AvailableModels (Connect JSON),
// ported from OmniRoute src/lib/providerModels/cursorAvailableModels.ts and
// cursorAutoCatalog.ts.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/base64"
)

// AvailableModelsURL is Cursor's model catalog RPC.
const AvailableModelsURL = APIBaseURL + "/aiserver.v1.AiService/AvailableModels"

// LiveModel is one catalog entry (Cursor model id, display name).
type LiveModel struct {
	ID   string
	Name string
}

var cursorSegmentOverrides = map[string]string{
	"gpt": "GPT", "claude": "Claude", "gemini": "Gemini", "grok": "Grok", "kimi": "Kimi",
	"composer": "Composer", "opus": "Opus", "sonnet": "Sonnet", "haiku": "Haiku", "codex": "Codex",
	"mini": "Mini", "nano": "Nano", "max": "Max", "high": "High", "low": "Low", "medium": "Medium",
	"xhigh": "XHigh", "none": "None", "fast": "Fast", "thinking": "Thinking", "extra": "Extra",
	"spark": "Spark", "preview": "Preview", "flash": "Flash", "pro": "Pro",
}

var cursorDigitPairRe = regexp.MustCompile(`(\d+)-(\d+)(-|$)`)

// HumanizeModelID ports humanizeCursorModelId ("claude-opus-4-7" -> "Claude Opus 4.7").
func HumanizeModelID(id string) string {
	if id == "auto" {
		return "Auto (Server Picks)"
	}
	// JS uses (?=-|$); capturing the "-" instead consumes it, which yields the
	// same non-overlapping matches.
	collapsed := cursorDigitPairRe.ReplaceAllString(id, "$1.$2$3")
	parts := strings.Split(collapsed, "-")
	for i, p := range parts {
		switch {
		case cursorSegmentOverrides[p] != "":
			parts[i] = cursorSegmentOverrides[p]
		case p != "" && p[0] >= '0' && p[0] <= '9':
		case p != "":
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

func pickString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// NormalizeAvailableModels parses an AvailableModels JSON payload, skips
// disabled/unusable entries, and always exposes auto plus the auto-cost /
// auto-balance / auto-intelligence router modes.
func NormalizeAvailableModels(payload []byte) ([]LiveModel, error) {
	var root any
	if err := json.Unmarshal(payload, &root); err != nil {
		return nil, err
	}
	var candidates []any
	if obj, ok := root.(map[string]any); ok {
		for _, k := range []string{"models", "availableModels", "available_models", "model"} {
			if arr, okArr := obj[k].([]any); okArr {
				candidates = append(candidates, arr...)
			}
		}
		if nested, okNested := obj["models"].(map[string]any); okNested {
			for _, k := range []string{"models", "items", "list"} {
				if arr, okArr := nested[k].([]any); okArr {
					candidates = append(candidates, arr...)
				}
			}
		}
	}
	if arr, ok := root.([]any); ok {
		candidates = append(candidates, arr...)
	}
	seen := map[string]bool{}
	var out []LiveModel
	for _, item := range candidates {
		if s, ok := item.(string); ok {
			id := strings.TrimSpace(s)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, LiveModel{ID: id, Name: HumanizeModelID(id)})
			continue
		}
		rec, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := pickString(rec, "name", "modelId", "model_id", "id", "slug")
		if id == "" || seen[id] {
			continue
		}
		if rec["disabled"] == true || rec["isDisabled"] == true || rec["usable"] == false || rec["isUsable"] == false {
			continue
		}
		seen[id] = true
		name := pickString(rec, "displayName", "display_name", "title", "label")
		if name == "" {
			name = HumanizeModelID(id)
		}
		out = append(out, LiveModel{ID: id, Name: name})
	}
	return ensureAutoEntries(out), nil
}

func ensureAutoEntries(models []LiveModel) []LiveModel {
	byID := map[string]LiveModel{}
	for _, m := range models {
		byID[m.ID] = m
	}
	out := models
	if _, ok := byID["auto"]; !ok {
		name := "Auto (current, default)"
		if d, okD := byID["default"]; okD && d.Name != "" {
			name = d.Name
		}
		out = append([]LiveModel{{ID: "auto", Name: name}}, out...)
		byID["auto"] = out[0]
	}
	for _, v := range []LiveModel{{"auto-cost", "Auto (cost)"}, {"auto-balance", "Auto (balance)"}, {"auto-intelligence", "Auto (intelligence)"}} {
		if _, ok := byID[v.ID]; !ok {
			out = append(out, v)
			byID[v.ID] = v
		}
	}
	return out
}

// IDEChecksum is the IDE-style x-cursor-checksum from OmniRoute CursorService:
// the unix-seconds string XORed with a rolling key (start 165), std base64, ",", machine id.
func IDEChecksum(machineID string, now time.Time) string {
	ts := strconv.FormatInt(now.Unix(), 10)
	key := 165
	enc := make([]byte, len(ts))
	for i := 0; i < len(ts); i++ {
		c := int(ts[i])
		enc[i] = byte(c ^ key)
		key = (key + c) & 0xff
	}
	return base64.StdEncoding.EncodeToString(enc) + "," + machineID
}

func cursorClientOS() string {
	switch runtime.GOOS {
	case "windows":
		return "windows"
	case "darwin":
		return "macos"
	}
	return "linux"
}

func cursorClientArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	}
	return runtime.GOARCH
}

// FetchAvailableModels calls AvailableModels with the IDE header profile.
// clientVersion is the pinned agent CLI build id (OmniRoute CURSOR_CONFIG.clientVersion).
func FetchAvailableModels(ctx context.Context, client *http.Client, accessToken, machineID, clientVersion string) ([]LiveModel, error) {
	if strings.TrimSpace(accessToken) == "" {
		return nil, errors.New("cursor access token is required for AvailableModels")
	}
	if machineID == "" {
		machineID = LocalMachineID()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, AvailableModelsURL, bytes.NewReader([]byte("{}")))
	if err != nil {
		return nil, err
	}
	ua := "Cursor/" + clientVersion
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("User-Agent", ua)
	req.Header.Set("X-Cursor-Client-Version", clientVersion)
	req.Header.Set("X-Cursor-Client-Type", "ide")
	req.Header.Set("X-Cursor-Client-Os", cursorClientOS())
	req.Header.Set("X-Cursor-Client-Arch", cursorClientArch())
	req.Header.Set("X-Cursor-Client-Device-Type", "desktop")
	req.Header.Set("X-Cursor-User-Agent", ua)
	req.Header.Set("X-Cursor-Checksum", IDEChecksum(machineID, time.Now()))
	req.Header.Set("X-Ghost-Mode", "false")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("cursor AvailableModels failed: %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); strings.Contains(ct, "proto") {
		return nil, errors.New("cursor AvailableModels returned protobuf; JSON catalog unavailable")
	}
	return NormalizeAvailableModels(body)
}
