package filenameparser

import (
	"path/filepath"
	"strings"
	"unicode"
)

// vrWord is one filename word that names a VR projection, stereo packing, eye
// order, or capture lens. vrWords is the single table of these words: the
// release parser reads it to classify technical tokens, and DetectVR reads it
// to find VR evidence for the scanner.
type vrWord struct {
	// kind is the parser token kind: projection, stereo, eye_order, or lens.
	kind string
	// value is the parser's value for the token.
	value string
	// projection is the presentation projection the word implies, if any,
	// and fov its field of view in degrees.
	projection string
	fov        float64
	// stereo is the packing the word implies, if any.
	stereo string
	// explicit words prove VR on their own; a stereo word does not, because
	// flat 3D films are packed side by side too.
	explicit bool
}

var vrWords = map[string]vrWord{
	"vr180":  {kind: "projection", value: "equirectangular_180", projection: "equirectangular_180", fov: 180, explicit: true},
	"erp180": {kind: "projection", value: "equirectangular_180", projection: "equirectangular_180", fov: 180, explicit: true},
	"vr360":  {kind: "projection", value: "equirectangular_360", projection: "equirectangular_360", fov: 360, explicit: true},
	"erp360": {kind: "projection", value: "equirectangular_360", projection: "equirectangular_360", fov: 360, explicit: true},
	"fisheye180": {kind: "projection", value: "fisheye_180", projection: "fisheye_180", fov: 180,
		explicit: true},
	"fisheye200": {kind: "projection", value: "fisheye_200", projection: "fisheye_200", fov: 200,
		explicit: true},
	// A cubemap word is parsed, but only probed spherical metadata makes a
	// presentation a cubemap.
	"cubemap": {kind: "projection", value: "cubemap_360"},

	"sbs":          {kind: "stereo", value: "side_by_side", stereo: "side_by_side"},
	"hsbs":         {kind: "stereo", value: "side_by_side", stereo: "side_by_side"},
	"fsbs":         {kind: "stereo", value: "side_by_side", stereo: "side_by_side"},
	"side-by-side": {kind: "stereo", value: "side_by_side", stereo: "side_by_side"},
	"lr":           {kind: "stereo", value: "side_by_side", stereo: "side_by_side"},
	"3dh":          {kind: "stereo", value: "side_by_side", stereo: "side_by_side"},
	"tb":           {kind: "stereo", value: "top_bottom", stereo: "top_bottom"},
	"htb":          {kind: "stereo", value: "top_bottom", stereo: "top_bottom"},
	"hou":          {kind: "stereo", value: "top_bottom", stereo: "top_bottom"},
	"ftb":          {kind: "stereo", value: "top_bottom", stereo: "top_bottom"},
	"ou":           {kind: "stereo", value: "top_bottom", stereo: "top_bottom"},
	"over-under":   {kind: "stereo", value: "top_bottom", stereo: "top_bottom"},
	"top-bottom":   {kind: "stereo", value: "top_bottom", stereo: "top_bottom"},
	"3dv":          {kind: "stereo", value: "top_bottom", stereo: "top_bottom"},
	"mono":         {kind: "stereo", value: "mono", stereo: "mono"},

	// RL is a right-eye-first side-by-side frame.
	"rl":          {kind: "eye_order", value: "right_first", stereo: "side_by_side"},
	"right-first": {kind: "eye_order", value: "right_first"},
	"rightfirst":  {kind: "eye_order", value: "right_first"},
	"left-first":  {kind: "eye_order", value: "left_first"},
	"leftfirst":   {kind: "eye_order", value: "left_first"},

	// Capture lenses record fisheye footage. The lens is kept as the
	// presentation's lens profile.
	"mkx200":     {kind: "lens", value: "MKX200", projection: "fisheye_200", fov: 200, explicit: true},
	"mkx220":     {kind: "lens", value: "MKX220", projection: "fisheye_220", fov: 220, explicit: true},
	"vrca220":    {kind: "lens", value: "VRCA220", projection: "fisheye_220", fov: 220, explicit: true},
	"rf52":       {kind: "lens", value: "RF52", projection: "fisheye_190", fov: 190, explicit: true},
	"fisheye190": {kind: "lens", value: "FISHEYE190", projection: "fisheye_190", fov: 190, explicit: true},
}

// classifyVRWord returns the parser token kind and value of a VR word.
func classifyVRWord(value string) (string, string) {
	if word, ok := vrWords[value]; ok {
		return word.kind, word.value
	}
	return "", ""
}

// VRHint is the VR evidence in one filename.
type VRHint struct {
	// Projection is the projection the name states, or "" when it states
	// none. HorizontalFOV and VerticalFOV are its field of view.
	Projection    string
	HorizontalFOV float64
	VerticalFOV   float64
	// StereoLayout is the packing a stereo word states (side_by_side,
	// top_bottom, or mono), or "".
	StereoLayout string
	// EyeOrder is right_first or left_first when the name states it.
	EyeOrder string
	// LensProfile is the capture lens a lens word names, such as MKX200.
	LensProfile string
	// Degrees is 180 or 360 when the name carries a field-of-view number
	// anywhere. A bare number is only a hint: it never makes a file VR and
	// never changes the layout of a 2:1 frame; only Explicit evidence does.
	Degrees int
	// Explicit is true when the name alone proves VR: a projection or lens
	// word, or a 180/360 number next to a stereo word or after "oculus".
	Explicit bool
}

// DetectVR reads the VR evidence in a path's file name. Only the base name
// counts: a folder called "VR" or "oculus_180" says nothing about one file.
// Words match whole tokens, never substrings, so vr1800, vr1800p and vr3600
// are not VR. A bare 180 or 360 (a year, 1800, a title such as "360 Degrees")
// is never explicit; it becomes explicit only next to a stereo word
// ("_LR_180", "180_LR", "7k_180_LR", "180x180_3dh", "180_side-by-side") or
// after "oculus".
func DetectVR(relativePath string) VRHint {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(relativePath, "\\", "/")))
	base = strings.TrimSuffix(base, filepath.Ext(base))
	tokens := vrTokens(base)
	var hint VRHint
	setProjection := func(projection string, fov float64) {
		hint.Projection = projection
		hint.HorizontalFOV, hint.VerticalFOV = fov, 180
		if strings.HasPrefix(projection, "fisheye") {
			hint.VerticalFOV = fov
		}
		hint.Explicit = true
	}
	isStereo := func(index int) bool {
		if index < 0 || index >= len(tokens) {
			return false
		}
		// "mono" packs no pair of eyes, so it is no VR marker: "scene_mono_360"
		// is a title, not mono 360.
		word, ok := lookupVRWord(tokens[index])
		return ok && word.stereo != "" && word.stereo != "mono"
	}
	// nextToStereo reports whether the run of degree tokens holding index
	// ("180_180x180") borders a two-eye stereo word on either side.
	nextToStereo := func(index int) bool {
		first, last := index, index
		for first > 0 && degreeToken(tokens[first-1]) != 0 {
			first--
		}
		for last+1 < len(tokens) && degreeToken(tokens[last+1]) != 0 {
			last++
		}
		return isStereo(first-1) || isStereo(last+1)
	}
	lensFound := false
	for index, token := range tokens {
		if word, ok := lookupVRWord(token); ok {
			if word.stereo != "" && hint.StereoLayout == "" {
				hint.StereoLayout = word.stereo
			}
			if word.kind == "eye_order" && hint.EyeOrder == "" {
				hint.EyeOrder = word.value
			}
			// A lens is the most specific statement: it decides the
			// projection even when an equirectangular word also appears.
			if word.kind == "lens" && !lensFound {
				lensFound = true
				hint.LensProfile = word.value
				setProjection(word.projection, word.fov)
			} else if word.explicit && hint.Projection == "" {
				setProjection(word.projection, word.fov)
			}
			continue
		}
		degrees := degreeToken(token)
		if degrees == 0 {
			continue
		}
		if hint.Degrees == 0 {
			hint.Degrees = degrees
		}
		adjacent := nextToStereo(index) || (degrees == 180 && index > 0 && tokens[index-1] == "oculus")
		if adjacent && hint.Projection == "" {
			hint.Degrees = degrees
			if degrees == 180 {
				setProjection("equirectangular_180", 180)
			} else {
				setProjection("equirectangular_360", 360)
			}
		}
	}
	if hint.Projection == "equirectangular_180" && hint.Degrees == 0 {
		hint.Degrees = 180
	} else if hint.Projection == "equirectangular_360" && hint.Degrees == 0 {
		hint.Degrees = 360
	}
	return hint
}

// vrTokens splits a lower-case base name into words. Separators are
// anything but letters and digits; a hyphenated chunk that is itself a VR
// word ("side-by-side", "over-under", "right-first") stays one word, also
// inside a longer chunk ("clip-360-over-under"); other hyphens split words.
func vrTokens(base string) []string {
	chunks := strings.FieldsFunc(base, func(r rune) bool {
		return r != '-' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	tokens := make([]string, 0, len(chunks))
	for _, chunk := range chunks {
		chunk = strings.Trim(chunk, "-")
		if chunk == "" {
			continue
		}
		if !strings.Contains(chunk, "-") {
			tokens = append(tokens, chunk)
			continue
		}
		parts := strings.FieldsFunc(chunk, func(r rune) bool { return r == '-' })
		for index := 0; index < len(parts); index++ {
			// Keep the longest hyphenated VR word starting here
			// ("side-by-side" before "side-by").
			joined := ""
			for end := min(len(parts), index+3); end > index+1; end-- {
				if candidate := strings.Join(parts[index:end], "-"); vrWords[candidate].kind != "" {
					joined, index = candidate, end-1
					break
				}
			}
			if joined == "" {
				joined = parts[index]
			}
			tokens = append(tokens, joined)
		}
	}
	return tokens
}

// lookupVRWord finds a whole-token VR word. The vr180 and vr360 markers also
// match as the end of a studio-prefixed token ("baduckvr180") when a letter
// comes before them; "vr1800", "vr1800p" and "vr3600" never match.
func lookupVRWord(token string) (vrWord, bool) {
	if word, ok := vrWords[token]; ok {
		return word, true
	}
	for _, marker := range []string{"vr180", "vr360"} {
		if len(token) > len(marker) && strings.HasSuffix(token, marker) {
			if previous := rune(token[len(token)-len(marker)-1]); unicode.IsLetter(previous) {
				return vrWords[marker], true
			}
		}
	}
	return vrWord{}, false
}

// degreeToken returns 180 or 360 for a field-of-view token: the number
// itself or a 180x180 / 360x180 angle pair. Anything else, 1800 and years
// included, is 0.
func degreeToken(token string) int {
	switch token {
	case "180", "180x180":
		return 180
	case "360", "360x180":
		return 360
	}
	return 0
}
