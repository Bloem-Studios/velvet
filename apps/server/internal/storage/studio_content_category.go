package storage

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"
)

// Studio content memberships are performer memberships for studios: for
// each studio, how many of its scenes each category and video choice lists, every nonzero count,
// and the same catalog_entities.content_choices bits. A studio under a content category lists
// when at least one of its own scenes is in it (one scene must also pass a video choice given with
// it), and its count is those scenes. A parent studio counts its own scenes only, as its plain
// scene count and the studio video filter do: a child's scenes are the child's.
//
// They stay current as performers' do. The links trigger queues a studio whose scene links change
// (a scene's studio set, cleared or moved, a studio merge or unmerge, a scene or studio delete);
// the merges trigger queues the studios of a scene merged away or back; and the scene refresh
// queues the studios of every scene whose categories or video formats it changed. The refresh
// drains the studio queue after the performer queue. A studio deleted takes its rows with it
// (ON DELETE CASCADE).
//
// Existing studios are filled by a catalog data repair after the upgrade
// (studioContentMembershipRepair), in committed batches of studios by ID. A batch and the queue
// refresh both lock the studios they count, in ID order, so the two never write one studio's rows
// at once. Until the repair completes, a studio read under a category says
// contentCategoriesPending, and a studio read under a video choice alone keeps counting the
// scenes it joins directly, as it did before; once it completes, that read uses the memberships too.

// contentMembership is a kind's membership table and the column naming its entity.
type contentMembership struct {
	kind          CatalogEntityKind
	table, column string
}

var (
	performerContentMembership = contentMembership{CatalogEntityPerformer, "performer_content_memberships", "performer_id"}
	studioContentMembership    = contentMembership{CatalogEntityStudio, "studio_content_memberships", "studio_id"}
)

// contentMembershipOf is the membership of kind, for performers and studios.
func contentMembershipOf(kind CatalogEntityKind) (contentMembership, bool) {
	switch kind {
	case CatalogEntityPerformer:
		return performerContentMembership, true
	case CatalogEntityStudio:
		return studioContentMembership, true
	}
	return contentMembership{}, false
}

// studioContentMembershipRepair names the catalog data repair that fills existing studios'
// memberships (migrationStudioContentMemberships).
const studioContentMembershipRepair = "studio_content_memberships"

// studioContentMembershipBatch bounds one repair batch: the studios it locks and counts.
const studioContentMembershipBatch = 200

// studioContentMembershipPause is the pause between repair batches.
var studioContentMembershipPause = 20 * time.Millisecond

// studioContentMembershipStatements are migrationStudioContentMemberships' schema: the table, its
// choice index, the studio queue, the two trigger functions again (now queueing studios too) and
// the pending repair. All idempotent; no row is written but the repair's.
var studioContentMembershipStatements = []string{
	`CREATE TABLE IF NOT EXISTS studio_content_memberships (
		studio_id VARCHAR(36) NOT NULL,
		library_id VARCHAR(36) NOT NULL,
		category SMALLINT NOT NULL,
		video SMALLINT NOT NULL,
		scenes BIGINT NOT NULL,
		PRIMARY KEY (studio_id, category, video),
		FOREIGN KEY (studio_id) REFERENCES catalog_entities(id) ON DELETE CASCADE
	)`,
	`CREATE INDEX IF NOT EXISTS studio_content_memberships_choice_idx
		ON studio_content_memberships (library_id, category, video, studio_id) INCLUDE (scenes)`,
	`CREATE TABLE IF NOT EXISTS content_category_dirty_studios (studio_id VARCHAR(36) PRIMARY KEY)`,
	// Links: the scene's categories, and the linked performer's and studio's memberships.
	`CREATE OR REPLACE FUNCTION content_category_links_changed() RETURNS trigger AS $$
BEGIN
	IF TG_OP IN ('INSERT', 'UPDATE') THEN
		INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT scene_id FROM new_links ORDER BY 1
			ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id;
		INSERT INTO content_category_dirty_performers (performer_id) SELECT DISTINCT link.entity_id FROM new_links link
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'performer' ORDER BY 1
			ON CONFLICT (performer_id) DO UPDATE SET performer_id = EXCLUDED.performer_id;
		INSERT INTO content_category_dirty_studios (studio_id) SELECT DISTINCT link.entity_id FROM new_links link
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'studio' ORDER BY 1
			ON CONFLICT (studio_id) DO UPDATE SET studio_id = EXCLUDED.studio_id;
	END IF;
	IF TG_OP IN ('DELETE', 'UPDATE') THEN
		INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT scene_id FROM old_links ORDER BY 1
			ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id;
		INSERT INTO content_category_dirty_performers (performer_id) SELECT DISTINCT link.entity_id FROM old_links link
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'performer' ORDER BY 1
			ON CONFLICT (performer_id) DO UPDATE SET performer_id = EXCLUDED.performer_id;
		INSERT INTO content_category_dirty_studios (studio_id) SELECT DISTINCT link.entity_id FROM old_links link
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'studio' ORDER BY 1
			ON CONFLICT (studio_id) DO UPDATE SET studio_id = EXCLUDED.studio_id;
	END IF;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
	// Scene merges: a merged-away scene counts for no performer and no studio.
	`CREATE OR REPLACE FUNCTION content_category_merges_changed() RETURNS trigger AS $$
BEGIN
	IF TG_OP IN ('INSERT', 'UPDATE') THEN
		INSERT INTO content_category_dirty_performers (performer_id) SELECT DISTINCT link.entity_id FROM new_rows merge
			JOIN scene_entity_relationships link ON link.scene_id = merge.source_scene_id
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'performer' ORDER BY 1
			ON CONFLICT (performer_id) DO UPDATE SET performer_id = EXCLUDED.performer_id;
		INSERT INTO content_category_dirty_studios (studio_id) SELECT DISTINCT link.entity_id FROM new_rows merge
			JOIN scene_entity_relationships link ON link.scene_id = merge.source_scene_id
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'studio' ORDER BY 1
			ON CONFLICT (studio_id) DO UPDATE SET studio_id = EXCLUDED.studio_id;
	END IF;
	IF TG_OP IN ('DELETE', 'UPDATE') THEN
		INSERT INTO content_category_dirty_performers (performer_id) SELECT DISTINCT link.entity_id FROM old_rows merge
			JOIN scene_entity_relationships link ON link.scene_id = merge.source_scene_id
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'performer' ORDER BY 1
			ON CONFLICT (performer_id) DO UPDATE SET performer_id = EXCLUDED.performer_id;
		INSERT INTO content_category_dirty_studios (studio_id) SELECT DISTINCT link.entity_id FROM old_rows merge
			JOIN scene_entity_relationships link ON link.scene_id = merge.source_scene_id
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'studio' ORDER BY 1
			ON CONFLICT (studio_id) DO UPDATE SET studio_id = EXCLUDED.studio_id;
	END IF;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
	pendingCatalogDataRepairSQL(studioContentMembershipRepair),
}

// Lock order. A writer of scene links takes the linked entity's foreign key
// KEY SHARE (and a merge or delete then its row lock) before its links trigger writes the
// membership queues, and updates the catalog event sequence last. The queue refresh takes its
// queue rows first (claimed with SKIP LOCKED), then the entities it counts FOR NO KEY UPDATE SKIP
// LOCKED, which KEY SHARE does not block, then the memberships, the content choices and the event
// sequence. The studio membership repair takes its repair row, then its batch's studios the same
// way, and never a queue row. So neither counting path ever waits for an entity row while it
// holds a queue row: an entity another transaction holds goes back on the queue (the refresh) or
// waits for the repair's next batch, and is counted once that transaction has committed. A
// FOR UPDATE here deadlocked a link insert, whose trigger waited for the claimed queue row while
// its KEY SHARE held the studio the refresh waited for.

// lockContentEntitiesTx locks those of ids (sorted) that no other transaction holds, FOR NO KEY
// UPDATE SKIP LOCKED in ID order, and reports which it locked and which exist but are held
// elsewhere. An ID that is gone (its entity deleted) is in neither.
func (database *Database) lockContentEntitiesTx(ctx context.Context, tx *sql.Tx, ids []string) (locked,
	held []string, err error) {
	if contentMembershipBeforeEntityLock != nil {
		contentMembershipBeforeEntityLock()
	}
	placeholders, arguments := idPlaceholders(ids)
	existing, err := scanStrings(tx.QueryContext(ctx, database.bind(`SELECT id FROM catalog_entities
		WHERE id IN (`+placeholders+`) ORDER BY id`), arguments...))
	if err != nil {
		return nil, nil, fmt.Errorf("read entities to count their content memberships: %w", err)
	}
	locked, err = scanStrings(tx.QueryContext(ctx, database.bind(`SELECT id FROM catalog_entities
		WHERE id IN (`+placeholders+`) ORDER BY id FOR NO KEY UPDATE SKIP LOCKED`), arguments...))
	if err != nil {
		return nil, nil, fmt.Errorf("lock entities to count their content memberships: %w", err)
	}
	taken := make(map[string]bool, len(locked))
	for _, id := range locked {
		taken[id] = true
	}
	for _, id := range existing {
		if !taken[id] {
			held = append(held, id)
		}
	}
	return locked, held, nil
}

// contentMembershipBeforeEntityLock is a test seam run when a membership count is about to lock
// its entities: after the refresh claimed its queue rows.
var contentMembershipBeforeEntityLock func()

// RefreshStudioContentMembershipsBatch counts the memberships of up to limit studios after the
// repair's cursor, in one bounded transaction that locks them, and advances the cursor
// (studioContentMembershipRepair). A studio another transaction holds ends the batch before it, so
// it is counted by a later one; the batch never waits for it (see the lock order above). It reports
// whether the repair is complete and how many studios it counted.
func (database *Database) RefreshStudioContentMembershipsBatch(ctx context.Context, limit int) (bool, int, error) {
	if limit < 1 {
		limit = studioContentMembershipBatch
	}
	batch, err := database.beginCatalogDataRepairBatch(ctx, studioContentMembershipRepair)
	if err != nil {
		return false, 0, err
	}
	defer batch.release()
	if !batch.pending {
		database.studioMembershipsReady.Store(true)
		return true, 0, nil
	}
	ids, err := scanStrings(batch.tx.QueryContext(batch.work, database.bind(`SELECT id FROM catalog_entities
		WHERE kind='studio' AND id > ? ORDER BY id LIMIT ?`), batch.cursor, limit))
	if err != nil {
		return false, 0, fmt.Errorf("list studios to count: %w", err)
	}
	if len(ids) > 0 {
		// The studios no other transaction holds, up to the first one held: the cursor only moves
		// past studios this batch counts, so a held one is counted by a later batch (lock order).
		locked, _, err := database.lockContentEntitiesTx(batch.work, batch.tx, ids)
		if err != nil {
			return false, 0, err
		}
		prefix := 0
		for prefix < len(ids) && prefix < len(locked) && locked[prefix] == ids[prefix] {
			prefix++
		}
		if prefix == 0 {
			return false, 0, nil
		}
		ids = ids[:prefix]
	}
	if len(ids) == 0 {
		if err := batch.complete(database, studioContentMembershipRepair); err != nil {
			return false, 0, err
		}
		if err := batch.commit(studioContentMembershipRepair); err != nil {
			return false, 0, err
		}
		database.studioMembershipsReady.Store(true)
		return true, 0, nil
	}
	if _, err := database.countContentMembershipsTx(batch.work, batch.tx, studioContentMembership, ids); err != nil {
		return false, 0, err
	}
	if err := batch.advance(database, studioContentMembershipRepair, ids[len(ids)-1]); err != nil {
		return false, 0, err
	}
	return false, len(ids), batch.commit(studioContentMembershipRepair)
}

// RunStudioContentMembershipRepair runs the studio membership repair batch by batch until it is
// complete or ctx ends, logging its progress, and reports how many studios it counted.
func (database *Database) RunStudioContentMembershipRepair(ctx context.Context) (int, error) {
	total, started, logged := 0, time.Now(), time.Now()
	err := runCatalogDataRepair(ctx, studioContentMembershipPause, func(ctx context.Context) (bool, error) {
		done, counted, err := database.RefreshStudioContentMembershipsBatch(ctx, 0)
		total += counted
		if done && total > 0 {
			slog.Info("studio content memberships counted", "studios", total,
				"durationMs", time.Since(started).Milliseconds())
		} else if counted > 0 && time.Since(logged) >= 30*time.Second {
			logged = time.Now()
			slog.Info("counting studio content memberships", "studios", total)
		}
		return done, err
	})
	return total, err
}

// studioMembershipsPending reports whether studio memberships may still be incomplete: the repair
// has not finished, or the studio queue holds a studio of the library. A finished repair is
// remembered, so a read checks the queue only.
func (database *Database) studioMembershipsPending(ctx context.Context, libraryID string) (bool, error) {
	if !database.studioMembershipsReady.Load() {
		complete, err := database.CatalogDataRepairComplete(ctx, studioContentMembershipRepair)
		if err != nil {
			return true, err
		}
		if !complete {
			return true, nil
		}
		database.studioMembershipsReady.Store(true)
	}
	var queued bool
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM content_category_dirty_studios
		queued JOIN catalog_entities entity ON entity.id=queued.studio_id WHERE entity.library_id=?)`),
		libraryID).Scan(&queued); err != nil {
		return true, fmt.Errorf("read pending studio memberships: %w", err)
	}
	return queued, nil
}
