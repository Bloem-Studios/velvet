package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type actor struct {
	ID   string `json:"id"`
	Role string `json:"role"`
}

type request struct {
	Version   string          `json:"version"`
	RequestID string          `json:"requestId"`
	Kind      string          `json:"kind"`
	Name      string          `json:"name"`
	Method    string          `json:"method"`
	Actor     *actor          `json:"actor"`
	Payload   json.RawMessage `json:"payload"`
}

type userState struct {
	Revision int64           `json:"revision"`
	State    json.RawMessage `json:"state"`
}

type migrationReference struct {
	Kind              string   `json:"kind"`
	SourceID          string   `json:"sourceId"`
	CanonicalSceneID  string   `json:"canonicalSceneId"`
	CandidateSceneIDs []string `json:"candidateSceneIds"`
	Conflict          bool     `json:"conflict"`
}

type migrationReport struct {
	Digest      string `json:"digest"`
	Resolvable  int    `json:"resolvable"`
	Ambiguous   int    `json:"ambiguous"`
	Orphaned    int    `json:"orphaned"`
	Conflicting int    `json:"conflicting"`
}

func main() {
	var input request
	if err := json.NewDecoder(bufio.NewReader(os.Stdin)).Decode(&input); err != nil {
		return
	}
	payload, err := handle(input)
	if err != nil {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"version": input.Version, "requestId": input.RequestID, "ok": false, "error": "request rejected",
		})
		return
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"version": input.Version, "requestId": input.RequestID, "ok": true, "payload": payload,
	})
}

func handle(input request) (any, error) {
	if input.Kind == "migration" && input.Name == "migrate" {
		return map[string]any{"applied": true}, os.MkdirAll("/data/users", 0o700)
	}
	if input.Kind != "resource" || input.Name != "state" || input.Actor == nil || input.Actor.ID == "" {
		return nil, errors.New("unsupported request")
	}
	path := filepath.Join("/data/users", input.Actor.ID+".json")
	current, err := readState(path)
	if err != nil {
		return nil, err
	}
	if input.Method == "GET" {
		return current, nil
	}
	if input.Method != "PUT" {
		return nil, errors.New("unsupported method")
	}
	var operation struct {
		Operation string `json:"operation"`
	}
	if json.Unmarshal(input.Payload, &operation) != nil {
		return nil, errors.New("invalid operation")
	}
	if operation.Operation == "migration_dry_run" {
		return migrationDryRun(input.Payload)
	}
	if operation.Operation == "migration_import" {
		return importMigration(path, current, input.Payload)
	}
	if operation.Operation == "migration_rollback" {
		return rollbackMigration(path, current, input.Payload)
	}
	if operation.Operation == "migration_accept" {
		return acceptMigration(path, current, input.Payload)
	}
	if operation.Operation == "usage" {
		payload, _ := json.Marshal(current)
		return map[string]any{"revision": current.Revision, "bytes": len(payload)}, nil
	}
	if operation.Operation == "export" {
		audit, err := readAudit(path + ".audit.json")
		if err != nil {
			return nil, err
		}
		return map[string]any{"current": current, "audit": audit}, nil
	}
	if operation.Operation == "erase" {
		return eraseState(path, current, input.Payload)
	}
	var command struct {
		Operation        string          `json:"operation"`
		ExpectedRevision int64           `json:"expectedRevision"`
		State            json.RawMessage `json:"state"`
	}
	if json.Unmarshal(input.Payload, &command) != nil || command.Operation != "replace" ||
		command.ExpectedRevision != current.Revision || !json.Valid(command.State) || len(command.State) > 1<<20 {
		return nil, errors.New("invalid state replacement")
	}
	current = userState{Revision: current.Revision + 1, State: append(json.RawMessage(nil), command.State...)}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	payload, _ := json.Marshal(current)
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		return nil, err
	}
	if err := appendAudit(path, "replace", "", current.Revision); err != nil {
		return nil, err
	}
	return current, nil
}

func migrationDryRun(payload json.RawMessage) (migrationReport, error) {
	var command struct {
		References []migrationReference `json:"references"`
	}
	if json.Unmarshal(payload, &command) != nil || len(command.References) > 10000 {
		return migrationReport{}, errors.New("invalid migration dry-run")
	}
	report := migrationReport{Digest: migrationDigest(command.References)}
	for _, reference := range command.References {
		if reference.Kind == "" || reference.SourceID == "" {
			return migrationReport{}, errors.New("invalid migration reference")
		}
		switch {
		case reference.Conflict:
			report.Conflicting++
		case len(reference.CandidateSceneIDs) > 1:
			report.Ambiguous++
		case reference.CanonicalSceneID == "":
			report.Orphaned++
		default:
			report.Resolvable++
		}
	}
	return report, nil
}

func importMigration(path string, current userState, payload json.RawMessage) (userState, error) {
	var command struct {
		IdempotencyKey   string               `json:"idempotencyKey"`
		DryRunDigest     string               `json:"dryRunDigest"`
		ExpectedRevision int64                `json:"expectedRevision"`
		References       []migrationReference `json:"references"`
		State            json.RawMessage      `json:"state"`
	}
	if json.Unmarshal(payload, &command) != nil || command.IdempotencyKey == "" || len(command.IdempotencyKey) > 160 ||
		len(command.References) > 10000 || command.DryRunDigest != migrationDigest(command.References) || len(command.State) > 1<<20 {
		return userState{}, errors.New("invalid migration import")
	}
	receiptPath := path + ".imports.json"
	receipts, err := readImportReceipts(receiptPath)
	if err != nil {
		return userState{}, err
	}
	if previous, exists := receipts[command.IdempotencyKey]; exists {
		return previous, nil
	}
	if command.ExpectedRevision != current.Revision {
		return userState{}, errors.New("migration revision conflict")
	}
	var updatedState json.RawMessage
	var mappedState map[string]any
	var state map[string]json.RawMessage
	if len(command.State) > 0 {
		if !json.Valid(command.State) || json.Unmarshal(command.State, &mappedState) != nil || mappedState == nil {
			return userState{}, errors.New("migration state is invalid")
		}
		updatedState = append(json.RawMessage(nil), command.State...)
	} else {
		if json.Unmarshal(current.State, &state) != nil {
			state = map[string]json.RawMessage{}
		}
	}
	for _, reference := range command.References {
		if reference.CanonicalSceneID == "" || reference.Conflict || len(reference.CandidateSceneIDs) > 1 {
			return userState{}, errors.New("migration import contains unresolved reference")
		}
		if containsLegacyID(mappedState, reference.SourceID) {
			return userState{}, errors.New("migration state contains a legacy identifier")
		}
		if len(command.State) == 0 && reference.Kind == "favorite" {
			var favorites []string
			_ = json.Unmarshal(state["favorites"], &favorites)
			if !contains(favorites, reference.CanonicalSceneID) {
				favorites = append(favorites, reference.CanonicalSceneID)
			}
			state["favorites"], _ = json.Marshal(favorites)
		}
	}
	if len(command.State) == 0 {
		updatedState, _ = json.Marshal(state)
	}
	updated := userState{Revision: current.Revision + 1, State: updatedState}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return userState{}, err
	}
	backup, _ := json.Marshal(current)
	if err := os.WriteFile(path+".backup."+safeKey(command.IdempotencyKey)+".json", backup, 0o600); err != nil {
		return userState{}, err
	}
	updatedPayload, _ := json.Marshal(updated)
	if err := os.WriteFile(path, updatedPayload, 0o600); err != nil {
		return userState{}, err
	}
	receipts[command.IdempotencyKey] = updated
	receiptPayload, _ := json.Marshal(receipts)
	if err := os.WriteFile(receiptPath, receiptPayload, 0o600); err != nil {
		return userState{}, err
	}
	if err := appendAudit(path, "migration_import", command.IdempotencyKey, updated.Revision); err != nil {
		return userState{}, err
	}
	return updated, nil
}

func containsLegacyID(value any, legacyID string) bool {
	if legacyID == "" {
		return true
	}
	switch typed := value.(type) {
	case string:
		return strings.Contains(typed, legacyID)
	case []any:
		for _, item := range typed {
			if containsLegacyID(item, legacyID) {
				return true
			}
		}
	case map[string]any:
		for key, item := range typed {
			if strings.Contains(key, legacyID) || containsLegacyID(item, legacyID) {
				return true
			}
		}
	}
	return false
}

func rollbackMigration(path string, current userState, payload json.RawMessage) (userState, error) {
	var command struct {
		IdempotencyKey   string `json:"idempotencyKey"`
		ExpectedRevision int64  `json:"expectedRevision"`
	}
	if json.Unmarshal(payload, &command) != nil || command.IdempotencyKey == "" ||
		command.ExpectedRevision != current.Revision {
		return userState{}, errors.New("invalid migration rollback")
	}
	backupPath := path + ".backup." + safeKey(command.IdempotencyKey) + ".json"
	backupPayload, err := os.ReadFile(backupPath)
	if err != nil {
		return userState{}, err
	}
	var previous userState
	if json.Unmarshal(backupPayload, &previous) != nil || !json.Valid(previous.State) {
		return userState{}, errors.New("migration backup is invalid")
	}
	previous.Revision = current.Revision + 1
	restored, _ := json.Marshal(previous)
	if err := os.WriteFile(path, restored, 0o600); err != nil {
		return userState{}, err
	}
	receipts, err := readImportReceipts(path + ".imports.json")
	if err != nil {
		return userState{}, err
	}
	delete(receipts, command.IdempotencyKey)
	receiptPayload, _ := json.Marshal(receipts)
	if err := os.WriteFile(path+".imports.json", receiptPayload, 0o600); err != nil {
		return userState{}, err
	}
	if err := os.Remove(backupPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return userState{}, err
	}
	if err := appendAudit(path, "migration_rollback", command.IdempotencyKey, previous.Revision); err != nil {
		return userState{}, err
	}
	return previous, nil
}

func acceptMigration(path string, current userState, payload json.RawMessage) (userState, error) {
	var command struct {
		IdempotencyKey   string `json:"idempotencyKey"`
		ExpectedRevision int64  `json:"expectedRevision"`
	}
	if json.Unmarshal(payload, &command) != nil || command.IdempotencyKey == "" ||
		command.ExpectedRevision != current.Revision {
		return userState{}, errors.New("invalid migration acceptance")
	}
	backupPath := path + ".backup." + safeKey(command.IdempotencyKey) + ".json"
	if _, err := os.Stat(backupPath); err != nil {
		return userState{}, err
	}
	if err := os.Remove(backupPath); err != nil {
		return userState{}, err
	}
	if err := appendAudit(path, "migration_accept", command.IdempotencyKey, current.Revision); err != nil {
		return userState{}, err
	}
	return current, nil
}

func eraseState(path string, current userState, payload json.RawMessage) (userState, error) {
	var command struct {
		ExpectedRevision int64 `json:"expectedRevision"`
	}
	if json.Unmarshal(payload, &command) != nil || command.ExpectedRevision != current.Revision {
		return userState{}, errors.New("invalid erasure request")
	}
	matches, err := filepath.Glob(path + ".*")
	if err != nil {
		return userState{}, err
	}
	for _, match := range matches {
		if err := os.Remove(match); err != nil && !errors.Is(err, os.ErrNotExist) {
			return userState{}, err
		}
	}
	erased := userState{Revision: current.Revision + 1, State: json.RawMessage(`{}`)}
	encoded, _ := json.Marshal(erased)
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		return userState{}, err
	}
	return erased, nil
}

func migrationDigest(references []migrationReference) string {
	payload, _ := json.Marshal(references)
	digest := sha256.Sum256(payload)
	return fmt.Sprintf("%x", digest[:])
}

func readImportReceipts(path string) (map[string]userState, error) {
	payload, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]userState{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := map[string]userState{}
	if json.Unmarshal(payload, &result) != nil {
		return nil, errors.New("migration receipts are invalid")
	}
	return result, nil
}

func safeKey(value string) string {
	digest := sha256.Sum256([]byte(value))
	return fmt.Sprintf("%x", digest[:8])
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

type auditEvent struct {
	Action      string `json:"action"`
	OperationID string `json:"operationId,omitempty"`
	Revision    int64  `json:"revision"`
}

func appendAudit(path, action, key string, revision int64) error {
	auditPath := path + ".audit.json"
	events, err := readAudit(auditPath)
	if err != nil {
		return err
	}
	if len(events) >= 1000 {
		events = append([]auditEvent(nil), events[len(events)-999:]...)
	}
	operationID := ""
	if key != "" {
		operationID = safeKey(key)
	}
	events = append(events, auditEvent{Action: action, OperationID: operationID, Revision: revision})
	payload, _ := json.Marshal(events)
	return os.WriteFile(auditPath, payload, 0o600)
}

func readAudit(path string) ([]auditEvent, error) {
	payload, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []auditEvent{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := []auditEvent{}
	if json.Unmarshal(payload, &result) != nil || len(result) > 1000 {
		return nil, errors.New("user-data audit is invalid")
	}
	return result, nil
}

func readState(path string) (userState, error) {
	payload, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return userState{State: json.RawMessage(`{}`)}, nil
	}
	if err != nil {
		return userState{}, err
	}
	var state userState
	if json.Unmarshal(payload, &state) != nil || state.Revision < 0 || !json.Valid(state.State) {
		return userState{}, errors.New("stored state is invalid")
	}
	return state, nil
}
