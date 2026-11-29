package main

import (
	"encoding/json"
	"os"
)

func main() {
	var request struct{ Version, RequestID string }
	_ = json.NewDecoder(os.Stdin).Decode(&request)
	_, retainedErr := os.Stat("/data/retained.txt")
	seed, _ := os.ReadFile("/data/private.txt")
	err := os.WriteFile("/data/retained.txt", []byte("retained"), 0o600)
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"version": request.Version, "requestId": request.RequestID, "ok": err == nil,
		"payload": map[string]any{"previous": retainedErr == nil, "private": string(seed)},
	})
}
