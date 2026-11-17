package claude

import (
	"strconv"
	"strings"
	"sync"

	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/MoeForge/moego/ojson"
	log "github.com/sirupsen/logrus"
	"github.com/tiktoken-go/tokenizer"
)

const (
	defaultLongContextThreshold = 60000
	subagentTagOpen             = "<CCR-SUBAGENT-MODEL>"
	subagentTagClose            = "</CCR-SUBAGENT-MODEL>"
)

var routerCodec = sync.OnceValues(func() (tokenizer.Codec, error) { return tokenizer.Get(tokenizer.Cl100kBase) })

// routeClaudeCodeModel rewrites the request model by claude-code-router scenario.
// A <CCR-SUBAGENT-MODEL> tag in the system prompt always wins and is stripped.
// Scenario routes apply only to Claude Code built-in claude-* ids, so models picked
// explicitly with /model (cloaked ids are already decoded) pass through unchanged.
func routeClaudeCodeModel(cfg *config.SDKConfig, rawJSON []byte) []byte {
	if cfg == nil || !cfg.ClaudeCodeRouter.Enabled {
		return rawJSON
	}
	r := cfg.ClaudeCodeRouter
	model := ojson.GetBytesNoCopy(rawJSON, "model").String()

	doc := ojson.NewDoc(rawJSON)
	scenario := "subagent"
	target, stripped := takeSubagentModel(doc, rawJSON)
	if target == "" && strings.HasPrefix(strings.ToLower(model), "claude-") {
		target, scenario = pickScenario(r, model, rawJSON)
	}
	if target == "" {
		if stripped {
			return doc.Bytes()
		}
		return rawJSON
	}
	if errSet := doc.Set("model", target); errSet != nil {
		log.Warnf("claude-code-router: set model: %v", errSet)
		return rawJSON
	}
	log.Debugf("claude-code-router: %s %s -> %s", scenario, model, target)
	return doc.Bytes()
}

// pickScenario follows claude-code-router order: long context, background, web search, think, default.
func pickScenario(r config.ClaudeCodeRouterConfig, model string, rawJSON []byte) (string, string) {
	if r.LongContext != "" {
		threshold := r.LongContextThreshold
		if threshold <= 0 {
			threshold = defaultLongContextThreshold
		}
		if estimatePromptTokens(rawJSON, threshold) > threshold {
			return r.LongContext, "long-context"
		}
	}
	if r.Background != "" && strings.Contains(strings.ToLower(model), "haiku") {
		return r.Background, "background"
	}
	if r.WebSearch != "" && hasWebSearchTool(rawJSON) {
		return r.WebSearch, "web-search"
	}
	if r.Think != "" {
		if t := ojson.GetBytesNoCopy(rawJSON, "thinking.type").String(); t != "" && t != "disabled" {
			return r.Think, "think"
		}
	}
	return r.Default, "default"
}

func hasWebSearchTool(rawJSON []byte) bool {
	for _, tool := range ojson.GetBytesNoCopy(rawJSON, "tools").Array() {
		if strings.HasPrefix(tool.Get("type").String(), "web_search") {
			return true
		}
	}
	return false
}

// takeSubagentModel removes the first <CCR-SUBAGENT-MODEL>x</CCR-SUBAGENT-MODEL> tag from the
// system prompt and returns x.
func takeSubagentModel(doc *ojson.Doc, rawJSON []byte) (string, bool) {
	system := ojson.GetBytesNoCopy(rawJSON, "system")
	if system.Type == ojson.String {
		model, rest, ok := cutSubagentTag(system.String())
		return model, ok && doc.Set("system", rest) == nil
	}
	for i, block := range system.Array() {
		if model, rest, ok := cutSubagentTag(block.Get("text").String()); ok {
			return model, doc.Set("system."+strconv.Itoa(i)+".text", rest) == nil
		}
	}
	return "", false
}

func cutSubagentTag(text string) (model, rest string, ok bool) {
	before, after, found := strings.Cut(text, subagentTagOpen)
	if !found {
		return "", text, false
	}
	inner, tail, found := strings.Cut(after, subagentTagClose)
	if !found {
		return "", text, false
	}
	return strings.TrimSpace(inner), before + tail, true
}

// estimatePromptTokens counts cl100k tokens of system, message text, tool payloads and tool
// schemas, skipping images. A BPE token is at least one byte, so text no longer than limit
// is returned as its byte length without tokenizing.
func estimatePromptTokens(rawJSON []byte, limit int) int {
	var b strings.Builder
	add := func(s string) {
		if s != "" {
			b.WriteString(s)
			b.WriteByte('\n')
		}
	}
	addBlocks := func(v ojson.Result) {
		if v.Type == ojson.String {
			add(v.String())
			return
		}
		for _, block := range v.Array() {
			switch block.Get("type").String() {
			case "text":
				add(block.Get("text").String())
			case "tool_use":
				add(block.Get("input").Raw)
			case "tool_result":
				if c := block.Get("content"); c.Type == ojson.String {
					add(c.String())
				} else {
					for _, part := range c.Array() {
						add(part.Get("text").String())
					}
				}
			}
		}
	}
	addBlocks(ojson.GetBytesNoCopy(rawJSON, "system"))
	for _, msg := range ojson.GetBytesNoCopy(rawJSON, "messages").Array() {
		addBlocks(msg.Get("content"))
	}
	for _, tool := range ojson.GetBytesNoCopy(rawJSON, "tools").Array() {
		add(tool.Get("name").String())
		add(tool.Get("description").String())
		add(tool.Get("input_schema").Raw)
	}
	text := b.String()
	if len(text) <= limit {
		return len(text)
	}
	codec, err := routerCodec()
	if err != nil {
		return len(text) / 4
	}
	n, err := codec.Count(text)
	if err != nil {
		return len(text) / 4
	}
	return n
}
