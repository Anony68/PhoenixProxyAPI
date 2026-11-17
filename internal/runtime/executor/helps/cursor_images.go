package helps

// Cursor vision input, ported from OmniRoute open-sse/utils/cursorImages.ts and
// cursorAgentProtobuf/imageEncoding.ts. OpenAI image_url parts (data: URLs or
// public http(s) URLs) are decoded, re-encoded toward a small JPEG, and sent as
// SelectedImage blobIdWithData entries in UserMessage.selected_context.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	// Register decoders for image.Decode / image.DecodeConfig.
	_ "image/gif"
	_ "image/png"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// MaxCursorImageBytes caps one prepared image on the wire.
	MaxCursorImageBytes = 1024 * 1024
	// MaxCursorImageDecodeBytes caps inbound decode/fetch before JPEG prep.
	MaxCursorImageDecodeBytes = 16 * 1024 * 1024
	// MaxCursorImages caps images attached to one turn.
	MaxCursorImages = 12

	cursorVisionSoftMaxBytes   = 100 * 1024
	cursorVisionMaxEdge        = 2000
	cursorImageMaxDecodeEdge   = 8192
	cursorImageMaxPixels       = 25_000_000
	cursorVisionSoftMinEdge    = 256
	cursorVisionSoftShrink     = 0.85
	cursorImageFetchTimeout    = 15 * time.Second
	cursorImageMaxRedirectHops = 3
)

var cursorVisionQualities = []int{85, 70, 55, 40}

var cursorPassthroughMIME = map[string]bool{"image/jpeg": true, "image/jpg": true, "image/png": true, "image/gif": true, "image/webp": true}

// CursorImageError is a client error with a clean, path-free message (HTTP 400).
type CursorImageError struct{ Msg string }

func (e *CursorImageError) Error() string { return e.Msg }

func imgErr(msg string) error { return &CursorImageError{Msg: msg} }

// CursorImage is one prepared image ready for SelectedImage encoding.
type CursorImage struct {
	Data          []byte
	MimeType      string
	Width, Height int
	UUID          string
}

// ExtractCursorImageURLs returns image_url urls from an OpenAI content array, in order.
func ExtractCursorImageURLs(content ojson.Result) []string {
	var urls []string
	for _, part := range content.Array() {
		if part.Get("type").String() != "image_url" {
			continue
		}
		iu := part.Get("image_url")
		if iu.Type == ojson.String {
			urls = append(urls, iu.String())
		} else if u := iu.Get("url"); u.Type == ojson.String {
			urls = append(urls, u.String())
		}
	}
	return urls
}

var base64BodyRe = regexp.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`)

func decodeCursorDataURL(raw string) ([]byte, string, error) {
	comma := strings.IndexByte(raw, ',')
	if comma < 0 {
		return nil, "", imgErr("Image data URL is malformed.")
	}
	header, payload := raw[5:comma], raw[comma+1:]
	mime := strings.ToLower(strings.TrimSpace(strings.SplitN(header, ";", 2)[0]))
	if mime == "" {
		mime = "application/octet-stream"
	}
	if !strings.HasPrefix(mime, "image/") {
		return nil, "", imgErr("Image data URL must have an image/* media type.")
	}
	if !strings.Contains(strings.ToLower(header), ";base64") {
		return nil, "", imgErr("Image data URL must be base64-encoded.")
	}
	if len(payload) > MaxCursorImageDecodeBytes*2 {
		return nil, "", imgErr("Image input is too large to process safely.")
	}
	normalized := strings.Join(strings.Fields(payload), "")
	if normalized == "" || len(normalized)%4 != 0 || !base64BodyRe.MatchString(normalized) {
		return nil, "", imgErr("Image data URL contains invalid base64 data.")
	}
	if len(normalized)*3/4 > MaxCursorImageDecodeBytes {
		return nil, "", imgErr("Image input is too large to process safely.")
	}
	data, err := base64.StdEncoding.DecodeString(normalized)
	if err != nil || len(data) == 0 {
		return nil, "", imgErr("Image data URL contains invalid base64 data.")
	}
	return data, mime, nil
}

// isCursorPrivateHost ports OmniRoute's isPrivateHost.
func isCursorPrivateHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	if h == "" || h == "localhost" || h == "0.0.0.0" || h == "::" || h == "127.0.0.1" || h == "::1" ||
		strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") ||
		strings.HasPrefix(h, "::ffff:") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	if addr.Is4In6() {
		return true
	}
	if addr.Is4() {
		b := addr.As4()
		a, s := b[0], b[1]
		return a == 0 || a == 10 || a == 127 || (a == 169 && s == 254) || (a == 192 && s == 168) ||
			(a == 172 && s >= 16 && s <= 31) || (a == 100 && s >= 64 && s <= 127)
	}
	return addr.IsLoopback() || strings.HasPrefix(h, "fc") || strings.HasPrefix(h, "fd") || strings.HasPrefix(h, "fe80:")
}

func validateCursorImageURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, imgErr("Image URL is invalid or uses an unsupported scheme.")
	}
	if isCursorPrivateHost(u.Hostname()) {
		return nil, imgErr("Image URL points to a blocked address.")
	}
	return u, nil
}

// cursorImageLookup is a test seam for DNS resolution.
var cursorImageLookup = func(ctx context.Context, host string) ([]string, error) {
	return net.DefaultResolver.LookupHost(ctx, host)
}

// cursorImageClient dials only public addresses, re-checking the connected IP
// so DNS rebinding between lookup and connect cannot reach a private host.
var cursorImageClient = &http.Client{
	Timeout: cursorImageFetchTimeout,
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: cursorImageFetchTimeout,
			Control: func(_, address string, _ syscall.RawConn) error {
				host, _, err := net.SplitHostPort(address)
				if err != nil || isCursorPrivateHost(host) {
					return errors.New("blocked address")
				}
				return nil
			},
		}).DialContext,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// fetchCursorImage follows up to 3 redirects manually, validating every hop.
// The 15 s timeout bounds a client-supplied URL fetch; no upstream session exists yet.
func fetchCursorImage(ctx context.Context, raw string) ([]byte, string, error) {
	current := raw
	for hop := 0; hop <= cursorImageMaxRedirectHops; hop++ {
		u, err := validateCursorImageURL(current)
		if err != nil {
			return nil, "", err
		}
		if _, errIP := netip.ParseAddr(strings.Trim(u.Hostname(), "[]")); errIP != nil {
			addrs, errLookup := cursorImageLookup(ctx, u.Hostname())
			if errLookup != nil {
				return nil, "", imgErr("Image URL host could not be resolved.")
			}
			for _, a := range addrs {
				if isCursorPrivateHost(a) {
					return nil, "", imgErr("Image URL points to a blocked address.")
				}
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, "", imgErr("Image URL is invalid.")
		}
		resp, err := cursorImageClient.Do(req)
		if err != nil {
			return nil, "", imgErr("Could not fetch the image URL.")
		}
		data, mime, next, errRead := readCursorImageResponse(resp, u)
		_ = resp.Body.Close()
		if errRead != nil {
			return nil, "", errRead
		}
		if next != "" {
			current = next
			continue
		}
		return data, mime, nil
	}
	return nil, "", imgErr("Image URL has too many redirects.")
}

func readCursorImageResponse(resp *http.Response, base *url.URL) ([]byte, string, string, error) {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		loc := resp.Header.Get("Location")
		if loc == "" {
			return nil, "", "", imgErr("Image URL redirect is missing a destination.")
		}
		next, err := base.Parse(loc)
		if err != nil {
			return nil, "", "", imgErr("Image URL redirect destination is invalid.")
		}
		return nil, "", next.String(), nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "", imgErr(fmt.Sprintf("Could not fetch the image URL (status %d).", resp.StatusCode))
	}
	mime := strings.TrimSpace(strings.SplitN(strings.ToLower(resp.Header.Get("Content-Type")), ";", 2)[0])
	if !strings.HasPrefix(mime, "image/") {
		return nil, "", "", imgErr("Image URL did not return an image content type.")
	}
	if n, err := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64); err == nil && n > MaxCursorImageDecodeBytes {
		return nil, "", "", imgErr("Image input is too large to process safely.")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxCursorImageDecodeBytes+1))
	if err != nil {
		return nil, "", "", imgErr("Could not fetch the image URL.")
	}
	if len(data) > MaxCursorImageDecodeBytes {
		return nil, "", "", imgErr("Image input is too large to process safely.")
	}
	return data, mime, "", nil
}

// sniffCursorImageFormat returns png/jpeg/gif/webp from magic bytes, or "".
func sniffCursorImageFormat(d []byte) string {
	switch {
	case len(d) >= 8 && bytes.Equal(d[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		return "png"
	case len(d) >= 6 && bytes.Equal(d[:4], []byte("GIF8")):
		return "gif"
	case len(d) >= 4 && d[0] == 0xff && d[1] == 0xd8:
		return "jpeg"
	case len(d) >= 12 && bytes.Equal(d[:4], []byte("RIFF")) && bytes.Equal(d[8:12], []byte("WEBP")):
		return "webp"
	}
	return ""
}

// sniffCursorImageDimensions reads width/height from PNG/GIF/WebP/JPEG headers.
func sniffCursorImageDimensions(d []byte) (int, int, bool) {
	if len(d) >= 24 && sniffCursorImageFormat(d) == "png" {
		w := int(uint32(d[16])<<24 | uint32(d[17])<<16 | uint32(d[18])<<8 | uint32(d[19]))
		h := int(uint32(d[20])<<24 | uint32(d[21])<<16 | uint32(d[22])<<8 | uint32(d[23]))
		if w > 0 && h > 0 {
			return w, h, true
		}
	}
	if len(d) >= 10 && bytes.Equal(d[:4], []byte("GIF8")) {
		w, h := int(d[6])|int(d[7])<<8, int(d[8])|int(d[9])<<8
		if w > 0 && h > 0 {
			return w, h, true
		}
	}
	if len(d) >= 30 && bytes.Equal(d[:4], []byte("RIFF")) && bytes.Equal(d[8:12], []byte("WEBP")) {
		switch string(d[12:16]) {
		case "VP8X":
			w := 1 + (int(d[24]) | int(d[25])<<8 | int(d[26])<<16)
			h := 1 + (int(d[27]) | int(d[28])<<8 | int(d[29])<<16)
			return w, h, true
		case "VP8 ":
			if d[23] == 0x9d && d[24] == 0x01 && d[25] == 0x2a {
				w := (int(d[26]) | int(d[27])<<8) & 0x3fff
				h := (int(d[28]) | int(d[29])<<8) & 0x3fff
				if w > 0 && h > 0 {
					return w, h, true
				}
			}
		case "VP8L":
			if d[20] == 0x2f {
				raw := uint32(d[21]) | uint32(d[22])<<8 | uint32(d[23])<<16 | uint32(d[24])<<24
				return int(raw&0x3fff) + 1, int((raw>>14)&0x3fff) + 1, true
			}
		}
	}
	if len(d) >= 4 && d[0] == 0xff && d[1] == 0xd8 {
		off := 2
		for off+8 < len(d) {
			if d[off] != 0xff {
				break
			}
			marker := d[off+1]
			if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd9) {
				off += 2
				continue
			}
			length := int(d[off+2])<<8 | int(d[off+3])
			if marker == 0xc0 || marker == 0xc2 {
				h := int(d[off+5])<<8 | int(d[off+6])
				w := int(d[off+7])<<8 | int(d[off+8])
				if w > 0 && h > 0 {
					return w, h, true
				}
				break
			}
			if length < 2 {
				break
			}
			off += 2 + length
		}
	}
	return 0, 0, false
}

func tooLargeDims(w, h int) bool {
	return max(w, h) > cursorImageMaxDecodeEdge || w*h > cursorImageMaxPixels
}

func encodeCursorJPEG(src image.Image, w, h, quality int) ([]byte, error) {
	img := src
	if b := src.Bounds(); w > 0 && h > 0 && (w != b.Dx() || h != b.Dy()) {
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
		img = dst
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// prepareCursorImage re-encodes toward a JPEG under the 100 KiB soft cap:
// quality ladder 85/70/55/40, then shrink edges by 0.85 down to 256 px.
func prepareCursorImage(data []byte, mime string) (CursorImage, error) {
	mime = strings.ToLower(mime)
	if !cursorPassthroughMIME[mime] {
		return CursorImage{}, imgErr("Image input type is unsupported.")
	}
	format := sniffCursorImageFormat(data)
	sw, sh, sniffed := sniffCursorImageDimensions(data)
	if sniffed && tooLargeDims(sw, sh) {
		return CursorImage{}, imgErr("Image input dimensions are too large.")
	}
	declaredJPEG := mime == "image/jpeg" || mime == "image/jpg"
	if declaredJPEG && format == "jpeg" && sniffed && len(data) <= cursorVisionSoftMaxBytes {
		return CursorImage{Data: data, MimeType: "image/jpeg", Width: sw, Height: sh}, nil
	}
	cfg, _, errCfg := image.DecodeConfig(bytes.NewReader(data))
	if errCfg != nil {
		return CursorImage{}, imgErr("Image input is undecodable or unsupported.")
	}
	if tooLargeDims(cfg.Width, cfg.Height) {
		return CursorImage{}, imgErr("Image input dimensions are too large.")
	}
	src, _, errDecode := image.Decode(bytes.NewReader(data))
	if errDecode != nil {
		return CursorImage{}, imgErr("Image input is undecodable or unsupported.")
	}
	width, height := src.Bounds().Dx(), src.Bounds().Dy()
	if declaredJPEG && format == "jpeg" && len(data) <= cursorVisionSoftMaxBytes {
		return CursorImage{Data: data, MimeType: "image/jpeg", Width: width, Height: height}, nil
	}
	tw, th := width, height
	if edge := max(width, height); edge > cursorVisionMaxEdge {
		scale := float64(cursorVisionMaxEdge) / float64(edge)
		tw, th = max(1, int(math.Round(float64(width)*scale))), max(1, int(math.Round(float64(height)*scale)))
	}
	result := func(enc []byte) CursorImage {
		w, h, ok := sniffCursorImageDimensions(enc)
		if !ok {
			w, h = tw, th
		}
		return CursorImage{Data: enc, MimeType: "image/jpeg", Width: w, Height: h}
	}
	var best []byte
	for _, q := range cursorVisionQualities {
		enc, err := encodeCursorJPEG(src, tw, th, q)
		if err != nil {
			return CursorImage{}, imgErr("Image input is undecodable or unsupported.")
		}
		if best == nil || len(enc) < len(best) {
			best = enc
		}
		if len(enc) <= cursorVisionSoftMaxBytes {
			return result(enc), nil
		}
	}
	lowest := cursorVisionQualities[len(cursorVisionQualities)-1]
	for len(best) > cursorVisionSoftMaxBytes && max(tw, th) > cursorVisionSoftMinEdge {
		nw, nh := max(1, int(math.Round(float64(tw)*cursorVisionSoftShrink))), max(1, int(math.Round(float64(th)*cursorVisionSoftShrink)))
		if max(nw, nh) < cursorVisionSoftMinEdge {
			scale := float64(cursorVisionSoftMinEdge) / float64(max(tw, th))
			tw, th = max(1, int(math.Round(float64(tw)*scale))), max(1, int(math.Round(float64(th)*scale)))
		} else {
			tw, th = nw, nh
		}
		enc, err := encodeCursorJPEG(src, tw, th, lowest)
		if err != nil {
			return CursorImage{}, imgErr("Image input is undecodable or unsupported.")
		}
		if len(enc) < len(best) {
			best = enc
		}
		if len(enc) <= cursorVisionSoftMaxBytes {
			return result(enc), nil
		}
		if max(tw, th) <= cursorVisionSoftMinEdge {
			break
		}
	}
	return result(best), nil
}

// ResolveCursorImages turns image urls into prepared images. Errors are *CursorImageError.
func ResolveCursorImages(ctx context.Context, urls []string) ([]CursorImage, error) {
	if len(urls) > MaxCursorImages {
		return nil, imgErr(fmt.Sprintf("Too many images in one request (max %d).", MaxCursorImages))
	}
	out := make([]CursorImage, 0, len(urls))
	for _, raw := range urls {
		if raw == "" {
			return nil, imgErr("Image URL is missing.")
		}
		var data []byte
		var mime string
		var err error
		if strings.HasPrefix(strings.ToLower(raw), "data:") {
			data, mime, err = decodeCursorDataURL(raw)
		} else {
			data, mime, err = fetchCursorImage(ctx, raw)
		}
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			return nil, imgErr("Image input is empty.")
		}
		img, err := prepareCursorImage(data, mime)
		if err != nil {
			return nil, err
		}
		if len(img.Data) > MaxCursorImageBytes {
			return nil, imgErr("Image input is too large (max 1 MiB). Resize and retry.")
		}
		img.UUID = uuid.NewString()
		out = append(out, img)
	}
	return out, nil
}

func cursorImageAttachmentPath(id, mime string) string {
	ext := "png"
	switch strings.ToLower(mime) {
	case "image/jpeg", "image/jpg":
		ext = "jpg"
	case "image/gif":
		ext = "gif"
	case "image/webp":
		ext = "webp"
	}
	return "attachment-" + id + "." + ext
}

// encodeCursorSelectedImage builds a SelectedImage body and stores the bytes
// in blobs under the hex sha256 blob id (served on KV get_blob).
func encodeCursorSelectedImage(img CursorImage, blobs map[string][]byte) []byte {
	sum := sha256.Sum256(img.Data)
	if blobs != nil {
		blobs[fmt.Sprintf("%x", sum)] = img.Data
	}
	out := pbAppendString(nil, 2, img.UUID)
	out = pbAppendString(out, 3, cursorImageAttachmentPath(img.UUID, img.MimeType))
	if img.Width > 0 && img.Height > 0 {
		out = append(out, pbMessage(4, pbAppendUint(nil, 1, uint64(img.Width)), pbAppendUint(nil, 2, uint64(img.Height)))...)
	}
	if img.MimeType != "" {
		out = pbAppendString(out, 7, img.MimeType)
	}
	return append(out, pbMessage(9, pbAppendBytes(nil, 1, sum[:]), pbAppendBytes(nil, 2, img.Data))...)
}
