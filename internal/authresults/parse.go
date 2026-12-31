package authresults

import "strings"

// parsed is the content of one Authentication-Results header.
type parsed struct {
	serverID string // authserv-id, lower-cased; empty if the header has none
	methods  []methodResult
}

// methodResult is one "method=result" statement with its properties.
type methodResult struct {
	method string
	result string
	props  map[string]string
}

// parse reads a header value. It is lenient about syntax but strict about
// quoting and comments, since both can carry text chosen by the sender.
func parse(value string) parsed {
	var p parsed
	for i, segment := range splitSegments(value) {
		pairs := scanPairs(segment)
		if len(pairs) == 0 {
			continue
		}
		// The first segment is the authserv-id. Microsoft leaves it out and
		// starts with the first result right away.
		if i == 0 && !pairs[0].hasValue {
			p.serverID = strings.ToLower(pairs[0].key)
			continue
		}
		if !pairs[0].hasValue {
			continue // "none"
		}
		method, _, _ := strings.Cut(strings.ToLower(pairs[0].key), "/")
		m := methodResult{method: method, result: strings.ToLower(pairs[0].value), props: map[string]string{}}
		for _, pair := range pairs[1:] {
			key := strings.ToLower(pair.key)
			if _, exists := m.props[key]; exists || !pair.hasValue {
				continue
			}
			m.props[key] = pair.value
		}
		p.methods = append(p.methods, m)
	}
	return p
}

// splitSegments removes comments and splits at semicolons outside quotes.
func splitSegments(value string) []string {
	var segments []string
	var current strings.Builder
	depth := 0
	quoted := false
	for i := 0; i < len(value); i++ {
		c := value[i]
		isEscape := c == '\\' && (quoted || depth > 0) && i+1 < len(value)
		switch {
		case isEscape && depth > 0:
			i++
		case isEscape:
			current.WriteByte(c)
			i++
			current.WriteByte(value[i])
		case depth > 0 && c == '(':
			depth++
		case depth > 0 && c == ')':
			depth--
		case depth > 0:
			// inside a comment
		case c == '"':
			quoted = !quoted
			current.WriteByte(c)
		case quoted:
			current.WriteByte(c)
		case c == '(':
			depth++
			current.WriteByte(' ')
		case c == ';':
			segments = append(segments, current.String())
			current.Reset()
		default:
			current.WriteByte(c)
		}
	}
	return append(segments, current.String())
}

type pair struct {
	key      string
	value    string
	hasValue bool
}

// scanPairs reads "key", "key=value" and "key = value" items. Only the first
// equals sign separates; later ones belong to the value (signature data).
func scanPairs(segment string) []pair {
	var pairs []pair
	rest := strings.TrimSpace(segment)
	for rest != "" {
		var p pair
		end := strings.IndexAny(rest, "= \t")
		if end < 0 {
			return append(pairs, pair{key: rest})
		}
		p.key = rest[:end]
		rest = strings.TrimSpace(rest[end:])
		if strings.HasPrefix(rest, "=") {
			p.hasValue = true
			p.value, rest = scanValue(strings.TrimSpace(rest[1:]))
			rest = strings.TrimSpace(rest)
		}
		pairs = append(pairs, p)
	}
	return pairs
}

// scanValue reads up to the next blank outside quotes and drops the quotes.
func scanValue(s string) (value, rest string) {
	var b strings.Builder
	quoted := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quoted && c == '\\' && i+1 < len(s):
			i++
			b.WriteByte(s[i])
		case c == '"':
			quoted = !quoted
		case !quoted && (c == ' ' || c == '\t'):
			return b.String(), s[i:]
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), ""
}
