package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrSubtitleNotFound = errors.New("subtitle not found")
var ErrSubtitleInvalid = errors.New("invalid subtitle")

type SceneSubtitle struct {
	ID         string    `json:"id"`
	LibraryID  string    `json:"libraryId"`
	SceneID    string    `json:"sceneId"`
	Label      string    `json:"label"`
	Language   string    `json:"language"`
	ContentRef string    `json:"-"`
	SHA256     string    `json:"sha256"`
	SizeBytes  int64     `json:"sizeBytes"`
	CreatedAt  time.Time `json:"createdAt"`
}

func (database *Database) subtitleScene(ctx context.Context, libraryID, sceneID string) (string, error) {
	graph, err := database.GetCanonicalSceneGraph(ctx, sceneID)
	if err != nil {
		return "", err
	}
	if graph.Library.ID != libraryID {
		return "", ErrSceneNotFound
	}
	return graph.Scene.ID, nil
}
func (database *Database) ListSceneSubtitles(ctx context.Context, libraryID, sceneID string) ([]SceneSubtitle, error) {
	id, err := database.subtitleScene(ctx, libraryID, sceneID)
	if err != nil {
		return nil, err
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT id,library_id,scene_id,label,language,content_ref,sha256,size_bytes,created_at FROM scene_subtitles WHERE library_id=? AND scene_id=? ORDER BY created_at,id`), libraryID, id)
	if err != nil {
		return nil, fmt.Errorf("list scene subtitles: %w", err)
	}
	defer rows.Close()
	values := []SceneSubtitle{}
	for rows.Next() {
		v, err := scanSubtitle(rows)
		if err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	return values, rows.Err()
}
func scanSubtitle(row interface{ Scan(...any) error }) (SceneSubtitle, error) {
	var value SceneSubtitle
	var created string
	err := row.Scan(&value.ID, &value.LibraryID, &value.SceneID, &value.Label, &value.Language, &value.ContentRef, &value.SHA256, &value.SizeBytes, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrSubtitleNotFound
	}
	if err != nil {
		return value, err
	}
	value.CreatedAt, err = parseTime(created)
	return value, err
}
func (database *Database) PutSceneSubtitle(ctx context.Context, value SceneSubtitle) (SceneSubtitle, error) {
	sceneID, err := database.subtitleScene(ctx, value.LibraryID, value.SceneID)
	if err != nil {
		return SceneSubtitle{}, err
	}
	value.SceneID = sceneID
	if value.Label == "" || len(value.Label) > 240 || value.Language == "" || len(value.Language) > 63 || len(value.SHA256) != 64 || value.ContentRef == "" || value.SizeBytes < 1 || value.SizeBytes > 2<<20 {
		return SceneSubtitle{}, ErrSubtitleInvalid
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return SceneSubtitle{}, err
	}
	defer tx.Rollback()
	// Serialize bounded attachment publication, including concurrent uploads.
	if _, err = tx.ExecContext(ctx, database.bind(`UPDATE scenes SET updated_at=updated_at WHERE id=?`), sceneID); err != nil {
		return SceneSubtitle{}, err
	}
	prior, err := scanSubtitle(tx.QueryRowContext(ctx, database.bind(`SELECT id,library_id,scene_id,label,language,content_ref,sha256,size_bytes,created_at FROM scene_subtitles WHERE scene_id=? AND sha256=? AND language=?`), sceneID, value.SHA256, value.Language))
	if err == nil {
		return prior, tx.Commit()
	}
	if !errors.Is(err, ErrSubtitleNotFound) {
		return SceneSubtitle{}, err
	}
	var count int
	if err = tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM scene_subtitles WHERE scene_id=?`), sceneID).Scan(&count); err != nil {
		return SceneSubtitle{}, err
	}
	if count >= 100 {
		return SceneSubtitle{}, ErrSubtitleInvalid
	}
	value.ID, err = newUUIDv7()
	if err != nil {
		return SceneSubtitle{}, err
	}
	value.CreatedAt = time.Now().UTC()
	_, err = tx.ExecContext(ctx, database.bind(`INSERT INTO scene_subtitles (id,library_id,scene_id,label,language,content_ref,sha256,size_bytes,created_at) VALUES (?,?,?,?,?,?,?,?,?)`), value.ID, value.LibraryID, value.SceneID, strings.TrimSpace(value.Label), value.Language, value.ContentRef, value.SHA256, value.SizeBytes, formatTime(value.CreatedAt))
	if err != nil {
		return SceneSubtitle{}, err
	}
	if err = database.enqueueCatalogChangedTx(ctx, tx, "catalog.subtitles", []byte(`{"operation":"attached"}`)); err != nil {
		return SceneSubtitle{}, err
	}
	return value, tx.Commit()
}
func (database *Database) GetSceneSubtitle(ctx context.Context, libraryID, sceneID, id string) (SceneSubtitle, error) {
	canonical, err := database.subtitleScene(ctx, libraryID, sceneID)
	if err != nil {
		return SceneSubtitle{}, err
	}
	return scanSubtitle(database.sql.QueryRowContext(ctx, database.bind(`SELECT id,library_id,scene_id,label,language,content_ref,sha256,size_bytes,created_at FROM scene_subtitles WHERE id=? AND scene_id=? AND library_id=?`), id, canonical, libraryID))
}
func (database *Database) DeleteSceneSubtitle(ctx context.Context, libraryID, sceneID, id string) error {
	canonical, err := database.subtitleScene(ctx, libraryID, sceneID)
	if err != nil {
		return err
	}
	result, err := database.sql.ExecContext(ctx, database.bind(`DELETE FROM scene_subtitles WHERE id=? AND library_id=? AND scene_id=?`), id, libraryID, canonical)
	if err != nil {
		return err
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return ErrSubtitleNotFound
	}
	return nil
}
