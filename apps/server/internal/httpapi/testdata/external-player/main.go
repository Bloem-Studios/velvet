// A stateless protocol fixture, invoked through the real signed WASI runtime.
package main

import (
	"encoding/json"
	"os"
)

func main() {
	var input struct {
		RequestID string         `json:"requestId"`
		Payload   map[string]any `json:"payload"`
	}
	_ = json.NewDecoder(os.Stdin).Decode(&input)
	var payload any = map[string]any{"media": input.Payload["mediaUrl"], "title": input.Payload["title"],
		"numericId": input.Payload["numericId"]}
	if input.Payload["operation"] == "describe" {
		payload = map[string]any{"name": "Fixture player", "scheme": "fixtureplayer", "capabilities": map[string]any{
			"containers": []string{"mp4"}, "videoCodecs": []string{"h264"}, "audioCodecs": []string{"aac"},
			"projections": []string{"rectilinear"}, "stereoLayouts": []string{"mono", "side_by_side", "top_bottom"}, "vrViewModes": []string{"immersive"},
			"devicePresentationClass": "spatial_vr", "maxWidth": 1920, "maxHeight": 1080, "maxBitrate": 10000000,
		}}
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"version": "v1", "requestId": input.RequestID, "ok": true, "payload": payload})
}
