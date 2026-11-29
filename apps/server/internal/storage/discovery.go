package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type DiscoveryKind string

const (
	DiscoveryScene     DiscoveryKind = "scene"
	DiscoveryImage     DiscoveryKind = "image"
	DiscoveryGallery   DiscoveryKind = "gallery"
	DiscoveryPerformer DiscoveryKind = "performer"
	DiscoveryStudio    DiscoveryKind = "studio"
	DiscoveryTag       DiscoveryKind = "tag"
	DiscoveryGroup     DiscoveryKind = "group"
	DiscoveryMarker    DiscoveryKind = "marker"
	DiscoveryFile      DiscoveryKind = "file"
	DiscoveryFolder    DiscoveryKind = "folder"
)

var ErrDiscoveryInvalid = errors.New("invalid catalog discovery request")

var allDiscoveryKinds = []DiscoveryKind{
	DiscoveryScene, DiscoveryImage, DiscoveryGallery, DiscoveryPerformer, DiscoveryStudio,
	DiscoveryTag, DiscoveryGroup, DiscoveryMarker, DiscoveryFile, DiscoveryFolder,
}

type SearchCatalogParams struct {
	LibraryID          string
	TargetID           string
	Query              string
	QueryMode          string
	DescriptionState   string
	ParentID           string
	IncludeDescendants bool
	Kinds              []DiscoveryKind
	Sort               string
	Direction          string
	AfterValue         string
	AfterKind          DiscoveryKind
	AfterID            string
	HasCursor          bool
	Limit              int
}

type DiscoveryResult struct {
	Kind                           DiscoveryKind
	ID, Title, Subtitle, SortValue string
	CreatedAt, UpdatedAt           time.Time
	// MatchedAlias is, for a performer, studio, tag or group the query matched by an alias and
	// not its name or description, the alias that matched.
	MatchedAlias string
}

type DiscoveryCount struct {
	Kind  DiscoveryKind
	Total int64
}

type DiscoveryPage struct {
	Items   []DiscoveryResult
	Counts  []DiscoveryCount
	HasMore bool
}

type CatalogStatistics struct {
	Scenes             int64 `json:"scenes"`
	Editions           int64 `json:"editions"`
	Presentations      int64 `json:"presentations"`
	Renditions         int64 `json:"renditions"`
	Blobs              int64 `json:"blobs"`
	Locations          int64 `json:"locations"`
	AvailableLocations int64 `json:"availableLocations"`
	AvailableBytes     int64 `json:"availableBytes"`
	Images             int64 `json:"images"`
	Galleries          int64 `json:"galleries"`
	Performers         int64 `json:"performers"`
	Studios            int64 `json:"studios"`
	Tags               int64 `json:"tags"`
	Groups             int64 `json:"groups"`
	Markers            int64 `json:"markers"`
}

func (database *Database) SearchCatalog(ctx context.Context, params SearchCatalogParams) (DiscoveryPage, error) {
	params.LibraryID = strings.TrimSpace(params.LibraryID)
	params.TargetID = strings.TrimSpace(params.TargetID)
	params.Query = strings.TrimSpace(params.Query)
	params.QueryMode = strings.ToLower(strings.TrimSpace(params.QueryMode))
	params.DescriptionState = strings.ToLower(strings.TrimSpace(params.DescriptionState))
	params.ParentID = strings.TrimSpace(params.ParentID)
	params.Sort = strings.TrimSpace(params.Sort)
	params.Direction = strings.ToLower(strings.TrimSpace(params.Direction))
	if len(params.Kinds) == 0 {
		params.Kinds = append([]DiscoveryKind(nil), allDiscoveryKinds...)
	}
	if params.Sort == "" {
		params.Sort = "name"
	}
	if params.Direction == "" {
		params.Direction = "asc"
	}
	if params.QueryMode == "" {
		params.QueryMode = "contains"
	}
	if params.DescriptionState == "" {
		params.DescriptionState = "any"
	}
	if params.LibraryID == "" || len(params.Query) > 500 || params.Limit < 1 || params.Limit > 200 ||
		(params.TargetID != "" && !isUUID(params.TargetID)) ||
		(params.Sort != "name" && params.Sort != "created_at" && params.Sort != "updated_at") ||
		(params.QueryMode != "contains" && params.QueryMode != "prefix" && params.QueryMode != "equals") ||
		(params.DescriptionState != "any" && params.DescriptionState != "present" && params.DescriptionState != "missing") ||
		(params.Direction != "asc" && params.Direction != "desc") || !validDiscoveryKinds(params.Kinds) ||
		(params.IncludeDescendants && params.ParentID == "") ||
		(params.ParentID != "" && !onlyEntityDiscoveryKinds(params.Kinds)) ||
		(params.HasCursor && (params.AfterValue == "" || !validDiscoveryKind(params.AfterKind) || strings.TrimSpace(params.AfterID) == "")) {
		return DiscoveryPage{}, ErrDiscoveryInvalid
	}
	if _, err := database.GetLibrary(ctx, params.LibraryID); err != nil {
		return DiscoveryPage{}, err
	}
	if params.ParentID != "" {
		var parentID string
		if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT id FROM catalog_entities
			WHERE library_id=? AND id=?`), params.LibraryID, params.ParentID).Scan(&parentID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return DiscoveryPage{}, ErrCatalogEntityNotFound
			}
			return DiscoveryPage{}, fmt.Errorf("validate catalog discovery hierarchy root: %w", err)
		}
	}

	base, baseArgs := discoveryUnion(params)
	conditions := make([]string, 0, 3)
	args := append([]any(nil), baseArgs...)
	if params.Query != "" {
		literal := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.ToLower(params.Query))
		match := literal
		if params.QueryMode == "contains" {
			match = "%" + literal + "%"
		} else if params.QueryMode == "prefix" {
			match += "%"
		}
		condition := `LOWER(title) LIKE ? ESCAPE '!' OR LOWER(subtitle) LIKE ? ESCAPE '!'
			OR LOWER(search_extra) LIKE ? ESCAPE '!'`
		args = append(args, match, match, match)
		if searchesAliases(params.Query) {
			// A performer, studio, tag or group also matches by an alias, in the same mode, from
			// aliasSearchMinimumLength characters.
			aliasLiteral := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(searchMatchKey(params.Query))
			aliasMatch := aliasLiteral
			if params.QueryMode == "contains" {
				aliasMatch = "%" + aliasLiteral + "%"
			} else if params.QueryMode == "prefix" {
				aliasMatch += "%"
			}
			condition += ` OR id IN (` + aliasMatchSQL + `)`
			args = append(args, aliasMatch, aliasMatch)
		}
		conditions = append(conditions, `(`+condition+`)`)
	}
	if params.TargetID != "" {
		conditions = append(conditions, "id=?")
		args = append(args, params.TargetID)
	}
	if params.DescriptionState != "any" {
		conditions = append(conditions, "description_present=?")
		args = append(args, params.DescriptionState == "present")
	}
	where := ""
	if len(conditions) != 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}

	counts, err := database.discoveryCounts(ctx, base, where, args)
	if err != nil {
		return DiscoveryPage{}, err
	}
	sortColumn := map[string]string{"name": "sort_name", "created_at": "created_at", "updated_at": "updated_at"}[params.Sort]
	pageWhere := where
	pageArgs := append([]any(nil), args...)
	if params.HasCursor {
		operator := ">"
		if params.Direction == "desc" {
			operator = "<"
		}
		connector := " WHERE "
		if pageWhere != "" {
			connector = " AND "
		}
		pageWhere += connector + fmt.Sprintf(`(%s %s ? OR (%s = ? AND (kind %s ? OR (kind = ? AND id %s ?))))`,
			sortColumn, operator, sortColumn, operator, operator)
		pageArgs = append(pageArgs, params.AfterValue, params.AfterValue, params.AfterKind,
			params.AfterKind, params.AfterID)
	}
	direction := strings.ToUpper(params.Direction)
	query := `WITH discovery AS (` + base + `) SELECT kind,id,title,subtitle,created_at,updated_at,` + sortColumn + `
		FROM discovery` + pageWhere + ` ORDER BY ` + sortColumn + ` ` + direction + `,kind ` + direction +
		`,id ` + direction + ` LIMIT ?`
	pageArgs = append(pageArgs, params.Limit+1)
	rows, err := database.sql.QueryContext(ctx, database.bind(query), pageArgs...)
	if err != nil {
		return DiscoveryPage{}, fmt.Errorf("search catalog: %w", err)
	}
	defer rows.Close()
	items := make([]DiscoveryResult, 0, params.Limit+1)
	for rows.Next() {
		var item DiscoveryResult
		var createdAt, updatedAt string
		if err := rows.Scan(&item.Kind, &item.ID, &item.Title, &item.Subtitle, &createdAt, &updatedAt,
			&item.SortValue); err != nil {
			return DiscoveryPage{}, fmt.Errorf("scan catalog search result: %w", err)
		}
		if item.CreatedAt, err = parseTime(createdAt); err != nil {
			return DiscoveryPage{}, fmt.Errorf("parse catalog search creation time: %w", err)
		}
		if item.UpdatedAt, err = parseTime(updatedAt); err != nil {
			return DiscoveryPage{}, fmt.Errorf("parse catalog search update time: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return DiscoveryPage{}, fmt.Errorf("iterate catalog search results: %w", err)
	}
	hasMore := len(items) > params.Limit
	if hasMore {
		items = items[:params.Limit]
	}
	if err := database.fillDiscoveryMatchedAliases(ctx, items, params); err != nil {
		return DiscoveryPage{}, err
	}
	return DiscoveryPage{Items: items, Counts: counts, HasMore: hasMore}, nil
}

// fillDiscoveryMatchedAliases sets MatchedAlias on the entity results the query matched by an alias
// and not by their name or description.
func (database *Database) fillDiscoveryMatchedAliases(ctx context.Context, items []DiscoveryResult, params SearchCatalogParams) error {
	query := strings.ToLower(strings.TrimSpace(params.Query))
	if query == "" || !searchesAliases(query) {
		return nil
	}
	textMatches := func(text string) bool {
		text = strings.ToLower(text)
		switch params.QueryMode {
		case "contains":
			return strings.Contains(text, query)
		case "prefix":
			return strings.HasPrefix(text, query)
		default:
			return text == query
		}
	}
	ids, indexes := []string{}, []int{}
	for index, item := range items {
		switch item.Kind {
		case DiscoveryPerformer, DiscoveryStudio, DiscoveryTag, DiscoveryGroup:
			if !textMatches(item.Title) && !textMatches(item.Subtitle) {
				ids, indexes = append(ids, item.ID), append(indexes, index)
			}
		}
	}
	matched, err := database.matchedAliases(ctx, ids, params.Query, params.QueryMode)
	if err != nil {
		return err
	}
	for _, index := range indexes {
		items[index].MatchedAlias = matched[items[index].ID]
	}
	return nil
}

func isUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index, char := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if char != '-' {
				return false
			}
			continue
		}
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')) {
			return false
		}
	}
	return true
}

func discoveryUnion(params SearchCatalogParams) (string, []any) {
	selected := make(map[DiscoveryKind]bool, len(params.Kinds))
	for _, kind := range params.Kinds {
		selected[kind] = true
	}
	parts := make([]string, 0, len(params.Kinds))
	args := make([]any, 0, len(params.Kinds)*2)
	add := func(kind DiscoveryKind, statement string, values ...any) {
		if !selected[kind] {
			return
		}
		parts = append(parts, statement)
		args = append(args, values...)
	}
	add(DiscoveryScene, `SELECT 'scene' AS kind,id,title,'' AS subtitle,created_at,updated_at,LOWER(title) AS sort_name,'' AS search_extra,false AS description_present
		FROM scenes s WHERE library_id=? AND NOT EXISTS (SELECT 1 FROM scene_identity_merges m
		WHERE m.source_scene_id=s.id)`, params.LibraryID)
	add(DiscoveryImage, `SELECT 'image' AS kind,id,title,description AS subtitle,created_at,updated_at,LOWER(title) AS sort_name,
		identity_key AS search_extra,(TRIM(description)<>'') AS description_present`+visibleCatalogImages, params.LibraryID)
	add(DiscoveryGallery, `SELECT 'gallery' AS kind,id,name AS title,description AS subtitle,created_at,updated_at,LOWER(name) AS sort_name,
		identity_key AS search_extra,(TRIM(description)<>'') AS description_present FROM catalog_galleries
		WHERE library_id=? AND `+BrowsableGallerySQL, params.LibraryID)
	for _, kind := range []DiscoveryKind{DiscoveryPerformer, DiscoveryStudio, DiscoveryTag, DiscoveryGroup} {
		statement := `SELECT kind,id,name AS title,description AS subtitle,created_at,updated_at,name_key AS sort_name,
			'' AS search_extra,(TRIM(description)<>'') AS description_present FROM catalog_entities WHERE library_id=? AND kind=?`
		values := []any{params.LibraryID, kind}
		if params.ParentID != "" && params.IncludeDescendants {
			statement += ` AND id IN (WITH RECURSIVE entity_scope(id) AS (
				SELECT id FROM catalog_entities WHERE library_id=? AND id=?
				UNION ALL SELECT child.id FROM catalog_entities child
				JOIN entity_scope parent ON child.parent_id=parent.id WHERE child.library_id=?
			) SELECT id FROM entity_scope)`
			values = append(values, params.LibraryID, params.ParentID, params.LibraryID)
		} else if params.ParentID != "" {
			statement += ` AND id=?`
			values = append(values, params.ParentID)
		}
		add(kind, statement, values...)
	}
	add(DiscoveryMarker, `SELECT 'marker' AS kind,marker.id,marker.title,scene.title AS subtitle,marker.created_at,marker.updated_at,
		LOWER(marker.title) AS sort_name,'' AS search_extra,false AS description_present FROM scene_markers marker
		JOIN scenes scene ON scene.id=marker.scene_id WHERE scene.library_id=?`, params.LibraryID)
	add(DiscoveryFile, `SELECT 'file' AS kind,location.id,location.relative_path AS title,source.name AS subtitle,location.created_at,
		location.updated_at,LOWER(location.relative_path) AS sort_name,'' AS search_extra,false AS description_present
		FROM file_locations location JOIN library_sources source ON source.id=location.source_id
		WHERE location.library_id=?`, params.LibraryID)
	add(DiscoveryFolder, `SELECT 'folder' AS kind,gallery.id,gallery.name AS title,source.name AS subtitle,gallery.created_at,gallery.updated_at,
		LOWER(gallery.name) AS sort_name,folder.directory_path AS search_extra,false AS description_present
		FROM catalog_galleries gallery JOIN scanner_folder_galleries folder ON folder.gallery_id=gallery.id
		JOIN library_sources source ON source.id=folder.source_id WHERE gallery.library_id=?`, params.LibraryID)
	return strings.Join(parts, " UNION ALL "), args
}

func (database *Database) discoveryCounts(ctx context.Context, base, where string, args []any) ([]DiscoveryCount, error) {
	rows, err := database.sql.QueryContext(ctx, database.bind(`WITH discovery AS (`+base+`) SELECT kind,COUNT(*)
		FROM discovery`+where+` GROUP BY kind ORDER BY kind`), args...)
	if err != nil {
		return nil, fmt.Errorf("count catalog search results: %w", err)
	}
	defer rows.Close()
	counts := []DiscoveryCount{}
	for rows.Next() {
		var count DiscoveryCount
		if err := rows.Scan(&count.Kind, &count.Total); err != nil {
			return nil, fmt.Errorf("scan catalog search count: %w", err)
		}
		counts = append(counts, count)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate catalog search counts: %w", err)
	}
	return counts, nil
}

func (database *Database) GetCatalogStatistics(ctx context.Context, libraryID string) (CatalogStatistics, error) {
	libraryID = strings.TrimSpace(libraryID)
	if libraryID == "" {
		return CatalogStatistics{}, ErrDiscoveryInvalid
	}
	if _, err := database.GetLibrary(ctx, libraryID); err != nil {
		return CatalogStatistics{}, err
	}
	var stats CatalogStatistics
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT
		(SELECT COUNT(*) FROM scenes s WHERE library_id=? AND NOT EXISTS
			(SELECT 1 FROM scene_identity_merges m WHERE m.source_scene_id=s.id)),
		(SELECT COUNT(*) FROM editions e JOIN scenes s ON s.id=e.scene_id WHERE s.library_id=?),
		(SELECT COUNT(*) FROM presentations p JOIN editions e ON e.id=p.edition_id JOIN scenes s ON s.id=e.scene_id WHERE s.library_id=?),
		(SELECT COUNT(*) FROM renditions r JOIN presentations p ON p.id=r.presentation_id JOIN editions e ON e.id=p.edition_id JOIN scenes s ON s.id=e.scene_id WHERE s.library_id=?),
		(SELECT COUNT(*) FROM (SELECT blob_id FROM file_locations WHERE library_id=? UNION
			SELECT member_blob_id FROM archive_image_locations WHERE library_id=?) discovery_blobs),
		((SELECT COUNT(*) FROM file_locations WHERE library_id=?)+
			(SELECT COUNT(*) FROM archive_image_locations WHERE library_id=?)),
		((SELECT COUNT(*) FROM file_locations WHERE library_id=? AND available=?)+
			(SELECT COUNT(*) FROM archive_image_locations WHERE library_id=? AND available=?)),
		(SELECT COALESCE(SUM(size_bytes),0) FROM file_locations WHERE library_id=? AND available=?),
		(SELECT COUNT(*)`+visibleCatalogImages+`),
		(SELECT COUNT(*) FROM catalog_galleries WHERE library_id=? AND `+BrowsableGallerySQL+`),
		(SELECT COUNT(*) FROM catalog_entities WHERE library_id=? AND kind='performer'),
		(SELECT COUNT(*) FROM catalog_entities WHERE library_id=? AND kind='studio'),
		(SELECT COUNT(*) FROM catalog_entities WHERE library_id=? AND kind='tag'),
		(SELECT COUNT(*) FROM catalog_entities WHERE library_id=? AND kind='group'),
		(SELECT COUNT(*) FROM scene_markers m JOIN scenes s ON s.id=m.scene_id WHERE s.library_id=?)`),
		libraryID, libraryID, libraryID, libraryID, libraryID, libraryID, libraryID, libraryID, libraryID,
		true, libraryID, true, libraryID, true,
		libraryID, libraryID, libraryID, libraryID, libraryID, libraryID, libraryID).Scan(
		&stats.Scenes, &stats.Editions, &stats.Presentations, &stats.Renditions, &stats.Blobs,
		&stats.Locations, &stats.AvailableLocations, &stats.AvailableBytes, &stats.Images, &stats.Galleries,
		&stats.Performers, &stats.Studios, &stats.Tags, &stats.Groups, &stats.Markers)
	if err != nil {
		return CatalogStatistics{}, fmt.Errorf("get catalog statistics: %w", err)
	}
	return stats, nil
}

func validDiscoveryKinds(kinds []DiscoveryKind) bool {
	if len(kinds) == 0 || len(kinds) > len(allDiscoveryKinds) {
		return false
	}
	seen := map[DiscoveryKind]bool{}
	for _, kind := range kinds {
		if !validDiscoveryKind(kind) || seen[kind] {
			return false
		}
		seen[kind] = true
	}
	return true
}

func onlyEntityDiscoveryKinds(kinds []DiscoveryKind) bool {
	for _, kind := range kinds {
		if kind != DiscoveryPerformer && kind != DiscoveryStudio && kind != DiscoveryTag && kind != DiscoveryGroup {
			return false
		}
	}
	return len(kinds) != 0
}

func validDiscoveryKind(kind DiscoveryKind) bool {
	for _, candidate := range allDiscoveryKinds {
		if kind == candidate {
			return true
		}
	}
	return false
}
