package backend

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hkdb/aerion/internal/kit/davutil"
)

// Download half of the ICS subscription source (type "ics").
//
// Feed URLs routinely carry a secret token in the path or query ("private
// address" links), so nothing in this file may put a URL into an error or a
// log line. net/http wraps every failure in a *url.Error that prints the full
// URL; describeICSFetchError replaces those with URL-free text.

const (
	// icsFetchTimeout bounds one download including redirects and body.
	icsFetchTimeout = 60 * time.Second

	icsMaxRedirects = 5
)

// icsMaxFeedBytes caps the (decompressed) feed size. A var so tests can lower it.
var icsMaxFeedBytes int64 = 20 << 20

var (
	errICSURLInvalid       = errors.New("calendar: enter a complete subscription URL starting with https://, http:// or webcal://")
	errICSRedirectLimit    = errors.New("too many redirects")
	errICSRedirectScheme   = errors.New("redirect to an unsupported address refused")
	errICSRedirectInsecure = errors.New("redirect from https to unencrypted http refused")
)

// icsValidators are the HTTP cache validators of the last imported feed.
// Stored as JSON in calendars.ctag, which force-resync clears — so a forced
// sync downloads unconditionally.
type icsValidators struct {
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"lastModified,omitempty"`
}

func (v icsValidators) encode() string {
	if v == (icsValidators{}) {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodeICSValidators(raw string) icsValidators {
	var v icsValidators
	if raw == "" {
		return v
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return icsValidators{}
	}
	return v
}

type icsFetchResult struct {
	body        []byte
	validators  icsValidators
	notModified bool
}

// normalizeICSURL validates a user-entered subscription URL and returns the
// form to download. webcal:// is an alias for "subscribe to this", not a
// protocol, and maps to https. The error never echoes the input.
func normalizeICSURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", errICSURLInvalid
	}
	switch strings.ToLower(u.Scheme) {
	case "webcal", "webcals", "https":
		u.Scheme = "https"
	case "http":
		u.Scheme = "http"
	default:
		return "", errICSURLInvalid
	}
	if u.Hostname() == "" {
		return "", errICSURLInvalid
	}
	u.Fragment = ""
	u.RawFragment = ""
	return u.String(), nil
}

// redactICSURL returns the part of a feed URL that is safe to store in the
// clear: scheme and host. Path, query and credentials may hold the token.
func redactICSURL(feedURL string) string {
	u, err := url.Parse(feedURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/…"
}

// fetchICSFeed downloads feedURL. Non-empty prev validators make the request
// conditional; a 304 answer is reported as notModified with no body.
func fetchICSFeed(ctx context.Context, feedURL string, prev icsValidators) (icsFetchResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return icsFetchResult{}, errICSURLInvalid
	}
	req.Header.Set("Accept", "text/calendar, text/plain;q=0.8, */*;q=0.5")
	if prev.ETag != "" {
		req.Header.Set("If-None-Match", prev.ETag)
	}
	if prev.LastModified != "" {
		req.Header.Set("If-Modified-Since", prev.LastModified)
	}

	client := &http.Client{
		Timeout: icsFetchTimeout,
		// The base transport the host installed for WebDAV: it honors
		// certificates the user accepted. The XML fixups around it would
		// buffer a mislabelled body without a size limit, so skip them.
		Transport:     davutil.NewXMLFixTransport(nil).Base,
		CheckRedirect: icsRedirectPolicy,
	}
	resp, err := client.Do(req)
	if err != nil {
		return icsFetchResult{}, describeICSFetchError(err)
	}
	defer resp.Body.Close()

	conditional := prev != (icsValidators{})
	if resp.StatusCode == http.StatusNotModified && conditional {
		return icsFetchResult{notModified: true, validators: prev}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return icsFetchResult{}, fmt.Errorf("server answered HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, icsMaxFeedBytes+1))
	if err != nil {
		return icsFetchResult{}, describeICSFetchError(err)
	}
	if int64(len(body)) > icsMaxFeedBytes {
		return icsFetchResult{}, fmt.Errorf("calendar file is larger than %d MB", icsMaxFeedBytes>>20)
	}
	return icsFetchResult{
		body: body,
		validators: icsValidators{
			ETag:         resp.Header.Get("ETag"),
			LastModified: resp.Header.Get("Last-Modified"),
		},
	}, nil
}

// icsRedirectPolicy allows cross-host redirects (feeds sit behind CDNs and
// link shorteners) but never a step down from https to http. It also drops the
// Referer header net/http adds, which would hand the tokenized URL to the
// redirect target.
func icsRedirectPolicy(req *http.Request, via []*http.Request) error {
	if len(via) > icsMaxRedirects {
		return errICSRedirectLimit
	}
	if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
		return errICSRedirectScheme
	}
	if req.URL.Scheme == "http" && via[len(via)-1].URL.Scheme == "https" {
		return errICSRedirectInsecure
	}
	req.Header.Del("Referer")
	return nil
}

// describeICSFetchError maps a net/http failure to text without any URL. It
// works from an allowlist: errors it does not know (a malformed Location
// header, for one, is quoted verbatim by net/http) become a generic message.
func describeICSFetchError(err error) error {
	for _, known := range []error{errICSRedirectLimit, errICSRedirectScheme, errICSRedirectInsecure} {
		if errors.Is(err, known) {
			return known
		}
	}
	if errors.Is(err, context.Canceled) {
		return errors.New("download cancelled")
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return errors.New("server did not answer in time")
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("download was cut off")
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return errors.New("server name could not be resolved")
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return errors.New("could not connect to the server")
	}
	if isCertificateError(err) {
		return errors.New("the server's certificate is not trusted")
	}
	return errors.New("download failed")
}

func isCertificateError(err error) bool {
	// The host's cert-aware dialer reports its own error type, which an
	// extension cannot import; its message starts with this prefix.
	if strings.Contains(err.Error(), "untrusted certificate:") {
		return true
	}
	var verification *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	return errors.As(err, &verification) || errors.As(err, &authority) ||
		errors.As(err, &hostname) || errors.As(err, &invalid)
}
