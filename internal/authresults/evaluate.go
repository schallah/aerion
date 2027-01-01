package authresults

import (
	"net"
	"slices"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// Status is the overall verdict shown for a message, based on DMARC.
type Status string

const (
	// StatusPass: the provider confirmed the domain in the From address.
	StatusPass Status = "pass"
	// StatusFail: the provider could not confirm it.
	StatusFail Status = "fail"
	// StatusNone: the provider checked, but there is no usable DMARC result.
	StatusNone Status = "none"
	// StatusUnchecked: there are no results from the user's own provider.
	StatusUnchecked Status = "unchecked"
)

// maxOtherServers bounds the ignored server names reported to the user.
const maxOtherServers = 3

// Check is a single SPF, DKIM or DMARC result.
type Check struct {
	Method string `json:"method"`
	Result string `json:"result"`
	Domain string `json:"domain,omitempty"`
}

// Verdict is what the trusted headers say about a message.
type Verdict struct {
	Status Status  `json:"status"`
	Domain string  `json:"domain"`           // Domain of the From address
	Server string  `json:"server,omitempty"` // Server that did the checks
	Checks []Check `json:"checks"`
	// OtherServers names servers whose results were ignored, so users can
	// find the right value for the account setting.
	OtherServers []string `json:"otherServers"`
}

// Trust describes whose results count for an account.
type Trust struct {
	// ServerID is the server name set by the user. It also covers names below
	// it. Empty means automatic detection from IMAPHost.
	ServerID string
	IMAPHost string
}

// IMAP hosts of the providers whose headers do not name a server related to the
// IMAP host.
var (
	gmailHosts      = []string{"imap.gmail.com", "imap.googlemail.com"}
	mailboxOrgHosts = []string{"imap.mailbox.org"}
	microsoftHosts  = []string{"outlook.office365.com", "outlook.office.com", "imap-mail.outlook.com"}
)

const (
	gmailServerID      = "mx.google.com"
	mailboxOrgServerID = "incoming_mbo"
)

// Evaluate works out the verdict for a message from its headers, topmost
// first, and its From address.
func Evaluate(headers []Header, trust Trust, fromEmail string) Verdict {
	v := Verdict{
		Status:       StatusUnchecked,
		Domain:       domainOf(fromEmail),
		Checks:       []Check{},
		OtherServers: []string{},
	}

	// The topmost trusted header is the most recent one. Some servers write
	// one header per method, so its neighbours from the same hop count too.
	// Anything below the next Received header was there before the provider
	// got the message and may be forged.
	trustedHop := -1
	var methods []methodResult
	for i, h := range headers {
		p := parse(h.Value)
		if !trust.accepts(p.serverID, i == 0) {
			v.addOtherServer(p.serverID)
			continue
		}
		if trustedHop < 0 {
			trustedHop = h.Hop
			v.Server = p.serverID
		}
		if h.Hop != trustedHop {
			break
		}
		methods = append(methods, p.methods...)
	}
	if trustedHop < 0 {
		return v
	}

	v.OtherServers = []string{}
	for _, m := range methods {
		if check, ok := m.check(); ok {
			v.Checks = append(v.Checks, check)
		}
	}
	v.Status = dmarcStatus(v.Checks, v.Domain)
	return v
}

// addOtherServer remembers the name of a server that is not trusted.
func (v *Verdict) addOtherServer(serverID string) {
	if !IsServerName(serverID) || len(v.OtherServers) == maxOtherServers || slices.Contains(v.OtherServers, serverID) {
		return
	}
	v.OtherServers = append(v.OtherServers, serverID)
}

// accepts reports whether results from the named server count.
func (t Trust) accepts(serverID string, isTopmost bool) bool {
	if t.ServerID != "" {
		configured := strings.ToLower(t.ServerID)
		return serverID == configured || strings.HasSuffix(serverID, "."+configured)
	}

	host := strings.ToLower(strings.TrimSuffix(t.IMAPHost, "."))
	switch {
	case slices.Contains(microsoftHosts, host):
		// Microsoft names no server. It always puts its own header on top.
		return serverID == "" && isTopmost
	case serverID == "" || host == "":
		return false
	case slices.Contains(gmailHosts, host):
		return serverID == gmailServerID
	case slices.Contains(mailboxOrgHosts, host) && serverID == mailboxOrgServerID:
		return true
	case serverID == host:
		return true
	case net.ParseIP(host) != nil:
		return false
	}
	return sameOrganization(serverID, host)
}

// dmarcStatus reduces the DMARC results to one status. Contradicting results
// never add up to a pass.
func dmarcStatus(checks []Check, fromDomain string) Status {
	status := StatusNone
	for _, c := range checks {
		if c.Method != "dmarc" {
			continue
		}
		switch {
		case c.Result == "fail":
			return StatusFail
		case c.Result != "pass" || c.Domain == "" || fromDomain == "":
			return StatusNone
		case !sameOrganization(c.Domain, fromDomain):
			// Passed, but for a domain other than the one shown to the user.
			return StatusFail
		}
		status = StatusPass
	}
	return status
}

// check converts a statement to a Check, or reports false for other methods.
func (m methodResult) check() (Check, bool) {
	var domain string
	switch m.method {
	case "spf":
		domain = firstDomain(m.props["smtp.mailfrom"], m.props["smtp.helo"])
	case "dkim":
		domain = firstDomain(m.props["header.d"], m.props["header.i"])
	case "dmarc":
		domain = firstDomain(m.props["header.from"])
	default:
		return Check{}, false
	}
	return Check{Method: m.method, Result: m.result, Domain: domain}, true
}

func firstDomain(values ...string) string {
	for _, v := range values {
		if d := domainOf(v); d != "" {
			return d
		}
	}
	return ""
}

// domainOf returns the ASCII form of the domain in an address or bare domain,
// or an empty string if there is no valid one.
func domainOf(address string) string {
	domain := address[strings.LastIndex(address, "@")+1:]
	domain = strings.TrimSuffix(strings.Trim(domain, "<> \t"), ".")
	ascii, err := idna.Lookup.ToASCII(domain)
	if err != nil || !IsServerName(ascii) {
		return ""
	}
	return ascii
}

// sameOrganization reports whether two host names belong to the same
// registrable domain, e.g. mx1.example.org and imap.example.org.
func sameOrganization(a, b string) bool {
	if a == b {
		return true
	}
	orgA, errA := publicsuffix.EffectiveTLDPlusOne(a)
	orgB, errB := publicsuffix.EffectiveTLDPlusOne(b)
	return errA == nil && errB == nil && orgA == orgB
}

// IsServerName reports whether s looks like a host name in lower-case ASCII.
func IsServerName(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, c := range label {
			isAllowed := c == '-' || c == '_' || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
			if !isAllowed {
				return false
			}
		}
	}
	return true
}
