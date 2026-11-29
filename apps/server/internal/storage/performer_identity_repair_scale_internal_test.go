package storage

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// This optional rehearsal uses the real repair path and a synthetic library with
// 26,000 performers, 3.7 million scene links, 500 previously split pairs,
// and current cast evidence for majority re-homes and scene folds.
func TestPerformerIdentityRepairAtLibraryScale(t *testing.T) {
	if os.Getenv("VELVET_IDENTITY_REPAIR_SCALE") != "1" {
		t.Skip("set VELVET_IDENTITY_REPAIR_SCALE=1 for the library-size rehearsal")
	}
	type refresh struct{ scene, cast string }
	var casts []refresh
	f, maintenance, _ := maintenanceFixture(t, func(f *splitFixture) {
		at := f.now()
		f.sql(`INSERT INTO catalog_entities (id,library_id,kind,name,name_key,match_key,description,created_at,updated_at)
			SELECT 'p-'||i,?,'performer','Performer '||n,'performer '||n,'performer '||n,'',?,?
			FROM generate_series(1,25999) i CROSS JOIN LATERAL
				(SELECT CASE WHEN i <= 1000 THEN (i + 1) / 2 ELSE i END AS n) names`, defaultLibraryID, at, at)
		f.sql(`INSERT INTO catalog_entity_aliases (library_id,namespace,external_id,entity_id,created_at)
			SELECT ?,'stashdb','s-'||i,'p-'||i,? FROM generate_series(1,25999) i
			UNION ALL SELECT ?,'theporndb','t-'||i,'p-'||(i*2-1),? FROM generate_series(1,500) i`,
			defaultLibraryID, at, defaultLibraryID, at)
		f.sql(`INSERT INTO scenes (id,library_id,title,created_at,updated_at)
			SELECT 'scene-'||i,?,'Scene '||i,?,? FROM generate_series(1,185000) i`, defaultLibraryID, at, at)
		f.sql(`INSERT INTO scene_entity_relationships (scene_id, entity_id, position)
			SELECT 'scene-'||s, 'p-'||(CASE WHEN s <= 1000 AND p < 2 THEN ((s+1)/2)*2-1+p
				ELSE 1001 + ((s*31+p*11) % 24999) END), p
			FROM generate_series(1,185000) s CROSS JOIN generate_series(0,19) p`)
		f.sql(`INSERT INTO scene_provider_metadata_claims
			(id,scene_id,provider_id,field_name,value_json,evidence_json,evidence_digest,confidence,authority,observed_at,created_at)
			SELECT 'stash-'||i,'scene-'||i,?,'performers',json_build_array(json_build_object('performer',
				json_build_object('id','s-'||CASE WHEN i <= 1000 THEN ((i+1)/2)*2 ELSE 1001+(i*31)%24999 END)))::text,
				'{}','stash-'||i,1,100,?,?
			FROM generate_series(1,185000) i
			UNION ALL
			SELECT 'tpdb-'||i,'scene-'||i,?,'performers',json_build_array(json_build_object('performer',
				json_build_object('id','t-'||((i+1)/2))))::text,
				'{}','tpdb-'||i,1,100,?,? FROM generate_series(1,1000) i`,
			f.providers["stashdb"], at, at, f.providers["theporndb"], at, at)
		f.sql(`INSERT INTO catalog_entity_split_events
			(id,library_id,kind,entity_id,new_entity_id,reason,snapshot_json,evidence_json,occurred_at,reversed_at)
			SELECT 'split-'||i,?,'performer','p-'||(i*2-1),'p-'||(i*2),'scale fixture','{}','{}',?,''
			FROM generate_series(1,500) i`, defaultLibraryID, at)
		root := f.entity
		for i := range 20 {
			name := fmt.Sprintf("Majority %d", i)
			source, destination, moved := fmt.Sprintf("ms-%d", i), fmt.Sprintf("md-%d", i), fmt.Sprintf("moved-%d", i)
			f.performer(source, name, "stashdb", source)
			f.performer(destination, name, "stashdb", destination)
			f.entity = source
			f.providerID("theporndb", moved, "")
			f.sql(`UPDATE relational_metadata_claims SET value_json = ? WHERE id = ?`, string(mustMetadataJSON(name)), "c-"+moved+"-name")
			cast := fmt.Sprintf(`[{"performer":{"id":%q,"name":%q}}]`, moved, name)
			for n := range 12 {
				scene := fmt.Sprintf("majority-%d-%d", i, n)
				switch {
				case n < 10:
					f.scene(scene, false, "stashdb:"+destination)
				case n == 10:
					f.scene(scene, false, "stashdb:"+source)
				default:
					f.scene(scene, false)
				}
				if n < 10 || n == 10 && i%2 == 0 {
					f.sql(`INSERT INTO scene_entity_relationships (scene_id,entity_id,position) VALUES (?,?,1)`, scene, destination)
				}
				applyPerformerCastForTest(f, "theporndb", scene, cast)
				if n == 10 && i%2 == 0 {
					// Some conflicting scenes begin with a stray provider-owned credit.
					f.sql(`INSERT INTO metadata_provider_relationship_ownership
						(provider_id,target_kind,target_id,entity_id,active,created_at) VALUES (?,'scene',?,?,TRUE,?)`,
						f.providers["theporndb"], scene, destination, f.now())
				}
				casts = append(casts, refresh{scene, cast})
			}

			name = fmt.Sprintf("Fold %d", i)
			source, destination = fmt.Sprintf("fs-%d", i), fmt.Sprintf("fd-%d", i)
			f.performer(source, name, "theporndb", source)
			f.performer(destination, name, "stashdb", destination)
			f.entity = source
			scene := fmt.Sprintf("fold-%d", i)
			f.scene(scene, false, "stashdb:"+destination)
			f.sql(`INSERT INTO scene_entity_relationships (scene_id,entity_id,position) VALUES (?,?,1)`, scene, destination)
			f.sql(`INSERT INTO metadata_provider_relationship_ownership
				(provider_id,target_kind,target_id,entity_id,active,created_at) VALUES (?,'scene',?,?,TRUE,?)`,
				f.providers["theporndb"], scene, source, f.now())
			cast = fmt.Sprintf(`[{"performer":{"id":%q,"name":%q}}]`, source, name)
			applyPerformerCastForTest(f, "theporndb", scene, cast)
			casts = append(casts, refresh{scene, cast})
		}
		f.entity = root
		f.sql(`ANALYZE`)
	})
	started := time.Now()
	preview, err := maintenance.PreviewRepair(f.ctx, defaultLibraryID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("preview: %s, totals %+v", time.Since(started).Round(time.Millisecond), preview.Totals)
	if preview.Totals.PastSplits != 500 || preview.Totals.IDsRehomed != 520 || preview.Totals.SceneRuleFolds != 30 ||
		preview.Totals.MajorityRehomes != 20 || preview.Totals.MajorityAgreeingScenes != 200 ||
		preview.Totals.MajorityContradictingScenes != 20 || preview.Totals.MajorityUnconfirmedScenes != 20 {
		t.Fatalf("unexpected repair coverage: %+v", preview.Totals)
	}
	started = time.Now()
	first, err := maintenance.applyRepairBatch(f.ctx, preview, nil, nil)
	if err != nil || first.Actions != performerRepairBatch {
		t.Fatalf("first repair batch: %+v %v", first, err)
	}
	applied, err := maintenance.ApplyRepair(f.ctx, preview)
	if err != nil || applied.Actions != len(preview.Actions) || len(applied.EventIDs) != 540 {
		t.Fatalf("resumed repair: %+v %v", applied, err)
	}
	t.Logf("apply with resume after the first batch: %s, actions %d, corrections %d",
		time.Since(started).Round(time.Millisecond), applied.Actions, len(applied.EventIDs))

	started = time.Now()
	for _, observation := range casts {
		applyPerformerCastForTest(f, "theporndb", observation.scene, observation.cast)
	}
	t.Logf("re-applied %d casts: %s", len(casts), time.Since(started).Round(time.Millisecond))
	started = time.Now()
	again, err := maintenance.PreviewRepair(f.ctx, defaultLibraryID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("preview after cast re-apply: %s, totals %+v", time.Since(started).Round(time.Millisecond), again.Totals)
	if again.Totals.DoubleCreditScenes != 0 {
		t.Fatalf("cast re-apply restored duplicate credits: %+v", again.Totals)
	}
	started = time.Now()
	reapplied, err := maintenance.ApplyRepair(f.ctx, again)
	if err != nil || len(reapplied.EventIDs) != 0 {
		t.Fatalf("re-apply created corrections: %+v, %v", reapplied, err)
	}
	t.Logf("repair re-apply: %s, actions %d, corrections %d",
		time.Since(started).Round(time.Millisecond), reapplied.Actions, len(reapplied.EventIDs))

	started = time.Now()
	f.performer("fold-survivor", "Fold 0", "iafd", "fold-survivor-id")
	if _, err := f.database.MergeCatalogEntities(f.ctx, "fold-survivor", "fd-0", "operator"); err != nil {
		t.Fatal(err)
	}
	applyPerformerCastForTest(f, "theporndb", "fold-0", `[{"performer":{"id":"fs-0","name":"Fold 0"}}]`)
	assertFoldLink(t, f, "fold-0", "fs-0", "fold-survivor", false)
	t.Logf("retained performer merge and refresh: %s", time.Since(started).Round(time.Millisecond))
	started = time.Now()
	afterMerge, err := maintenance.PreviewRepair(f.ctx, defaultLibraryID)
	if err != nil || afterMerge.Totals.DoubleCreditScenes != 0 {
		t.Fatalf("post-merge preview: %+v, %v", afterMerge.Totals, err)
	}
	result, err := maintenance.ApplyRepair(f.ctx, afterMerge)
	if err != nil || result.Actions != 0 || len(result.EventIDs) != 0 {
		t.Fatalf("post-merge repair: %+v, %v", result, err)
	}
	t.Logf("post-merge repair preview and apply: %s, duplicates %d, actions %d, corrections %d",
		time.Since(started).Round(time.Millisecond), afterMerge.Totals.DoubleCreditScenes, result.Actions, len(result.EventIDs))

}
