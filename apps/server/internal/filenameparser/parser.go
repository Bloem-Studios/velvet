package filenameparser

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Version 2.1.0 adds the 3dh, 3dv, MKX220, VRCA220, RF52 and FISHEYE190 VR words.
const Version = "2.1.0"

const (
	maximumInputRunes  = 4096
	maximumTitleRunes  = 500
	maximumTokens      = 256
	maximumReleaseYear = 2035
)

type Input struct {
	RelativePath string
	DurationMS   int64
	Width        int64
	Height       int64
	// Now is retained for source compatibility and deliberately ignored. Year
	// recognition is fixed to the parser version so identical bytes parse alike.
	Now time.Time
}

type Result struct {
	ParserVersion  string
	ProfileID      string
	ProfileVersion string
	Convention     string
	Title          string
	SeriesTitle    string
	Date           string
	Year           int
	Studio         string
	Performers     []string
	Tags           []string
	Season         int
	Episode        int
	EpisodeEnd     int
	EpisodeTitle   string
	EpisodeScheme  string
	Part           int
	Disc           int
	Edition        string
	ReleaseGroup   string
	ReleaseFlags   []string
	ContentHints   []string
	ExternalIDs    []ExternalID
	Checksums      []string
	ExcerptHint    bool
	Truncated      bool
	Confidence     float64
	Technical      Technical
	Tokens         []Token
	Ambiguities    []Ambiguity
}

type ExternalID struct {
	Namespace string
	Value     string
}

type Technical struct {
	Resolution      string
	Width           int64
	Height          int64
	FrameRate       float64
	Source          string
	VideoCodec      string
	VideoProfile    string
	AudioCodec      string
	AudioChannels   string
	AudioFeatures   []string
	HDRFormats      []string
	BitDepth        int
	Languages       []string
	Services        []string
	SubtitleFormats []string
	SubtitleFlags   []string
	Projection      string
	StereoLayout    string
	ThreeD          bool
	EyeOrder        string
	LensProfile     string
	DurationHintMS  int64
}

type Token struct {
	Raw            string
	Normalized     string
	Kind           string
	Consumed       bool
	Confidence     float64
	AmbiguityCodes []string
}

type Ambiguity struct {
	Code   string
	Values []string
}

var durationToken = regexp.MustCompile(`(?i)^(\d{1,4})(s|sec|secs|second|seconds|m|min|mins|minute|minutes)$`)
var (
	channelsToken = regexp.MustCompile(`^(?:1\.0|2\.0|2\.1|5\.1|6\.1|7\.1)$`)
	bitDepthToken = regexp.MustCompile(`^(8|10|12)[- ]?bit$`)
	releaseGroup  = regexp.MustCompile(`-([A-Za-z0-9][A-Za-z0-9_]{1,31})$`)
	episodeToken  = regexp.MustCompile(`(?i)^s(\d{1,2})e(\d{1,3})(?:-?e(\d{1,3}))?$`)
	languageToken = regexp.MustCompile(`^[a-z]{2,3}(?:-[a-z]{2})?$`)
	ddpToken      = regexp.MustCompile(`^ddp(1\.0|2\.0|2\.1|5\.1|7\.1)?$`)
	dimensions    = regexp.MustCompile(`^(\d{3,5})x(\d{3,5})$`)
	frameRate     = regexp.MustCompile(`^(\d{2,3}(?:\.\d{1,3})?)fps$`)
	partToken     = regexp.MustCompile(`^(?:part|pt)(\d{1,3})$`)
	discToken     = regexp.MustCompile(`^(?:disc|disk|cd)(\d{1,3})$`)
	externalID    = regexp.MustCompile(`^(tmdb|imdb|tvdb|stashdb)[-_:]([a-z0-9-]{1,191})$`)
	dateSeparated = regexp.MustCompile(`\b(\d{4})[._](\d{2})[._](\d{2})\b`)
	dateCompact   = regexp.MustCompile(`^(\d{4})(\d{2})(\d{2})$`)
	absoluteAnime = regexp.MustCompile(`^\[([^\[\]]{1,80})\]\s+(.+?)\s+-\s+(\d{1,4})(?:\s+-\s+(.+?))?\s+\(([^()]*)\)\s+\[([A-Fa-f0-9]{8,64})\]$`)
	checksumToken = regexp.MustCompile(`^[a-f0-9]{8,64}$`)
	dottedH26x    = regexp.MustCompile(`(?i)h\.26([45])`)
)

// Profile is a deterministic, versioned filename grammar. Profiles are immutable
// parser dependencies; installable extensions publish equivalent evidence through
// the assisted-proposal boundary rather than mutating this registry at runtime.
type Profile interface {
	ID() string
	Version() string
	Parse(Input) (Result, bool)
}

type Parser struct {
	profiles []Profile
}

type absoluteEpisodeProfile struct{}

func (absoluteEpisodeProfile) ID() string      { return "absolute-episode" }
func (absoluteEpisodeProfile) Version() string { return "1.0.0" }
func (absoluteEpisodeProfile) Parse(input Input) (Result, bool) {
	return parseAbsoluteEpisode(input.RelativePath)
}

type delimitedProfile struct{}

func (delimitedProfile) ID() string      { return "delimited-scene" }
func (delimitedProfile) Version() string { return "1.0.0" }
func (delimitedProfile) Parse(input Input) (Result, bool) {
	return parseDelimited(input.RelativePath)
}

func New(profiles ...Profile) Parser {
	configured := append([]Profile(nil), profiles...)
	configured = append(configured, absoluteEpisodeProfile{}, delimitedProfile{})
	return Parser{profiles: configured}
}

var defaultParser = New()

func Parse(input Input) Result {
	return defaultParser.Parse(input)
}

func (parser Parser) Parse(input Input) Result {
	stem := strings.TrimSpace(strings.TrimSuffix(filepath.Base(input.RelativePath), filepath.Ext(input.RelativePath)))
	stem, truncated := truncate(stem, maximumInputRunes)
	input.RelativePath = stem
	for _, profile := range parser.profiles {
		parsed, ok := profile.Parse(input)
		if !ok {
			continue
		}
		parsed.ParserVersion = Version
		parsed.ProfileID = profile.ID()
		parsed.ProfileVersion = profile.Version()
		parsed.Truncated = parsed.Truncated || truncated
		return finalizeResult(parsed)
	}
	stem, group := extractReleaseGroup(stem)
	words := expandCompoundTechnical(splitReleaseWords(stem))
	if len(words) > maximumTokens {
		words = words[:maximumTokens]
		truncated = true
	}
	result := Result{ParserVersion: Version, ProfileID: "general-release", ProfileVersion: "1.0.0",
		Convention: "plain", Confidence: 0.6, Truncated: truncated}
	result.ReleaseGroup = group
	titleWords := make([]string, 0, len(words))
	episodeTitleWords := make([]string, 0, len(words))
	metadataBoundary := false
	episodeSeen := false
	for index, word := range words {
		normalized := strings.ToLower(strings.TrimSpace(word))
		token := Token{Raw: word, Normalized: normalized, Kind: "title", Confidence: 0.9}
		kind, value := classifyTechnical(normalized)
		if kind == "year" {
			year, _ := strconv.Atoi(value)
			if year > maximumReleaseYear || (!hasTechnicalAfter(words, index) && !isTerminalReleaseYear(stem, words, index)) {
				kind = ""
			}
		}
		if kind == "language" && !metadataBoundary {
			kind = ""
		}
		if kind == "edition" && !metadataBoundary {
			kind = ""
		}
		if kind == "checksum" && !metadataBoundary {
			kind = ""
		}
		if index == 0 && kind != "episode" && kind != "date" {
			kind = ""
		}
		if kind == "" {
			if !metadataBoundary {
				if episodeSeen {
					episodeTitleWords = append(episodeTitleWords, word)
				} else {
					titleWords = append(titleWords, word)
				}
			}
		} else {
			if kind == "episode" {
				episodeSeen = true
			} else if kind == "date" && index == 0 {
				// Date-first media naming uses the following words as the title.
			} else {
				metadataBoundary = true
			}
			token.Kind, token.Consumed = kind, true
			token.Confidence = 0.98
			applyTechnical(&result, kind, value)
		}
		if !token.Consumed && !metadataBoundary {
			token.Kind = "title"
		}
		result.Tokens = append(result.Tokens, token)
	}
	result.Title = cleanTitle(strings.Join(titleWords, " "))
	if episodeSeen {
		result.SeriesTitle = result.Title
		result.EpisodeTitle = cleanTitle(strings.Join(episodeTitleWords, " "))
		if result.EpisodeTitle != "" {
			result.Title = result.EpisodeTitle
		}
	}
	if result.Title == "" {
		result.Title = cleanTitle(stem)
	}
	result.Title, result.Truncated = truncateWithState(result.Title, maximumTitleRunes, result.Truncated)
	if metadataBoundary || result.ReleaseGroup != "" {
		result.Convention = "release"
		result.Confidence = 0.95
	}
	if len(result.Ambiguities) > 0 && result.Confidence > 0.6 {
		result.Confidence = 0.6
	}
	annotateTokenAmbiguities(&result)
	result.ExcerptHint = result.ExcerptHint || result.Technical.DurationHintMS > 0 && input.DurationMS > 0 &&
		abs(input.DurationMS-result.Technical.DurationHintMS) <= 2_000 && input.DurationMS < 5*60*1000
	return finalizeResult(result)
}

func finalizeResult(result Result) Result {
	result.Title, result.Truncated = truncateWithState(result.Title, maximumTitleRunes, result.Truncated)
	if len(result.Tokens) > maximumTokens {
		result.Tokens = result.Tokens[:maximumTokens]
		result.Truncated = true
	}
	return result
}

func truncate(value string, maximum int) (string, bool) {
	runes := []rune(value)
	if len(runes) <= maximum {
		return value, false
	}
	return string(runes[:maximum]), true
}

func truncateWithState(value string, maximum int, already bool) (string, bool) {
	bounded, truncated := truncate(value, maximum)
	return bounded, already || truncated
}

func parseAbsoluteEpisode(stem string) (Result, bool) {
	match := absoluteAnime.FindStringSubmatch(stem)
	if len(match) != 7 {
		return Result{}, false
	}
	episode, err := strconv.Atoi(match[3])
	if err != nil || episode < 1 {
		return Result{}, false
	}
	result := Result{Title: cleanTitle(match[2]), SeriesTitle: cleanTitle(match[2]), Episode: episode,
		EpisodeTitle: cleanTitle(match[4]), EpisodeScheme: "absolute", ReleaseGroup: cleanTitle(match[1]),
		Checksums: []string{strings.ToUpper(match[6])}, Convention: "absolute_episode", Confidence: 0.97}
	appendEvidenceToken(&result, match[1], "release_group", true, 0.99)
	appendEvidenceToken(&result, match[2], "series_title", true, 0.99)
	appendEvidenceToken(&result, match[3], "episode", true, 0.99)
	if match[4] != "" {
		appendEvidenceToken(&result, match[4], "episode_title", true, 0.98)
	}
	appendEvidenceToken(&result, match[6], "checksum", true, 0.99)
	if result.EpisodeTitle != "" {
		result.Title = result.EpisodeTitle
	}
	for _, word := range expandCompoundTechnical(splitReleaseWords(match[5])) {
		if len(result.Tokens) >= maximumTokens {
			result.Truncated = true
			break
		}
		kind, value := classifyTechnical(strings.ToLower(word))
		if kind == "" {
			continue
		}
		applyTechnical(&result, kind, value)
		appendEvidenceToken(&result, word, kind, true, 0.98)
	}
	return result, result.Title != ""
}

func appendEvidenceToken(result *Result, raw, kind string, consumed bool, confidence float64) {
	if len(result.Tokens) >= maximumTokens {
		result.Truncated = true
		return
	}
	result.Tokens = append(result.Tokens, Token{Raw: raw, Normalized: strings.ToLower(strings.TrimSpace(raw)),
		Kind: kind, Consumed: consumed, Confidence: confidence})
}

func expandCompoundTechnical(words []string) []string {
	result := make([]string, 0, len(words))
	for _, word := range words {
		if kind, _ := classifyTechnical(strings.ToLower(word)); kind != "" || !strings.Contains(word, "-") {
			result = append(result, word)
			continue
		}
		parts := strings.Split(word, "-")
		allTechnical := len(parts) > 1
		for _, part := range parts {
			if kind, _ := classifyTechnical(strings.ToLower(part)); kind == "" {
				allTechnical = false
				break
			}
		}
		if allTechnical {
			result = append(result, parts...)
		} else {
			result = append(result, word)
		}
	}
	return result
}

func extractReleaseGroup(stem string) (string, string) {
	match := releaseGroup.FindStringSubmatch(stem)
	if len(match) != 2 {
		return stem, ""
	}
	prefix := strings.TrimSuffix(stem, match[0])
	words := expandCompoundTechnical(splitReleaseWords(prefix))
	for _, word := range words {
		kind, _ := classifyTechnical(strings.ToLower(word))
		if kind != "" && kind != "year" {
			return prefix, match[1]
		}
	}
	return stem, ""
}

func hasTechnicalAfter(words []string, index int) bool {
	for next := index + 1; next < len(words); next++ {
		kind, _ := classifyTechnical(strings.ToLower(words[next]))
		if kind != "" && kind != "year" {
			return true
		}
	}
	return false
}

func isTerminalReleaseYear(stem string, words []string, index int) bool {
	if index <= 0 || index != len(words)-1 {
		return false
	}
	previous := strings.ToLower(words[index-1])
	switch previous {
	case "of", "in", "from", "since", "before", "after":
		return false
	}
	year := words[index]
	if strings.HasSuffix(strings.TrimSpace(stem), "("+year+")") {
		return true
	}
	return len(words) >= 2
}

func classifyTechnical(value string) (string, string) {
	if parsed := parseDate(value); parsed != "" {
		return "date", parsed
	}
	if checksumToken.MatchString(value) {
		return "checksum", strings.ToUpper(value)
	}
	if match := externalID.FindStringSubmatch(value); len(match) == 3 {
		return "external_id", match[1] + ":" + match[2]
	}
	if match := partToken.FindStringSubmatch(value); len(match) == 2 {
		return "part", match[1]
	}
	if match := discToken.FindStringSubmatch(value); len(match) == 2 {
		return "disc", match[1]
	}
	if match := dimensions.FindStringSubmatch(value); len(match) == 3 {
		return "dimensions", match[1] + ":" + match[2]
	}
	if match := frameRate.FindStringSubmatch(value); len(match) == 2 {
		return "frame_rate", match[1]
	}
	if match := episodeToken.FindStringSubmatch(value); len(match) >= 3 {
		return "episode", strings.Join(match[1:], ":")
	}
	if parsed := resolution(value); parsed != "" {
		return "resolution", parsed
	}
	if parsed := parseYear(value); parsed != "" {
		return "year", parsed
	}
	if parsed := parseDuration(value); parsed > 0 {
		return "duration", strconv.FormatInt(parsed, 10)
	}
	if source, ok := map[string]string{
		"bluray": "BluRay", "blu-ray": "BluRay", "bdrip": "BluRay Rip", "brrip": "BluRay Rip",
		"web-dl": "WEB-DL", "webdl": "WEB-DL", "webrip": "WEBRip", "hdtv": "HDTV",
		"dvdrip": "DVD Rip", "remux": "Remux",
	}[value]; ok {
		return "source", source
	}
	if codec, ok := map[string]string{
		"x264": "H.264", "h264": "H.264", "avc": "H.264", "x265": "HEVC", "h265": "HEVC",
		"hevc": "HEVC", "av1": "AV1", "vp9": "VP9", "xvid": "Xvid", "prores": "ProRes",
	}[value]; ok {
		return "video_codec", codec
	}
	if profile, ok := map[string]string{
		"main10": "Main 10", "main-10": "Main 10", "high10": "High 10", "high-10": "High 10",
		"high": "High", "main": "Main",
	}[value]; ok {
		return "video_profile", profile
	}
	if codec, ok := map[string]string{
		"aac": "AAC", "ac3": "AC-3", "eac3": "E-AC-3", "ddp": "E-AC-3", "truehd": "TrueHD",
		"dts": "DTS", "dts-hd": "DTS-HD", "flac": "FLAC", "opus": "Opus", "mp3": "MP3",
	}[value]; ok {
		return "audio_codec", codec
	}
	if match := ddpToken.FindStringSubmatch(value); len(match) == 2 {
		return "audio_compound", "E-AC-3:" + match[1]
	}
	if hdr, ok := map[string]string{
		"dv": "Dolby Vision", "dovi": "Dolby Vision", "dolbyvision": "Dolby Vision",
		"hdr": "HDR", "hdr10": "HDR10", "hdr10+": "HDR10+", "hlg": "HLG",
	}[value]; ok {
		return "hdr", hdr
	}
	if channelsToken.MatchString(value) {
		return "audio_channels", value
	}
	if match := bitDepthToken.FindStringSubmatch(value); len(match) == 2 {
		return "bit_depth", match[1]
	}
	if value == "atmos" {
		return "audio_feature", "Dolby Atmos"
	}
	if format, ok := map[string]string{
		"srt": "SRT", "subrip": "SRT", "ass": "ASS", "ssa": "SSA", "vtt": "WebVTT", "webvtt": "WebVTT",
		"pgs": "PGS", "vobsub": "VobSub",
	}[value]; ok {
		return "subtitle_format", format
	}
	if flag, ok := map[string]string{
		"forced": "forced", "sdh": "sdh", "cc": "closed_caption", "subbed": "subbed", "dubbed": "dubbed",
	}[value]; ok {
		return "subtitle_flag", flag
	}
	if service, ok := map[string]string{
		"nf": "Netflix", "netflix": "Netflix", "amzn": "Amazon", "amazon": "Amazon",
		"dsnp": "Disney+", "hmax": "Max", "atvp": "Apple TV+", "hulu": "Hulu",
		"pcok": "Peacock", "pmtp": "Paramount+",
	}[value]; ok {
		return "service", service
	}
	if flag, ok := map[string]string{
		"proper": "Proper", "repack": "Repack", "rerip": "Rerip", "internal": "Internal",
		"limited": "Limited",
	}[value]; ok {
		return "release_flag", flag
	}
	if hint, ok := map[string]string{
		"sample": "sample", "trailer": "trailer", "teaser": "teaser", "preview": "preview", "clip": "clip",
	}[value]; ok {
		return "content_hint", hint
	}
	if value == "multi" || value == "multilang" {
		return "language", "multi"
	}
	if value == "dual" || value == "dual-audio" {
		return "language", "dual"
	}
	// Projection, stereo, eye-order and lens words come from the one VR word
	// table that DetectVR also reads.
	if kind, word := classifyVRWord(value); kind != "" {
		return kind, word
	}
	if value == "3d" || value == "stereoscopic" {
		return "three_d", "true"
	}
	if edition, ok := map[string]string{
		"extended": "Extended", "uncut": "Uncut", "remastered": "Remastered",
		"theatrical": "Theatrical", "directors": "Director's", "director's": "Director's",
		"final": "Final", "cut": "Cut", "criterion": "Criterion",
	}[value]; ok {
		return "edition", edition
	}
	if languageToken.MatchString(value) && isKnownLanguage(value) {
		return "language", normalizeLanguage(value)
	}
	return "", ""
}

func applyTechnical(result *Result, kind, value string) {
	switch kind {
	case "resolution":
		if result.Technical.Resolution != "" && result.Technical.Resolution != value &&
			resolutionRank(result.Technical.Resolution) != resolutionRank(value) {
			addAmbiguity(result, "multiple_resolutions", result.Technical.Resolution, value)
		}
		if result.Technical.Resolution == "" || resolutionRank(value) > resolutionRank(result.Technical.Resolution) ||
			(resolutionRank(value) == resolutionRank(result.Technical.Resolution) && strings.HasSuffix(value, "p") &&
				!strings.HasSuffix(result.Technical.Resolution, "p")) {
			result.Technical.Resolution = value
		}
	case "year":
		parsed, _ := strconv.Atoi(value)
		if result.Year != 0 && result.Year != parsed {
			addAmbiguity(result, "multiple_years", strconv.Itoa(result.Year), value)
			result.Year = 0
		} else if !hasAmbiguity(*result, "multiple_years") {
			result.Year = parsed
		} else {
			addAmbiguity(result, "multiple_years", value)
		}
	case "duration":
		result.Technical.DurationHintMS, _ = strconv.ParseInt(value, 10, 64)
	case "source":
		if result.Technical.Source == "" {
			result.Technical.Source = value
		} else if !strings.Contains(result.Technical.Source, value) {
			result.Technical.Source += " " + value
		}
	case "video_codec":
		if result.Technical.VideoCodec != "" && result.Technical.VideoCodec != value {
			addAmbiguity(result, "multiple_video_codecs", result.Technical.VideoCodec, value)
		}
		result.Technical.VideoCodec = value
	case "video_profile":
		result.Technical.VideoProfile = value
	case "audio_codec":
		result.Technical.AudioCodec = value
	case "audio_channels":
		result.Technical.AudioChannels = value
	case "hdr":
		result.Technical.HDRFormats = appendUnique(result.Technical.HDRFormats, value)
	case "bit_depth":
		result.Technical.BitDepth, _ = strconv.Atoi(value)
	case "episode":
		parts := strings.Split(value, ":")
		if len(parts) >= 2 {
			result.Season, _ = strconv.Atoi(parts[0])
			result.Episode, _ = strconv.Atoi(parts[1])
		}
		if len(parts) >= 3 && parts[2] != "" {
			result.EpisodeEnd, _ = strconv.Atoi(parts[2])
		}
	case "audio_compound":
		parts := strings.SplitN(value, ":", 2)
		result.Technical.AudioCodec = parts[0]
		if len(parts) == 2 && parts[1] != "" {
			result.Technical.AudioChannels = parts[1]
		}
	case "language":
		result.Technical.Languages = appendUnique(result.Technical.Languages, value)
	case "audio_feature":
		result.Technical.AudioFeatures = appendUnique(result.Technical.AudioFeatures, value)
	case "service":
		result.Technical.Services = appendUnique(result.Technical.Services, value)
	case "subtitle_format":
		result.Technical.SubtitleFormats = appendUnique(result.Technical.SubtitleFormats, value)
	case "subtitle_flag":
		result.Technical.SubtitleFlags = appendUnique(result.Technical.SubtitleFlags, value)
	case "release_flag":
		result.ReleaseFlags = appendUnique(result.ReleaseFlags, value)
	case "content_hint":
		result.ContentHints = appendUnique(result.ContentHints, value)
		result.ExcerptHint = true
	case "dimensions":
		parts := strings.SplitN(value, ":", 2)
		result.Technical.Width, _ = strconv.ParseInt(parts[0], 10, 64)
		result.Technical.Height, _ = strconv.ParseInt(parts[1], 10, 64)
	case "frame_rate":
		result.Technical.FrameRate, _ = strconv.ParseFloat(value, 64)
	case "projection":
		result.Technical.Projection = value
	case "stereo":
		result.Technical.StereoLayout = value
		if value != "mono" {
			result.Technical.ThreeD = true
		}
	case "three_d":
		result.Technical.ThreeD = true
	case "eye_order":
		result.Technical.EyeOrder = value
	case "lens":
		result.Technical.LensProfile = value
	case "edition":
		if result.Edition == "" {
			result.Edition = value
		} else {
			result.Edition += " " + value
		}
	case "part":
		result.Part, _ = strconv.Atoi(value)
	case "disc":
		result.Disc, _ = strconv.Atoi(value)
	case "external_id":
		parts := strings.SplitN(value, ":", 2)
		result.ExternalIDs = append(result.ExternalIDs, ExternalID{Namespace: parts[0], Value: parts[1]})
	case "checksum":
		result.Checksums = appendUnique(result.Checksums, value)
	case "date":
		result.Date = value
		result.Year, _ = strconv.Atoi(value[:4])
	}
}

func resolutionRank(value string) int {
	if strings.HasSuffix(value, "p") {
		number, _ := strconv.Atoi(strings.TrimSuffix(value, "p"))
		return number
	}
	switch value {
	case "8K":
		return 4320
	case "4K", "UHD":
		return 2160
	case "2K":
		return 1440
	case "FHD":
		return 1080
	case "HD":
		return 720
	case "SD":
		return 480
	default:
		return 0
	}
}

func addAmbiguity(result *Result, code string, values ...string) {
	for index := range result.Ambiguities {
		if result.Ambiguities[index].Code != code {
			continue
		}
		for _, value := range values {
			result.Ambiguities[index].Values = appendUnique(result.Ambiguities[index].Values, value)
		}
		return
	}
	unique := []string{}
	for _, value := range values {
		unique = appendUnique(unique, value)
	}
	result.Ambiguities = append(result.Ambiguities, Ambiguity{Code: code, Values: unique})
}

func annotateTokenAmbiguities(result *Result) {
	for _, ambiguity := range result.Ambiguities {
		kind := ""
		switch ambiguity.Code {
		case "multiple_years":
			kind = "year"
		case "multiple_resolutions":
			kind = "resolution"
		case "multiple_video_codecs":
			kind = "video_codec"
		}
		if kind == "" {
			continue
		}
		for index := range result.Tokens {
			if result.Tokens[index].Kind != kind {
				continue
			}
			result.Tokens[index].AmbiguityCodes = appendUnique(
				result.Tokens[index].AmbiguityCodes, ambiguity.Code)
			if result.Tokens[index].Confidence > 0.6 {
				result.Tokens[index].Confidence = 0.6
			}
		}
	}
}

func hasAmbiguity(result Result, code string) bool {
	for _, ambiguity := range result.Ambiguities {
		if ambiguity.Code == code {
			return true
		}
	}
	return false
}

func parseDate(value string) string {
	if parsed, err := time.Parse("2006-01-02", value); err == nil {
		return parsed.Format("2006-01-02")
	}
	if match := dateCompact.FindStringSubmatch(value); len(match) == 4 {
		candidate := match[1] + "-" + match[2] + "-" + match[3]
		if parsed, err := time.Parse("2006-01-02", candidate); err == nil {
			return parsed.Format("2006-01-02")
		}
	}
	return ""
}

func isKnownLanguage(value string) bool {
	base := strings.SplitN(value, "-", 2)[0]
	switch base {
	case "ar", "ara", "de", "deu", "ger", "en", "eng", "es", "spa", "fr", "fra", "fre",
		"hi", "hin", "it", "ita", "ja", "jpn", "ko", "kor", "nl", "nld", "dut", "pl", "pol",
		"pt", "por", "ru", "rus", "sv", "swe", "tr", "tur", "uk", "ukr", "zh", "zho", "chi":
		return true
	default:
		return false
	}
}

func normalizeLanguage(value string) string {
	parts := strings.SplitN(value, "-", 2)
	if len(parts) == 1 {
		return parts[0]
	}
	return parts[0] + "-" + strings.ToUpper(parts[1])
}

func parseYear(value string) string {
	if len(value) != 4 {
		return ""
	}
	year, err := strconv.Atoi(value)
	if err != nil || year < 1888 || year > 9999 {
		return ""
	}
	return value
}

func appendUnique(values []string, value string) []string {
	for _, current := range values {
		if current == value {
			return values
		}
	}
	return append(values, value)
}

func parseDelimited(stem string) (Result, bool) {
	result := Result{Convention: "delimited", Confidence: 0.98}
	tags := []string{}
	if open := strings.LastIndex(stem, "["); open >= 0 && strings.HasSuffix(stem, "]") {
		tags = splitNames(stem[open+1 : len(stem)-1])
		result.Tags = tags
		stem = strings.TrimSpace(stem[:open])
	}
	parts := strings.Split(stem, " - ")
	if len(parts) < 3 {
		return Result{}, false
	}
	for index := range parts {
		parts[index] = cleanTitle(parts[index])
	}
	dateIndex := -1
	for index, part := range parts {
		if _, err := time.Parse("2006-01-02", part); err == nil {
			dateIndex = index
			result.Date = part
			break
		}
	}
	if dateIndex < 0 || dateIndex >= len(parts)-1 {
		return Result{}, false
	}
	if dateIndex > 0 {
		result.Studio = parts[0]
		appendEvidenceToken(&result, parts[0], "studio", true, 0.99)
	}
	appendEvidenceToken(&result, parts[dateIndex], "date", true, 0.99)
	titleIndex := len(parts) - 1
	if consumeDelimitedReleaseSegment(&result, parts[titleIndex]) {
		titleIndex--
	}
	if titleIndex <= dateIndex {
		return Result{}, false
	}
	if titleIndex > dateIndex+1 {
		result.Performers = splitNames(strings.Join(parts[dateIndex+1:titleIndex], " - "))
		for _, performer := range result.Performers {
			appendEvidenceToken(&result, performer, "performer", true, 0.98)
		}
	}
	result.Title = parts[titleIndex]
	if result.Title == "" {
		return Result{}, false
	}
	appendEvidenceToken(&result, result.Title, "title", false, 0.99)
	for _, tag := range tags {
		appendEvidenceToken(&result, tag, "tag", true, 0.98)
	}
	return result, true
}

func consumeDelimitedReleaseSegment(result *Result, segment string) bool {
	stem, group := extractReleaseGroup(segment)
	words := expandCompoundTechnical(splitReleaseWords(stem))
	if len(words) == 0 {
		return false
	}
	type evidence struct {
		raw   string
		kind  string
		value string
	}
	parsed := make([]evidence, 0, len(words))
	for _, word := range words {
		kind, value := classifyTechnical(strings.ToLower(word))
		if kind == "" {
			return false
		}
		parsed = append(parsed, evidence{raw: word, kind: kind, value: value})
	}
	for _, item := range parsed {
		applyTechnical(result, item.kind, item.value)
		appendEvidenceToken(result, item.raw, item.kind, true, 0.98)
	}
	if group != "" {
		result.ReleaseGroup = group
		appendEvidenceToken(result, group, "release_group", true, 0.99)
	}
	return true
}

func splitNames(value string) []string {
	value = strings.ReplaceAll(value, "&", ",")
	seen := map[string]bool{}
	result := []string{}
	for _, item := range strings.Split(value, ",") {
		item = cleanTitle(item)
		key := strings.ToLower(item)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, item)
	}
	return result
}

func splitReleaseWords(value string) []string {
	value = dottedH26x.ReplaceAllString(value, "h26$1")
	value = dateSeparated.ReplaceAllString(value, "$1-$2-$3")
	runes := []rune(value)
	for index, character := range runes {
		if character == '_' || strings.ContainsRune("[](){},;", character) ||
			(character == '.' && !isDecimalSeparator(runes, index)) {
			runes[index] = ' '
		}
	}
	value = string(runes)
	return strings.Fields(value)
}

func isDecimalSeparator(value []rune, index int) bool {
	if index == 0 || index == len(value)-1 || value[index-1] < '0' || value[index-1] > '9' ||
		value[index+1] < '0' || value[index+1] > '9' {
		return false
	}
	leftDigits := 0
	for cursor := index - 1; cursor >= 0 && value[cursor] >= '0' && value[cursor] <= '9'; cursor-- {
		leftDigits++
	}
	rightDigits := 0
	for cursor := index + 1; cursor < len(value) && value[cursor] >= '0' && value[cursor] <= '9'; cursor++ {
		rightDigits++
	}
	return leftDigits <= 2 && rightDigits <= 3
}

func resolution(value string) string {
	switch value {
	case "sd", "hd", "fhd", "uhd", "2k", "4k", "8k":
		return strings.ToUpper(value)
	}
	if len(value) >= 4 && strings.HasSuffix(value, "p") {
		if number, err := strconv.Atoi(strings.TrimSuffix(value, "p")); err == nil && number >= 240 && number <= 8640 {
			return strconv.Itoa(number) + "p"
		}
	}
	return ""
}

func parseDuration(value string) int64 {
	match := durationToken.FindStringSubmatch(value)
	if len(match) != 3 {
		return 0
	}
	number, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		return 0
	}
	if strings.HasPrefix(strings.ToLower(match[2]), "s") {
		return number * 1000
	}
	return number * 60 * 1000
}

func cleanTitle(value string) string {
	return strings.Join(strings.Fields(strings.Trim(value, " -_.[](){}")), " ")
}

func abs(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}
