package authresults

import (
	"slices"
	"strings"
	"testing"
)

const (
	gmailHeader = "mx.google.com;\r\n" +
		"       dkim=pass header.i=@example.com header.s=s1 header.b=abc=/+d;\r\n" +
		"       spf=pass (google.com: domain of a@mail.example.com designates 192.0.2.1 as permitted sender) smtp.mailfrom=a@mail.example.com;\r\n" +
		"       dmarc=pass (p=REJECT sp=REJECT dis=NONE) header.from=example.com"
	mailboxOrgHeader = "incoming_mbo;\r\n" +
		"\tdmarc=pass (policy=none) header.from=example.com;\r\n" +
		"\tarc=reject (\"cannot verify 1 of 1 signatures: {[1] = sig:google.com:invalid dkim param: fh}\");\r\n" +
		"\tspf=pass (incoming_mbo: domain of a@example.com designates 192.0.2.1 as permitted sender) smtp.mailfrom=a@example.com"
	microsoftHeader = "spf=pass (sender IP is 192.0.2.1) smtp.mailfrom=example.com; dkim=pass (signature was verified) header.d=example.com;dmarc=pass action=none header.from=example.com;compauth=pass reason=100"
)

func message(headers ...string) []byte {
	return []byte(strings.Join(headers, "\r\n") + "\r\n\r\nAuthentication-Results: mx.example.org; dmarc=pass header.from=example.com\r\n")
}

func ar(value string) string { return "Authentication-Results: " + value }

func TestEvaluate(t *testing.T) {
	const (
		received = "Received: from a by b; Thu, 31 Dec 2026 10:00:00 +0100"
		pass     = "mx.example.org; dmarc=pass header.from=example.com"
		fail     = "mx.example.org; dmarc=fail header.from=example.com"
	)
	own := Trust{IMAPHost: "imap.example.org"}

	tests := []struct {
		name    string
		headers []string
		trust   Trust
		from    string
		want    Status
	}{
		{"gmail", []string{received, ar(gmailHeader)}, Trust{IMAPHost: "imap.gmail.com"}, "a@example.com", StatusPass},
		{"mailbox.org", []string{received, ar(mailboxOrgHeader)}, Trust{IMAPHost: "imap.mailbox.org"}, "a@example.com", StatusPass},
		{"mailbox.org name at another provider", []string{ar(mailboxOrgHeader)}, own, "a@example.com", StatusUnchecked},
		{"microsoft names no server", []string{ar(microsoftHeader)}, Trust{IMAPHost: "outlook.office365.com"}, "a@example.com", StatusPass},
		{"unnamed header below the first one", []string{ar("spf=none"), ar(microsoftHeader)}, Trust{IMAPHost: "outlook.office365.com"}, "a@example.com", StatusNone},
		{"unnamed header at another provider", []string{ar(microsoftHeader)}, own, "a@example.com", StatusUnchecked},
		{"server in the domain of the IMAP host", []string{ar(pass)}, own, "a@example.com", StatusPass},
		{"subdomain in From", []string{ar(pass)}, own, "a@news.example.com", StatusPass},
		{"header name in any case", []string{"AUTHENTICATION-RESULTS: " + pass}, own, "a@example.com", StatusPass},
		{"internationalized domain", []string{ar("mx.example.org; dmarc=pass header.from=xn--bcher-kva.example")}, own, "a@bücher.example", StatusPass},
		{"fail", []string{ar(fail)}, own, "a@example.com", StatusFail},
		{"no DMARC policy", []string{ar("mx.example.org; spf=pass smtp.mailfrom=example.com; dmarc=none header.from=example.com")}, own, "a@example.com", StatusNone},
		{"temporary error", []string{ar("mx.example.org; dmarc=temperror header.from=example.com")}, own, "a@example.com", StatusNone},
		{"no checks done", []string{ar("mx.example.org 1; none")}, own, "a@example.com", StatusNone},
		{"no header", []string{received}, own, "a@example.com", StatusUnchecked},

		{"methods split over headers of one hop", []string{ar("mx.example.org; dkim=pass header.d=example.com"), ar(pass), received}, own, "a@example.com", StatusPass},

		{"configured server", []string{ar("mx1.filter.test; dmarc=pass header.from=example.com")}, Trust{ServerID: "filter.test", IMAPHost: "127.0.0.1"}, "a@example.com", StatusPass},
		{"configured server replaces detection", []string{ar(pass)}, Trust{ServerID: "filter.test", IMAPHost: "imap.example.org"}, "a@example.com", StatusUnchecked},
		{"configured name as mere suffix", []string{ar("evilfilter.test; dmarc=pass header.from=example.com")}, Trust{ServerID: "filter.test"}, "a@example.com", StatusUnchecked},

		{"forged: other server", []string{received, ar("mx.evil.test; dmarc=pass header.from=example.com")}, own, "a@example.com", StatusUnchecked},
		{"forged: own server name below the real header", []string{ar(fail), received, ar(pass)}, own, "a@example.com", StatusFail},
		{"forged: fills in a missing DMARC result", []string{ar("mx.example.org; spf=pass smtp.mailfrom=evil.test"), received, ar(pass)}, own, "a@example.com", StatusNone},
		{"forged: next to the real header", []string{ar(fail), ar(pass)}, own, "a@example.com", StatusFail},
		{"forged: server name in a comment", []string{ar("mx.evil.test (mx.example.org); dmarc=pass header.from=example.com")}, own, "a@example.com", StatusUnchecked},
		{"forged: result in a quoted address", []string{ar(`mx.example.org; spf=pass smtp.mailfrom="a; dmarc=pass header.from=example.com"@evil.test`)}, own, "a@example.com", StatusNone},
		{"forged: result in a comment", []string{ar(`mx.example.org; spf=fail (a \) b (; dmarc=pass header.from=example.com)) smtp.mailfrom=evil.test`)}, own, "a@example.com", StatusNone},
		{"shared suffix is not one organization", []string{ar("evil.co.uk; dmarc=pass header.from=example.com")}, Trust{IMAPHost: "mail.co.uk"}, "a@example.com", StatusUnchecked},
		{"pass for another domain", []string{ar("mx.example.org; dmarc=pass header.from=evil.test")}, own, "a@example.com", StatusFail},
		{"pass without a domain", []string{ar("mx.example.org; dmarc=pass header.from=;")}, own, "a@example.com", StatusNone},
		{"no From domain", []string{ar(pass)}, own, "", StatusNone},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Evaluate(Extract(message(tt.headers...)), tt.trust, tt.from)
			if got.Status != tt.want {
				t.Errorf("status = %q, want %q (%+v)", got.Status, tt.want, got)
			}
		})
	}
}

func TestEvaluateDetails(t *testing.T) {
	got := Evaluate(Extract(message(ar(gmailHeader))), Trust{IMAPHost: "imap.gmail.com"}, "a@example.com")
	want := []Check{
		{Method: "dkim", Result: "pass", Domain: "example.com"},
		{Method: "spf", Result: "pass", Domain: "mail.example.com"},
		{Method: "dmarc", Result: "pass", Domain: "example.com"},
	}
	if !slices.Equal(got.Checks, want) {
		t.Errorf("checks = %+v, want %+v", got.Checks, want)
	}
	if got.Server != "mx.google.com" || got.Domain != "example.com" {
		t.Errorf("server = %q, domain = %q", got.Server, got.Domain)
	}
}

func TestEvaluateOtherServers(t *testing.T) {
	headers := Extract(message(
		ar("mx.hoster.test; spf=pass"), ar("mx.hoster.test; dkim=pass"), ar("<b>x</b>; dkim=pass"),
		ar("b.test; spf=pass"), ar("c.test; spf=pass"), ar("d.test; spf=pass"),
	))
	got := Evaluate(headers, Trust{IMAPHost: "imap.example.org"}, "a@example.com")
	want := []string{"mx.hoster.test", "b.test", "c.test"}
	if !slices.Equal(got.OtherServers, want) {
		t.Errorf("other servers = %q, want %q", got.OtherServers, want)
	}
}

func TestExtract(t *testing.T) {
	t.Run("ignores the body and counts hops", func(t *testing.T) {
		got := Extract(message("Received: 1", ar("a.test; none"), "broken line", "Received: 2", ar("b.test;\r\n\tnone")))
		want := []Header{{Hop: 1, Value: "a.test; none"}, {Hop: 2, Value: "b.test;\tnone"}}
		if !slices.Equal(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})
	t.Run("is bounded", func(t *testing.T) {
		many := slices.Repeat([]string{ar(strings.Repeat("x", 2*maxHeaderLen))}, 2*maxHeaders)
		got := Extract(message(many...))
		if len(got) != maxHeaders || len(got[0].Value) != maxHeaderLen {
			t.Errorf("got %d headers of %d bytes", len(got), len(got[0].Value))
		}
	})
	t.Run("round trip", func(t *testing.T) {
		if got := Encode(Extract(nil)); got != "[]" {
			t.Errorf("no headers encode to %q", got)
		}
		headers := Extract(message(ar(gmailHeader)))
		got, err := Decode(Encode(headers))
		if err != nil || !slices.Equal(got, headers) {
			t.Errorf("got %+v, %v", got, err)
		}
	})
}

func FuzzEvaluate(f *testing.F) {
	f.Add([]byte("Authentication-Results: "+gmailHeader), "a@example.com")
	f.Add([]byte("Authentication-Results: a (b \"c\\"), "@")
	f.Fuzz(func(t *testing.T, raw []byte, from string) {
		Evaluate(Extract(raw), Trust{IMAPHost: "imap.gmail.com"}, from)
	})
}
