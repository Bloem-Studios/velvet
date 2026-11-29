package featured

import (
	"regexp"
	"strings"
	"unicode"
)

// Eligibility: genre-type tags (positions, acts, themes and genres,
// settings and locations, people types) can be featured; appearance,
// production/technical and generic filler tags cannot, and stay in the A–Z
// list. A tag's StashDB category decides; a tag without one is eligible unless
// the fallback list below names it.

// Reason says why a family is or is not eligible.
type Reason string

const (
	ReasonCategory        Reason = "category"         // an eligible StashDB category
	ReasonNoCategory      Reason = "no_category"      // no category, not on the fallback list
	ReasonAppearance      Reason = "appearance"       // hair, body, ethnicity, clothing …
	ReasonProduction      Reason = "production"       // resolution, VR/POV format, studio …
	ReasonFiller          Reason = "filler"           // generic or miscellaneous
	ReasonPeopleGroup     Reason = "people_group"     // an unknown PEOPLE category
	ReasonFallbackExclude Reason = "fallback_exclude" // no category, on the fallback list
)

// Category name words, matched as whole folded words of the category name.
// Checked in this order: appearance, production, filler, then eligible.
var (
	appearanceWords = words("hair", "haircolor", "body", "bodytype", "breast", "breasts", "boobs", "tits", "butt", "ass",
		"pussy", "penis", "cock", "genitals", "eye", "eyes", "skin", "ethnicity", "ethnic", "race", "nationality",
		"tattoo", "tattoos", "piercing", "piercings", "pubic", "physical", "appearance", "features", "build", "height",
		"weight", "figure", "clothing", "clothes", "outfit", "attire", "accessories", "makeup", "nails", "parts")
	productionWords = words("production", "technical", "format", "formats", "resolution", "video", "recording",
		"camera", "quality", "lighting", "audio", "sound", "studio", "network", "release", "meta", "site", "source",
		"file", "vr", "pov")
	fillerWords   = words("misc", "miscellaneous", "other", "others", "general", "uncategorized", "generic")
	eligibleWords = words("position", "positions", "action", "actions", "act", "acts", "sex", "theme", "themes",
		"genre", "genres", "setting", "settings", "location", "locations", "place", "places", "scene", "role", "roles",
		"people", "relationship", "relationships", "fetish", "fetishes", "kink", "kinks", "age", "ages", "occupation",
		"character", "characters", "cast", "participants", "dynamic", "dynamics", "activity", "activities", "toys")
)

// FallbackExclusions are family keys (see FamilyKey) of tags that are not
// featured when no StashDB category says otherwise: appearance, production
// facts the scene page already shows (POV, 180°, resolutions), and filler.
// The token rules below catch the general patterns; this list holds the rest.
var FallbackExclusions = words(
	// Appearance.
	"blonde", "brunette", "redhead", "ginger", "caucasian", "white", "asian", "latina", "ebony", "petite", "curvy",
	"skinny", "tall", "short", "athletic", "bbw", "freckles",
	// Production and scene-page facts.
	"virtualreality", "fullhd", "4kavailable", "8kavailable", "pointofview",
	// Filler.
	"indoors", "allsex", "pussy", "sex", "hardcore", "porn", "video", "scene", "straight", "uncategorized",
)

// Token rules for tags without a category (whole folded words of the name).
var (
	// bodyParts and appearanceDescriptors: a name made only of descriptors and
	// ending in a body part is appearance ("Huge Tits", "Blue Eyes", "Brown
	// Hair", "Tits"); an act naming a body part is not ("Pussy Licking").
	bodyParts = words("tits", "titties", "boobs", "breasts", "nipples", "ass", "butt", "booty", "pussy", "labia",
		"cock", "dick", "penis", "hair", "eyes", "face", "legs", "skin", "body", "lips", "feet", "bush")
	appearanceDescriptors = words("big", "huge", "giant", "large", "small", "tiny", "medium", "natural", "fake",
		"real", "perky", "saggy", "round", "bubble", "thick", "hairy", "shaved", "trimmed", "hairless", "bald",
		"smooth", "long", "short", "curly", "wavy", "straight", "dark", "light", "pale", "tan", "tanned", "blue",
		"brown", "green", "hazel", "gray", "black", "blonde", "red", "auburn", "ginger", "white", "pink", "puffy",
		"pierced", "tattooed", "dyed", "colored", "pigtails")
	// markings anywhere in a name are appearance ("Tattooed", "Pierced Nipples").
	markings = words("tattoo", "tattoos", "tattooed", "piercing", "piercings", "pierced")
	// formatWords: a name made only of these and resolution-like tokens is a
	// production fact ("2160p", "4K", "VR 180", "60 FPS", "Point of View").
	formatWords = words("vr", "pov", "point", "of", "view", "3d", "2d", "sbs", "ou", "tb", "hd", "uhd", "hdr", "fps",
		"fisheye", "available", "virtual", "reality", "180", "190", "200", "220", "360", "stereo", "mono", "degree",
		"degrees", "full", "ultra", "resolution", "quality")
	number          = regexp.MustCompile(`^\d+$`)
	resolutionToken = regexp.MustCompile(`^(\d{3,4}p|\d{1,2}k|\d+fps|\d{3,4}x\d{3,4})$`)
)

// fallbackExcluded reports whether a tag without a category is appearance,
// production or filler by the fallback list or the token rules.
func fallbackExcluded(name string) (bool, Reason) {
	if FallbackExclusions[FamilyKey(name)] {
		return true, ReasonFallbackExclude
	}
	tokens := nameTokens(name)
	for _, token := range tokens {
		if markings[token] {
			return true, ReasonAppearance
		}
	}
	// A gender qualifier ("Blonde Hair (Female)") does not change whether the
	// rest is appearance; it is only ignored here, never for merging.
	for len(tokens) > 1 && (tokens[len(tokens)-1] == "female" || tokens[len(tokens)-1] == "male") {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) == 0 {
		return false, ReasonNoCategory
	}
	if bodyParts[tokens[len(tokens)-1]] {
		descriptive := true
		for _, token := range tokens[:len(tokens)-1] {
			if !appearanceDescriptors[token] {
				descriptive = false
				break
			}
		}
		if descriptive {
			return true, ReasonAppearance
		}
	}
	// A number alone ("69") is not a format; with a format word ("60 FPS") it is.
	format, formatWord := true, false
	for _, token := range tokens {
		switch {
		case formatWords[token] || resolutionToken.MatchString(token):
			formatWord = true
		case number.MatchString(token):
		default:
			format = false
		}
	}
	if format && formatWord {
		return true, ReasonProduction
	}
	return false, ReasonNoCategory
}

func words(values ...string) map[string]bool {
	result := make(map[string]bool, len(values))
	for _, value := range values {
		result[value] = true
	}
	return result
}

func categoryWords(name string) []string {
	return strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func anyWord(tokens []string, set map[string]bool) bool {
	joined := strings.Join(tokens, "")
	if set[joined] {
		return true
	}
	for _, token := range tokens {
		if set[token] {
			return true
		}
	}
	return false
}

// CategoryEligible decides a StashDB category. An unknown category follows its
// group: ACTION and SCENE are eligible, PEOPLE is not (it is mostly
// appearance; people types such as roles and ages are named above).
func CategoryEligible(category, group string) (bool, Reason) {
	tokens := categoryWords(category)
	switch {
	case anyWord(tokens, appearanceWords):
		return false, ReasonAppearance
	case anyWord(tokens, productionWords):
		return false, ReasonProduction
	case anyWord(tokens, fillerWords):
		return false, ReasonFiller
	case anyWord(tokens, eligibleWords):
		return true, ReasonCategory
	}
	if strings.EqualFold(strings.TrimSpace(group), "PEOPLE") {
		return false, ReasonPeopleGroup
	}
	return true, ReasonCategory
}

// TagEligible decides one tag: by its StashDB category when it has one,
// otherwise by the fallback list.
func TagEligible(tag Tag) (bool, Reason) {
	if strings.TrimSpace(tag.Category) != "" || strings.TrimSpace(tag.CategoryGroup) != "" {
		return CategoryEligible(tag.Category, tag.CategoryGroup)
	}
	if excluded, reason := fallbackExcluded(tag.Name); excluded {
		return false, reason
	}
	return true, ReasonNoCategory
}
