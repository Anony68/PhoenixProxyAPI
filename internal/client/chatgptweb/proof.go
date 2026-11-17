package chatgptweb

import (
	cryptorand "crypto/rand"
	"encoding/json"
	"fmt"
	mathrand "math/rand"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
)

type mathRand = mathrand.Rand

func mathRandNew(seed int64) *mathRand {
	return mathrand.New(mathrand.NewSource(seed))
}

const (
	PrefixRequirements  = "gAAAAAC"
	PrefixProof         = "gAAAAAB"
	Suffix              = "~S"
	ErrorPrefix         = "wQ8Lk5FbGpA2NcR9dShT6gYjU7VxZ4D"
	DefaultErrorPayload = "ImUi"
	DefaultFlow         = "chatgpt"
	fingerprintSize     = 25
)

var browserWindowKeys = []string{
	"onchange", "onclick", "onload", "onerror", "onresize",
	"onmouseover", "onmouseout", "onfocus", "onblur", "onscroll",
	"onkeydown", "onkeyup", "onkeypress",
	"requestIdleCallback", "requestAnimationFrame", "setTimeout",
	"fetch", "console", "Promise", "Map", "Set", "WeakMap", "WeakSet",
	"crypto", "performance", "navigator", "document", "location", "history",
	"localStorage", "sessionStorage", "indexedDB",
	"Image", "XMLHttpRequest", "FormData", "Headers", "Request", "Response",
	"alert", "confirm", "prompt", "close", "focus", "blur",
	"addEventListener", "removeEventListener", "dispatchEvent",
	"scrollTo", "scrollBy", "scroll", "matchMedia", "getComputedStyle",
	"getSelection", "find", "stop", "open", "print", "captureEvents",
	"releaseEvents", "queueMicrotask", "reportError", "structuredClone",
	"isSecureContext", "crossOriginIsolated", "originAgentCluster",
	"speechSynthesis", "MediaSource", "Blob", "File", "FileReader",
	"Atomics", "SharedArrayBuffer", "WebAssembly", "BigInt", "Symbol", "Proxy",
}

var browserDocumentKeys = []string{
	"_reactListening8in7sfyhjvp", "_reactListeningo743lnnpvdg",
	"_reactContainer$5pyziap1brc", "__reactContainer$b63yiita51i",
	"location", "cookie", "referrer", "currentScript", "body", "head", "documentElement",
}

var browserNavigatorProbes = []string{
	"windowControlsOverlay−[object WindowControlsOverlay]",
	"geolocation−[object Geolocation]",
	"clipboard−[object Clipboard]",
	"mediaDevices−[object MediaDevices]",
	"permissions−[object Permissions]",
	"bluetooth−[object Bluetooth]",
	"usb−[object USB]",
	"serial−[object Serial]",
	"hid−[object HID]",
	"presentation−[object Presentation]",
	"credentials−[object CredentialsContainer]",
}

var browserScriptURLs = []string{
	"https://chatgpt.com/backend-api/sentinel/sdk.js",
	"https://chatgpt.com/sentinel/20260423af3c/sdk.js",
}

// Config contains the explicit browser context used to create sentinel tokens.
type Config struct {
	DeviceID            string
	UserAgent           string
	Language            string
	Languages           string
	Platform            string
	Timezone            string
	ScreenWidth         int
	ScreenHeight        int
	HardwareConcurrency int
	JSHeapSizeLimit     int64
	SentinelSV          string
	BuildID             string
	FixedRandom         *float64
}

func NewConfig(userAgent string) *Config {
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}
	return &Config{
		DeviceID:            randomUUID(),
		UserAgent:           userAgent,
		Language:            "en-US",
		Languages:           "en-US,en",
		Platform:            "Win32",
		Timezone:            "America/Los_Angeles",
		ScreenWidth:         1920,
		ScreenHeight:        1080,
		HardwareConcurrency: 8,
		JSHeapSizeLimit:     4294967296,
		SentinelSV:          "20260423af3c",
		BuildID:             DefaultBuildID,
	}
}

func randomUUID() string {
	var b [16]byte
	_, _ = cryptorand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func EncodeConfig(config []any) string {
	b, err := json.Marshal(config)
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(b)
}

func EncodeString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(b)
}

func FNV1aHash(text string) string {
	const (
		fnvOffset = 2166136261
		fnvPrime  = 16777619
	)
	h := uint32(fnvOffset)
	for _, ch := range text {
		h ^= uint32(ch)
		h = imul32(h, fnvPrime)
	}
	h ^= h >> 16
	h = imul32(h, 2246822507)
	h ^= h >> 13
	h = imul32(h, 3266489909)
	h ^= h >> 16
	return fmt.Sprintf("%08x", h)
}

func imul32(a, b uint32) uint32 {
	return (a * b) & 0xFFFFFFFF
}

func (c *Config) rngFloat(rng *mathRand) float64 {
	if c.FixedRandom != nil {
		return *c.FixedRandom
	}
	return rng.Float64()
}

type fingerprintOptions struct {
	UserAgent           string
	Languages           []string
	Platform            string
	ScreenWidth         int
	ScreenHeight        int
	HardwareConcurrency int
	Timezone            string
	PageOpenedSeconds   float64
	BuildID             string
	RandomDocKey        string
	RandomWindowKey     string
	JSHeapSizeLimit     int64
	Rand                *mathrand.Rand
}

func buildFingerprint25(opts fingerprintOptions) []any {
	r := opts.Rand
	if r == nil {
		r = mathRandNew(time.Now().UnixNano())
	}
	ua := opts.UserAgent
	if ua == "" {
		ua = DefaultUserAgent
	}
	langs := opts.Languages
	if len(langs) == 0 {
		langs = []string{"en-US", "en"}
	}
	primaryLang := langs[0]
	platform := opts.Platform
	if platform == "" {
		platform = "Win32"
	}
	w, h := opts.ScreenWidth, opts.ScreenHeight
	if w == 0 {
		w = 1920
	}
	if h == 0 {
		h = 1080
	}
	timezone := opts.Timezone
	if timezone == "" {
		timezone = "America/Los_Angeles"
	}
	var dateStr string
	if loc, err := time.LoadLocation(timezone); err == nil {
		dateStr = jsDateToString(time.Now().In(loc))
	}
	if dateStr == "" {
		dateStr = jsDateToString(time.Now())
	}
	jsHeap := opts.JSHeapSizeLimit
	if jsHeap == 0 {
		jsHeap = 4294967296
	}
	r4 := r.Float64()
	buildID := opts.BuildID
	if buildID == "" {
		buildID = DefaultBuildID
	}
	navigatorProbe := browserNavigatorProbes[r.Intn(len(browserNavigatorProbes))]
	docKey := opts.RandomDocKey
	if docKey == "" {
		docKey = browserDocumentKeys[r.Intn(len(browserDocumentKeys))]
	}
	winKey := opts.RandomWindowKey
	if winKey == "" {
		winKey = browserWindowKeys[r.Intn(len(browserWindowKeys))]
	}
	perfNow := opts.PageOpenedSeconds * 1000
	if perfNow < 0 {
		perfNow = 0
	}
	hwConc := opts.HardwareConcurrency
	if hwConc == 0 {
		hwConc = 8
	}
	timeOrigin := float64(time.Now().UnixMilli()) - perfNow
	scriptURL := browserScriptURLs[r.Intn(len(browserScriptURLs))]
	windowProbes := [7]int{}
	_ = platform
	return []any{
		w + h,
		dateStr,
		jsHeap,
		0,
		ua,
		scriptURL,
		buildID,
		primaryLang,
		strings.Join(langs, ","),
		r4,
		navigatorProbe,
		docKey,
		winKey,
		perfNow,
		"",
		"",
		hwConc,
		timeOrigin,
		windowProbes[0],
		windowProbes[1],
		windowProbes[2],
		windowProbes[3],
		windowProbes[4],
		windowProbes[5],
		windowProbes[6],
	}
}

func jsDateToString(t time.Time) string {
	head := t.Format("Mon Jan 02 2006 15:04:05")
	_, offset := t.Zone()
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	hours := offset / 3600
	minutes := (offset % 3600) / 60
	gmt := fmt.Sprintf("GMT%s%02d%02d", sign, hours, minutes)
	tzShort := shortName(t)
	tzFull := fullTzName(tzShort)
	if tzFull == "" {
		tzFull = tzShort
	}
	return head + " " + gmt + " (" + tzFull + ")"
}

func shortName(t time.Time) string {
	name, _ := t.Zone()
	return name
}

func fullTzName(short string) string {
	tzMap := map[string]string{
		"PDT": "Pacific Daylight Time", "PST": "Pacific Standard Time",
		"EDT": "Eastern Daylight Time", "EST": "Eastern Standard Time",
		"CDT": "Central Daylight Time", "CST": "Central Standard Time",
		"MDT": "Mountain Daylight Time", "MST": "Mountain Standard Time",
		"BST": "British Summer Time", "GMT": "Greenwich Mean Time",
		"UTC": "Coordinated Universal Time", "JST": "Japan Standard Time",
		"KST": "Korea Standard Time", "AEST": "Australian Eastern Standard Time",
		"AEDT": "Australian Eastern Daylight Time", "NZST": "New Zealand Standard Time",
		"NZDT": "New Zealand Daylight Time", "CST_CN": "China Standard Time",
	}
	return tzMap[short]
}

func (c *Config) buildConfig(rng *mathRand, attempt *int, elapsedMs *int64) []any {
	opts := fingerprintOptions{
		UserAgent:           c.UserAgent,
		Platform:            c.Platform,
		ScreenWidth:         c.ScreenWidth,
		ScreenHeight:        c.ScreenHeight,
		HardwareConcurrency: c.HardwareConcurrency,
		JSHeapSizeLimit:     c.JSHeapSizeLimit,
		BuildID:             c.BuildID,
		Timezone:            c.Timezone,
		Rand:                rng,
	}
	if c.Languages != "" {
		opts.Languages = splitLangList(c.Languages)
	} else {
		opts.Languages = []string{c.Language, "en"}
	}
	config := buildFingerprint25(opts)
	if attempt != nil {
		config[3] = *attempt
	} else {
		config[3] = 1
	}
	if elapsedMs != nil {
		config[9] = *elapsedMs
	} else {
		config[9] = c.rngFloat(rng)
	}
	if c.DeviceID != "" {
		config[14] = c.DeviceID
	}
	return config
}

func splitLangList(s string) []string {
	out := []string{}
	cur := ""
	for _, r := range s {
		if r == ',' {
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func (c *Config) GenerateRequirementsToken() string {
	rng := mathRandNew(time.Now().UnixNano())
	config := c.buildConfig(rng, nil, nil)
	config[3] = 1
	encoded := EncodeConfig(config)
	return PrefixRequirements + encoded + Suffix
}

func (c *Config) SolveProofOfWork(seed, difficulty string) string {
	if seed == "" || difficulty == "" {
		return PrefixProof + Suffix
	}
	startTime := time.Now()
	rng := mathRandNew(time.Now().UnixNano())
	diffLen := len(difficulty)
	if diffLen > 8 {
		return BuildFailToken("invalid difficulty")
	}
	const maxIter = 500_000
	for i := 0; i < maxIter; i++ {
		nonce := i
		elapsed := time.Since(startTime).Milliseconds()
		config := c.buildConfig(rng, &nonce, &elapsed)
		encoded := EncodeConfig(config)
		hashResult := FNV1aHash(seed + encoded)
		if hashResult[:diffLen] <= difficulty {
			return PrefixProof + encoded + Suffix
		}
	}
	return PrefixProof + ErrorPrefix + DefaultErrorPayload + Suffix
}

func BuildFailToken(errMessage string) string {
	if errMessage == "" {
		errMessage = "e"
	}
	return PrefixProof + ErrorPrefix + EncodeString(errMessage) + Suffix
}

func String(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func (c *Config) RequirementsToken() string {
	return c.GenerateRequirementsToken()
}

func SolveProofToken(seed, difficulty, userAgent string) string {
	c := NewConfig(userAgent)
	return c.SolveProofOfWork(seed, difficulty)
}

func BuildSentinelRequestBody(p, deviceID, flow string) string {
	if flow == "" {
		flow = DefaultFlow
	}
	doc := ojson.NewDocString(`{"flow":"","id":"","p":""}`)
	_ = doc.Set("flow", flow)
	_ = doc.Set("id", deviceID)
	_ = doc.Set("p", p)
	return doc.String()
}

type SentinelTokenHeader struct {
	P    string `json:"p"`
	T    string `json:"t"`
	C    string `json:"c"`
	ID   string `json:"id"`
	Flow string `json:"flow"`
}

func BuildSentinelTokenHeader(p, turnstileToken, sentinelToken, deviceID, flow string) string {
	if flow == "" {
		flow = DefaultFlow
	}
	h := SentinelTokenHeader{P: p, T: turnstileToken, C: sentinelToken, ID: deviceID, Flow: flow}
	doc := ojson.NewDocString(`{"p":"","t":"","c":"","id":"","flow":""}`)
	_ = doc.Set("p", h.P)
	_ = doc.Set("t", h.T)
	_ = doc.Set("c", h.C)
	_ = doc.Set("id", h.ID)
	_ = doc.Set("flow", h.Flow)
	return doc.String()
}
