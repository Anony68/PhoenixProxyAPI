package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"

	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/Anony68/PhoenixProxyAPI/internal/runtime/executor"
	"github.com/Anony68/PhoenixProxyAPI/internal/util"
	sdkAuth "github.com/Anony68/PhoenixProxyAPI/sdk/auth"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
	"github.com/tiktoken-go/tokenizer"
)

// WebProbeOptions configures the web-model limit probe.
type WebProbeOptions struct {
	ConfigPath string
	Provider   string // chatgpt-web or gemini-web
	Model      string // upstream id without the provider prefix, e.g. gpt-6.1-sol-wm
	AuthName   string // optional auth file name; the first enabled credential otherwise
	MinChars   int    // first prompt size
	MaxChars   int    // stop growing at this size
	Recall     bool   // also measure how much of the prompt the model can still read back
	Out        io.Writer
}

// webProbeSender sends one prompt and returns the answer text or an error with its HTTP status.
type webProbeSender func(ctx context.Context, prompt string) (string, error)

// probeOutcome classifies one attempt.
type probeOutcome struct {
	ok     bool
	status int
	answer string
	err    error
}

// DoWebProbe measures a web model's limits with real requests on a stored credential:
//   - accept limit: the largest prompt the site accepts (grow by doubling, then binary search);
//   - recall limit: the largest accepted prompt whose first line the model can still repeat.
//
// Every step is a real request on the account, so the probe stops on auth or rate-limit errors.
func DoWebProbe(opts WebProbeOptions) int {
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	send, errSetup := newWebProbeSender(opts)
	if errSetup != nil {
		fmt.Fprintf(out, "webprobe: %v\n", errSetup)
		return 1
	}
	return runWebProbe(context.Background(), opts, send, out)
}

func runWebProbe(ctx context.Context, opts WebProbeOptions, send webProbeSender, out io.Writer) int {
	minChars, maxChars := opts.MinChars, opts.MaxChars
	if minChars <= 0 {
		minChars = 16_000
	}
	if maxChars < minChars {
		maxChars = 4_000_000
	}
	fmt.Fprintf(out, "webprobe %s/%s: accept limit, %d..%d characters\n", opts.Provider, opts.Model, minChars, maxChars)

	try := func(size int) (probeOutcome, bool) {
		prompt := webProbeFiller(size) + "\n\nReply with exactly: OK"
		answer, err := send(ctx, prompt)
		outcome := probeOutcome{ok: err == nil, answer: answer, err: err, status: webProbeStatus(err)}
		fmt.Fprintf(out, "  %9d chars ~%8d tokens -> %s\n", size, webProbeTokens(prompt), describeProbe(outcome))
		if !outcome.ok && webProbeFatal(outcome.status) {
			fmt.Fprintf(out, "webprobe: stopped, status %d is not a size limit (%v)\n", outcome.status, err)
			return outcome, false
		}
		return outcome, true
	}

	lastOK, firstFail := 0, 0
	var failure probeOutcome
	for size := minChars; ; size *= 2 {
		if size > maxChars {
			size = maxChars
		}
		outcome, cont := try(size)
		if !cont {
			return 1
		}
		if outcome.ok {
			lastOK = size
		} else {
			firstFail, failure = size, outcome
			break
		}
		if size == maxChars {
			break
		}
	}
	if lastOK == 0 {
		fmt.Fprintf(out, "webprobe: even %d characters failed (%s); lower -min\n", minChars, describeProbe(failure))
		return 1
	}
	for firstFail > 0 && firstFail-lastOK > lastOK/20 {
		mid := lastOK + (firstFail-lastOK)/2
		outcome, cont := try(mid)
		if !cont {
			return 1
		}
		if outcome.ok {
			lastOK = mid
		} else {
			firstFail, failure = mid, outcome
		}
	}
	acceptTokens := webProbeTokens(webProbeFiller(lastOK))
	if firstFail > 0 {
		fmt.Fprintf(out, "ACCEPT LIMIT: about %d characters (~%d tokens); %d characters fail with %s\n", lastOK, acceptTokens, firstFail, describeProbe(failure))
	} else {
		fmt.Fprintf(out, "ACCEPT LIMIT: at least %d characters (~%d tokens); raise -max to search further\n", lastOK, acceptTokens)
	}

	if !opts.Recall {
		return 0
	}
	fmt.Fprintf(out, "webprobe: recall check, a code on the first line must be repeated after the filler\n")
	bestRecall := 0
	for _, fraction := range []int{16, 8, 4, 2, 1} {
		size := lastOK / fraction
		if size < 1000 {
			continue
		}
		code := fmt.Sprintf("ZX-%06d", rand.IntN(1_000_000))
		prompt := "The secret code is " + code + ". Remember it.\n\n" + webProbeFiller(size) +
			"\n\nWhat is the secret code given on the very first line? Reply with the code only."
		answer, err := send(ctx, prompt)
		recalled := err == nil && strings.Contains(answer, code)
		status := "recalled"
		switch {
		case err != nil:
			status = "error: " + describeProbe(probeOutcome{status: webProbeStatus(err), err: err})
			if webProbeFatal(webProbeStatus(err)) {
				fmt.Fprintf(out, "webprobe: stopped, status %d is not a size limit (%v)\n", webProbeStatus(err), err)
				return 1
			}
		case !recalled:
			status = "NOT recalled"
		}
		fmt.Fprintf(out, "  %9d chars ~%8d tokens -> %s\n", size, webProbeTokens(prompt), status)
		if recalled {
			bestRecall = size
		}
	}
	if bestRecall > 0 {
		fmt.Fprintf(out, "RECALL LIMIT: the model still reads the start of a %d-character prompt (~%d tokens)\n", bestRecall, webProbeTokens(webProbeFiller(bestRecall)))
	} else {
		fmt.Fprintf(out, "RECALL LIMIT: the model did not recall the first line at any tested size\n")
	}
	return 0
}

// webProbeFiller builds deterministic numbered sentences of the given length; they tokenize like
// ordinary prose, unlike a run of one repeated character.
func webProbeFiller(size int) string {
	var b strings.Builder
	b.Grow(size + 80)
	for i := 1; b.Len() < size; i++ {
		fmt.Fprintf(&b, "Line %06d: the quick brown fox jumps over the lazy dog near river bank number %d.\n", i, i%97)
	}
	return b.String()[:size]
}

func webProbeTokens(text string) int {
	enc, err := tokenizer.Get(tokenizer.O200kBase)
	if err != nil {
		return len(text) / 4
	}
	n, err := enc.Count(text)
	if err != nil {
		return len(text) / 4
	}
	return n
}

func webProbeStatus(err error) int {
	var status interface{ StatusCode() int }
	if errors.As(err, &status) && status != nil {
		return status.StatusCode()
	}
	return 0
}

// webProbeFatal reports errors that say nothing about size: bad credential or a rate limit.
func webProbeFatal(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests
}

func describeProbe(o probeOutcome) string {
	if o.ok {
		return "accepted"
	}
	msg := ""
	if o.err != nil {
		msg = o.err.Error()
		if len(msg) > 120 {
			msg = msg[:120] + "..."
		}
	}
	if o.status != 0 {
		return fmt.Sprintf("HTTP %d %s", o.status, msg)
	}
	return msg
}

func newWebProbeSender(opts WebProbeOptions) (webProbeSender, error) {
	provider := strings.TrimSpace(opts.Provider)
	if provider != "chatgpt-web" && provider != "gemini-web" {
		return nil, fmt.Errorf("-provider must be chatgpt-web or gemini-web")
	}
	model := strings.TrimPrefix(strings.TrimSpace(opts.Model), provider+"/")
	if model == "" {
		return nil, fmt.Errorf("-model is required")
	}
	cfg, err := config.LoadConfig(opts.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	authDir, err := util.ResolveAuthDir(cfg.AuthDir)
	if err != nil {
		return nil, fmt.Errorf("auth dir: %w", err)
	}
	store := sdkAuth.NewFileTokenStore()
	store.SetBaseDir(authDir)
	auths, err := store.List(context.Background())
	if err != nil {
		return nil, fmt.Errorf("list credentials: %w", err)
	}
	var record *cliproxyauth.Auth
	for _, a := range auths {
		if a == nil || a.Disabled || !strings.EqualFold(a.Provider, provider) {
			continue
		}
		if opts.AuthName != "" && a.ID != opts.AuthName && a.FileName != opts.AuthName {
			continue
		}
		record = a
		break
	}
	if record == nil {
		return nil, fmt.Errorf("no enabled %s credential found in %s", provider, authDir)
	}
	var exec interface {
		Execute(context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error)
	}
	if provider == "chatgpt-web" {
		exec = executor.NewChatGPTWebExecutor(cfg)
	} else {
		exec = executor.NewGeminiWebExecutor(cfg)
	}
	publicModel := provider + "/" + model
	return func(ctx context.Context, prompt string) (string, error) {
		doc := ojson.NewDocString(`{"model":"","messages":[{"role":"user","content":""}]}`)
		_ = doc.Set("model", publicModel)
		_ = doc.Set("messages.0.content", prompt)
		resp, errExec := exec.Execute(ctx, record, cliproxyexecutor.Request{Model: publicModel, Payload: doc.Bytes()}, cliproxyexecutor.Options{
			SourceFormat: sdktranslator.FormatOpenAI,
			Metadata:     map[string]any{executor.WebProbeNoTrimMetadataKey: true},
		})
		if errExec != nil {
			return "", errExec
		}
		return ojson.GetBytes(resp.Payload, "choices.0.message.content").String(), nil
	}, nil
}
