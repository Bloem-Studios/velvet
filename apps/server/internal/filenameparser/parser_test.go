package filenameparser_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/filenameparser"
)

type conventionProfile struct{}

func (conventionProfile) ID() string      { return "sample-convention" }
func (conventionProfile) Version() string { return "3.2.1" }
func (conventionProfile) Parse(input filenameparser.Input) (filenameparser.Result, bool) {
	if !strings.HasPrefix(input.RelativePath, "CUSTOM ") {
		return filenameparser.Result{}, false
	}
	return filenameparser.Result{Title: strings.TrimPrefix(input.RelativePath, "CUSTOM "),
		Convention: "custom", Confidence: 1}, true
}

func TestParseSeparatesCanonicalTitleFromTechnicalExcerptEvidence(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "samples/Big Buck Bunny 720p 30s.mp4",
		DurationMS:   30_000,
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})

	if result.Title != "Big Buck Bunny" {
		t.Fatalf("canonical title = %q, want Big Buck Bunny", result.Title)
	}
	if result.Technical.Resolution != "720p" {
		t.Fatalf("resolution = %q, want 720p", result.Technical.Resolution)
	}
	if result.Technical.DurationHintMS != 30_000 || !result.ExcerptHint {
		t.Fatalf("duration/excerpt evidence = %#v, excerpt=%v", result.Technical, result.ExcerptHint)
	}
	if result.Confidence < 0.9 || result.ParserVersion == "" {
		t.Fatalf("parser result lost confidence/version: %#v", result)
	}
}

func TestParsePreservesDelimitedSceneIdentity(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "incoming/Acme - 2026-08-10 - Alice & Bob - Moonlight [Featured, VR].mp4",
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})

	if result.Convention != "delimited" || result.Title != "Moonlight" || result.Date != "2026-08-10" ||
		result.Studio != "Acme" {
		t.Fatalf("delimited identity = %#v", result)
	}
	if len(result.Performers) != 2 || result.Performers[0] != "Alice" || result.Performers[1] != "Bob" {
		t.Fatalf("performers = %#v", result.Performers)
	}
	if len(result.Tags) != 2 || result.Tags[0] != "Featured" || result.Tags[1] != "VR" {
		t.Fatalf("tags = %#v", result.Tags)
	}
	assertTokenKinds(t, result.Tokens, "studio", "date", "performer", "performer", "title", "tag", "tag")
}

func TestParseDelimitedSceneIgnoresTrailingReleaseOnlySegment(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "Umbra Films/Scent of Pines/Umbra Films - 2017-09-28 - Scent of Pines - [WEBDL-2160p]-XTR.mp4",
	})

	if result.Title != "Scent of Pines" || result.Studio != "Umbra Films" ||
		result.Date != "2017-09-28" {
		t.Fatalf("delimited release-suffix identity = %#v", result)
	}
	if len(result.Performers) != 0 {
		t.Fatalf("release-suffix performers = %#v, want none", result.Performers)
	}
	if result.ReleaseGroup != "XTR" || result.Technical.Source != "WEB-DL" ||
		result.Technical.Resolution != "2160p" {
		t.Fatalf("release-suffix evidence = %#v", result)
	}
}

func TestParseUnderstandsMovieReleaseNaming(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "movies/The.Lattice.1999.2160p.UHD.BluRay.REMUX.DV.HDR10.HEVC.TrueHD.7.1.Atmos-GROUP.mkv",
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})

	if result.Title != "The Lattice" || result.Year != 1999 || result.ReleaseGroup != "GROUP" {
		t.Fatalf("movie identity = %#v", result)
	}
	if result.Technical.Resolution != "2160p" || result.Technical.Source != "BluRay Remux" ||
		result.Technical.VideoCodec != "HEVC" || result.Technical.AudioCodec != "TrueHD" ||
		result.Technical.AudioChannels != "7.1" {
		t.Fatalf("technical release evidence = %#v", result.Technical)
	}
	if len(result.Technical.HDRFormats) != 2 || result.Technical.HDRFormats[0] != "Dolby Vision" ||
		result.Technical.HDRFormats[1] != "HDR10" {
		t.Fatalf("HDR evidence = %#v", result.Technical.HDRFormats)
	}
}

func TestParseUnderstandsEpisodicReleaseNaming(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "shows/The.Long.Way.S02E03-E04.The.Ridge.1080p.WEB-DL.H264.DDP5.1.en-US-GROUP.mkv",
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})

	if result.SeriesTitle != "The Long Way" || result.Title != "The Ridge" || result.EpisodeTitle != "The Ridge" ||
		result.Season != 2 || result.Episode != 3 || result.EpisodeEnd != 4 {
		t.Fatalf("episode identity = %#v", result)
	}
	if result.Technical.AudioCodec != "E-AC-3" || result.Technical.AudioChannels != "5.1" ||
		len(result.Technical.Languages) != 1 || result.Technical.Languages[0] != "en-US" {
		t.Fatalf("episode technical evidence = %#v", result.Technical)
	}
}

func TestParseUnderstandsVRAndStereoTechnicalNaming(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "vr/Sunset.VR180.8K.7680x3840.SBS.RL.HEVC.10bit.60fps.MKX200.mp4",
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})

	if result.Title != "Sunset" || result.Technical.Projection != "equirectangular_180" ||
		result.Technical.StereoLayout != "side_by_side" || result.Technical.EyeOrder != "right_first" {
		t.Fatalf("VR identity = %#v", result)
	}
	if result.Technical.Width != 7680 || result.Technical.Height != 3840 ||
		result.Technical.BitDepth != 10 || result.Technical.FrameRate != 60 ||
		result.Technical.LensProfile != "MKX200" {
		t.Fatalf("VR technical evidence = %#v", result.Technical)
	}
}

func TestParseRetainsEditionPartsLanguagesAndProviderIdentifiers(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "movies/Night.Courier.2049.2017.Final.Cut.Part1.Disc2.2160p.BluRay.x265.10bit.[tmdb-900001].[en].[es].mkv",
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})

	if result.Title != "Night Courier 2049" || result.Year != 2017 || result.Edition != "Final Cut" ||
		result.Part != 1 || result.Disc != 2 {
		t.Fatalf("edition identity = %#v", result)
	}
	if len(result.ExternalIDs) != 1 || result.ExternalIDs[0].Namespace != "tmdb" ||
		result.ExternalIDs[0].Value != "900001" {
		t.Fatalf("provider identifiers = %#v", result.ExternalIDs)
	}
	if len(result.Technical.Languages) != 2 || result.Technical.Languages[0] != "en" ||
		result.Technical.Languages[1] != "es" {
		t.Fatalf("languages = %#v", result.Technical.Languages)
	}
}

func TestParseDoesNotStripAmbiguousTitleTokens(t *testing.T) {
	tests := map[string]string{
		"4K.mp4":                          "4K",
		"Haze.mkv":                        "Haze",
		"1931.2019.1080p.BluRay.x264.mkv": "1931",
		"Final.Departure.2000.1080p.mkv":  "Final Departure",
	}
	for relativePath, expected := range tests {
		t.Run(relativePath, func(t *testing.T) {
			result := filenameparser.Parse(filenameparser.Input{RelativePath: relativePath,
				Now: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)})
			if result.Title != expected {
				t.Fatalf("title = %q, want %q; result=%#v", result.Title, expected, result)
			}
		})
	}
}

func TestParseRecognizesCalendarDatesWithoutTreatingThemAsTitleWords(t *testing.T) {
	for _, relativePath := range []string{
		"A Quiet Morning 2024-06-03 1080p.mp4",
		"A.Quiet.Morning.2024.06.03.1080p.mp4",
		"A_Quiet_Morning_20240603_1080p.mp4",
	} {
		result := filenameparser.Parse(filenameparser.Input{RelativePath: relativePath,
			Now: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)})
		if result.Title != "A Quiet Morning" || result.Date != "2024-06-03" {
			t.Fatalf("dated identity for %q = %#v", relativePath, result)
		}
	}
}

func TestParseKeepsTitleFollowingLeadingCalendarDate(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "2024-06-03 Big Buck Bunny 720p.mp4",
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})
	if result.Title != "Big Buck Bunny" || result.Date != "2024-06-03" ||
		result.Technical.Resolution != "720p" {
		t.Fatalf("date-first identity = %#v", result)
	}
}

func TestParseReportsConflictingIdentityAndTechnicalEvidence(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "Movie.2019.2020.1080p.2160p.x264.x265.mkv",
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})

	if result.Title != "Movie" || result.Year != 0 || result.Technical.Resolution != "2160p" ||
		result.Technical.VideoCodec != "HEVC" {
		t.Fatalf("conflicting result = %#v", result)
	}
	codes := map[string]bool{}
	for _, ambiguity := range result.Ambiguities {
		codes[ambiguity.Code] = true
	}
	if !codes["multiple_years"] || !codes["multiple_resolutions"] || !codes["multiple_video_codecs"] ||
		result.Confidence > 0.65 {
		t.Fatalf("ambiguities were not retained: %#v", result)
	}
	for _, kind := range []string{"year", "resolution", "video_codec"} {
		found := false
		for _, token := range result.Tokens {
			if token.Kind == kind && len(token.AmbiguityCodes) > 0 && token.Confidence <= 0.6 {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s tokens were not linked to ambiguity evidence: %#v", kind, result.Tokens)
		}
	}
}

func TestParseUnderstandsAbsoluteEpisodeAndReleaseGroupNaming(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "anime/[SubsCrew] Fernwood - 28 (1080p) [A1B2C3D4].mkv",
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})

	if result.Title != "Fernwood" || result.SeriesTitle != "Fernwood" || result.Episode != 28 ||
		result.EpisodeScheme != "absolute" || result.ReleaseGroup != "SubsCrew" {
		t.Fatalf("absolute episode identity = %#v", result)
	}
	if len(result.Checksums) != 1 || result.Checksums[0] != "A1B2C3D4" ||
		result.Technical.Resolution != "1080p" {
		t.Fatalf("release evidence = %#v", result)
	}
	assertTokenKinds(t, result.Tokens, "release_group", "series_title", "episode", "checksum", "resolution")
}

func TestParseUnderstandsPlexStyleBracedAndBracketedMetadata(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "Movie Name (2020) {tmdb-12345} [BluRay-1080p][x265][AAC-5.1].mkv",
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})

	if result.Title != "Movie Name" || result.Year != 2020 || result.Technical.Resolution != "1080p" ||
		result.Technical.Source != "BluRay" || result.Technical.VideoCodec != "HEVC" ||
		result.Technical.AudioCodec != "AAC" || result.Technical.AudioChannels != "5.1" {
		t.Fatalf("Plex-style identity = %#v", result)
	}
	if len(result.ExternalIDs) != 1 || result.ExternalIDs[0].Namespace != "tmdb" ||
		result.ExternalIDs[0].Value != "12345" {
		t.Fatalf("Plex-style external ID = %#v", result.ExternalIDs)
	}
}

func TestParseRetainsStreamingServiceAudioAndReleaseFlags(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "Movie.Title.2024.1080p.NF.WEB-DL.MULTi.DDP5.1.Atmos.H264.PROPER.REPACK.mkv",
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})

	if result.Title != "Movie Title" || result.Year != 2024 || len(result.Technical.Services) != 1 ||
		result.Technical.Services[0] != "Netflix" || len(result.Technical.AudioFeatures) != 1 ||
		result.Technical.AudioFeatures[0] != "Dolby Atmos" {
		t.Fatalf("streaming release evidence = %#v", result)
	}
	if len(result.Technical.Languages) != 1 || result.Technical.Languages[0] != "multi" ||
		len(result.ReleaseFlags) != 2 || result.ReleaseFlags[0] != "Proper" || result.ReleaseFlags[1] != "Repack" {
		t.Fatalf("release flags = %#v languages=%#v", result.ReleaseFlags, result.Technical.Languages)
	}
}

func TestParseMarksSamplesTrailersAndClipsWithoutMakingThemPartOfTheTitle(t *testing.T) {
	for _, suffix := range []string{"sample", "trailer", "teaser", "preview", "clip"} {
		result := filenameparser.Parse(filenameparser.Input{RelativePath: "Big.Buck.Bunny.2008.720p." + suffix + ".mp4",
			Now: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)})
		if result.Title != "Big Buck Bunny" || !result.ExcerptHint || len(result.ContentHints) != 1 {
			t.Fatalf("%s excerpt identity = %#v", suffix, result)
		}
	}
}

func TestParseRetainsExtendedCodecSubtitleAnd3DVocabulary(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{
		RelativePath: "Feature.2023.2160p.WEBRip.AV1.Main10.HDR10+.AAC.2.0.en-US.forced.srt.3D.HSBS.mkv",
		Now:          time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC),
	})
	if result.Title != "Feature" || result.Technical.VideoCodec != "AV1" ||
		result.Technical.VideoProfile != "Main 10" || result.Technical.StereoLayout != "side_by_side" ||
		!result.Technical.ThreeD {
		t.Fatalf("extended video evidence = %#v", result)
	}
	if len(result.Technical.SubtitleFormats) != 1 || result.Technical.SubtitleFormats[0] != "SRT" ||
		len(result.Technical.SubtitleFlags) != 1 || result.Technical.SubtitleFlags[0] != "forced" {
		t.Fatalf("subtitle evidence = %#v", result.Technical)
	}
}

func TestParseRetainsTrailingChecksumsAsEvidence(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{RelativePath: "Movie.2020.1080p.x264.A1B2C3D4.mkv",
		Now: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)})
	if result.Title != "Movie" || len(result.Checksums) != 1 || result.Checksums[0] != "A1B2C3D4" {
		t.Fatalf("checksum evidence = %#v", result)
	}
}

func TestParseBoundsUntrustedFilenameWorkAndEvidence(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{RelativePath: strings.Repeat("word_", 2_000) + "1080p.mp4",
		Now: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)})
	if !result.Truncated || len([]rune(result.Title)) > 500 || len(result.Tokens) > 256 {
		t.Fatalf("unbounded parse result: title=%d tokens=%d truncated=%v",
			len([]rune(result.Title)), len(result.Tokens), result.Truncated)
	}
}

func TestParseUsesVersionFixedYearBoundsRegardlessOfClock(t *testing.T) {
	early := filenameparser.Parse(filenameparser.Input{RelativePath: "Archive.2030.1080p.mkv",
		Now: time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)})
	late := filenameparser.Parse(filenameparser.Input{RelativePath: "Archive.2030.1080p.mkv",
		Now: time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC)})
	if early.Title != "Archive" || early.Year != 2030 || late.Title != early.Title || late.Year != early.Year {
		t.Fatalf("version-fixed year identity changed with clock: early=%#v late=%#v", early, late)
	}
}

func TestParseRecognizesTerminalReleaseYearsWithoutEatingNumericTitles(t *testing.T) {
	tests := []struct {
		path  string
		title string
		year  int
	}{
		{path: "Big.Buck.Bunny.2008.mp4", title: "Big Buck Bunny", year: 2008},
		{path: "Movie Name (2020).mkv", title: "Movie Name", year: 2020},
		{path: "1931.mp4", title: "1931"},
		{path: "Harbor.of.1984.mkv", title: "Harbor of 1984"},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			result := filenameparser.Parse(filenameparser.Input{RelativePath: test.path})
			if result.Title != test.title || result.Year != test.year {
				t.Fatalf("terminal-year identity = %#v, want title=%q year=%d", result, test.title, test.year)
			}
		})
	}
}

func TestParseBoundsAbsoluteEpisodeEvidence(t *testing.T) {
	result := filenameparser.Parse(filenameparser.Input{RelativePath: "[Group] Series - 28 (" +
		strings.Repeat("1080p ", 400) + ") [A1B2C3D4].mkv"})
	if !result.Truncated || len(result.Tokens) > 256 {
		t.Fatalf("absolute episode evidence was not bounded: tokens=%d truncated=%v", len(result.Tokens), result.Truncated)
	}
}

func TestParserAcceptsImmutableVersionedProfiles(t *testing.T) {
	parser := filenameparser.New(conventionProfile{})
	result := parser.Parse(filenameparser.Input{RelativePath: "CUSTOM Example.mp4"})
	if result.Title != "Example" || result.ProfileID != "sample-convention" || result.ProfileVersion != "3.2.1" {
		t.Fatalf("custom profile result = %#v", result)
	}
}

func assertTokenKinds(t *testing.T, tokens []filenameparser.Token, expected ...string) {
	t.Helper()
	if len(tokens) != len(expected) {
		t.Fatalf("token count = %d, want %d: %#v", len(tokens), len(expected), tokens)
	}
	for index, kind := range expected {
		if tokens[index].Kind != kind || tokens[index].Confidence <= 0 {
			t.Fatalf("token %d = %#v, want kind %q with confidence", index, tokens[index], kind)
		}
	}
}

func FuzzParseIsBoundedAndNeverPanics(f *testing.F) {
	for _, seed := range []string{
		"Big Buck Bunny 720p 30s.mp4",
		"[Group] Series - 01 (1080p) [A1B2C3D4].mkv",
		"Movie.2024.2160p.WEB-DL.DV.H265-GROUP.mkv",
		"\x00\xff[[(....mp4",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, relativePath string) {
		result := filenameparser.Parse(filenameparser.Input{RelativePath: relativePath,
			Now: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)})
		if len([]rune(result.Title)) > 500 || len(result.Tokens) > 256 {
			t.Fatalf("parse result exceeded its bounds: title=%d tokens=%d",
				len([]rune(result.Title)), len(result.Tokens))
		}
	})
}
