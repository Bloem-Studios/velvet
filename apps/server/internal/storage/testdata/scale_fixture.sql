-- Scale fixture: a synthetic library of 162,413 scenes and 26,000
-- performers, sized like a large real-world library. Deterministic: every
-- choice is a hash of the row number.
\set ON_ERROR_STOP on
BEGIN;
CREATE OR REPLACE FUNCTION scale_pick(value text, modulus integer) RETURNS integer LANGUAGE sql IMMUTABLE AS
	$$ SELECT (('x' || substr(md5(value), 1, 8))::bit(32)::bigint % modulus)::integer $$;

INSERT INTO libraries (id, name, name_key, created_at, updated_at)
	VALUES ('00000000-0000-4000-8000-0000000cc2a1', 'Scale fixture', 'scale fixture', '2024-01-01T00:00:00Z',
		'2024-01-01T00:00:00Z');

INSERT INTO metadata_providers (id, library_id, provider_key, name, provider_version, endpoint, secret_reference,
	allowed_fields_json, enabled, outbound_enabled, include_drafts, include_fingerprints, timeout_ms, max_retries,
	max_result_bytes, created_at, updated_at, adapter_kind)
	VALUES ('00000000-0000-4000-8000-0000000cc2b1', '00000000-0000-4000-8000-0000000cc2a1', 'stashdb', 'StashDB',
		'stash-box-v1', 'https://stashdb.example/graphql', '', '[]', TRUE, TRUE, FALSE, FALSE, 10000, 1, 1000000,
		'2024-01-01T00:00:00Z', '2024-01-01T00:00:00Z', 'plugin');

-- Performers: 0-18199 women, 18200-23919 men, 23920-24699 trans women,
-- 24700-24829 trans men, 24830-24959 non-binary, 24960-25999 unknown.
INSERT INTO catalog_entities (id, library_id, kind, name, name_key, description, created_at, updated_at, match_key)
SELECT md5('performer' || n)::uuid::text, '00000000-0000-4000-8000-0000000cc2a1', 'performer',
	'Performer ' || n, 'performer ' || lpad(n::text, 6, '0'), '',
	to_char(timestamp '2020-01-01' + n * interval '53 minutes', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
	to_char(timestamp '2020-01-01' + n * interval '53 minutes', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
	'performer ' || n
FROM generate_series(0, 25999) n;

INSERT INTO relational_metadata_claims (id, entity_id, field_name, value_json, provider, provider_version,
	evidence_json, confidence, authority, observed_at, created_at)
SELECT md5('gender' || n)::uuid::text, md5('performer' || n)::uuid::text, 'gender',
	CASE WHEN n < 18200 THEN '"FEMALE"' WHEN n < 23920 THEN '"MALE"' WHEN n < 24700 THEN '"TRANSGENDER_FEMALE"'
		WHEN n < 24830 THEN '"TRANSGENDER_MALE"' ELSE '"NON_BINARY"' END,
	'stashdb', 'stash-box-v1', '{}', 1, 50, '2026-11-01T00:00:00Z', '2026-11-01T00:00:00Z'
FROM generate_series(0, 24959) n;

-- A person's override on one performer in a hundred (a woman read as a man).
INSERT INTO metadata_overrides (id, entity_id, field_name, value_json, actor, active_key, created_at, cleared_by)
SELECT md5('override' || n)::uuid::text, md5('performer' || n)::uuid::text, 'gender', '"MALE"', 'admin', 'active',
	'2026-11-02T00:00:00Z', ''
FROM generate_series(0, 18199, 100) n;

-- Tags: 2,000 general tags and the category tags.
INSERT INTO catalog_entities (id, library_id, kind, name, name_key, description, created_at, updated_at, match_key,
	content_category_excludes)
SELECT md5('tag' || n)::uuid::text, '00000000-0000-4000-8000-0000000cc2a1', 'tag', 'Tag ' || n,
	'tag ' || lpad(n::text, 5, '0'), '', '2020-01-01T00:00:00Z', '2020-01-01T00:00:00Z', 'tag ' || n, 0
FROM generate_series(0, 1999) n;
INSERT INTO catalog_entities (id, library_id, kind, name, name_key, description, created_at, updated_at, match_key,
	content_category_excludes)
VALUES (md5('category-gay')::uuid::text, '00000000-0000-4000-8000-0000000cc2a1', 'tag', 'Gay', 'gay', '',
		'2020-01-01T00:00:00Z', '2020-01-01T00:00:00Z', 'gay', 5),
	(md5('category-straight')::uuid::text, '00000000-0000-4000-8000-0000000cc2a1', 'tag', 'Straight', 'straight', '',
		'2020-01-01T00:00:00Z', '2020-01-01T00:00:00Z', 'straight', 6),
	(md5('category-trans')::uuid::text, '00000000-0000-4000-8000-0000000cc2a1', 'tag', 'Trans', 'trans', '',
		'2020-01-01T00:00:00Z', '2020-01-01T00:00:00Z', 'trans', 3);

-- Scenes, one edition and presentation each; a quarter VR.
INSERT INTO scenes (id, library_id, title, created_at, updated_at)
SELECT md5('scene' || n)::uuid::text, '00000000-0000-4000-8000-0000000cc2a1', 'Scene ' || n,
	to_char(timestamp '2018-01-01' + n * interval '17 minutes', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
	to_char(timestamp '2018-01-01' + n * interval '17 minutes', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
FROM generate_series(0, 162412) n;
INSERT INTO editions (id, scene_id, position, name, created_at)
SELECT md5('edition' || n)::uuid::text, md5('scene' || n)::uuid::text, 0, '', '2018-01-01T00:00:00Z'
FROM generate_series(0, 162412) n;
INSERT INTO presentations (id, edition_id, position, kind, projection, horizontal_fov, vertical_fov, stereo_layout,
	eye_order, lens_profile, flat_view_mode, created_at)
SELECT md5('presentation' || n)::uuid::text, md5('edition' || n)::uuid::text, 0, 'video',
	CASE WHEN scale_pick('vr' || n, 4) = 0 THEN 'equirectangular' ELSE '' END, 0, 0,
	CASE WHEN scale_pick('vr' || n, 4) = 0 THEN 'side_by_side' ELSE '' END, '', '', '', '2018-01-01T00:00:00Z'
FROM generate_series(0, 162412) n;

-- Each scene's performers by its mix (percent of scenes):
--   0-21 none; 22-58 woman+man; 59-72 solo woman; 73-79 two women;
--   80-84 two women+man; 85-87 two men; 88-89 solo man; 90-91 trans woman+man;
--   92 trans man+woman; 93-94 woman+unknown; 95 non-binary+woman; 96 three men;
--   97-98 woman+man+unknown; 99 two unknown.
CREATE TEMP TABLE scale_slots (scene integer, slot integer, pool text) ON COMMIT DROP;
INSERT INTO scale_slots
SELECT n, slot, pool FROM (SELECT n, scale_pick('mix' || n, 100) AS mix FROM generate_series(0, 162412) n) scenes
CROSS JOIN LATERAL (VALUES
	(0, CASE WHEN mix BETWEEN 22 AND 58 OR mix BETWEEN 59 AND 72 OR mix BETWEEN 73 AND 84 OR mix IN (92, 93, 94, 95)
			OR mix IN (97, 98) THEN 'woman'
		WHEN mix BETWEEN 85 AND 89 OR mix = 96 THEN 'man' WHEN mix IN (90, 91) THEN 'trans_woman'
		WHEN mix = 99 THEN 'unknown' END),
	(1, CASE WHEN mix BETWEEN 22 AND 58 OR mix BETWEEN 80 AND 84 OR mix IN (90, 91) OR mix IN (97, 98) THEN 'man'
		WHEN mix BETWEEN 73 AND 79 THEN 'woman' WHEN mix BETWEEN 85 AND 87 OR mix = 96 THEN 'man'
		WHEN mix = 92 THEN 'trans_man' WHEN mix IN (93, 94, 99) THEN 'unknown' WHEN mix = 95 THEN 'non_binary' END),
	(2, CASE WHEN mix BETWEEN 80 AND 84 THEN 'woman' WHEN mix = 96 THEN 'man' WHEN mix IN (97, 98) THEN 'unknown' END)
) AS slots(slot, pool)
WHERE pool IS NOT NULL;

INSERT INTO scene_entity_relationships (scene_id, entity_id, position)
SELECT DISTINCT ON (md5('scene' || scene), performer) md5('scene' || scene)::uuid::text,
	md5('performer' || performer)::uuid::text, slot
FROM (SELECT scene, slot, CASE pool
		WHEN 'woman' THEN scale_pick('p' || scene || '-' || slot, 18200)
		WHEN 'man' THEN 18200 + scale_pick('p' || scene || '-' || slot, 5720)
		WHEN 'trans_woman' THEN 23920 + scale_pick('p' || scene || '-' || slot, 780)
		WHEN 'trans_man' THEN 24700 + scale_pick('p' || scene || '-' || slot, 130)
		WHEN 'non_binary' THEN 24830 + scale_pick('p' || scene || '-' || slot, 130)
		ELSE 24960 + scale_pick('p' || scene || '-' || slot, 1040) END AS performer
	FROM scale_slots) picked;

-- Three general tags a scene, and category tags on a few, some against the
-- genders: Straight on 4%, Gay on 3%, Trans on 1% (none on the scenes without
-- performers but 3% of them).
INSERT INTO scene_entity_relationships (scene_id, entity_id, position)
SELECT DISTINCT ON (scene_id, entity_id) scene_id, entity_id, position FROM (
	SELECT md5('scene' || n)::uuid::text AS scene_id,
		md5('tag' || scale_pick('t' || n || '-' || k, 2000))::uuid::text AS entity_id, 10 + k AS position
	FROM generate_series(0, 162412) n CROSS JOIN generate_series(0, 2) k) tags;
INSERT INTO scene_entity_relationships (scene_id, entity_id, position)
SELECT md5('scene' || n)::uuid::text, md5('category-' || CASE WHEN scale_pick('c' || n, 100) < 4 THEN 'straight'
	WHEN scale_pick('c' || n, 100) < 7 THEN 'gay' ELSE 'trans' END)::uuid::text, 20
FROM generate_series(0, 162412) n
WHERE scale_pick('c' || n, 100) < 8 AND (scale_pick('mix' || n, 100) >= 22 OR scale_pick('none' || n, 100) < 3);

DROP FUNCTION scale_pick(text, integer);
COMMIT;
ANALYZE;
