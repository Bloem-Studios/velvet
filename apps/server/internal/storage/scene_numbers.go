package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Scene numbers: a stable, collision-free positive integer per
// scene for players that key their state by a number, such as DeoVR's video
// id. A scene gets the next unused number the first time one is asked for;
// a number is never reused, so its row outlives the scene.

// ErrSceneNumberNotFound reports a scene number no scene holds.
var ErrSceneNumberNotFound = errors.New("scene number not found")

// maxSceneNumberAttempts bounds the retries of a number lost to a concurrent
// assignment. Each lost attempt means another assignment succeeded.
const maxSceneNumberAttempts = 8

// EnsureSceneNumericID returns the scene's number, assigning the next one on
// first use. It returns ErrSceneNotFound for a scene that does not exist.
//
// Only contention is retried: a unique violation (another server numbered
// this scene, whose number is read back, or took the number this one tried)
// or a serialization failure, a few times with a short backoff. Any other
// error fails at once, so a read-only or broken database never loops. No
// lock is held while waiting: the unique constraints decide every race.
func (database *Database) EnsureSceneNumericID(ctx context.Context, sceneID string) (int64, error) {
	sceneID = strings.TrimSpace(sceneID)
	if sceneID == "" {
		return 0, ErrSceneNotFound
	}
	if number, err := database.sceneNumericID(ctx, sceneID); err == nil || !errors.Is(err, sql.ErrNoRows) {
		return number, err
	}
	var lastErr error
	for attempt := range maxSceneNumberAttempts {
		number, err := database.assignSceneNumericID(ctx, sceneID)
		if err == nil || errors.Is(err, ErrSceneNotFound) {
			return number, err
		}
		if !sceneNumberContention(err) {
			return 0, fmt.Errorf("assign scene number: %w", err)
		}
		lastErr = err
		if winner, readErr := database.sceneNumericID(ctx, sceneID); readErr == nil {
			return winner, nil
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, fmt.Errorf("assign scene number: %w", ctx.Err())
		case <-timer.C:
		}
	}
	return 0, fmt.Errorf("assign scene number after %d attempts: %w", maxSceneNumberAttempts, lastErr)
}

// sceneNumberContention reports an error a concurrent assignment causes: a
// unique violation (SQLSTATE 23505) or a serialization failure (40001).
func sceneNumberContention(err error) bool {
	message := strings.ToLower(err.Error())
	return isUniqueConstraintError(err) || strings.Contains(message, "sqlstate 23505") ||
		strings.Contains(message, "sqlstate 40001") || strings.Contains(message, "could not serialize")
}

func (database *Database) sceneNumericID(ctx context.Context, sceneID string) (int64, error) {
	var number int64
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT numeric_id FROM scene_numeric_ids WHERE scene_id=?`),
		sceneID).Scan(&number)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read scene number: %w", err)
	}
	return number, err
}

// assignSceneNumericID numbers one scene in a transaction. A concurrent
// assignment of the same number fails the insert, and the caller retries.
func (database *Database) assignSceneNumericID(ctx context.Context, sceneID string) (int64, error) {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var number int64
	err = tx.QueryRowContext(ctx, database.bind(`SELECT numeric_id FROM scene_numeric_ids WHERE scene_id=?`),
		sceneID).Scan(&number)
	if err == nil {
		return number, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM scenes WHERE id=?)`),
		sceneID).Scan(&exists); err != nil {
		return 0, err
	}
	if !exists {
		return 0, ErrSceneNotFound
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(numeric_id),0)+1 FROM scene_numeric_ids`).
		Scan(&number); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO scene_numeric_ids (numeric_id,scene_id,created_at)
		VALUES (?,?,?)`), number, sceneID, formatTime(time.Now().UTC())); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return number, nil
}

// ResolveSceneNumericID returns the scene that holds a number. A number whose
// scene was deleted, or never assigned, is ErrSceneNumberNotFound.
func (database *Database) ResolveSceneNumericID(ctx context.Context, number int64) (string, error) {
	var sceneID string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT numbers.scene_id FROM scene_numeric_ids numbers
		JOIN scenes ON scenes.id=numbers.scene_id WHERE numbers.numeric_id=?`), number).Scan(&sceneID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSceneNumberNotFound
	}
	if err != nil {
		return "", fmt.Errorf("resolve scene number: %w", err)
	}
	return sceneID, nil
}

// hydrateSceneProjections fills each scene's distinct presentation
// projections in one query.
// PresentationFormat is the frame format of one of a scene's presentations:
// what a player needs to know whether it can show it.
type PresentationFormat struct {
	Projection   string `json:"projection"`
	StereoLayout string `json:"stereoLayout"`
	EyeOrder     string `json:"eyeOrder"`
	LensProfile  string `json:"lensProfile,omitempty"`
}

func (database *Database) hydrateSceneProjections(ctx context.Context, scenes []Scene) error {
	if len(scenes) == 0 {
		return nil
	}
	arguments := make([]any, len(scenes))
	indexes := make(map[string]int, len(scenes))
	for index := range scenes {
		arguments[index] = scenes[index].ID
		indexes[scenes[index].ID] = index
		scenes[index].Projections = []string{}
		scenes[index].PresentationFormats = []PresentationFormat{}
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT DISTINCT editions.scene_id,presentations.projection,
		presentations.stereo_layout,presentations.eye_order,presentations.lens_profile
		FROM presentations JOIN editions ON editions.id=presentations.edition_id
		WHERE editions.scene_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(scenes)), ",")+`)
		ORDER BY editions.scene_id,presentations.projection,presentations.stereo_layout,presentations.eye_order,
			presentations.lens_profile`), arguments...)
	if err != nil {
		return fmt.Errorf("read scene projections: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sceneID string
		var format PresentationFormat
		if err := rows.Scan(&sceneID, &format.Projection, &format.StereoLayout, &format.EyeOrder,
			&format.LensProfile); err != nil {
			return fmt.Errorf("scan scene projection: %w", err)
		}
		index, ok := indexes[sceneID]
		if !ok {
			continue
		}
		scene := &scenes[index]
		scene.PresentationFormats = append(scene.PresentationFormats, format)
		if count := len(scene.Projections); count == 0 || scene.Projections[count-1] != format.Projection {
			scene.Projections = append(scene.Projections, format.Projection)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate scene projections: %w", err)
	}
	return nil
}
