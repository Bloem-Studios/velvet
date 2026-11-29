package playback

import (
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/transcode"
)

// derivedEyeRegion is the eye a derived 2D picture of a packed stereo
// presentation keeps: the requested flat eye, right only when
// asked for and left otherwise, read from the presentation's stored eye
// regions, which already account for right-eye-first files. Mono frames
// keep the whole frame (nil). The plan response still reports full_frame,
// since the derived picture is delivered whole.
func derivedEyeRegion(presentation storage.Presentation, requested FlatEyeMode) *transcode.EyeRegion {
	switch presentation.StereoLayout {
	case "side_by_side", "top_bottom":
	default:
		return nil
	}
	rendering := storage.NormalizePresentationRendering(presentation)
	stored := rendering.LeftEyeRegion
	if requested == FlatEyeRight {
		stored = rendering.RightEyeRegion
	}
	region := transcode.EyeRegion{U: stored.U, V: stored.V, Width: stored.Width, Height: stored.Height}
	if !region.Valid() {
		return nil
	}
	return &region
}
