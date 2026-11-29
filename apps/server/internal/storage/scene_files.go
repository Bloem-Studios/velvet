package storage

import (
	"context"
	"fmt"
)

// SceneFileLocation connects one catalog rendition to a source-relative file.
// Callers must restrict this inventory detail to administrators.
type SceneFileLocation struct {
	EditionID, PresentationID, RenditionID string
	LocationID, SourceID, SourceName       string
	RelativePath                           string
	Available                              bool
	SizeBytes                              int64
}

func (database *Database) ListSceneFileLocations(ctx context.Context, sceneID string) ([]SceneFileLocation, error) {
	graph, err := database.GetCanonicalSceneGraph(ctx, sceneID)
	if err != nil {
		return nil, err
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT e.id,p.id,r.id,fl.id,
		fl.source_id,src.name,fl.relative_path,fl.available,fl.size_bytes
		FROM editions e JOIN presentations p ON p.edition_id=e.id
		JOIN renditions r ON r.presentation_id=p.id
		JOIN file_locations fl ON fl.blob_id=r.blob_id AND fl.library_id=?
		JOIN library_sources src ON src.id=fl.source_id
		WHERE e.scene_id=? ORDER BY e.position,p.position,r.position,src.name,fl.relative_path,fl.id`),
		graph.Library.ID, graph.Scene.ID)
	if err != nil {
		return nil, fmt.Errorf("list scene file locations: %w", err)
	}
	defer rows.Close()
	files := make([]SceneFileLocation, 0)
	for rows.Next() {
		var file SceneFileLocation
		if err := rows.Scan(&file.EditionID, &file.PresentationID, &file.RenditionID,
			&file.LocationID, &file.SourceID, &file.SourceName, &file.RelativePath,
			&file.Available, &file.SizeBytes); err != nil {
			return nil, fmt.Errorf("scan scene file location: %w", err)
		}
		files = append(files, file)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scene file locations: %w", err)
	}
	return files, nil
}
