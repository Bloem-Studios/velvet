package main

import (
	"encoding/json"
	"os"
)

func main() {
	var request struct{ Version, RequestID, Name string }
	_ = json.NewDecoder(os.Stdin).Decode(&request)
	if request.Name == "fail" {
		_ = os.WriteFile("/data/partial.txt", []byte("preserved-direct-write"), 0600)
		_, _ = os.Stdout.WriteString("malformed guest result")
		return
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"version": request.Version, "requestId": request.RequestID, "ok": true, "payload": map[string]bool{"healthy": true}})
}
