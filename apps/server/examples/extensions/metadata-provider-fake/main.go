// Command metadata-provider-fake is a test-only metadata provider for the
// metadata-provider.v1 and v2 contracts. The entity name (or, for
// candidate_images, the candidate external ID) selects a scenario so tests can
// drive brokered fetches, review candidates, candidate images,
// plugin-reported failures, and contract drift. It echoes the request it
// received so tests can prove what Core disclosed (and that no credential
// crossed the boundary).
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
)

type brokerResult struct {
	RequestID  string          `json:"requestId"`
	StatusCode int             `json:"statusCode"`
	Body       []byte          `json:"body"`
	Error      string          `json:"error"`
	State      json.RawMessage `json:"state"`
}

type request struct {
	Version      string          `json:"version"`
	RequestID    string          `json:"requestId"`
	Kind         string          `json:"kind"`
	Name         string          `json:"name"`
	Payload      json.RawMessage `json:"payload"`
	BrokerResult *brokerResult   `json:"brokerResult"`
}

type fetch struct {
	Contract  string `json:"contract"`
	Operation string `json:"operation"`
	Provider  struct {
		Key             string `json:"key"`
		Endpoint        string `json:"endpoint"`
		CredentialBound bool   `json:"credentialBound"`
		CredentialKind  string `json:"credentialKind"`
	} `json:"provider"`
	Entity struct {
		Kind       string `json:"kind"`
		Name       string `json:"name"`
		ExternalID string `json:"externalId"`
	} `json:"entity"`
	Candidate struct {
		Kind       string `json:"kind"`
		ExternalID string `json:"externalId"`
	} `json:"candidate"`
}

func main() {
	raw, _ := io.ReadAll(bufio.NewReader(os.Stdin))
	var input request
	_ = json.Unmarshal(raw, &input)
	write := func(value map[string]any) {
		value["version"], value["requestId"] = input.Version, input.RequestID
		_ = json.NewEncoder(os.Stdout).Encode(value)
	}
	var call fetch
	reply := func(envelope map[string]any) {
		if _, ok := envelope["contract"]; !ok {
			envelope["contract"] = call.Contract
		}
		write(map[string]any{"ok": true, "payload": envelope})
	}
	get := func(id, url, handle string) {
		write(map[string]any{"ok": false, "brokerRequest": map[string]any{"requestId": id, "method": "GET", "url": url,
			"headers": map[string]string{"Accept": "application/json"}, "credentialHandle": handle}})
	}
	if input.Kind != "resource" || input.Name != "metadata-provider" || json.Unmarshal(input.Payload, &call) != nil ||
		(call.Contract != "metadata-provider.v1" && call.Contract != "metadata-provider.v2") ||
		(call.Operation == "candidate_images" && call.Contract != "metadata-provider.v2") {
		write(map[string]any{"ok": false, "error": "unsupported request"})
		return
	}
	handle := ""
	if call.Provider.CredentialBound {
		handle = "provider-bearer"
		// A v3-style API key goes in the query, as TMDB's plugin sends it.
		if call.Provider.CredentialKind == "api_key" {
			handle = "provider-query-api-key"
		}
	}
	// "placed" fetches with a handle whose placement the manifest declares.
	if call.Entity.Name == "placed" && call.Provider.CredentialBound {
		handle, call.Entity.Name = "provider-key", "fetch"
	}
	base := strings.TrimRight(call.Provider.Endpoint, "/")
	if call.Operation == "candidate_images" {
		candidateImages(call, input.BrokerResult, base, handle, reply, get)
		return
	}
	echo := map[string]any{"received": string(raw)}
	matched := func(field string, value any) {
		reply(map[string]any{"outcome": "matched", "claims": []map[string]any{{"field": field, "value": value,
			"evidence": echo, "confidence": 1, "authority": 50}}})
	}
	switch call.Entity.Name {
	case "echo":
		matched("name", "echo")
	case "fetch":
		if input.BrokerResult == nil {
			get("lookup", base+"/lookup/"+call.Entity.ExternalID, handle)
			return
		}
		result := input.BrokerResult
		switch {
		case result.Error == "response_too_large":
			reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "result_too_large"}})
		case result.Error != "":
			reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "provider_failed"}})
		case result.StatusCode == 401:
			reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "authentication_failed"}})
		case result.StatusCode == 429:
			reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "rate_limited", "retryAfterSeconds": 30}})
		default:
			var body struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(result.Body, &body) != nil || body.ID == "" {
				reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "invalid_result"}})
				return
			}
			matched("external_alias", map[string]string{"namespace": call.Provider.Key, "externalId": body.ID})
		}
	case "state":
		const saved = `{"displayName":"saved profile"}`
		if input.BrokerResult == nil {
			write(map[string]any{"brokerRequest": map[string]any{"requestId": "file", "method": "GET", "url": base + "/file",
				"state": json.RawMessage(saved)}})
			return
		}
		if input.BrokerResult.Error != "" || string(input.BrokerResult.State) != saved {
			reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "invalid_result"}})
			return
		}
		matched("name", "saved profile")
	case "optional-portrait":
		if input.BrokerResult == nil {
			get("profile", base+"/boobs/Example", "")
			return
		}
		if input.BrokerResult.RequestID == "profile" && input.BrokerResult.StatusCode == 200 {
			get("portrait-file", base+"/boobs/File:Portrait.jpg", "")
			return
		}
		matched("name", "Example")
	case "chain":
		steps := []string{"first", "second", "third"}
		next := 0
		if input.BrokerResult != nil {
			if input.BrokerResult.Error != "" {
				reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "provider_budget_exhausted"}})
				return
			}
			for index, step := range steps {
				if step == input.BrokerResult.RequestID {
					next = index + 1
				}
			}
		}
		if next < len(steps) {
			get(steps[next], base+"/"+steps[next], "")
			return
		}
		matched("name", "chain")
	case "candidates":
		reply(map[string]any{"outcome": "candidates", "candidates": []map[string]any{
			{"externalId": "a", "displayName": "Candidate A", "evidence": map[string]any{"score": 1}},
			{"externalId": "b", "displayName": "Candidate B", "evidence": map[string]any{"score": 0.5}}}})
	case "nomatch":
		reply(map[string]any{"outcome": "no_match"})
	case "scratch":
		// Keeps state in its workspace between broker rounds of one
		// invocation; a fresh invocation must not see it.
		const scratch = "/data/scratch.txt"
		if input.BrokerResult == nil {
			if _, err := os.Stat(scratch); err == nil {
				reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "invalid_result"}})
				return
			}
			if os.WriteFile(scratch, []byte(call.Entity.ExternalID), 0o600) != nil {
				reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "provider_failed"}})
				return
			}
			get("scratch", base+"/scratch", "")
			return
		}
		remembered, err := os.ReadFile(scratch)
		if err != nil {
			reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "provider_failed"}})
			return
		}
		matched("name", string(remembered))
	case "image-host":
		// Requests an image from the host named by the external ID, with the
		// credential when one is bound.
		if input.BrokerResult == nil {
			get("image", "https://"+call.Entity.ExternalID+"/image.jpg", handle)
			return
		}
		if input.BrokerResult.Error != "" {
			reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "permission_denied"}})
			return
		}
		matched("name", "image-host")
	case "drift":
		drifted := "metadata-provider.v2"
		if call.Contract == drifted {
			drifted = "metadata-provider.v1"
		}
		reply(map[string]any{"contract": drifted, "outcome": "no_match"})
	case "unknown-field":
		reply(map[string]any{"outcome": "no_match", "observedAt": "2026-01-01T00:00:00Z"})
	case "reject":
		write(map[string]any{"ok": false, "error": "rejected"})
	default:
		reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "not-a-known-code"}})
	}
}

// candidateImages resolves review images for one candidate. "portrait"
// looks the candidate up at the provider endpoint first.
func candidateImages(call fetch, result *brokerResult, base, handle string, reply func(map[string]any),
	get func(id, url, handle string)) {
	image := func(url string, width, height int) map[string]any {
		return map[string]any{"url": url, "width": width, "height": height}
	}
	switch call.Candidate.ExternalID {
	case "portrait":
		if result == nil {
			get("detail", base+"/"+call.Candidate.Kind+"/portrait", handle)
			return
		}
		var body struct {
			URL string `json:"url"`
		}
		if result.Error != "" || json.Unmarshal(result.Body, &body) != nil || body.URL == "" {
			reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "provider_failed"}})
			return
		}
		reply(map[string]any{"outcome": "matched", "images": []map[string]any{image(body.URL, 600, 900)}})
	case "none":
		reply(map[string]any{"outcome": "no_match"})
	case "insecure":
		reply(map[string]any{"outcome": "matched", "images": []map[string]any{image("http://images.example/a.jpg", 1, 1)}})
	case "negative":
		reply(map[string]any{"outcome": "matched", "images": []map[string]any{image("https://images.example/a.jpg", -1, 1)}})
	case "many":
		images := []map[string]any{}
		for index := 0; index < 21; index++ {
			images = append(images, image("https://images.example/a.jpg", 1, 1))
		}
		reply(map[string]any{"outcome": "matched", "images": images})
	case "unknown-field":
		reply(map[string]any{"outcome": "matched", "images": []map[string]any{{"url": "https://images.example/a.jpg", "bytes": "x"}}})
	default:
		reply(map[string]any{"outcome": "failed", "failure": map[string]any{"code": "rate_limited", "retryAfterSeconds": 5}})
	}
}
