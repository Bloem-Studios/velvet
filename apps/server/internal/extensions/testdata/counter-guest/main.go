// Command counter-guest is a test-only user-data:store guest that does what
// a clear-generation check does: it reads a stored value, takes a moment, and
// writes the value it computed from that read. "bump" adds one and answers the
// new value; "fail" writes a changed value and a marker, then refuses; "trap"
// writes the same and exits without answering; "read" answers the value.
package main

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"
)

type request struct {
	Version   string `json:"version"`
	RequestID string `json:"requestId"`
	Payload   struct {
		Operation string `json:"operation"`
	} `json:"payload"`
}

func main() {
	var input request
	_ = json.NewDecoder(os.Stdin).Decode(&input)
	stored, _ := os.ReadFile("/data/counter")
	counter, _ := strconv.Atoi(strings.TrimSpace(string(stored)))
	reply := func(ok bool, value int) {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"version": input.Version, "requestId": input.RequestID,
			"ok": ok, "payload": map[string]any{"counter": value}, "error": "refused"})
	}
	switch input.Payload.Operation {
	case "bump":
		// A window in which an overlapping invocation would read the same value.
		time.Sleep(20 * time.Millisecond)
		counter++
		_ = os.WriteFile("/data/counter", []byte(strconv.Itoa(counter)), 0o600)
		reply(true, counter)
	case "fail", "trap":
		_ = os.WriteFile("/data/counter", []byte(strconv.Itoa(counter+1000)), 0o600)
		_ = os.WriteFile("/data/partial", []byte("must not be published"), 0o600)
		if input.Payload.Operation == "trap" {
			os.Exit(3)
		}
		reply(false, counter+1000)
	default:
		reply(true, counter)
	}
}
