package problemreports

import (
	"net"
	"regexp"
	"strings"
	"unicode"
)

// MaxServerNames bounds how many names one report is redacted against.
const MaxServerNames = 8

// ServerNames are the user's own server's host names, checked
// against DNS limits and compiled once per report: every mention of one, as a
// complete host, becomes [server]. A name given in Unicode is matched in its
// ASCII (punycode) form too, and the reverse. A nil *ServerNames names none.
type ServerNames struct {
	names    []string
	matchers []*regexp.Regexp
}

// NewServerNames keeps the hosts that are valid names (a port and one
// terminal dot are dropped), lower-cased and without repeats, at most
// MaxServerNames of them, each in its Unicode and ASCII forms, and compiles
// each form's matcher. Anything else is ignored: a name only ever adds to
// what is redacted.
func NewServerNames(hosts []string) *ServerNames {
	names := &ServerNames{}
	kept := 0
	for _, host := range hosts {
		name, ok := ValidServerName(host)
		if !ok || names.has(name) || kept >= MaxServerNames {
			continue
		}
		forms := []string{name}
		if net.ParseIP(name) == nil {
			if forms = hostForms(name); forms == nil {
				continue
			}
		}
		kept++
		for _, form := range forms {
			if names.has(form) {
				continue
			}
			names.names = append(names.names, form)
			// A complete host only: no label character, and no dot that goes
			// on into another label, on either side ("media" is not in
			// "media.alice.example").
			names.matchers = append(names.matchers, regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}.-])(`+
				regexp.QuoteMeta(form)+`)($|[^\p{L}\p{N}.-]|\.(?:$|[^\p{L}\p{N}-]))`))
		}
	}
	return names
}

func (names *ServerNames) has(name string) bool {
	for _, known := range names.names {
		if known == name {
			return true
		}
	}
	return false
}

// List is the names, lower-cased, every form of each.
func (names *ServerNames) List() []string {
	if names == nil {
		return nil
	}
	return append([]string(nil), names.names...)
}

// contains reports whether host (lower-cased, port stripped) is one of them.
func (names *ServerNames) contains(host string) bool {
	return names != nil && names.has(strings.TrimSuffix(host, "."))
}

// ValidServerName is host as a server name: its port and one terminal dot
// dropped, normalized and lower-cased, and within DNS limits (253 characters
// and labels of 1 to 63 in its ASCII form; labels of letters, digits and
// hyphens in any script, or punycode), or an IP address. It reports false
// for anything else.
func ValidServerName(host string) (string, bool) {
	host = strings.TrimSpace(host)
	if host == "" || len(host) > 1024 {
		return "", false
	}
	name := strings.ToLower(normalizeText(stripPort(host)))
	name = strings.TrimSuffix(name, ".")
	if name == "" || name == placeholderHost || name == placeholderServer {
		return "", false
	}
	if net.ParseIP(name) != nil {
		return name, true
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" {
			return "", false
		}
		for _, character := range label {
			if !(unicode.IsLetter(character) || unicode.IsNumber(character) || character == '-') {
				return "", false
			}
		}
	}
	forms := hostForms(name)
	if forms == nil {
		return "", false
	}
	ascii := forms[len(forms)-1]
	if len(ascii) > 253 {
		return "", false
	}
	for _, label := range strings.Split(ascii, ".") {
		if len(label) > 63 {
			return "", false
		}
	}
	return name, true
}

// replace replaces every complete mention of one of the names with [server].
func (names *ServerNames) replace(text string) (string, int) {
	if names == nil {
		return text, 0
	}
	count := 0
	for _, pattern := range names.matchers {
		for range maxRulePasses {
			matches := pattern.FindAllStringSubmatchIndex(text, -1)
			if matches == nil {
				break
			}
			var builder strings.Builder
			last := 0
			for _, match := range matches {
				builder.WriteString(text[last:match[4]])
				builder.WriteString(placeholderServer)
				last = match[5]
				count++
			}
			builder.WriteString(text[last:])
			text = builder.String()
		}
	}
	return text, count
}
