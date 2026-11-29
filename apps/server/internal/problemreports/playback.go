package problemreports

import (
	"encoding/json"
	"fmt"
)

// OwnedSession is what Core itself holds for one of the sender's playback
// sessions: the scene and rendition it played, and its media's duration as
// Core measured it (0 when unknown).
type OwnedSession struct {
	SceneID, RenditionID string
	DurationMS           int64
}

// KeepOwnedPlayback makes every playback entry (current, and each of
// recentSessions) name only what Core knows. An entry whose session is the
// sender's own keeps it, and the scene and rendition it names are replaced
// by that session's own (a client cannot make an owned session vouch for
// another scene), and a position past the session's own duration is dropped.
// Any other entry loses its session, scene and rendition ids and its position:
// a report never names another account's playback, or a scene the sender did
// not play through their own session. content is a sanitized playback part
// (SanitizeJSONPart has already dropped every unexpected shape). It returns
// the part and how many ids it removed or replaced.
func KeepOwnedPlayback(content []byte, owned map[string]OwnedSession) ([]byte, int, error) {
	var document map[string]any
	if err := json.Unmarshal(content, &document); err != nil {
		return nil, 0, fmt.Errorf("%w: playback is not an object", ErrInvalidPart)
	}
	changed := 0
	fix := func(entry any) {
		fields, ok := entry.(map[string]any)
		if !ok {
			return
		}
		sessionID, _ := fields["sessionId"].(string)
		session, mine := owned[sessionID]
		if !mine {
			for _, name := range []string{"sessionId", "sceneId", "renditionId"} {
				if _, present := fields[name]; present {
					delete(fields, name)
					changed++
				}
			}
			return
		}
		// Present ids are replaced by the session's own; an id the client left
		// out (discreet mode leaves out the scene) stays out.
		for name, value := range map[string]string{"sceneId": session.SceneID, "renditionId": session.RenditionID} {
			supplied, present := fields[name]
			if !present {
				continue
			}
			if value == "" {
				delete(fields, name)
				changed++
				continue
			}
			if supplied != value {
				fields[name] = value
				changed++
			}
		}
	}
	fix(document["current"])
	// A position is kept only within the owned session's own duration: a
	// number a client chooses freely could carry anything.
	if current, ok := document["current"].(map[string]any); ok {
		if position, present := current["positionMs"]; present {
			sessionID, _ := current["sessionId"].(string)
			session, mine := owned[sessionID]
			value, number := position.(float64)
			if !mine || !number || session.DurationMS <= 0 || value < 0 || value > float64(session.DurationMS) {
				delete(current, "positionMs")
				changed++
			}
		}
	}
	if sessions, ok := document["recentSessions"].([]any); ok {
		for _, entry := range sessions {
			fix(entry)
		}
	}
	if changed == 0 {
		return content, 0, nil
	}
	cleaned, err := json.Marshal(document)
	if err != nil {
		return nil, 0, ErrInvalidPart
	}
	return cleaned, changed, nil
}
