// Package authresults reads the SPF, DKIM and DMARC results a receiving mail
// server records in the Authentication-Results header (RFC 8601). Aerion never
// runs these checks itself; it only decides which header can be trusted and
// what it says about the domain in the From address.
package authresults

import (
	"encoding/json"
	"strings"
)

const (
	// maxHeaders and maxHeaderLen bound what is kept per message. Senders can
	// add as many of these headers as they like; the provider's own ones are
	// at the top, so cutting off at the bottom loses nothing that matters.
	maxHeaders   = 20
	maxHeaderLen = 16 * 1024
)

// Header is one Authentication-Results header as found in a message.
type Header struct {
	// Hop is the number of Received headers above this one. Headers with the
	// same hop were added in one place, headers with a higher one earlier.
	Hop   int    `json:"hop"`
	Value string `json:"value"`
}

// Extract returns the Authentication-Results headers of a raw message, topmost
// first. raw may be a whole message or only its header block.
func Extract(raw []byte) []Header {
	headers := []Header{}
	hop := 0
	for _, field := range headerFields(string(raw)) {
		name, value, found := strings.Cut(field, ":")
		if !found {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "received":
			hop++
		case "authentication-results":
			value = strings.TrimSpace(value)
			if len(value) > maxHeaderLen {
				value = value[:maxHeaderLen]
			}
			headers = append(headers, Header{Hop: hop, Value: strings.ToValidUTF8(value, "")})
		}
		if len(headers) == maxHeaders {
			break
		}
	}
	return headers
}

// headerFields splits a header block into unfolded fields. It never fails: a
// malformed line further down must not hide the results above it.
func headerFields(raw string) []string {
	var fields []string
	for raw != "" {
		var line string
		line, raw, _ = strings.Cut(raw, "\n")
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			break
		}
		isFolded := line[0] == ' ' || line[0] == '\t'
		if isFolded && len(fields) > 0 {
			fields[len(fields)-1] += line
			continue
		}
		fields = append(fields, line)
	}
	return fields
}

// Encode serializes headers for storage. No headers encode to "[]", which
// tells "looked, none there" apart from a message that was never looked at.
func Encode(headers []Header) string {
	if len(headers) == 0 {
		return "[]"
	}
	data, err := json.Marshal(headers)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// Decode reads what Encode wrote.
func Decode(stored string) ([]Header, error) {
	var headers []Header
	if err := json.Unmarshal([]byte(stored), &headers); err != nil {
		return nil, err
	}
	return headers, nil
}
