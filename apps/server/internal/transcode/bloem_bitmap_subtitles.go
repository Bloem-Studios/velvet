package transcode

// Bloem: subtitle codecs that are pictures, not text. FFmpeg cannot encode them as WebVTT ("Subtitle encoding
// currently only possible from text to text or bitmap to bitmap"), so the planner omits them rather than plan a
// conversion that fails the whole playback (the caption extraction error aborts packaging).
var bloemBitmapSubtitleCodecs = map[string]struct{}{
	"hdmv_pgs_subtitle": {}, "pgssub": {}, "pgs": {}, "dvd_subtitle": {}, "dvdsub": {}, "vobsub": {},
	"dvb_subtitle": {}, "dvbsub": {}, "xsub": {},
}

func bloemBitmapSubtitle(codec string) bool {
	_, ok := bloemBitmapSubtitleCodecs[normalize(codec)]
	return ok
}
