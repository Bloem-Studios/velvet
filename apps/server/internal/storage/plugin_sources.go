package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"github.com/Velvet-Project/velvet-server/internal/pluginsources"
)

func (database *Database) EnsureOfficialPluginSource(ctx context.Context, url string) error {
	_, err := database.sql.ExecContext(ctx, database.bind(`INSERT INTO plugin_sources (id,name,url,enabled,official) VALUES (?,?,?,?,?) ON CONFLICT (id) DO UPDATE SET url=excluded.url,enabled=excluded.enabled,official=excluded.official`), pluginsources.OfficialID, "Velvet Project", url, true, true)
	return err
}
func (database *Database) ListPluginSources(ctx context.Context) ([]pluginsources.Source, error) {
	rows, err := database.sql.QueryContext(ctx, `SELECT id,name,url,enabled,official FROM plugin_sources ORDER BY official DESC,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []pluginsources.Source{}
	for rows.Next() {
		var item pluginsources.Source
		if err := rows.Scan(&item.ID, &item.Name, &item.URL, &item.Enabled, &item.Official); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
func (database *Database) AddPluginSource(ctx context.Context, name, url string) (pluginsources.Source, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return pluginsources.Source{}, err
	}
	item := pluginsources.Source{ID: hex.EncodeToString(bytes[:]), Name: name, URL: url, Enabled: true}
	result, err := database.sql.ExecContext(ctx, database.bind(`INSERT INTO plugin_sources (id,name,url,enabled,official) VALUES (?,?,?,?,?) ON CONFLICT (url) DO NOTHING`), item.ID, name, url, true, false)
	if err != nil {
		return pluginsources.Source{}, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return pluginsources.Source{}, err
	}
	if n == 0 {
		return pluginsources.Source{}, pluginsources.ErrConflict
	}
	return item, nil
}
func (database *Database) SetPluginSourceEnabled(ctx context.Context, id string, enabled bool) (pluginsources.Source, error) {
	if id == pluginsources.OfficialID && !enabled {
		return pluginsources.Source{}, pluginsources.ErrOfficial
	}
	var item pluginsources.Source
	err := database.sql.QueryRowContext(ctx, database.bind(`UPDATE plugin_sources SET enabled=? WHERE id=? RETURNING id,name,url,enabled,official`), enabled, id).Scan(&item.ID, &item.Name, &item.URL, &item.Enabled, &item.Official)
	if errors.Is(err, sql.ErrNoRows) {
		err = pluginsources.ErrNotFound
	}
	return item, err
}
func (database *Database) RemovePluginSource(ctx context.Context, id string) error {
	if id == pluginsources.OfficialID {
		return pluginsources.ErrOfficial
	}
	result, err := database.sql.ExecContext(ctx, database.bind(`DELETE FROM plugin_sources WHERE id=? AND official=FALSE`), id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return pluginsources.ErrNotFound
	}
	return nil
}
