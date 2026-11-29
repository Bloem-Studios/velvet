package main

import (
	"bufio"
	"encoding/json"
	"os"
)

type request struct {
	Version      string          `json:"version"`
	RequestID    string          `json:"requestId"`
	Kind         string          `json:"kind"`
	Name         string          `json:"name"`
	Method       string          `json:"method"`
	Actor        json.RawMessage `json:"actor"`
	Payload      json.RawMessage `json:"payload"`
	BrokerResult *brokerResult   `json:"brokerResult"`
}

type brokerResult struct {
	RequestID  string              `json:"requestId"`
	StatusCode int                 `json:"statusCode"`
	Headers    map[string][]string `json:"headers"`
	Body       []byte              `json:"body"`
	Error      string              `json:"error"`
}

func main() {
	var input request
	_ = json.NewDecoder(bufio.NewReader(os.Stdin)).Decode(&input)
	if input.Name == "timeout" {
		// Runs until the host ends it at its deadline or cancellation. A WASI
		// guest's sleep is a no-op in the worker (wazero gives a module no real
		// clock to sleep on), so time.Sleep here would return at once; only work
		// that never finishes is still running when the host stops it.
		for {
		}
	}
	if input.Name == "reject" || input.Name == "malformed" {
		_ = os.WriteFile("/data/uncommitted.json", []byte(`{"must":"not persist"}`), 0o600)
		if input.Name == "malformed" {
			_, _ = os.Stdout.WriteString("not-json\n")
			return
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"version": input.Version, "requestId": input.RequestID, "ok": false, "error": "rejected",
		})
		return
	}
	if input.Name == "broker-fetch" && input.BrokerResult == nil {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"version": input.Version, "requestId": input.RequestID, "ok": false,
			"brokerRequest": map[string]any{"requestId": "provider-page-1", "method": "GET",
				"url": "https://api.themoviedb.org/3/movie/11", "credentialHandle": "provider-api"},
		})
		return
	}
	if input.Name == "broker-fetch" {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"version": input.Version, "requestId": input.RequestID, "ok": true,
			"payload": map[string]any{"providerStatus": input.BrokerResult.StatusCode,
				"providerBody": string(input.BrokerResult.Body), "providerError": input.BrokerResult.Error},
		})
		return
	}
	if input.Kind == "event" {
		file, _ := os.OpenFile("/data/events.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		payload, _ := json.Marshal(input)
		_, _ = file.Write(append(payload, '\n'))
		_ = file.Close()
	}
	if input.Kind == "migration" || input.Kind == "resource" {
		_ = os.WriteFile("/data/owned.json", input.Payload, 0o600)
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"version": input.Version, "requestId": input.RequestID, "ok": true,
		"payload": map[string]any{"accepted": true, "method": input.Method, "actor": input.Actor},
	})
}
