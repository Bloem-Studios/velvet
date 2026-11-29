package playback

// MasterPreparing reports whether a playback session is still waiting for the
// first probe-valid master. Pending has not published anything. Running has
// published only when the master resource exists. Playback Trust and the
// manifest response both use this, so "ready" is not a second definition.
func MasterPreparing(status string, masterPublished bool) bool {
	switch status {
	case "pending":
		return true
	case "running":
		return !masterPublished
	default:
		return false
	}
}
