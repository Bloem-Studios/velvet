package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Nil means leave the field alone. Empty values are intentional overrides, not
// resets. ResetFields explicitly removes only the named overrides.
type SceneMetadataPatch struct {
	Description  *string            `json:"description,omitempty"`
	ReleaseDate  *string            `json:"releaseDate,omitempty"`
	StudioCode   *string            `json:"studioCode,omitempty"`
	Director     *string            `json:"director,omitempty"`
	URLs         *[]string          `json:"urls,omitempty"`
	CustomFields *map[string]string `json:"customFields,omitempty"`
	ResetFields  []string           `json:"resetFields,omitempty"`
}

type sceneMetadataField string

const (
	sceneMetadataDescription  sceneMetadataField = "description"
	sceneMetadataReleaseDate  sceneMetadataField = "releaseDate"
	sceneMetadataStudioCode   sceneMetadataField = "studioCode"
	sceneMetadataDirector     sceneMetadataField = "director"
	sceneMetadataURLs         sceneMetadataField = "urls"
	sceneMetadataCustomFields sceneMetadataField = "customFields"
)

func parseSceneMetadataField(value string) (sceneMetadataField, bool) {
	field := sceneMetadataField(value)
	switch field {
	case sceneMetadataDescription, sceneMetadataReleaseDate, sceneMetadataStudioCode,
		sceneMetadataDirector, sceneMetadataURLs, sceneMetadataCustomFields:
		return field, true
	default:
		return "", false
	}
}

func (patch SceneMetadataPatch) values() (map[sceneMetadataField]string, error) {
	invalid := func() (map[sceneMetadataField]string, error) {
		return nil, fmt.Errorf("%w: invalid scene metadata", ErrInvalidCanonicalGraph)
	}
	values := map[sceneMetadataField]string{}
	for field, value := range map[sceneMetadataField]*string{
		sceneMetadataDescription: patch.Description,
		sceneMetadataReleaseDate: patch.ReleaseDate,
		sceneMetadataStudioCode:  patch.StudioCode,
		sceneMetadataDirector:    patch.Director,
	} {
		if value == nil {
			continue
		}
		limit := 500
		if field == sceneMetadataDescription {
			limit = 20000
		}
		if len(*value) > limit {
			return invalid()
		}
		if field == sceneMetadataReleaseDate && *value != "" {
			if _, err := time.Parse("2006-01-02", *value); err != nil {
				return invalid()
			}
		}
		encoded, _ := json.Marshal(*value)
		values[field] = string(encoded)
	}
	if patch.URLs != nil {
		if len(*patch.URLs) > 100 {
			return invalid()
		}
		urls := []string{}
		seen := map[string]bool{}
		for _, value := range *patch.URLs {
			value = strings.TrimSpace(value)
			if !validSceneURL(value) {
				return invalid()
			}
			if !seen[value] {
				urls = append(urls, value)
				seen[value] = true
			}
		}
		encoded, _ := json.Marshal(urls)
		values[sceneMetadataURLs] = string(encoded)
	}
	if patch.CustomFields != nil {
		if len(*patch.CustomFields) > 50 {
			return invalid()
		}
		for key, value := range *patch.CustomFields {
			if strings.TrimSpace(key) == "" || len(key) > 120 || len(value) > 2000 {
				return invalid()
			}
		}
		encoded, _ := json.Marshal(*patch.CustomFields)
		values[sceneMetadataCustomFields] = string(encoded)
	}
	if len(patch.ResetFields) > 6 {
		return invalid()
	}
	for _, field := range patch.ResetFields {
		metadataField, ok := parseSceneMetadataField(field)
		if !ok {
			return invalid()
		}
		if _, exists := values[metadataField]; exists {
			return invalid()
		}
	}
	return values, nil
}

func (database *Database) writeSceneMetadataOverrides(ctx context.Context, tx *sql.Tx, sceneID, actor string, resets []string, values map[sceneMetadataField]string) error {
	if actor == "" {
		actor = "system:catalog"
	}
	if len(actor) > 191 {
		return ErrInvalidCanonicalGraph
	}
	for _, field := range resets {
		metadataField, _ := parseSceneMetadataField(field)
		fieldName := string(metadataField)
		var prior string
		err := tx.QueryRowContext(ctx, database.bind(`SELECT value_json FROM scene_metadata_overrides WHERE scene_id=? AND field_name=?`), sceneID, fieldName).Scan(&prior)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read scene metadata override for reset: %w", err)
		}
		if err := database.recordSceneMetadataOverrideTx(ctx, tx, sceneID, fieldName, prior, "reset", actor); err != nil {
			return fmt.Errorf("record scene metadata override reset: %w", err)
		}
		if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM scene_metadata_overrides WHERE scene_id=? AND field_name=?`), sceneID, fieldName); err != nil {
			return fmt.Errorf("delete reset scene metadata override: %w", err)
		}
	}
	for field, value := range values {
		fieldName := string(field)
		var prior string
		err := tx.QueryRowContext(ctx, database.bind(`SELECT value_json FROM scene_metadata_overrides WHERE scene_id=? AND field_name=?`), sceneID, fieldName).Scan(&prior)
		if err == nil && prior == value {
			continue
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read prior scene metadata override: %w", err)
		}
		if err := database.recordSceneMetadataOverrideTx(ctx, tx, sceneID, fieldName, value, "set", actor); err != nil {
			return fmt.Errorf("record scene metadata override set: %w", err)
		}
		if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM scene_metadata_overrides WHERE scene_id=? AND field_name=?`), sceneID, fieldName); err != nil {
			return fmt.Errorf("replace scene metadata override: %w", err)
		}
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO scene_metadata_overrides (scene_id,field_name,value_json,updated_at) VALUES (?,?,?,?)`), sceneID, fieldName, value, formatTime(time.Now().UTC())); err != nil {
			return fmt.Errorf("store scene metadata override: %w", err)
		}
	}
	return nil
}

type SceneMetadataOverrideEvent struct {
	ID, SceneID, Field, Action, Actor string
	ValueJSON                         json.RawMessage
	CreatedAt                         time.Time
}

func (database *Database) recordSceneMetadataOverrideTx(ctx context.Context, tx *sql.Tx, sceneID, field, value, action, actor string) error {
	id, err := newUUIDv7()
	if err != nil {
		return fmt.Errorf("create scene metadata override event ID: %w", err)
	}
	_, err = tx.ExecContext(ctx, database.bind(`INSERT INTO scene_metadata_override_history
		(id,scene_id,field_name,value_json,action,actor,created_at) VALUES (?,?,?,?,?,?,?)`),
		id, sceneID, field, value, action, actor, formatTime(time.Now().UTC()))
	if err != nil {
		return fmt.Errorf("record scene metadata override event: %w", err)
	}
	return nil
}

func (database *Database) ListSceneMetadataOverrideHistory(ctx context.Context, sceneID, field string) ([]SceneMetadataOverrideEvent, error) {
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT id,scene_id,field_name,value_json,action,actor,created_at
		FROM scene_metadata_override_history WHERE scene_id=? AND field_name=? ORDER BY created_at,id`), sceneID, field)
	if err != nil {
		return nil, fmt.Errorf("list scene metadata override history: %w", err)
	}
	defer rows.Close()
	result := []SceneMetadataOverrideEvent{}
	for rows.Next() {
		var event SceneMetadataOverrideEvent
		var value, created string
		if err := rows.Scan(&event.ID, &event.SceneID, &event.Field, &value, &event.Action, &event.Actor, &created); err != nil {
			return nil, fmt.Errorf("scan scene metadata override event: %w", err)
		}
		event.ValueJSON = json.RawMessage(value)
		if event.CreatedAt, err = parseTime(created); err != nil {
			return nil, fmt.Errorf("parse scene metadata override event time: %w", err)
		}
		result = append(result, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scene metadata override history: %w", err)
	}
	return result, nil
}

func validSceneURL(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && len(value) <= 2048 && parsed.Hostname() != "" && parsed.User == nil &&
		(parsed.Scheme == "https" || parsed.Scheme == "http")
}

func sceneClaimURLs(encoded string) []string {
	var values []json.RawMessage
	if json.Unmarshal([]byte(encoded), &values) != nil {
		return nil
	}
	result := []string{}
	for _, value := range values {
		var raw string
		if json.Unmarshal(value, &raw) != nil {
			var item struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(value, &item) != nil {
				continue
			}
			raw = item.URL
		}
		raw = strings.TrimSpace(raw)
		if validSceneURL(raw) {
			result = append(result, raw)
		}
	}
	return result
}

// sceneURLKey compares web links while leaving the displayed URL untouched.
func sceneURLKey(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return raw
	}
	host := strings.TrimPrefix(strings.ToLower(parsed.Host), "www.")
	key := "http://" + host + strings.TrimSuffix(parsed.EscapedPath(), "/")
	if parsed.RawQuery != "" || parsed.ForceQuery {
		key += "?" + parsed.RawQuery
	}
	if _, fragment, present := strings.Cut(raw, "#"); present {
		key += "#" + fragment
	}
	return key
}

func appendSceneURLs(result, candidates []string, seen map[string]struct{}) []string {
	for _, candidate := range candidates {
		if len(result) == 100 {
			break
		}
		key := sceneURLKey(candidate)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, candidate)
	}
	return result
}
