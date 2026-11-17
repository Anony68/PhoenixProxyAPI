package cursor

import (
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestChecksumMatchesOmniRoute(t *testing.T) {
	// Expected value computed with OmniRoute's generateCursorChecksum at Date.now()=1763000000000.
	got := Checksum("abc", time.UnixMilli(1763000000000))
	if got != "Q_z-5wXCabc" {
		t.Fatalf("checksum = %q, want Q_z-5wXCabc", got)
	}
}

func TestParsePollResponse(t *testing.T) {
	if r := ParsePollResponse(404, nil); r.Status != PollPending {
		t.Fatalf("404 status = %q", r.Status)
	}
	r := ParsePollResponse(200, []byte(`{"accessToken":"a","refreshToken":"r"}`))
	if r.Status != PollOK || r.AccessToken != "a" || r.RefreshToken != "r" {
		t.Fatalf("200 result = %+v", r)
	}
	if r := ParsePollResponse(200, []byte(`{"accessToken":"a"}`)); r.Status != PollError {
		t.Fatalf("missing refresh status = %q", r.Status)
	}
	if r := ParsePollResponse(500, nil); r.Status != PollError || r.HTTPStatus != 500 {
		t.Fatalf("500 result = %+v", r)
	}
}

func TestNewLoginParams(t *testing.T) {
	p, err := NewLoginParams()
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(p.LoginURL)
	if err != nil || !strings.HasPrefix(p.LoginURL, LoginURL+"?") {
		t.Fatalf("login url = %q", p.LoginURL)
	}
	q := u.Query()
	if q.Get("uuid") != p.UUID || q.Get("mode") != "login" || q.Get("redirectTarget") != "cli" || q.Get("challenge") == "" {
		t.Fatalf("query = %v", q)
	}
	if strings.Contains(p.LoginURL, p.Verifier) {
		t.Fatal("login url leaks the verifier")
	}
}

func TestCreateAuthRecordFromJWT(t *testing.T) {
	payload := "eyJzdWIiOiJ1c2VyXzEiLCJlbWFpbCI6IkFAQi5jb20iLCJleHAiOjIwMDAwMDAwMDB9"
	token := "h." + payload + ".s"
	rec, err := CreateAuthRecord(RecordInput{AccessToken: token, RefreshToken: "r", MachineID: "m", AuthMethod: "deep_control"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.FileName != "cursor-a@b.com.json" || rec.Provider != "cursor" {
		t.Fatalf("record = %s %s", rec.FileName, rec.Provider)
	}
	if rec.Metadata["account_id"] != "user_1" || rec.Metadata["machine_id"] != "m" || rec.Metadata["refresh_token"] != "r" {
		t.Fatalf("metadata = %v", rec.Metadata)
	}
	want := time.Unix(2000000000, 0).Add(-5 * time.Minute).UTC().Format(time.RFC3339)
	if rec.Metadata["expired"] != want {
		t.Fatalf("expired = %v, want %s", rec.Metadata["expired"], want)
	}
}

func TestValidateImport(t *testing.T) {
	long := strings.Repeat("x", 60)
	if ValidateImport("short", "") == nil {
		t.Fatal("short token accepted")
	}
	if err := ValidateImport(long, "0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if ValidateImport(long, "not-a-machine-id") == nil {
		t.Fatal("bad machine id accepted")
	}
}

func TestMachineIDParsingAndHash(t *testing.T) {
	mac := "  |   \"IOPlatformUUID\" = \"ABCDEF01-2345-6789-ABCD-EF0123456789\"\n  |   \"other\" = 1\n"
	if got := parseMacPlatformUUID(mac); got != "abcdef01-2345-6789-abcd-ef0123456789" {
		t.Fatalf("mac uuid = %q", got)
	}
	win := "\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Cryptography\r\n    MachineGuid    REG_SZ    1A2B3C4D-0000-1111-2222-333344445555\r\n\r\n"
	if got := parseWindowsMachineGUID(win); got != "1a2b3c4d-0000-1111-2222-333344445555" {
		t.Fatalf("windows guid = %q", got)
	}
	// Expected value from OmniRoute: sha256("abc-123"+"endpoint-proxy-salt").hex.slice(0,16).
	if got := hashMachineID("abc-123", "endpoint-proxy-salt"); got != "2f3b109997d639c8" {
		t.Fatalf("hash = %q", got)
	}
}

func TestRawMachineIDFallbackOrder(t *testing.T) {
	oldOS, oldRead, oldHost, oldRun := machineGOOS, readMachineFile, machineHostname, runMachineCommand
	defer func() {
		machineGOOS, readMachineFile, machineHostname, runMachineCommand = oldOS, oldRead, oldHost, oldRun
	}()
	machineGOOS = "linux"
	readMachineFile = func(path string) ([]byte, error) {
		if path == "/etc/machine-id" {
			return []byte("0123456789ABCDEF\n"), nil
		}
		return nil, os.ErrNotExist
	}
	if got := rawMachineID(); got != "0123456789abcdef" {
		t.Fatalf("linux id = %q", got)
	}
	readMachineFile = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	machineHostname = func() (string, error) { return "Host-A", nil }
	if got := rawMachineID(); got != "host-a" {
		t.Fatalf("hostname id = %q", got)
	}
}
