package chatgptweb

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"

	authchatgpt "github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
)

// Client is one upstream connection with its own cookie jar.
type Client interface {
	Do(context.Context, string, string, http.Header, []byte) (*http.Response, error)
	Cookies(string) []*http.Cookie
	SetCookies(string, []*http.Cookie)
	SetProxy(string) error
}

type tlsClient struct {
	client    tls_client.HttpClient
	userAgent string
}

// NewClient builds a TLS client. An empty proxy stays direct. An empty profile is chrome_150.
func NewClient(proxyURL, userAgent, tlsProfile string) (Client, error) {
	profile, err := clientProfile(tlsProfile)
	if err != nil {
		return nil, err
	}
	httpClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(),
		tls_client.WithCookieJar(tls_client.NewCookieJar()),
		tls_client.WithClientProfile(profile),
	)
	if err != nil {
		return nil, fmt.Errorf("chatgpt-web: tls client: %w", err)
	}
	out := &tlsClient{client: httpClient, userAgent: userAgent}
	if strings.TrimSpace(proxyURL) != "" {
		if errProxy := out.SetProxy(proxyURL); errProxy != nil {
			return nil, errProxy
		}
	}
	return out, nil
}

// NewClientFromRuntime copies the runtime proxy, user agent, and chatgpt.com cookies.
func NewClientFromRuntime(rt *authchatgpt.Runtime) (Client, error) {
	if rt == nil {
		return nil, fmt.Errorf("chatgpt-web: runtime is nil")
	}
	client, err := NewClient(rt.ProxyURL(), rt.UserAgent(), tlsProfileForUserAgent(rt.UserAgent()))
	if err != nil {
		return nil, err
	}
	for rawURL, cookies := range rt.CookieSnapshot() {
		client.SetCookies(rawURL, cookies)
	}
	return &runtimeClient{Client: client, rt: rt}, nil
}

type runtimeClient struct {
	Client
	rt *authchatgpt.Runtime
}

func (c *runtimeClient) Do(ctx context.Context, method, rawURL string, headers http.Header, body []byte) (*http.Response, error) {
	response, err := c.Client.Do(ctx, method, rawURL, headers, body)
	if err == nil && c.rt != nil {
		c.rt.StoreCookies(rawURL, c.Client.Cookies(rawURL))
	}
	return response, err
}

func (c *runtimeClient) SetCookies(rawURL string, cookies []*http.Cookie) {
	c.Client.SetCookies(rawURL, cookies)
	if c.rt != nil {
		c.rt.StoreCookies(rawURL, cookies)
	}
}

func (c *tlsClient) Do(ctx context.Context, method, rawURL string, headers http.Header, body []byte) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := fhttp.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, err
	}
	for key, values := range headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	if c.userAgent != "" && req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	return convertResponse(resp), nil
}

func (c *tlsClient) SetProxy(proxyURL string) error {
	if strings.TrimSpace(proxyURL) == "" {
		return nil
	}
	return c.client.SetProxy(proxyURL)
}

func (c *tlsClient) SetCookies(rawURL string, cookies []*http.Cookie) {
	if c == nil || len(cookies) == 0 {
		return
	}
	target, err := url.Parse(rawURL)
	if err != nil {
		return
	}
	jar := c.client.GetCookieJar()
	if jar == nil {
		return
	}
	jar.SetCookies(target, toFHTTPCookies(cookies))
}

func (c *tlsClient) Cookies(rawURL string) []*http.Cookie {
	if c == nil {
		return nil
	}
	target, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	return fromFHTTPCookies(c.client.GetCookies(target))
}

func convertResponse(resp *fhttp.Response) *http.Response {
	if resp == nil {
		return nil
	}
	return &http.Response{
		Status:           resp.Status,
		StatusCode:       resp.StatusCode,
		Proto:            resp.Proto,
		ProtoMajor:       resp.ProtoMajor,
		ProtoMinor:       resp.ProtoMinor,
		Header:           http.Header(resp.Header),
		Body:             resp.Body,
		ContentLength:    resp.ContentLength,
		TransferEncoding: resp.TransferEncoding,
		Close:            resp.Close,
		Uncompressed:     resp.Uncompressed,
		Trailer:          http.Header(resp.Trailer),
	}
}

func toFHTTPCookies(cookies []*http.Cookie) []*fhttp.Cookie {
	out := make([]*fhttp.Cookie, 0, len(cookies))
	for _, cookie := range cookies {
		if cookie == nil || cookie.Name == "" {
			continue
		}
		out = append(out, &fhttp.Cookie{
			Name:       cookie.Name,
			Value:      cookie.Value,
			Path:       cookie.Path,
			Domain:     cookie.Domain,
			Expires:    cookie.Expires,
			RawExpires: cookie.RawExpires,
			MaxAge:     cookie.MaxAge,
			Secure:     cookie.Secure,
			HttpOnly:   cookie.HttpOnly,
			SameSite:   fhttp.SameSite(cookie.SameSite),
			Raw:        cookie.Raw,
			Unparsed:   cookie.Unparsed,
		})
	}
	return out
}

func fromFHTTPCookies(cookies []*fhttp.Cookie) []*http.Cookie {
	out := make([]*http.Cookie, 0, len(cookies))
	for _, cookie := range cookies {
		if cookie == nil {
			continue
		}
		out = append(out, &http.Cookie{
			Name:       cookie.Name,
			Value:      cookie.Value,
			Path:       cookie.Path,
			Domain:     cookie.Domain,
			Expires:    cookie.Expires,
			RawExpires: cookie.RawExpires,
			MaxAge:     cookie.MaxAge,
			Secure:     cookie.Secure,
			HttpOnly:   cookie.HttpOnly,
			SameSite:   http.SameSite(cookie.SameSite),
		})
	}
	return out
}
