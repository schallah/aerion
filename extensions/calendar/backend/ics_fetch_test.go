package backend

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const icsTestToken = "s3cr3t-token"

func TestNormalizeICSURL(t *testing.T) {
	valid := map[string]string{
		"https://example.com/a.ics?key=1":   "https://example.com/a.ics?key=1",
		"  http://example.com/a.ics ":       "http://example.com/a.ics",
		"webcal://example.com/a.ics":        "https://example.com/a.ics",
		"WebCal://example.com/a.ics#top":    "https://example.com/a.ics",
		"webcals://example.com/a%20b.ics":   "https://example.com/a%20b.ics",
		"https://user:pw@example.com/a.ics": "https://user:pw@example.com/a.ics",
	}
	for in, want := range valid {
		if got, err := normalizeICSURL(in); err != nil || got != want {
			t.Errorf("normalizeICSURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "example.com/a.ics", "file:///etc/passwd", "ftp://example.com/a.ics", "https://", "https:///a.ics", "https://exa mple.com/" + icsTestToken, "http://[::1/" + icsTestToken} {
		_, err := normalizeICSURL(in)
		if err == nil {
			t.Errorf("normalizeICSURL(%q) accepted an invalid address", in)
			continue
		}
		if strings.Contains(err.Error(), icsTestToken) {
			t.Errorf("error leaks the address: %v", err)
		}
	}
}

func TestRedactICSURL(t *testing.T) {
	got := redactICSURL("https://user:pw@example.com:8443/private-" + icsTestToken + "/a.ics?key=" + icsTestToken)
	if got != "https://example.com:8443/…" {
		t.Errorf("redactICSURL = %q", got)
	}
}

func TestFetchICSFeed_ConditionalRequest(t *testing.T) {
	const modified = "Wed, 30 Dec 2026 17:00:34 GMT"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` && r.Header.Get("If-Modified-Since") == modified {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Last-Modified", modified)
		_, _ = w.Write([]byte("body"))
	}))
	defer srv.Close()

	first, err := fetchICSFeed(context.Background(), srv.URL, icsValidators{})
	if err != nil || first.notModified || string(first.body) != "body" {
		t.Fatalf("first fetch: %+v, %v", first, err)
	}
	// Through the stored form, as the provider does it.
	second, err := fetchICSFeed(context.Background(), srv.URL, decodeICSValidators(first.validators.encode()))
	if err != nil || !second.notModified {
		t.Fatalf("second fetch: %+v, %v; want notModified", second, err)
	}
	if (icsValidators{}).encode() != "" || decodeICSValidators("not json") != (icsValidators{}) {
		t.Error("empty or foreign ctag values must decode to no validators")
	}
}

func TestFetchICSFeed_SizeLimit(t *testing.T) {
	old := icsMaxFeedBytes
	icsMaxFeedBytes = 1 << 20
	t.Cleanup(func() { icsMaxFeedBytes = old })
	size := 1 << 20
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", size)))
	}))
	defer srv.Close()
	if _, err := fetchICSFeed(context.Background(), srv.URL, icsValidators{}); err != nil {
		t.Errorf("a feed of exactly the limit must pass: %v", err)
	}
	size++
	if _, err := fetchICSFeed(context.Background(), srv.URL, icsValidators{}); err == nil || !strings.Contains(err.Error(), "larger than 1 MB") {
		t.Errorf("oversized feed: got %v", err)
	}
}

func TestFetchICSFeed_CrossHostRedirectDropsReferer(t *testing.T) {
	var referer string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		referer = r.Header.Get("Referer")
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()
	srv := httptest.NewServer(http.RedirectHandler(target.URL+"/cdn.ics", http.StatusFound))
	defer srv.Close()

	res, err := fetchICSFeed(context.Background(), srv.URL+"/"+icsTestToken, icsValidators{})
	if err != nil || string(res.body) != "ok" {
		t.Fatalf("redirect not followed: %v", err)
	}
	if referer != "" {
		t.Errorf("Referer leaked to the redirect target: %q", referer)
	}
}

func TestICSRedirectPolicy(t *testing.T) {
	request := func(raw string) *http.Request {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: u, Header: http.Header{}}
	}
	secure, plain := request("https://a.example/x"), request("http://a.example/x")
	cases := []struct {
		name string
		to   *http.Request
		via  []*http.Request
		want error
	}{
		{"https to other https host", request("https://b.example/x"), []*http.Request{secure}, nil},
		{"http upgraded to https", secure, []*http.Request{plain}, nil},
		{"https downgraded", plain, []*http.Request{secure}, errICSRedirectInsecure},
		{"downgrade after an upgrade", plain, []*http.Request{plain, secure}, errICSRedirectInsecure},
		{"foreign scheme", request("file:///etc/passwd"), []*http.Request{secure}, errICSRedirectScheme},
		{"last allowed hop", secure, []*http.Request{secure, secure, secure, secure, secure}, nil},
		{"one too many", secure, []*http.Request{secure, secure, secure, secure, secure, secure}, errICSRedirectLimit},
	}
	for _, tc := range cases {
		if err := icsRedirectPolicy(tc.to, tc.via); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
}

// Every failure must read well and must not contain the feed URL, which
// net/http puts into its own errors.
func TestFetchICSFeed_ErrorsNeverContainURL(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer srv.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/slow"):
			select {
			case <-release:
			case <-r.Context().Done():
			}
		case strings.HasPrefix(r.URL.Path, "/loop"):
			http.Redirect(w, r, r.URL.Path+"x", http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/badloc"):
			w.Header().Set("Location", "http://[::1/"+icsTestToken)
			w.WriteHeader(http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/cut"):
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write([]byte("BEGIN:VCALENDAR"))
		case strings.HasPrefix(r.URL.Path, "/unasked304"):
			w.WriteHeader(http.StatusNotModified)
		default:
			http.Error(w, "gone "+icsTestToken, http.StatusNotFound)
		}
	}))
	defer plain.Close()
	defer close(release)
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := closed.Addr().String()
	_ = closed.Close()

	cases := map[string]struct{ url, want string }{
		"status":           {plain.URL + "/missing/", "HTTP 404"},
		"unrequested 304":  {plain.URL + "/unasked304/", "HTTP 304"},
		"timeout":          {plain.URL + "/slow/", "in time"},
		"redirect loop":    {plain.URL + "/loop/", "too many redirects"},
		"broken location":  {plain.URL + "/badloc/", "download failed"},
		"truncated body":   {plain.URL + "/cut/", "cut off"},
		"refused":          {"http://" + closedAddr + "/", "could not connect"},
		"unknown host":     {"https://feed.invalid/", "resolved"},
		"bad certificate":  {srv.URL + "/", "certificate is not trusted"},
		"credentials host": {"http://user:" + icsTestToken + "@" + closedAddr + "/", "could not connect"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			timeout := 20 * time.Second
			if name == "timeout" {
				timeout = 100 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			_, err := fetchICSFeed(ctx, tc.url+icsTestToken+".ics?key="+icsTestToken, icsValidators{})
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %q, want it to contain %q", err, tc.want)
			}
			if strings.Contains(err.Error(), icsTestToken) {
				t.Errorf("error leaks the address: %q", err)
			}
		})
	}
}
