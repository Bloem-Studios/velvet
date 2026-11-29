package storage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// refreshGalleryContentsTx is the single automatic reconciliation boundary.
// Imported order is authoritative until an operator edits items or chapters.
// Afterwards, retain surviving items in that order and append new discoveries.
func (database *Database) refreshGalleryContentsTx(ctx context.Context, tx *sql.Tx, libraryID, galleryID string,
	incoming []GalleryItemInput) error {
	var manualOrder, manualCover bool
	var oldCover sql.NullString
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT manual_order,manual_cover,cover_image_id
		FROM catalog_galleries WHERE library_id=? AND id=?`), libraryID, galleryID).
		Scan(&manualOrder, &manualCover, &oldCover); err != nil {
		return fmt.Errorf("read gallery import policy: %w", err)
	}
	items := incoming
	var chapters []GalleryChapter
	if manualOrder {
		available := make(map[string]bool, len(incoming))
		retained := make(map[string]bool, len(incoming))
		for _, item := range incoming {
			available[item.ImageID] = true
		}
		items = make([]GalleryItemInput, 0, len(incoming))
		rows, err := tx.QueryContext(ctx, database.bind(`SELECT image_id,chapter_index FROM gallery_items
			WHERE gallery_id=? ORDER BY position,image_id`), galleryID)
		if err != nil {
			return fmt.Errorf("read manual gallery order: %w", err)
		}
		for rows.Next() {
			var item GalleryItemInput
			var chapter sql.NullInt64
			if err := rows.Scan(&item.ImageID, &chapter); err != nil {
				_ = rows.Close()
				return err
			}
			if available[item.ImageID] {
				if chapter.Valid {
					value := chapter.Int64
					item.ChapterIndex = &value
				}
				items = append(items, item)
				retained[item.ImageID] = true
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, item := range incoming {
			if !retained[item.ImageID] {
				items = append(items, item)
				retained[item.ImageID] = true
			}
		}
		rows, err = tx.QueryContext(ctx, database.bind(`SELECT chapter_index,title FROM gallery_chapters
			WHERE gallery_id=? ORDER BY chapter_index`), galleryID)
		if err != nil {
			return fmt.Errorf("read manual gallery chapters: %w", err)
		}
		for rows.Next() {
			var chapter GalleryChapter
			if err := rows.Scan(&chapter.Index, &chapter.Title); err != nil {
				_ = rows.Close()
				return err
			}
			chapters = append(chapters, chapter)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	for index := range items {
		items[index].Position = int64(index)
	}
	cover := ""
	if len(items) > 0 {
		cover = items[0].ImageID
	}
	if manualCover {
		cover = oldCover.String
	}
	if cover != oldCover.String {
		if _, err := tx.ExecContext(ctx, database.bind(automaticArtworkOnly(`DELETE FROM catalog_artwork_bindings
			WHERE library_id=? AND target_kind=? AND target_id=? AND role=?`)), libraryID, ArtworkTargetGallery,
			galleryID, "cover", manualArtworkRecipeVersion); err != nil {
			return fmt.Errorf("reset refreshed gallery artwork: %w", err)
		}
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE catalog_galleries SET cover_image_id=? WHERE id=?`),
			nullableString(cover), galleryID); err != nil {
			return fmt.Errorf("refresh gallery cover: %w", err)
		}
	}
	return database.replaceGalleryContentsTx(ctx, tx, libraryID, galleryID, cover, chapters, items)
}

// naturalFilenameLess compares digit runs without integer conversion, so even
// very large sequence numbers sort numerically. Case/zero-padding ties have a
// deterministic byte-order fallback, independent of filesystem enumeration.
func naturalFilenameLess(left, right string) bool {
	a, b := strings.ToLower(left), strings.ToLower(right)
	for len(a) > 0 && len(b) > 0 {
		if a[0] >= '0' && a[0] <= '9' && b[0] >= '0' && b[0] <= '9' {
			i, j := 0, 0
			for i < len(a) && a[i] >= '0' && a[i] <= '9' {
				i++
			}
			for j < len(b) && b[j] >= '0' && b[j] <= '9' {
				j++
			}
			x, y := strings.TrimLeft(a[:i], "0"), strings.TrimLeft(b[:j], "0")
			if len(x) != len(y) {
				return len(x) < len(y)
			}
			if x != y {
				return x < y
			}
			a, b = a[i:], b[j:]
			continue
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		a, b = a[1:], b[1:]
	}
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return left < right
}
