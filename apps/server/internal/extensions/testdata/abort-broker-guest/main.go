package main

import (
	"encoding/json"
	"os"
)

func main() {
	var request struct {
		Version, RequestID string
		Payload            json.RawMessage
		BrokerResult       json.RawMessage
	}
	_ = json.NewDecoder(os.Stdin).Decode(&request)
	launches, _ := os.OpenFile("/data/launches", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if launches != nil {
		launches.WriteString("launch\n")
		launches.Close()
	}
	_ = os.WriteFile("/data/partial.txt", []byte("preserved marker"), 0600)
	if len(request.BrokerResult) != 0 && string(request.BrokerResult) != "null" {
		os.Stdout.WriteString("malformed-after-real-broker")
		return
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"version": request.Version, "requestId": request.RequestID, "ok": false,
		"brokerRequest": map[string]any{"requestId": "real-proposals", "capability": "relationship-proposal:write", "operation": "write-batch", "payload": request.Payload}})
}
