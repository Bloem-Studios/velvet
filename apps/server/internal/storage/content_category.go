package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/contentcategory"
)

// Content category rule v2. The rule lives in
// internal/contentcategory; storage keeps every value it derives, so a
// category or video choice is an indexed predicate on stored columns and
// never resolves genders on a read (by design):
//
//   - a tag's categories, catalog_entities.content_category_tags (the
//     categories its name names), written with every insert and rename;
//   - a performer's resolved gender, catalog_entities.content_gender
//     (normalised) and content_gender_group (contentGender* below): an
//     active override, else the best-ranked unexpired provider claim;
//   - a scene's categories, scenes.content_categories (a contentcategory.Mask,
//     0 for All only), with content_category_flags (mixed, fallback), and
//     its video formats, scenes.video_formats (flat, VR);
//   - each performer's membership, performer_content_memberships: how many of
//     the performer's scenes pass each category and video choice, a row for
//     every nonzero count, and catalog_entities.content_choices, a bit for
//     each choice with a row (contentChoiceBit), so the directory lists a
//     performer under a choice with a filter on its own row while it walks
//     the name or created-at index, and reads the counts by the choice's
//     index.
//
// Statement triggers enqueue every row a write can change: links, gender
// claims and overrides, providers (claim eligibility), tag categories,
// editions and presentations, and scene merges. A scene's video formats are
// the exception: the presentation and edition triggers write them in the
// writer's own statement (they read only the scene's presentations), so the
// VR and flat filters are as current as the presentations, and queue the
// scene's performers. RefreshContentCategories
// drains the queues in order (genders, then scenes, then memberships), each
// batch in its own transaction, so a write is reflected within a refresh
// pass, and the migration's backfill runs the same way. A sweep re-resolves
// the genders whose winning claim expired since the last pass.
//
// A batch that changes a stored value advances the catalog generation in its
// own transaction (MarkDirectoryDerivedFieldsChangedTx), so the
// directory's snapshots and cached first pages, and the featured categories'
// snapshot, are rebuilt from the new values; a batch that changes nothing
// leaves the generation alone. A directory walk already in progress keeps the
// snapshot it started on, by design: its order can lag a refresh until
// the walk ends or its snapshot expires (15 minutes), and its rows are read
// fresh on every page.

// contentGender* are the stored gender groups.
const (
	contentGenderUnknown = 0
	contentGenderWoman   = 1
	contentGenderMan     = 2
	contentGenderTrans   = 3
)

// Scene content category flags.
const (
	contentCategoryMixed    = 1
	contentCategoryFallback = 2
)

// Scene video formats; the membership table's video 0 is any format.
const (
	videoFormatFlat = 1
	videoFormatVR   = 2
)

func contentGenderGroupCode(group contentcategory.GenderGroup) int64 {
	switch group {
	case contentcategory.Woman:
		return contentGenderWoman
	case contentcategory.Man:
		return contentGenderMan
	case contentcategory.TransGroup:
		return contentGenderTrans
	}
	return contentGenderUnknown
}

// contentCategoryTags is the stored categories of an entity's name: the tag
// rule for tags, nothing for every other kind.
func contentCategoryTags(kind CatalogEntityKind, name string) int64 {
	if kind != CatalogEntityTag {
		return 0
	}
	return int64(contentcategory.TagCategories(name))
}

// recomputeContentCategoryTagsTx writes every tag's categories under the
// current rule, inside a migration transaction. It reads each library's tags
// through the (library_id, kind, name_key, id) index and writes only rows
// whose categories change; the change triggers enqueue their scenes.
func (database *Database) recomputeContentCategoryTagsTx(ctx context.Context, tx *sql.Tx) error {
	libraryIDs, err := scanStrings(tx.QueryContext(ctx, `SELECT id FROM libraries ORDER BY id`))
	if err != nil {
		return fmt.Errorf("list libraries for content category tags: %w", err)
	}
	type change struct {
		id   string
		tags int64
	}
	for _, libraryID := range libraryIDs {
		rows, err := tx.QueryContext(ctx, database.bind(`SELECT id,name,content_category_tags FROM catalog_entities
			WHERE library_id=? AND kind=? ORDER BY name_key,id`), libraryID, string(CatalogEntityTag))
		if err != nil {
			return fmt.Errorf("list tags for content category tags: %w", err)
		}
		changes := []change{}
		for rows.Next() {
			var id, name string
			var current int64
			if err := rows.Scan(&id, &name, &current); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan tag for content category tags: %w", err)
			}
			if tags := contentCategoryTags(CatalogEntityTag, name); tags != current {
				changes = append(changes, change{id, tags})
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate tags for content category tags: %w", err)
		}
		_ = rows.Close()
		for _, item := range changes {
			if _, err := tx.ExecContext(ctx, database.bind(`UPDATE catalog_entities SET content_category_tags=? WHERE id=?`),
				item.tags, item.id); err != nil {
				return fmt.Errorf("write content category tags: %w", err)
			}
		}
	}
	return nil
}

func scanStrings(rows *sql.Rows, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []string{}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// contentCategoryV2Statements are the schema of rule v2's stored values and
// the triggers that keep them current, all idempotent.
//
// Every trigger queues with ON CONFLICT DO UPDATE in key order (round 2):
// re-queueing a row that is already queued locks it until the writer
// commits, so a refresh, which claims with SKIP LOCKED, never takes a row whose
// change it cannot see yet; and a row the refresh has already claimed makes the
// writer wait for the refresh to commit, then queues it again.
var contentCategoryV2Statements = []string{
	`ALTER TABLE catalog_entities ADD COLUMN IF NOT EXISTS content_gender VARCHAR(64) NOT NULL DEFAULT ''`,
	`ALTER TABLE catalog_entities ADD COLUMN IF NOT EXISTS content_gender_group SMALLINT NOT NULL DEFAULT 0`,
	// A performer's choices with at least one scene (contentChoiceBit), which the directory's
	// ordered index walks filter by instead of joining the memberships.
	`ALTER TABLE catalog_entities ADD COLUMN IF NOT EXISTS content_choices INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE scenes ADD COLUMN IF NOT EXISTS content_categories SMALLINT NOT NULL DEFAULT 0`,
	`ALTER TABLE scenes ADD COLUMN IF NOT EXISTS content_category_flags SMALLINT NOT NULL DEFAULT 0`,
	`ALTER TABLE scenes ADD COLUMN IF NOT EXISTS video_formats SMALLINT NOT NULL DEFAULT 0`,
	`CREATE TABLE IF NOT EXISTS performer_content_memberships (
		performer_id VARCHAR(36) NOT NULL,
		library_id VARCHAR(36) NOT NULL,
		category SMALLINT NOT NULL,
		video SMALLINT NOT NULL,
		scenes BIGINT NOT NULL,
		PRIMARY KEY (performer_id, category, video),
		FOREIGN KEY (performer_id) REFERENCES catalog_entities(id) ON DELETE CASCADE
	)`,
	`CREATE INDEX IF NOT EXISTS performer_content_memberships_choice_idx
		ON performer_content_memberships (library_id, category, video, performer_id) INCLUDE (scenes)`,
	`CREATE TABLE IF NOT EXISTS content_category_dirty_genders (entity_id VARCHAR(36) PRIMARY KEY)`,
	`CREATE TABLE IF NOT EXISTS content_category_dirty_scenes (scene_id VARCHAR(36) PRIMARY KEY)`,
	`CREATE TABLE IF NOT EXISTS content_category_dirty_performers (performer_id VARCHAR(36) PRIMARY KEY)`,
	`CREATE TABLE IF NOT EXISTS content_category_expiry_sweeps (
		policy VARCHAR(64) PRIMARY KEY,
		swept_until VARCHAR(35) NOT NULL
	)`,
	// Links: the scene's categories, and the linked performer's membership.
	`CREATE OR REPLACE FUNCTION content_category_links_changed() RETURNS trigger AS $$
BEGIN
	IF TG_OP IN ('INSERT', 'UPDATE') THEN
		INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT scene_id FROM new_links ORDER BY 1
			ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id;
		INSERT INTO content_category_dirty_performers (performer_id) SELECT DISTINCT link.entity_id FROM new_links link
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'performer' ORDER BY 1
			ON CONFLICT (performer_id) DO UPDATE SET performer_id = EXCLUDED.performer_id;
	END IF;
	IF TG_OP IN ('DELETE', 'UPDATE') THEN
		INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT scene_id FROM old_links ORDER BY 1
			ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id;
		INSERT INTO content_category_dirty_performers (performer_id) SELECT DISTINCT link.entity_id FROM old_links link
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'performer' ORDER BY 1
			ON CONFLICT (performer_id) DO UPDATE SET performer_id = EXCLUDED.performer_id;
	END IF;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
	// Gender claims and overrides: the performer's gender.
	`CREATE OR REPLACE FUNCTION content_category_genders_changed() RETURNS trigger AS $$
BEGIN
	IF TG_OP IN ('INSERT', 'UPDATE') THEN
		INSERT INTO content_category_dirty_genders (entity_id) SELECT DISTINCT entity_id FROM new_rows
			WHERE field_name = 'gender' ORDER BY 1 ON CONFLICT (entity_id) DO UPDATE SET entity_id = EXCLUDED.entity_id;
	END IF;
	IF TG_OP IN ('DELETE', 'UPDATE') THEN
		INSERT INTO content_category_dirty_genders (entity_id) SELECT DISTINCT entity_id FROM old_rows
			WHERE field_name = 'gender' ORDER BY 1 ON CONFLICT (entity_id) DO UPDATE SET entity_id = EXCLUDED.entity_id;
	END IF;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
	// Providers: which gender claims are eligible to win.
	`CREATE OR REPLACE FUNCTION content_category_providers_changed() RETURNS trigger AS $$
BEGIN
	IF TG_OP IN ('INSERT', 'UPDATE') THEN
		INSERT INTO content_category_dirty_genders (entity_id) SELECT DISTINCT claim.entity_id FROM new_rows provider
			JOIN catalog_entities entity ON entity.library_id = provider.library_id AND entity.kind = 'performer'
			JOIN relational_metadata_claims claim ON claim.entity_id = entity.id AND claim.field_name = 'gender'
				AND claim.provider = provider.provider_key ORDER BY 1
			ON CONFLICT (entity_id) DO UPDATE SET entity_id = EXCLUDED.entity_id;
	END IF;
	IF TG_OP IN ('DELETE', 'UPDATE') THEN
		INSERT INTO content_category_dirty_genders (entity_id) SELECT DISTINCT claim.entity_id FROM old_rows provider
			JOIN catalog_entities entity ON entity.library_id = provider.library_id AND entity.kind = 'performer'
			JOIN relational_metadata_claims claim ON claim.entity_id = entity.id AND claim.field_name = 'gender'
				AND claim.provider = provider.provider_key ORDER BY 1
			ON CONFLICT (entity_id) DO UPDATE SET entity_id = EXCLUDED.entity_id;
	END IF;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
	// A tag's categories: its scenes.
	`CREATE OR REPLACE FUNCTION content_category_tags_changed() RETURNS trigger AS $$
BEGIN
	INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT link.scene_id FROM new_rows changed
		JOIN old_rows previous ON previous.id = changed.id
		JOIN scene_entity_relationships link ON link.entity_id = changed.id
		WHERE changed.content_category_tags <> previous.content_category_tags ORDER BY 1
		ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
	// Presentations and editions: the scene's video formats. The scene refresh is their only writer:
	// a trigger that wrote them could be overwritten by a refresh that
	// read the presentations before the change committed, so these only queue the scene.
	`CREATE OR REPLACE FUNCTION content_category_presentations_changed() RETURNS trigger AS $$
BEGIN
	IF TG_OP IN ('INSERT', 'UPDATE') THEN
		INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT edition.scene_id FROM new_rows presentation
			JOIN editions edition ON edition.id = presentation.edition_id ORDER BY 1 ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id;
	END IF;
	IF TG_OP IN ('DELETE', 'UPDATE') THEN
		INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT edition.scene_id FROM old_rows presentation
			JOIN editions edition ON edition.id = presentation.edition_id ORDER BY 1 ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id;
	END IF;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
	`CREATE OR REPLACE FUNCTION content_category_editions_changed() RETURNS trigger AS $$
BEGIN
	IF TG_OP IN ('INSERT', 'UPDATE') THEN
		INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT scene_id FROM new_rows ORDER BY 1 ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id;
	END IF;
	IF TG_OP IN ('DELETE', 'UPDATE') THEN
		INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT scene_id FROM old_rows ORDER BY 1 ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id;
	END IF;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
	// Updates that change nothing the rule reads queue nothing: providers'
	// eligibility columns, presentations' format and edition, editions'
	// scene. (PostgreSQL allows no column list with transition tables.)
	`CREATE OR REPLACE FUNCTION content_category_providers_updated() RETURNS trigger AS $$
BEGIN
	INSERT INTO content_category_dirty_genders (entity_id) SELECT DISTINCT claim.entity_id
		FROM (SELECT provider.library_id, provider.provider_key FROM new_rows provider JOIN old_rows previous
				ON previous.id = provider.id
			WHERE (provider.provider_key, provider.library_id, provider.adapter_kind, provider.plugin_id)
				IS DISTINCT FROM (previous.provider_key, previous.library_id, previous.adapter_kind, previous.plugin_id)
			UNION SELECT previous.library_id, previous.provider_key FROM new_rows provider JOIN old_rows previous
				ON previous.id = provider.id
			WHERE (provider.provider_key, provider.library_id, provider.adapter_kind, provider.plugin_id)
				IS DISTINCT FROM (previous.provider_key, previous.library_id, previous.adapter_kind, previous.plugin_id)
		) changed
		JOIN catalog_entities entity ON entity.library_id = changed.library_id AND entity.kind = 'performer'
		JOIN relational_metadata_claims claim ON claim.entity_id = entity.id AND claim.field_name = 'gender'
			AND claim.provider = changed.provider_key ORDER BY 1
		ON CONFLICT (entity_id) DO UPDATE SET entity_id = EXCLUDED.entity_id;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
	`CREATE OR REPLACE FUNCTION content_category_presentations_updated() RETURNS trigger AS $$
BEGIN
	INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT edition.scene_id
		FROM new_rows presentation JOIN old_rows previous ON previous.id = presentation.id
		JOIN editions edition ON edition.id IN (presentation.edition_id, previous.edition_id)
		WHERE (presentation.projection, presentation.stereo_layout, presentation.edition_id)
			IS DISTINCT FROM (previous.projection, previous.stereo_layout, previous.edition_id) ORDER BY 1
		ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
	`CREATE OR REPLACE FUNCTION content_category_editions_updated() RETURNS trigger AS $$
BEGIN
	INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT changed.scene_id FROM (
		SELECT edition.scene_id FROM new_rows edition JOIN old_rows previous ON previous.id = edition.id
			WHERE edition.scene_id IS DISTINCT FROM previous.scene_id
		UNION SELECT previous.scene_id FROM new_rows edition JOIN old_rows previous ON previous.id = edition.id
			WHERE edition.scene_id IS DISTINCT FROM previous.scene_id) changed ORDER BY 1
		ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
	// Scene merges: a merged-away scene counts for no performer.
	`CREATE OR REPLACE FUNCTION content_category_merges_changed() RETURNS trigger AS $$
BEGIN
	IF TG_OP IN ('INSERT', 'UPDATE') THEN
		INSERT INTO content_category_dirty_performers (performer_id) SELECT DISTINCT link.entity_id FROM new_rows merge
			JOIN scene_entity_relationships link ON link.scene_id = merge.source_scene_id
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'performer' ORDER BY 1
			ON CONFLICT (performer_id) DO UPDATE SET performer_id = EXCLUDED.performer_id;
	END IF;
	IF TG_OP IN ('DELETE', 'UPDATE') THEN
		INSERT INTO content_category_dirty_performers (performer_id) SELECT DISTINCT link.entity_id FROM old_rows merge
			JOIN scene_entity_relationships link ON link.scene_id = merge.source_scene_id
			JOIN catalog_entities entity ON entity.id = link.entity_id AND entity.kind = 'performer' ORDER BY 1
			ON CONFLICT (performer_id) DO UPDATE SET performer_id = EXCLUDED.performer_id;
	END IF;
	RETURN NULL;
END
$$ LANGUAGE plpgsql`,
}

// contentCategoryV2RepairStatements are round 2's schema (migrationContentCategoryV2Repairs): the
// rule v2 statements again, for a database whose triggers still wrote formats, then the tables
// round 2 adds and the video formats every scene's presentations give now.
var contentCategoryV2RepairStatements = append(append([]string{}, contentCategoryV2Statements...),
	`DROP FUNCTION IF EXISTS content_category_refresh_formats(VARCHAR[])`,
	`CREATE TABLE IF NOT EXISTS content_category_parked (
		queue VARCHAR(16) NOT NULL,
		row_id VARCHAR(36) NOT NULL,
		error TEXT NOT NULL,
		parked_at VARCHAR(35) NOT NULL,
		PRIMARY KEY (queue, row_id)
	)`,
	`CREATE TABLE IF NOT EXISTS content_category_reconcile (
		id SMALLINT PRIMARY KEY CHECK (id = 1),
		cursor_id VARCHAR(36) NOT NULL DEFAULT '',
		started_at VARCHAR(35) NOT NULL DEFAULT '',
		due_at VARCHAR(35) NOT NULL DEFAULT '',
		checked BIGINT NOT NULL DEFAULT 0,
		requeued BIGINT NOT NULL DEFAULT 0,
		work_ms BIGINT NOT NULL DEFAULT 0,
		finished_at VARCHAR(35) NOT NULL DEFAULT '',
		last_checked BIGINT NOT NULL DEFAULT 0,
		last_requeued BIGINT NOT NULL DEFAULT 0,
		last_elapsed_ms BIGINT NOT NULL DEFAULT 0,
		last_work_ms BIGINT NOT NULL DEFAULT 0
	)`,
	`INSERT INTO content_category_reconcile (id) VALUES (1) ON CONFLICT (id) DO NOTHING`,
	`CREATE TABLE IF NOT EXISTS content_category_revisions (
		library_id VARCHAR(36) PRIMARY KEY,
		revision BIGINT NOT NULL DEFAULT 0,
		FOREIGN KEY (library_id) REFERENCES libraries(id) ON DELETE CASCADE
	)`,
	`ALTER TABLE featured_category_snapshots ADD COLUMN IF NOT EXISTS content_category_revision BIGINT NOT NULL DEFAULT 0`,
	// Every scene's formats as its presentations give them, written only where they differ.
	`UPDATE scenes SET video_formats = computed.formats FROM (
		SELECT video_edition.scene_id,
			MAX(CASE WHEN `+presentationIsVRSQL+` THEN 0 ELSE 1 END) * `+fmt.Sprint(videoFormatFlat)+` +
			MAX(CASE WHEN `+presentationIsVRSQL+` THEN 1 ELSE 0 END) * `+fmt.Sprint(videoFormatVR)+` AS formats
		FROM editions video_edition JOIN presentations video_presentation ON video_presentation.edition_id = video_edition.id
		GROUP BY video_edition.scene_id) computed
	WHERE scenes.id = computed.scene_id AND scenes.video_formats <> computed.formats`,
)

// contentCategoryTriggers are the statement triggers of rule v2: table,
// function, the transition tables' names, and the function of an update
// when it differs (one that reads only the columns that matter).
var contentCategoryTriggers = []struct {
	table, function, oldName, newName, updateFunction string
}{
	{"scene_entity_relationships", "content_category_links_changed", "old_links", "new_links", ""},
	{"relational_metadata_claims", "content_category_genders_changed", "old_rows", "new_rows", ""},
	{"metadata_overrides", "content_category_genders_changed", "old_rows", "new_rows", ""},
	{"metadata_providers", "content_category_providers_changed", "old_rows", "new_rows",
		"content_category_providers_updated"},
	{"presentations", "content_category_presentations_changed", "old_rows", "new_rows",
		"content_category_presentations_updated"},
	{"editions", "content_category_editions_changed", "old_rows", "new_rows", "content_category_editions_updated"},
	{"scene_identity_merges", "content_category_merges_changed", "old_rows", "new_rows", ""},
}

// installContentCategoryV2Tx creates rule v2's stored values and triggers.
func (database *Database) installContentCategoryV2Tx(ctx context.Context, tx *sql.Tx) error {
	for _, statement := range contentCategoryV2Statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("install content category rule v2: %w", err)
		}
	}
	for _, trigger := range contentCategoryTriggers {
		update := trigger.function
		if trigger.updateFunction != "" {
			update = trigger.updateFunction
		}
		for _, event := range []struct{ name, when, referencing, function string }{
			{"inserted", "INSERT", "NEW TABLE AS " + trigger.newName, trigger.function},
			{"updated", "UPDATE", "OLD TABLE AS " + trigger.oldName + " NEW TABLE AS " + trigger.newName, update},
			{"deleted", "DELETE", "OLD TABLE AS " + trigger.oldName, trigger.function},
		} {
			name := "content_category_" + trigger.table + "_" + event.name
			if _, err := tx.ExecContext(ctx, `DROP TRIGGER IF EXISTS `+name+` ON `+trigger.table); err != nil {
				return fmt.Errorf("replace content category trigger: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `CREATE TRIGGER `+name+` AFTER `+event.when+` ON `+trigger.table+`
				REFERENCING `+event.referencing+` FOR EACH STATEMENT EXECUTE FUNCTION `+event.function+`()`); err != nil {
				return fmt.Errorf("create content category trigger: %w", err)
			}
		}
	}
	for _, statement := range []string{
		`DROP TRIGGER IF EXISTS content_category_tags_updated ON catalog_entities`,
		`CREATE TRIGGER content_category_tags_updated AFTER UPDATE ON catalog_entities
			REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows
			FOR EACH STATEMENT EXECUTE FUNCTION content_category_tags_changed()`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("create content category tag trigger: %w", err)
		}
	}
	return nil
}

// enqueueContentCategoryBackfillTx queues every performer's gender and
// membership and every scene for the drainer: the rule v2 backfill, which
// RefreshContentCategories runs in batches after the migration.
func (database *Database) enqueueContentCategoryBackfillTx(ctx context.Context, tx *sql.Tx) error {
	for _, statement := range []string{
		`INSERT INTO content_category_dirty_genders (entity_id) SELECT id FROM catalog_entities WHERE kind='performer'
			ON CONFLICT DO NOTHING`,
		`INSERT INTO content_category_dirty_scenes (scene_id) SELECT id FROM scenes ON CONFLICT DO NOTHING`,
		`INSERT INTO content_category_dirty_performers (performer_id) SELECT id FROM catalog_entities
			WHERE kind='performer' ON CONFLICT DO NOTHING`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("queue the content category backfill: %w", err)
		}
	}
	return nil
}

// membershipKey is one membership row's key.
type membershipKey struct {
	entity          string
	category, video int64
}

// scanMemberships reads membership rows as returned by a write.
func scanMemberships(rows *sql.Rows, err error) (map[membershipKey]int64, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[membershipKey]int64{}
	for rows.Next() {
		var key membershipKey
		var scenes int64
		if err := rows.Scan(&key.entity, &key.category, &key.video, &scenes); err != nil {
			return nil, err
		}
		result[key] = scenes
	}
	return result, rows.Err()
}

const contentGenderExpirySweepInterval = 3 * time.Minute

// sweepExpiredContentGenders queues the performers whose gender claims, from
// a provider whose claims expire, expired since the last sweep: their winner
// may have changed with no write. Each policy remembers the cutoff it swept
// to. Observations are stored as text and compared in byte order (COLLATE
// "C"), as claimObservationSecondLayout describes.
func (database *Database) sweepExpiredContentGenders(ctx context.Context) error {
	now := database.claimResolutionNow().Truncate(contentGenderExpirySweepInterval)
	for _, policy := range providerExpiryPolicies {
		key := policy.adapterKind + "/" + policy.pluginID
		cutoff := policy.cutoff(now).Format(claimObservationSecondLayout)
		var swept string
		err := database.sql.QueryRowContext(ctx, database.bind(`SELECT swept_until FROM content_category_expiry_sweeps
			WHERE policy=?`), key).Scan(&swept)
		if errors.Is(err, sql.ErrNoRows) {
			// The first sweep is the migration's backfill, which resolves
			// every gender at its own time.
			if _, err := database.sql.ExecContext(ctx, database.bind(`INSERT INTO content_category_expiry_sweeps
				(policy,swept_until) VALUES (?,?) ON CONFLICT (policy) DO NOTHING`), key, cutoff); err != nil {
				return fmt.Errorf("start the content gender expiry sweep: %w", err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("read the content gender expiry sweep: %w", err)
		}
		if swept >= cutoff {
			continue
		}
		tx, err := database.sql.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin the content gender expiry sweep: %w", err)
		}
		// Claim this interval before reading the claims. A competing drainer that
		// read the same cutoff must not repeat the sweep or move the watermark back.
		advanced, err := tx.ExecContext(ctx, database.bind(`UPDATE content_category_expiry_sweeps
			SET swept_until=? WHERE policy=? AND swept_until=?`), cutoff, key, swept)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("advance the content gender expiry sweep: %w", err)
		}
		changed, err := advanced.RowsAffected()
		if err != nil || changed == 0 {
			_ = tx.Rollback()
			if err != nil {
				return fmt.Errorf("read the content gender expiry sweep update: %w", err)
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO content_category_dirty_genders (entity_id)
			SELECT DISTINCT claim.entity_id FROM relational_metadata_claims claim
			JOIN catalog_entities entity ON entity.id=claim.entity_id AND entity.kind='performer'
			JOIN metadata_providers provider ON provider.library_id=entity.library_id
				AND provider.provider_key=claim.provider
			WHERE claim.field_name='gender' AND (provider.adapter_kind=? OR provider.plugin_id=?)
			AND claim.observed_at COLLATE "C" >= ? AND claim.observed_at COLLATE "C" < ?
			ORDER BY 1 ON CONFLICT (entity_id) DO UPDATE SET entity_id = EXCLUDED.entity_id`), policy.adapterKind, policy.pluginID, swept, cutoff); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("queue expired content genders: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit the content gender expiry sweep: %w", err)
		}
	}
	return nil
}

// sceneContentCategorySQL keeps the scenes (alias.id, alias.content_categories
// of the scenes table) the category lists. It returns "" for All. The bit is
// a constant, so a partial index on it can serve the predicate.
func sceneContentCategorySQL(category contentcategory.Category, scene string) string {
	bit := category.Bit()
	if bit == 0 {
		return ""
	}
	return fmt.Sprintf(` AND (%s.content_categories & %d)<>0`, scene, bit)
}

// sceneVideoFormatSQL keeps the scenes (alias) with a presentation of the
// video choice ("vr" or "flat"); it returns "" for any.
func sceneVideoFormatSQL(video, scene string) string {
	switch video {
	case "vr":
		return fmt.Sprintf(` AND (%s.video_formats & %d)<>0`, scene, videoFormatVR)
	case "flat":
		return fmt.Sprintf(` AND (%s.video_formats & %d)<>0`, scene, videoFormatFlat)
	}
	return ""
}

// membershipChoice is a category and video choice as the membership table
// keys it.
func membershipChoice(category contentcategory.Category, video string) (int64, int64) {
	var format int64
	switch video {
	case "vr":
		format = videoFormatVR
	case "flat":
		format = videoFormatFlat
	}
	return int64(category.Bit()), format
}

// contentChoiceBit is a category and video choice's bit in
// catalog_entities.content_choices: three bits per category (All, Straight,
// Gay, Trans), one per format (any, flat, VR).
func contentChoiceBit(categoryBit, format int64) int64 {
	var index int64
	switch contentcategory.Mask(categoryBit) {
	case contentcategory.Straight.Bit():
		index = 1
	case contentcategory.Gay.Bit():
		index = 2
	case contentcategory.Trans.Bit():
		index = 3
	}
	return 1 << (index*3 + format)
}

// entityChoiceSQL keeps the performers or studios (alias) with at least one
// scene that passes the category and video choice, by their stored choices.
// It returns "" when nothing is chosen, which lists every one.
func entityChoiceSQL(category contentcategory.Category, video, entity string) (string, []any) {
	categoryBit, format := membershipChoice(category, video)
	if categoryBit == 0 && format == 0 {
		return "", nil
	}
	return ` AND (` + entity + `.content_choices & CAST(? AS INTEGER))<>0`, []any{contentChoiceBit(categoryBit, format)}
}

// entityChoiceCountsTx reads every performer's or studio's (membership's kind) scene count under
// a choice in a library, from the choice's index.
func (database *Database) entityChoiceCountsTx(ctx context.Context, tx *sql.Tx, membership contentMembership,
	libraryID string, category contentcategory.Category, video string) (map[string]int64, error) {
	categoryBit, format := membershipChoice(category, video)
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT `+membership.column+`,scenes FROM `+membership.table+`
		WHERE library_id=? AND category=? AND video=?`), libraryID, categoryBit, format)
	if err != nil {
		return nil, fmt.Errorf("read %s choice counts: %w", membership.kind, err)
	}
	defer rows.Close()
	counts := map[string]int64{}
	for rows.Next() {
		var id string
		var count int64
		if err := rows.Scan(&id, &count); err != nil {
			return nil, fmt.Errorf("scan %s choice count: %w", membership.kind, err)
		}
		counts[id] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s choice counts: %w", membership.kind, err)
	}
	return counts, nil
}

// hydrateEntityChoiceCounts sets each performer's or studio's (membership's kind) scene count to
// its scenes that pass the category and video choice, from its memberships' primary keys.
func (database *Database) hydrateEntityChoiceCounts(ctx context.Context, membership contentMembership,
	entities []CatalogEntity, category contentcategory.Category, video string) error {
	if len(entities) == 0 {
		return nil
	}
	ids := make([]string, len(entities))
	for index := range entities {
		ids[index] = entities[index].ID
	}
	placeholders, arguments := idPlaceholders(ids)
	categoryBit, format := membershipChoice(category, video)
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT `+membership.column+`,scenes FROM `+membership.table+`
		WHERE category=? AND video=? AND `+membership.column+` IN (`+placeholders+`)`),
		append([]any{categoryBit, format}, arguments...)...)
	if err != nil {
		return fmt.Errorf("read %s choice counts: %w", membership.kind, err)
	}
	defer rows.Close()
	counts := map[string]int64{}
	for rows.Next() {
		var id string
		var count int64
		if err := rows.Scan(&id, &count); err != nil {
			return fmt.Errorf("scan %s choice count: %w", membership.kind, err)
		}
		counts[id] = count
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate %s choice counts: %w", membership.kind, err)
	}
	for index := range entities {
		entities[index].SceneCount = counts[entities[index].ID]
	}
	return nil
}

// ContentCategoryCounts is a count for each category that selects.
type ContentCategoryCounts struct {
	Straight int64 `json:"straight"`
	Gay      int64 `json:"gay"`
	Trans    int64 `json:"trans"`
}

// ContentCategoryDiagnostics counts what rule v2 decided in a library, from the
// stored values: numbers only.
type ContentCategoryDiagnostics struct {
	RuleVersion string `json:"ruleVersion"`
	// Scenes and Performers are what each category lists (merged-away scenes count for none).
	Scenes     ContentCategoryCounts `json:"scenes"`
	Performers ContentCategoryCounts `json:"performers"`
	// AllOnlyScenes have no performers and no category tag, so only All lists them. A scene still
	// queued is pending, not All only.
	AllOnlyScenes int64 `json:"allOnlyScenes"`
	// MixedScenes have performers of known and of unknown gender; MixedFallbackScenes of them
	// were not decided by the known genders, so their tags decided, or Straight.
	MixedScenes         int64 `json:"mixedScenes"`
	MixedFallbackScenes int64 `json:"mixedFallbackScenes"`
	// Pending is the rows still queued for the refresh, in every library; until it is zero some
	// counts are not final.
	Pending int64 `json:"pending"`
	// Parked is the rows the refresh set aside because it could not write them (each logged with
	// its error); a later write to the row, or the next reconciliation, tries it again.
	Parked int64 `json:"parked"`
	// Reconciliation is the last finished sweep that compared every scene's stored values with a
	// fresh computation.
	Reconciliation ContentCategoryReconcileSummary `json:"reconciliation"`
}

// ContentCategoryDiagnostics reads libraryID's rule v2 counts.
func (database *Database) ContentCategoryDiagnostics(ctx context.Context, libraryID string) (ContentCategoryDiagnostics, error) {
	if _, err := database.GetLibrary(ctx, strings.TrimSpace(libraryID)); err != nil {
		return ContentCategoryDiagnostics{}, err
	}
	result := ContentCategoryDiagnostics{RuleVersion: contentcategory.Version}
	straight, gay, trans := contentcategory.Straight.Bit(), contentcategory.Gay.Bit(), contentcategory.Trans.Bit()
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT
			COUNT(*) FILTER (WHERE (content_categories & ?)<>0),
			COUNT(*) FILTER (WHERE (content_categories & ?)<>0),
			COUNT(*) FILTER (WHERE (content_categories & ?)<>0),
			COUNT(*) FILTER (WHERE content_categories=0 AND NOT EXISTS (SELECT 1 FROM content_category_dirty_scenes
				queued WHERE queued.scene_id=scenes.id)),
			COUNT(*) FILTER (WHERE (content_category_flags & ?)<>0),
			COUNT(*) FILTER (WHERE (content_category_flags & ?)=?)
		FROM scenes WHERE library_id=? AND NOT EXISTS (SELECT 1 FROM scene_identity_merges m WHERE m.source_scene_id=scenes.id)`),
		int64(straight), int64(gay), int64(trans), contentCategoryMixed, contentCategoryMixed|contentCategoryFallback,
		contentCategoryMixed|contentCategoryFallback, libraryID).Scan(&result.Scenes.Straight, &result.Scenes.Gay,
		&result.Scenes.Trans, &result.AllOnlyScenes, &result.MixedScenes, &result.MixedFallbackScenes); err != nil {
		return ContentCategoryDiagnostics{}, fmt.Errorf("count content category decisions: %w", err)
	}
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT
			COUNT(*) FILTER (WHERE category=?), COUNT(*) FILTER (WHERE category=?), COUNT(*) FILTER (WHERE category=?)
		FROM performer_content_memberships WHERE library_id=? AND video=0`), int64(straight), int64(gay), int64(trans),
		libraryID).Scan(&result.Performers.Straight, &result.Performers.Gay, &result.Performers.Trans); err != nil {
		return ContentCategoryDiagnostics{}, fmt.Errorf("count content category performers: %w", err)
	}
	if err := database.sql.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM content_category_dirty_genders)
		+ (SELECT COUNT(*) FROM content_category_dirty_scenes)
		+ (SELECT COUNT(*) FROM content_category_dirty_performers)
		+ (SELECT COUNT(*) FROM content_category_dirty_studios)`).Scan(&result.Pending); err != nil {
		return ContentCategoryDiagnostics{}, fmt.Errorf("count the content category queues: %w", err)
	}
	if err := database.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM content_category_parked`).Scan(&result.Parked); err != nil {
		return ContentCategoryDiagnostics{}, fmt.Errorf("count parked content category rows: %w", err)
	}
	state, err := database.contentCategoryReconciliation(ctx)
	if err != nil {
		return ContentCategoryDiagnostics{}, err
	}
	result.Reconciliation = ContentCategoryReconcileSummary{FinishedAt: state.FinishedAt, Scenes: state.LastScenes,
		Requeued: state.LastRequeued, WorkMS: state.LastWorkMS, ElapsedMS: state.LastDurationMS}
	return result, nil
}

// contentCategoryRefreshInterval is how often the drainer looks at its
// queues when it has nothing to do.
const contentCategoryRefreshInterval = time.Second

// lockContentCategoryKeysTx takes, in key order, the content category queue rows of entities and
// of the scenes they are on: an identity write (a merge, unmerge or split) calls it after the
// library's identity lock and before its first write. The lock order is the library's identity
// lock, then queue keys (genders, scenes, performers, each in key order), then scenes by ID; the
// refresh takes queue keys (skipping locked ones) and then scenes by ID, so neither waits on the
// other while holding what the other needs (a merge and the gender refresh
// deadlocked). The rows also queue the work the write's triggers would queue.
func (database *Database) lockContentCategoryKeysTx(ctx context.Context, tx *sql.Tx, entityIDs []string) error {
	if len(entityIDs) == 0 {
		return nil
	}
	ids := slices.Sorted(slices.Values(entityIDs))
	placeholders, arguments := idPlaceholders(ids)
	values := `SELECT id FROM (VALUES ` + strings.Repeat("(?),", len(ids)-1) + `(?)) AS keys(id)
		WHERE EXISTS (SELECT 1 FROM catalog_entities entity WHERE entity.id = keys.id AND entity.kind = 'performer') ORDER BY 1`
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO content_category_dirty_genders (entity_id) ` + values +
			` ON CONFLICT (entity_id) DO UPDATE SET entity_id = EXCLUDED.entity_id`, arguments},
		{`INSERT INTO content_category_dirty_scenes (scene_id) SELECT DISTINCT scene_id FROM scene_entity_relationships
			WHERE entity_id IN (` + placeholders + `) ORDER BY 1 ON CONFLICT (scene_id) DO UPDATE SET scene_id = EXCLUDED.scene_id`, arguments},
		{`INSERT INTO content_category_dirty_performers (performer_id) ` + values +
			` ON CONFLICT (performer_id) DO UPDATE SET performer_id = EXCLUDED.performer_id`, arguments},
	} {
		if _, err := tx.ExecContext(ctx, database.bind(statement.sql), statement.args...); err != nil {
			return fmt.Errorf("lock content category keys: %w", err)
		}
	}
	return nil
}
