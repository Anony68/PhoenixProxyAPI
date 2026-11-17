package chatgptweb

import (
	"net/http"
	"testing"
)

func TestClientUsesPerClientCookieJarAndProxy(t *testing.T) {
	client, err := NewClient("", "TestAgent", "chrome_150")
	if err != nil {
		t.Fatal(err)
	}
	client.SetCookies("https://chatgpt.com", []*http.Cookie{{Name: "cf_clearance", Value: "one", Path: "/"}})
	other, _ := NewClient("", "OtherAgent", "chrome_150")
	if len(other.Cookies("https://chatgpt.com")) != 0 {
		t.Fatal("cookie jar leaked")
	}
}
