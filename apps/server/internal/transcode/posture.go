package transcode

// ImmersivePresentation is the one posture for a Presentation. Playback view
// selection and generated Renditions both use it, so a packed stereo frame is
// not treated as flat on one path and immersive on the other.
func ImmersivePresentation(kind, projection, stereoLayout string) bool {
	kind = normalize(kind)
	projection = normalize(projection)
	if kind != "" && kind != "flat" {
		return true
	}
	if projection != "" && projection != "rectilinear" {
		return true
	}
	return PackedStereo(stereoLayout)
}

// PackedStereo reports a side-by-side or over-under frame. An empty layout is
// not packed; callers that have not stored a layout yet stay on the flat path.
func PackedStereo(stereoLayout string) bool {
	switch normalize(stereoLayout) {
	case "side_by_side", "sbs", "top_bottom", "over_under", "tb":
		return true
	default:
		return false
	}
}

// EquirectangularProjection is a sphere the viewer can project itself. A
// derived flat crop is the wrong rendition when the client offers that view.
func EquirectangularProjection(projection string) bool {
	switch normalize(projection) {
	case "equirectangular", "equirectangular_360", "equirectangular_180":
		return true
	default:
		return false
	}
}
