package helps

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
)

func noisyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewSource(1))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(r.Intn(256)), uint8(r.Intn(256)), uint8(r.Intn(256)), 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestResolveCursorImagesDataURL(t *testing.T) {
	raw := noisyPNG(t, 600, 400)
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)
	images, err := ResolveCursorImages(context.Background(), []string{dataURL})
	if err != nil {
		t.Fatal(err)
	}
	img := images[0]
	if img.MimeType != "image/jpeg" || len(img.Data) > cursorVisionSoftMaxBytes || img.UUID == "" {
		t.Fatalf("prepared = %s %d bytes", img.MimeType, len(img.Data))
	}
	if w, h, ok := sniffCursorImageDimensions(img.Data); !ok || w != img.Width || h != img.Height {
		t.Fatalf("dims = %d %d %v vs %d %d", w, h, ok, img.Width, img.Height)
	}
}

func TestDecodeCursorDataURLErrors(t *testing.T) {
	cases := map[string]string{
		"data:text/plain;base64,aGk=":    "image/* media type",
		"data:image/png,abc":             "base64-encoded",
		"data:image/png;base64,@@@@":     "invalid base64",
		"data:image/png;base64":          "malformed",
		"data:image/png;base64,aGk":      "invalid base64",
		"data:image/svg+xml;base64,aGk=": "",
	}
	for in, want := range cases {
		_, _, err := decodeCursorDataURL(in)
		if want == "" {
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", in, err, want)
		}
	}
	if _, err := ResolveCursorImages(context.Background(), []string{"data:image/svg+xml;base64,aGk="}); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("svg err = %v", err)
	}
}

func TestCursorImageSSRFGuard(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "10.1.2.3", "169.254.169.254", "metadata.google.internal", "[::1]", "fd00::1", "100.64.0.1", "::ffff:10.0.0.1"} {
		if !isCursorPrivateHost(host) {
			t.Errorf("%s should be private", host)
		}
	}
	if isCursorPrivateHost("8.8.8.8") || isCursorPrivateHost("example.com") {
		t.Fatal("public host blocked")
	}
	_, _, err := fetchCursorImage(context.Background(), "http://127.0.0.1/x.png")
	var ie *CursorImageError
	if !errors.As(err, &ie) || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("err = %v", err)
	}
	old := cursorImageLookup
	defer func() { cursorImageLookup = old }()
	cursorImageLookup = func(context.Context, string) ([]string, error) { return []string{"10.0.0.5"}, nil }
	if _, _, err = fetchCursorImage(context.Background(), "https://rebind.example/x.png"); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("rebind err = %v", err)
	}
}

func TestReadCursorImageResponse(t *testing.T) {
	base, _ := url.Parse("https://a.example/img/x.png")
	resp := &http.Response{StatusCode: 302, Header: http.Header{"Location": {"../y.png"}}, Body: io.NopCloser(strings.NewReader(""))}
	if _, _, next, err := readCursorImageResponse(resp, base); err != nil || next != "https://a.example/y.png" {
		t.Fatalf("redirect = %q %v", next, err)
	}
	resp = &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader("x"))}
	if _, _, _, err := readCursorImageResponse(resp, base); err == nil {
		t.Fatal("non-image accepted")
	}
}

func TestEncodeCursorRunRequestWithImage(t *testing.T) {
	img := CursorImage{Data: []byte{0xff, 0xd8, 1, 2}, MimeType: "image/jpeg", Width: 10, Height: 20, UUID: "u1"}
	blobs := map[string][]byte{}
	frame := EncodeCursorRunRequest(CursorRunInput{Model: "auto", UserText: "see", Images: []CursorImage{img}, Blobs: blobs, Tools: ojson.Result{}})
	_, payload, err := ReadCursorConnectFrame(bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	selected := findPB(t, payload, 1, 2, 1, 1, 3, 1).Bytes
	if got := string(findPB(t, selected, 3).Bytes); got != "attachment-u1.jpg" {
		t.Fatalf("path = %q", got)
	}
	if got := findPB(t, selected, 4, 2).Varint; got != 20 {
		t.Fatalf("height = %d", got)
	}
	if got := findPB(t, selected, 9, 2).Bytes; !bytes.Equal(got, img.Data) {
		t.Fatal("blob data mismatch")
	}
	if len(blobs) != 1 {
		t.Fatalf("blobs = %d", len(blobs))
	}
}
