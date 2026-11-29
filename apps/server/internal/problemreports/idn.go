package problemreports

import "strings"

// Punycode (RFC 3492) for host labels, so a server named in Unicode is also
// recognised in its ASCII form and the reverse. The same codec,
// step for step, is Web's src/modules/diagnostics/idn.ts.

const (
	punyBase        = 36
	punyTMin        = 1
	punyTMax        = 26
	punySkew        = 38
	punyDamp        = 700
	punyInitialBias = 72
	punyInitialN    = 128
	punyMaxValue    = 1 << 30
)

func punyAdapt(delta, points int, first bool) int {
	if first {
		delta /= punyDamp
	} else {
		delta /= 2
	}
	delta += delta / points
	k := 0
	for delta > ((punyBase-punyTMin)*punyTMax)/2 {
		delta /= punyBase - punyTMin
		k += punyBase
	}
	return k + (punyBase-punyTMin+1)*delta/(delta+punySkew)
}

func punyThreshold(k, bias int) int {
	switch {
	case k <= bias:
		return punyTMin
	case k >= bias+punyTMax:
		return punyTMax
	default:
		return k - bias
	}
}

func punyDigit(digit int) byte {
	if digit < 26 {
		return byte('a' + digit)
	}
	return byte('0' + digit - 26)
}

// punycodeEncode encodes a label's code points (without the xn-- prefix).
func punycodeEncode(label string) (string, bool) {
	input := []rune(label)
	var output strings.Builder
	for _, character := range input {
		if character < 0x80 {
			output.WriteRune(character)
		}
	}
	basic := output.Len()
	handled := basic
	if basic > 0 {
		output.WriteByte('-')
	}
	n, delta, bias := punyInitialN, 0, punyInitialBias
	for handled < len(input) {
		next := punyMaxValue
		for _, character := range input {
			if int(character) >= n && int(character) < next {
				next = int(character)
			}
		}
		if (next - n) > (punyMaxValue-delta)/(handled+1) {
			return "", false
		}
		delta += (next - n) * (handled + 1)
		n = next
		for _, character := range input {
			if int(character) < n {
				delta++
				if delta >= punyMaxValue {
					return "", false
				}
			}
			if int(character) != n {
				continue
			}
			q := delta
			for k := punyBase; ; k += punyBase {
				t := punyThreshold(k, bias)
				if q < t {
					break
				}
				output.WriteByte(punyDigit(t + (q-t)%(punyBase-t)))
				q = (q - t) / (punyBase - t)
			}
			output.WriteByte(punyDigit(q))
			bias = punyAdapt(delta, handled+1, handled == basic)
			delta = 0
			handled++
		}
		delta++
		n++
	}
	return output.String(), true
}

// punycodeDecode decodes a label's punycode (without the xn-- prefix).
func punycodeDecode(encoded string) (string, bool) {
	var output []rune
	position := 0
	if last := strings.LastIndexByte(encoded, '-'); last >= 0 {
		for _, character := range encoded[:last] {
			if character >= 0x80 {
				return "", false
			}
			output = append(output, character)
		}
		position = last + 1
	}
	n, index, bias := punyInitialN, 0, punyInitialBias
	for position < len(encoded) {
		old, weight := index, 1
		for k := punyBase; ; k += punyBase {
			if position >= len(encoded) {
				return "", false
			}
			character := encoded[position]
			position++
			var digit int
			switch {
			case character >= '0' && character <= '9':
				digit = int(character-'0') + 26
			case character >= 'a' && character <= 'z':
				digit = int(character - 'a')
			case character >= 'A' && character <= 'Z':
				digit = int(character - 'A')
			default:
				return "", false
			}
			if digit > (punyMaxValue-index)/weight {
				return "", false
			}
			index += digit * weight
			t := punyThreshold(k, bias)
			if digit < t {
				break
			}
			if weight > punyMaxValue/(punyBase-t) {
				return "", false
			}
			weight *= punyBase - t
		}
		points := len(output) + 1
		bias = punyAdapt(index-old, points, old == 0)
		if index/points > punyMaxValue-n {
			return "", false
		}
		n += index / points
		index %= points
		if n > 0x10ffff || (n >= 0xd800 && n <= 0xdfff) {
			return "", false
		}
		output = append(output[:index], append([]rune{rune(n)}, output[index:]...)...)
		index++
	}
	return string(output), true
}

// hostForms are a host name's Unicode and ASCII (punycode) forms, both lower
// case, or just the one when they are the same; nil when a label does not
// convert.
func hostForms(name string) []string {
	labels := strings.Split(name, ".")
	ascii := make([]string, len(labels))
	unicode := make([]string, len(labels))
	for index, label := range labels {
		switch {
		case strings.HasPrefix(label, "xn--"):
			decoded, ok := punycodeDecode(label[4:])
			if !ok {
				return nil
			}
			ascii[index], unicode[index] = label, decoded
		case isASCII(label):
			ascii[index], unicode[index] = label, label
		default:
			encoded, ok := punycodeEncode(label)
			if !ok {
				return nil
			}
			ascii[index], unicode[index] = "xn--"+encoded, label
		}
	}
	first, second := strings.Join(unicode, "."), strings.Join(ascii, ".")
	if first == second {
		return []string{first}
	}
	return []string{first, second}
}

func isASCII(text string) bool {
	for index := 0; index < len(text); index++ {
		if text[index] >= 0x80 {
			return false
		}
	}
	return true
}
