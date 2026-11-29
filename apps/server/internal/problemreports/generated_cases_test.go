package problemreports

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// The generated property corpus: secrets of every kind, embedded
// in description lines (the one free text a report carries) in every encoding
// the redactor reads, from a fixed seed. Web's
// src/modules/diagnostics/__tests__/generatedCases.test.ts generates exactly
// the same cases, step for step; both sides assert that no secret survives and
// that the digest of every output is the one the shared fixture records.

type generatedCase struct {
	line      string
	forbidden []string
	hosts     []string
}

type xorshift struct{ state uint32 }

func (random *xorshift) next() uint32 {
	x := random.state
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	random.state = x
	return x
}

func (random *xorshift) below(n int) int { return int(random.next() % uint32(n)) }

func (random *xorshift) pick(values []string) string { return values[random.below(len(values))] }

func (random *xorshift) word(alphabet string, least, most int) string {
	length := least + random.below(most-least+1)
	var builder strings.Builder
	for range length {
		builder.WriteByte(alphabet[random.below(len(alphabet))])
	}
	return builder.String()
}

const (
	generatedLower = "abcdefghijkmnpqrstuvwxyz"
	generatedAlnum = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	generatedHex   = "0123456789abcdef"
)

var (
	generatedHostSuffixes = []string{"com", "net", "org", "local", "lan", "home", "homelab", "internal", "example",
		"test", "name", "io", "de", "uk", "dev", "cloud", "рф", "xn--p1ai"}
	generatedUnicodeWords = []string{"café", "домашний", "ñandú", "zürich"}
	generatedTemplates    = []string{"%s", "It stopped after %s", "I tried %s twice and nothing played",
		"%s - then the video froze", "Steps: open %s, press play"}
	// generatedFormatCharacters are default-ignorable characters a pasted
	// text may hide in a word: a soft hyphen, a bidi mark, the combining
	// grapheme joiner, a bidi isolate.
	generatedFormatCharacters = []rune{0x00ad, 0x200e, 0x034f, 0x2066}
)

// generatedPercentEncode encodes every byte but A-Z a-z 0-9 - _ . ~.
func generatedPercentEncode(text string) string {
	var builder strings.Builder
	for index := 0; index < len(text); index++ {
		character := text[index]
		if character >= 'A' && character <= 'Z' || character >= 'a' && character <= 'z' ||
			character >= '0' && character <= '9' || strings.IndexByte("-_.~", character) >= 0 {
			builder.WriteByte(character)
			continue
		}
		fmt.Fprintf(&builder, "%%%02X", character)
	}
	return builder.String()
}

// generatedJSONEscape escapes as a JSON writer that escapes slashes and every
// non-ASCII character does.
func generatedJSONEscape(text string) string {
	var builder strings.Builder
	for _, character := range text {
		switch {
		case character == '\\' || character == '"' || character == '/':
			builder.WriteByte('\\')
			builder.WriteRune(character)
		case character < 0x80:
			builder.WriteRune(character)
		default:
			for _, unit := range utf16.Encode([]rune{character}) {
				fmt.Fprintf(&builder, "\\u%04x", unit)
			}
		}
	}
	return builder.String()
}

// generatedFullwidth writes every printable ASCII character in its fullwidth
// form and a space as an ideographic space: NFKC reads them back.
func generatedFullwidth(text string) string {
	var builder strings.Builder
	for _, character := range text {
		switch {
		case character >= 0x21 && character <= 0x7e:
			builder.WriteRune(0xff01 + character - 0x21)
		case character == ' ':
			builder.WriteRune(0x3000)
		default:
			builder.WriteRune(character)
		}
	}
	return builder.String()
}

// generatedFormatted hides a format character after every second character.
func generatedFormatted(text string) string {
	var builder strings.Builder
	index := 0
	for _, character := range text {
		builder.WriteRune(character)
		if index%2 == 1 {
			builder.WriteRune(generatedFormatCharacters[(index/2)%len(generatedFormatCharacters)])
		}
		index++
	}
	return builder.String()
}

// makeGeneratedCase is one description line: one generated secret, or (one time in
// three) two side by side, each in its own encoding, in a template.
func makeGeneratedCase(random *xorshift) generatedCase {
	item := generatedFragment(random)
	if random.below(3) == 0 {
		second := generatedFragment(random)
		item.line += " " + second.line
		item.forbidden = append(item.forbidden, second.forbidden...)
		item.hosts = append(item.hosts, second.hosts...)
	}
	item.line = fmt.Sprintf(random.pick(generatedTemplates), item.line)
	return item
}

// generatedFragment is one secret in its context and encoding (line holds
// the fragment).
func generatedFragment(random *xorshift) generatedCase {
	var fragment string
	var forbidden, hosts []string
	host := func() (string, []string) {
		first := random.word(generatedLower, 6, 10)
		if random.below(4) == 0 {
			first = random.pick(generatedUnicodeWords) + random.word(generatedLower, 3, 5)
		}
		labels := []string{first}
		if random.below(2) == 0 {
			labels = append(labels, random.word(generatedLower, 3, 6))
		}
		labels = append(labels, random.pick(generatedHostSuffixes))
		name := strings.Join(labels, ".")
		secret := []string{first}
		if random.below(5) == 0 {
			if forms := hostForms(name); len(forms) == 2 {
				name = forms[1]
				secret = append(secret, strings.Split(name, ".")[0])
			}
		}
		switch random.below(3) {
		case 1:
			name = strings.ToUpper(name)
		case 2:
			first, size := utf8.DecodeRuneInString(name)
			name = string(unicode.ToUpper(first)) + name[size:]
		}
		switch random.below(4) {
		case 0:
			name += "."
		case 1:
			name += ":8443"
		}
		return name, secret
	}
	splittable := true
	switch random.below(9) {
	case 0:
		value := random.word(generatedAlnum, 10, 16)
		fragment = fmt.Sprintf(random.pick([]string{"password=%s", "pass: %s", "pwd=%s", "secret = %s", "api_key=%s",
			"db_password=%s", "PG_PASSWORD=%s"}), value)
		forbidden = []string{value}
	case 1:
		value := random.word(generatedAlnum, 16, 24)
		fragment = fmt.Sprintf(random.pick([]string{"token=%s", "access_token=%s", "Authorization: Bearer %s",
			"bearer %s", "session_token: %s"}), value)
		forbidden = []string{value}
	case 2:
		octets := [4]int{1 + random.below(223), random.below(256), random.below(256), random.below(256)}
		address := fmt.Sprintf("%d.%d.%d.%d", octets[0], octets[1], octets[2], octets[3])
		value := uint32(octets[0])<<24 | uint32(octets[1])<<16 | uint32(octets[2])<<8 | uint32(octets[3])
		// inet_aton forms: the whole address as one decimal or hex number.
		switch random.below(3) {
		case 1:
			address = fmt.Sprintf("%d", value)
		case 2:
			address = fmt.Sprintf("0x%08x", value)
		}
		fragment = fmt.Sprintf(random.pick([]string{"from %s", "%s:8443", "connect %s failed", "http://%s/x"}), address)
		forbidden = []string{address}
	case 3:
		groups := make([]string, 8)
		for index := range groups {
			groups[index] = random.word(generatedHex, 1, 4)
			if random.below(2) == 0 {
				groups[index] = strings.ToUpper(groups[index])
			}
		}
		address := strings.Join(groups, ":")
		fragment = fmt.Sprintf(random.pick([]string{"peer %s", "[%s]:443", "addr=%s"}), address)
		forbidden = []string{address}
	case 4:
		name, secret := host()
		fragment = fmt.Sprintf(random.pick([]string{"GET https://%s/api failed", "connect to %s", "host=%s",
			"%s timed out", "see %s"}), name)
		forbidden = secret
		if random.below(4) == 0 {
			// The server's own name, given as the person reached it.
			hosts = []string{name}
		}
	case 5:
		prefix := random.pick([]string{"/Users/", "/users/", "/USERS/", "/home/", "/HOME/", "/Home/", `C:\Users\`,
			`c:\users\`, `C:\USERS\`, `D:\Documents and Settings\`})
		user := random.word(generatedLower, 1, 1) + random.word(generatedAlnum, 4, 9)
		separator := "/"
		if strings.Contains(prefix, `\`) {
			separator = `\`
		}
		suffix := random.pick([]string{"movie.mp4", "Downloads" + separator + "a.txt", ""})
		path := prefix + user
		if suffix != "" {
			path += separator + suffix
		}
		fragment = fmt.Sprintf(random.pick([]string{"open %s failed", "file %s", "%s: ERROR EIO"}), path)
		forbidden = []string{user}
	case 6:
		server, share := random.word(generatedLower, 4, 8), random.word(generatedLower, 4, 8)
		user := random.word(generatedLower, 1, 1) + random.word(generatedAlnum, 4, 8)
		path := `\\` + server + `\` + share + `\` + user + `\file.txt`
		fragment = fmt.Sprintf(random.pick([]string{"copy %s failed", "%s", `open "%s"`, `C:\tmp\x %s`,
			`\\backup\data\file.txt %s`}), path)
		forbidden = []string{server, share, user}
	case 7:
		// User info without a scheme, with its host.
		user, password := random.word(generatedLower, 4, 8), random.word(generatedAlnum, 6, 12)
		name, secret := host()
		fragment = fmt.Sprintf(random.pick([]string{"rsync %s:%s@%s", "ssh %s:%s@%s failed"}), user, password, name)
		forbidden = append([]string{user, password}, secret...)
		// Split, the name would be a word and the password another.
		splittable = false
	default:
		local := random.word(generatedLower, 5, 9)
		name, secret := host()
		name = strings.TrimSuffix(strings.Split(name, ":")[0], ".")
		fragment = fmt.Sprintf(random.pick([]string{"mail %s@%s", "from: %s@%s", "<%s@%s>"}), local, name)
		forbidden = append([]string{local}, secret...)
	}
	switch encoding := random.below(9); {
	case encoding >= 1 && encoding <= 4, encoding == 5 && !splittable:
		for range max(1, encoding%5) {
			fragment = generatedPercentEncode(fragment)
		}
	case encoding == 5:
		// Split across whitespace: the key encoded, the value after a space.
		if cut := strings.IndexAny(fragment, "=:"); cut >= 0 {
			fragment = generatedPercentEncode(fragment[:cut+1]) + " " + strings.TrimLeft(fragment[cut+1:], " ")
		} else {
			fragment = generatedPercentEncode(fragment)
		}
	case encoding == 6:
		fragment = generatedJSONEscape(fragment)
	case encoding == 7:
		fragment = generatedFullwidth(fragment)
	case encoding == 8:
		fragment = generatedFormatted(fragment)
	}
	return generatedCase{line: fragment, forbidden: forbidden, hosts: hosts}
}

type generatedFixture struct {
	Seed   uint32 `json:"seed"`
	Count  int    `json:"count"`
	Digest string `json:"digest"`
}

func loadGeneratedFixture(t *testing.T) generatedFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "api", "fixtures", "problem-report-redaction-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Generated generatedFixture `json:"generatedCases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Generated.Seed == 0 || fixture.Generated.Count < 1000 {
		t.Fatalf("generated corpus = %+v", fixture.Generated)
	}
	return fixture.Generated
}

// No generated secret survives redaction, in any encoding, and every output
// is exactly the one Web makes (the digest).
func TestGeneratedSecretsNeverSurvive(t *testing.T) {
	fixture := loadGeneratedFixture(t)
	random := &xorshift{state: fixture.Seed}
	digest := sha256.New()
	leaks := 0
	for index := range fixture.Count {
		item := makeGeneratedCase(random)
		output, _ := RedactWithServerHosts(item.line, item.hosts)
		fmt.Fprintf(digest, "%s\n", output)
		seen := strings.ToLower(normalizeText(output))
		for _, secret := range item.forbidden {
			if strings.Contains(seen, strings.ToLower(normalizeText(secret))) {
				leaks++
				if leaks <= 20 {
					t.Errorf("case %d: %q survives in %q (from %q)", index, secret, output, item.line)
				}
			}
		}
		if again, _ := RedactWithServerHosts(output, item.hosts); again != output {
			t.Errorf("case %d: redacting the output again changed it: %q -> %q", index, output, again)
		}
	}
	if leaks > 0 {
		t.Fatalf("%d secrets survived in %d generated cases", leaks, fixture.Count)
	}
	if got := hex.EncodeToString(digest.Sum(nil)); got != fixture.Digest {
		t.Fatalf("generated outputs digest = %s, fixture has %s (Web must match)", got, fixture.Digest)
	}
}
