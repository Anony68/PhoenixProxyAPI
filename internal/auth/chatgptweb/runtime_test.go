package chatgptweb

import (
	"testing"
)

func TestRuntimeCookieJarsDoNotLeak(t *testing.T) {
	a := mustAuth(t, "a")
	b := mustAuth(t, "b")
	ra, _ := RuntimeFor(a)
	rb, _ := RuntimeFor(b)
	if err := ra.ImportBrowserCookies([]BrowserCookie{{Name: "cf_clearance", Value: "secret", Domain: "chatgpt.com", Path: "/"}}, "UA-A"); err != nil {
		t.Fatal(err)
	}
	if got := rb.Cookies("https://chatgpt.com"); len(got) != 0 {
		t.Fatalf("leaked cookies: %#v", got)
	}
	if got := ra.Cookies("https://chatgpt.com"); len(got) != 1 || got[0].Value != "secret" {
		t.Fatalf("stored cookies: %#v", got)
	}
}
