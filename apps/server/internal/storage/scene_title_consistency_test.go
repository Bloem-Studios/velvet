package storage_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// Consistent scene titles: providers that
// disagree on a title only by case or punctuation publish one spelling,
// whatever order they wrote in; titles that really differ publish as before;
// an operator's title always wins; existing scenes are corrected by an
// idempotent background pass.

func TestSceneTitleConsistency(t *testing.T) {
	runSceneTitleConsistency(t, storagetest.Open(t))
}

func runSceneTitleConsistency(t *testing.T, database *storage.Database) {
	t.Run("same title in another spelling", func(t *testing.T) { sceneTitleSpellingIsStable(t, database) })
	t.Run("different titles", func(t *testing.T) { sceneTitleDisagreementIsUnchanged(t, database) })
	t.Run("manual title", func(t *testing.T) { sceneTitleManualEditWins(t, database) })
	t.Run("backfill", func(t *testing.T) { sceneTitleBackfillIsResumableAndIdempotent(t, database) })
	t.Run("combine", func(t *testing.T) { sceneTitleCombinePublishesTheRuleSpelling(t, database) })
	t.Run("pass and apply", func(t *testing.T) { sceneTitlePassNeverOverwritesANewerApply(t, database) })
	t.Run("concurrent applies", func(t *testing.T) { sceneTitleConcurrentAppliesSeeEachOther(t, database) })
	t.Run("claim budget", func(t *testing.T) { sceneTitlePassSplitsBatchesByClaims(t, database) })
	t.Run("blocked batch", func(t *testing.T) { sceneTitlePassStopsWhileBlockedOnALock(t, database) })
	t.Run("combining apply", func(t *testing.T) { sceneTitleCombiningApplyCountsItsOwnTitle(t, database) })
	t.Run("oversized scene", func(t *testing.T) { sceneTitlePassSkipsAnOversizedScene(t, database) })
	t.Run("batch deadline", func(t *testing.T) { sceneTitleBatchStopsAtItsDeadline(t, database) })
	t.Run("streaming deadline", func(t *testing.T) { sceneTitleBatchReadStopsAtItsDeadline(t, database) })
	t.Run("apply to a combined scene", func(t *testing.T) { applyToACombinedSceneLandsOnItsCanonicalScene(t, database) })
	t.Run("combine keeps the newer observation", func(t *testing.T) { combineKeepsTheNewerObservation(t, database) })
	t.Run("sub-second observations", func(t *testing.T) { subSecondObservationsCompareAsTime(t, database) })
}

// Observation times are stored with a fraction whose width varies
// ("…:00Z", "…:00.1Z"), so "newer" must mean later in time, not later in
// text: 100 ms after a whole second is newer, though it sorts first as text.
func subSecondObservationsCompareAsTime(t *testing.T, database *storage.Database) {
	fixture := newCombineFixture(t, database)
	whole, later := at(1), at(1).Add(100*time.Millisecond)
	description := func(provider storage.MetadataProvider, scene storage.Scene, value string, authority int64,
		observed time.Time, extra ...sceneClaim) {
		fixture.t.Helper()
		claims := append(extra, sceneClaim{"description", jsonString(value), authority, 1, observed})
		fixture.claim(provider, scene, claims...)
	}
	for _, order := range []struct {
		name            string
		first, second   time.Time
		secondIsNewer   bool
		wantDescription string
	}{
		{"second 100 ms later", whole, later, true, "StashDB description"},
		{"second 100 ms earlier", later, whole, false, "ThePornDB description"},
	} {
		// The plain upsert: StashDB observes the same description again with a
		// higher authority.
		scene := fixture.scene("upsert-" + order.name + ".mp4")
		description(fixture.theporndb, scene, "ThePornDB description", 20, whole)
		description(fixture.stashdb, scene, "StashDB description", 10, order.first)
		description(fixture.stashdb, scene, "StashDB description", 30, order.second)
		if got := fixture.views(scene).detail.Description; got != order.wantDescription {
			t.Errorf("upsert, %s: description %q, want %q", order.name, got, order.wantDescription)
		}

		// The combine: the source holds the second observation of a claim the
		// canonical scene holds at the first.
		label := "observed-" + strings.ReplaceAll(order.name, " ", "-")
		canonical, source := fixture.scene("canonical-"+label+".mp4"), fixture.scene("source-"+label+".mp4")
		description(fixture.theporndb, canonical, "ThePornDB description", 20, whole)
		description(fixture.stashdb, canonical, "StashDB description", 10, order.first, stashdbAlias(label))
		description(fixture.stashdb, source, "StashDB description", 30, order.second, stashdbAlias(label))
		if got := fixture.views(canonical).detail.Description; got != order.wantDescription {
			t.Errorf("combine, %s: description %q, want %q", order.name, got, order.wantDescription)
		}
	}

	// A provider's latest observation of a field, and the most recent of
	// equal-ranked titles, are the later in time.
	scene := fixture.scene("latest.mp4")
	description(fixture.stashdb, scene, "Later description", 10, later)
	description(fixture.stashdb, scene, "Earlier description", 10, whole)
	if got := fixture.views(scene).detail.Description; got != "Later description" {
		t.Errorf("latest observation: description %q, want the later one", got)
	}
	titled := fixture.scene("latest-title.mp4")
	fixture.claim(fixture.stashdb, titled, sceneClaim{"title", `"Later Title"`, 50, 1, later})
	fixture.claim(fixture.theporndb, titled, sceneClaim{"title", `"Earlier Title"`, 50, 1, whole})
	if title := fixture.sceneRow(titled).Title; title != "Later Title" {
		t.Errorf("title ranking: title %q, want the later one", title)
	}
}

// combineFixture has stash-box providers that may name scene ids.
type combineFixture struct {
	sceneClaimFixture
	stashdb, theporndb storage.MetadataProvider
}

func newCombineFixture(t *testing.T, database *storage.Database) combineFixture {
	fixture := newSceneClaimFixture(t, database)
	fields := append([]string{"external_alias"}, sceneClaimFields...)
	provider := func(key string) storage.MetadataProvider {
		created, err := database.CreateMetadataProvider(fixture.ctx, storage.CreateMetadataProviderParams{
			LibraryID: fixture.library.ID, Key: key, Name: key, Version: "1", AllowedFields: fields})
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	return combineFixture{sceneClaimFixture: fixture, stashdb: provider("stashdb"), theporndb: provider("theporndb")}
}

func stashdbAlias(id string) sceneClaim {
	return sceneClaim{"external_alias", fmt.Sprintf(`{"namespace":"stashdb","externalId":%q}`, id), 50, 1, at(0)}
}

// combined makes two scenes and combines the first into the second through
// a StashDB id, returning the source (now a redirect) and canonical scenes.
func (fixture combineFixture) combined(label string) (storage.Scene, storage.Scene) {
	fixture.t.Helper()
	canonical, source := fixture.scene("canonical-"+label+".mp4"), fixture.scene("source-"+label+".mp4")
	fixture.claim(fixture.stashdb, canonical, stashdbAlias(label))
	fixture.claim(fixture.stashdb, source, stashdbAlias(label))
	return source, canonical
}

// A queued apply can still name a scene that was combined into another; its
// claims land on the canonical scene, whatever order they come in.
func applyToACombinedSceneLandsOnItsCanonicalScene(t *testing.T, database *storage.Database) {
	fixture := newCombineFixture(t, database)

	source, canonical := fixture.combined("redirect-title")
	fixture.claim(fixture.stashdb, source, stashdbAlias("redirect-title"),
		sceneClaim{"title", `"Fresh Title"`, 50, 1, at(5)})
	for scene, want := range map[string]int{source.ID: 0, canonical.ID: 1} {
		if count, err := storage.SceneProviderClaimCountForTest(database, scene, "title"); err != nil || count != want {
			t.Errorf("title claims on %s: %d, want %d (%v)", scene, count, want, err)
		}
	}

	source, canonical = fixture.combined("redirect-description")
	fixture.claim(fixture.stashdb, source, stashdbAlias("redirect-description"),
		sceneClaim{"description", `"Fresh description"`, 50, 1, at(5)})
	if description := fixture.views(canonical).detail.Description; description != "Fresh description" {
		t.Errorf("an apply to a combined scene must describe its canonical scene, got %q", description)
	}

	source, canonical = fixture.combined("redirect-markers")
	markers, err := database.CreateMetadataProvider(fixture.ctx, storage.CreateMetadataProviderParams{
		LibraryID: fixture.library.ID, Key: "timestamp-trade", Name: "timestamp.trade", Version: "1",
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataTimestampTradePluginID,
		ContentProfile: storage.MetadataContentProfileAdult, Endpoint: "https://timestamp.trade",
		AllowedFields: []string{"marker_set", "external_alias"}, RequestBudget: 25})
	if err != nil {
		t.Fatal(err)
	}
	if markers, err = database.UpdateMetadataProviderPolicy(fixture.ctx, markers.ID, storage.UpdateMetadataProviderPolicyParams{
		OutboundEnabled: true, ContentProfile: storage.MetadataContentProfileAdult}, "operator"); err != nil {
		t.Fatal(err)
	}
	// Timestamp.trade names its marker set before its scene id.
	if err := database.AccumulateSceneMetadataClaims(fixture.ctx, markers.ID, source.ID, []storage.ProviderMetadataClaim{
		{Field: "marker_set", Confidence: 1, Authority: 50, ObservedAt: at(5),
			EvidenceJSON: json.RawMessage(`{"pullOnly":true,"submittedLocalData":false}`),
			ValueJSON: json.RawMessage(`{"namespace":"timestamp-trade","sceneExternalId":"tt-redirect","cursor":"",` +
				`"complete":true,"policy":"review","markers":[{"externalId":"m-1","title":"Opening","startMs":12500,"endMs":12500}]}`)},
		{Field: "external_alias", Confidence: 1, Authority: 50, ObservedAt: at(5), EvidenceJSON: json.RawMessage(`{}`),
			ValueJSON: json.RawMessage(`{"namespace":"timestamp-trade","externalId":"tt-redirect"}`)},
	}); err != nil {
		t.Errorf("a marker apply to a combined scene must succeed: %v", err)
	}
	page, err := database.ListSceneMarkersPage(fixture.ctx, storage.ListSceneMarkersPageParams{SceneID: canonical.ID, Limit: 10})
	if err != nil || page.Total != 1 {
		t.Errorf("the canonical scene must receive the markers: %#v, %v", page, err)
	}
}

// A combine keeps the newer of two observations of the same claim, as a
// claim write would, before it publishes the canonical title.
func combineKeepsTheNewerObservation(t *testing.T, database *storage.Database) {
	fixture := newCombineFixture(t, database)

	// StashDB raises the authority of a description the canonical scene
	// already holds from StashDB at an older observation.
	canonical, source := fixture.scene("canonical-description.mp4"), fixture.scene("source-description.mp4")
	fixture.claim(fixture.stashdb, canonical, stashdbAlias("newer-description"),
		sceneClaim{"description", `"StashDB description"`, 10, 1, at(1)})
	fixture.claim(fixture.theporndb, canonical, sceneClaim{"description", `"ThePornDB description"`, 20, 1, at(1)})
	fixture.claim(fixture.stashdb, source, stashdbAlias("newer-description"),
		sceneClaim{"description", `"StashDB description"`, 30, 1, at(5)})
	if description := fixture.views(canonical).detail.Description; description != "StashDB description" {
		t.Errorf("the combine must keep StashDB's newer authority, got %q", description)
	}
	if count, err := storage.SceneProviderClaimCountForTest(database, source.ID, "description"); err != nil || count != 0 {
		t.Errorf("the combined observation must leave the source scene: %d, %v", count, err)
	}

	// StashDB repeats an older spelling it had replaced; another provider has
	// a third spelling of the same title.
	canonical, source = fixture.scene("canonical-title.mp4"), fixture.scene("source-title.mp4")
	fixture.claim(fixture.stashdb, canonical, stashdbAlias("newer-title"),
		sceneClaim{"title", `"Name of scene"`, 50, 1, at(1)})
	fixture.title(fixture.stashdb, canonical, "NAME OF SCENE", 50, 3)
	fixture.title(fixture.theporndb, canonical, "Name Of Scene", 50, 4)
	fixture.expectTitle("before the combine", canonical, "NAME OF SCENE")
	fixture.claim(fixture.stashdb, source, stashdbAlias("newer-title"),
		sceneClaim{"title", `"Name of scene"`, 50, 1, at(5)})
	if title := fixture.sceneRow(canonical).Title; title != "Name of scene" {
		t.Errorf("the combine must publish StashDB's latest spelling, got %q", title)
	}
}

// A batch's reads stop at its execution deadline too: a query whose later
// rows are slow is interrupted, not only one that is slow before its first
// row.
func sceneTitleBatchReadStopsAtItsDeadline(t *testing.T, database *storage.Database) {
	storage.SetSceneTitleBatchDeadlineForTest(t, 300*time.Millisecond)
	result := make(chan error, 1)
	started := time.Now()
	go func() { result <- storage.RunSlowStreamingSceneTitleQueryForTest(context.Background(), database) }()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("a read past the batch deadline must fail")
		}
		if elapsed := time.Since(started); elapsed > 10*time.Second {
			t.Fatalf("a slow row was read past the deadline: %s", elapsed)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("a slow row was read past the batch deadline")
	}
}

// An apply that names an alias before its title, as stash-box scene results
// do, and so combines its scene into another, publishes the canonical title
// from its own title claim too, in either scene id order.
func sceneTitleCombiningApplyCountsItsOwnTitle(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	fields := append([]string{"external_alias"}, sceneClaimFields...)
	provider := func(key string) storage.MetadataProvider {
		created, err := database.CreateMetadataProvider(fixture.ctx, storage.CreateMetadataProviderParams{
			LibraryID: fixture.library.ID, Key: key, Name: key, Version: "1", AllowedFields: fields})
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	stashdb, theporndb := provider("stashdb"), provider("theporndb")
	alias := func(id string) sceneClaim {
		return sceneClaim{"external_alias", fmt.Sprintf(`{"namespace":"stashdb","externalId":%q}`, id), 50, 1, at(0)}
	}
	for index, canonicalFirst := range []bool{true, false} {
		for _, canonicalTitle := range []string{"Name Of Scene", ""} {
			label := fmt.Sprintf("%d-%t-%q", index, canonicalFirst, canonicalTitle)
			var source, canonical storage.Scene
			if canonicalFirst {
				canonical, source = fixture.scene("canonical-"+label+".mp4"), fixture.scene("source-"+label+".mp4")
			} else {
				source, canonical = fixture.scene("source-"+label+".mp4"), fixture.scene("canonical-"+label+".mp4")
			}
			externalID := "combining-" + label
			// The canonical scene holds the StashDB id, and maybe ThePornDB's
			// title in another case.
			fixture.claim(stashdb, canonical, alias(externalID))
			if canonicalTitle != "" {
				fixture.title(theporndb, canonical, canonicalTitle, 50, 1)
			}
			// StashDB's apply to the source names that id first, then its title.
			fixture.claim(stashdb, source, alias(externalID), sceneClaim{"title", `"Name of scene"`, 50, 1, at(2)})
			if title := fixture.sceneRow(canonical).Title; title != "Name of scene" {
				t.Fatalf("combining apply %s: title %q, want %q", label, title, "Name of scene")
			}
		}
	}
}

// A scene whose title claims exceed one batch's budget is skipped by the pass
// and counted, never read, so it cannot hold a batch; the pass still
// finishes, and the scene's next provider claim write publishes its title.
func sceneTitlePassSkipsAnOversizedScene(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	alpha, beta := fixture.provider("alpha"), fixture.provider("beta")
	oversized := fixture.scene("oversized.mp4")
	for day := range 4 {
		fixture.title(alpha, oversized, fmt.Sprintf("Oversized %d", day), 50, day)
	}
	fixture.title(beta, oversized, "OVERSIZED 3", 50, 3)
	if err := storage.WriteSceneTitleAsLegacyForTest(database, oversized.ID, "OVERSIZED 3"); err != nil {
		t.Fatal(err)
	}
	ordinary := fixture.scene("ordinary.mp4")
	fixture.title(alpha, ordinary, "Ordinary", 50, 1)
	fixture.title(beta, ordinary, "ORDINARY", 50, 2)
	if err := storage.WriteSceneTitleAsLegacyForTest(database, ordinary.ID, "ORDINARY"); err != nil {
		t.Fatal(err)
	}
	storage.SetSceneTitleClaimBudgetForTest(t, 4)
	if err := storage.ForgetSceneTitleReconciliationForTest(database); err != nil {
		t.Fatal(err)
	}
	// Any scene the pass read would wait here past the deadline and fail it.
	storage.SetSceneTitleBatchDeadlineForTest(t, 500*time.Millisecond)
	storage.SetSceneTitleChosenForTest(func(sceneID, _ string) {
		if sceneID == oversized.ID {
			time.Sleep(time.Second)
		}
	})
	t.Cleanup(func() { storage.SetSceneTitleChosenForTest(nil) })
	result, err := database.ReconcileUntouchedSceneProviderTitles(fixture.ctx, 0)
	if err != nil {
		t.Fatalf("a pass with an oversized scene must finish: %v", err)
	}
	if result.Skipped < 1 {
		t.Fatalf("the oversized scene must be counted as skipped: %#v", result)
	}
	fixture.expectTitle("skipped oversized scene", oversized, "OVERSIZED 3")
	fixture.expectTitle("ordinary scene beside it", ordinary, "Ordinary")
	if result, err := database.ReconcileUntouchedSceneProviderTitles(fixture.ctx, 0); err != nil || result.Skipped != 0 {
		t.Fatalf("a finished pass must not run again: %#v, %v", result, err)
	}
	storage.SetSceneTitleChosenForTest(nil)
	fixture.title(beta, oversized, "OVERSIZED 3", 50, 9)
	fixture.expectTitle("next provider write", oversized, "Oversized 3")
}

// A batch's statements stop at its execution deadline even when the pass was
// detached from the server's stop, so a stop never waits on a long batch:
// a running statement is interrupted, and a batch past its deadline rolls
// back and keeps no progress.
func sceneTitleBatchStopsAtItsDeadline(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	storage.SetSceneTitleBatchDeadlineForTest(t, 300*time.Millisecond)

	started := time.Now()
	if err := storage.RunSlowSceneTitleStatementForTest(fixture.ctx, database); err == nil {
		t.Fatal("a statement past the batch deadline must fail")
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("a running statement was not interrupted at the deadline: %s", elapsed)
	}

	alpha, beta := fixture.provider("alpha"), fixture.provider("beta")
	scene := fixture.scene("slow.mp4")
	fixture.title(alpha, scene, "Slow scene", 50, 1)
	fixture.title(beta, scene, "SLOW SCENE", 50, 2)
	if err := storage.WriteSceneTitleAsLegacyForTest(database, scene.ID, "SLOW SCENE"); err != nil {
		t.Fatal(err)
	}
	if err := storage.ForgetSceneTitleReconciliationForTest(database); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(fixture.ctx)
	defer stop()
	storage.SetSceneTitleChosenForTest(func(sceneID, _ string) {
		if sceneID == scene.ID {
			stop()
			time.Sleep(600 * time.Millisecond)
		}
	})
	t.Cleanup(func() { storage.SetSceneTitleChosenForTest(nil) })
	result := make(chan error, 1)
	started = time.Now()
	go func() {
		_, err := database.ReconcileUntouchedSceneProviderTitles(ctx, 0)
		result <- err
	}()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("a batch past its deadline must not report success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a stopped pass waited on a batch past its deadline")
	}
	if cursor, err := storage.SceneTitleCursorForTest(fixture.ctx, database); err != nil || cursor != "" {
		t.Fatalf("a batch past its deadline must roll back its progress: cursor %q, %v", cursor, err)
	}
	if title := fixture.sceneRow(scene).Title; title != "SLOW SCENE" {
		t.Fatalf("a batch past its deadline must roll back its titles, got %q", title)
	}
	storage.SetSceneTitleChosenForTest(nil)
	if _, err := database.ReconcileUntouchedSceneProviderTitles(fixture.ctx, 0); err != nil {
		t.Fatal(err)
	}
	fixture.expectTitle("after the deadline", scene, "Slow scene")
}

// A scene combine moves the source's title claims onto the canonical scene
// and then touches it, so the canonical title is published as the claims
// move, in either scene id order.
func sceneTitleCombinePublishesTheRuleSpelling(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	fields := append([]string{"external_alias"}, sceneClaimFields...)
	provider := func(key string) storage.MetadataProvider {
		created, err := database.CreateMetadataProvider(fixture.ctx, storage.CreateMetadataProviderParams{
			LibraryID: fixture.library.ID, Key: key, Name: key, Version: "1", AllowedFields: fields})
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	stashdb, theporndb := provider("stashdb"), provider("theporndb")
	alias := func(namespace, id string) sceneClaim {
		return sceneClaim{"external_alias", fmt.Sprintf(`{"namespace":%q,"externalId":%q}`, namespace, id), 50, 1, at(0)}
	}
	for index, canonicalFirst := range []bool{true, false} {
		var source, canonical storage.Scene
		if canonicalFirst {
			canonical, source = fixture.scene(fmt.Sprintf("canonical-%d.mp4", index)),
				fixture.scene(fmt.Sprintf("source-%d.mp4", index))
		} else {
			source, canonical = fixture.scene(fmt.Sprintf("source-%d.mp4", index)),
				fixture.scene(fmt.Sprintf("canonical-%d.mp4", index))
		}
		externalID := fmt.Sprintf("combined-%d", index)
		fixture.claim(theporndb, canonical, sceneClaim{"title", `"Name Of Scene"`, 50, 1, at(1)},
			alias("theporndb", externalID))
		fixture.title(stashdb, source, "Name of scene", 50, 2)
		fixture.expectTitle("canonical before the combine", canonical, "Name Of Scene")
		// theporndb names the source scene as its scene: the source combines
		// into the canonical scene, carrying stashdb's title claim.
		fixture.claim(theporndb, source, alias("theporndb", externalID))
		if title := fixture.sceneRow(canonical).Title; title != "Name of scene" {
			t.Fatalf("combine (canonical first %t): title %q, want the rule's spelling %q", canonicalFirst, title,
				"Name of scene")
		}
	}
}

// startSceneTitleApply writes a title claim on another goroutine and reports
// its result on the returned channel.
func startSceneTitleApply(database *storage.Database, provider storage.MetadataProvider, scene storage.Scene,
	title string, authority int64, day int) chan error {
	done := make(chan error, 1)
	go func() {
		done <- database.AccumulateSceneMetadataClaims(context.Background(), provider.ID, scene.ID,
			[]storage.ProviderMetadataClaim{{Field: "title", ValueJSON: json.RawMessage(jsonString(title)),
				EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: authority, ObservedAt: at(day)}})
	}()
	return done
}

// holdFirstTitleChoice runs during, the first time a title is chosen for
// scene, between choosing and writing it.
func holdFirstTitleChoice(t *testing.T, scene storage.Scene, during func()) {
	var held atomic.Bool
	storage.SetSceneTitleChosenForTest(func(sceneID, _ string) {
		if sceneID == scene.ID && held.CompareAndSwap(false, true) {
			during()
		}
	})
	t.Cleanup(func() { storage.SetSceneTitleChosenForTest(nil) })
}

// waitBriefly waits for done, or a second for a writer that is (correctly)
// blocked; it reports whether done arrived.
func waitBriefly(done chan error) (bool, error) {
	select {
	case err := <-done:
		return true, err
	case <-time.After(time.Second):
		return false, nil
	}
}

// The title pass never writes a title chosen from claims older than an apply
// that commits while it runs: the apply waits for the library lock the pass
// holds, then publishes from every claim.
func sceneTitlePassNeverOverwritesANewerApply(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	alpha, beta := fixture.provider("alpha"), fixture.provider("beta")
	scene := fixture.scene("raced.mp4")
	fixture.title(alpha, scene, "Old Title", 50, 1)
	if err := storage.ForgetSceneTitleReconciliationForTest(database); err != nil {
		t.Fatal(err)
	}
	var apply chan error
	early := false
	var applyErr error
	holdFirstTitleChoice(t, scene, func() {
		apply = startSceneTitleApply(database, beta, scene, "New Title", 90, 2)
		early, applyErr = waitBriefly(apply)
	})
	if _, err := database.ReconcileUntouchedSceneProviderTitles(fixture.ctx, 0); err != nil {
		t.Fatal(err)
	}
	if !early {
		applyErr = <-apply
	}
	if applyErr != nil {
		t.Fatal(applyErr)
	}
	fixture.expectTitle("pass racing an apply", scene, "New Title")
}

// Two applies to one scene see each other's claims: the second waits for the
// first's library lock, so the published spelling follows the rule, not the
// commit order.
func sceneTitleConcurrentAppliesSeeEachOther(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	alpha, beta := fixture.provider("alpha"), fixture.provider("beta")
	scene := fixture.scene("concurrent.mp4")
	var second chan error
	early := false
	var secondErr error
	holdFirstTitleChoice(t, scene, func() {
		second = startSceneTitleApply(database, alpha, scene, "Name of scene", 50, 2)
		early, secondErr = waitBriefly(second)
	})
	fixture.title(beta, scene, "Name Of Scene", 50, 1)
	if !early {
		secondErr = <-second
	}
	if secondErr != nil {
		t.Fatal(secondErr)
	}
	fixture.expectTitle("concurrent applies", scene, "Name of scene")
}

// A batch takes fewer scenes when their title claims exceed the claim
// budget, and the pass still covers every scene.
func sceneTitlePassSplitsBatchesByClaims(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	alpha, beta := fixture.provider("alpha"), fixture.provider("beta")
	scenes := []storage.Scene{}
	for index := range 4 {
		scene := fixture.scene(fmt.Sprintf("budget-%d.mp4", index))
		fixture.title(alpha, scene, fmt.Sprintf("Budget scene %d", index), 50, 1)
		fixture.title(beta, scene, fmt.Sprintf("BUDGET SCENE %d", index), 50, 2)
		if err := storage.WriteSceneTitleAsLegacyForTest(database, scene.ID,
			fmt.Sprintf("BUDGET SCENE %d", index)); err != nil {
			t.Fatal(err)
		}
		scenes = append(scenes, scene)
	}
	storage.SetSceneTitleClaimBudgetForTest(t, 3)
	changedPerBatch := []int{}
	storage.SetSceneTitleBatchCommittedForTest(func(_, _ string, changed int) {
		changedPerBatch = append(changedPerBatch, changed)
	})
	t.Cleanup(func() { storage.SetSceneTitleBatchCommittedForTest(nil) })
	changed, err := storage.ReconcileSceneTitlesAgainForTest(fixture.ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	if changed != len(scenes) {
		t.Fatalf("the pass changed %d titles, want %d", changed, len(scenes))
	}
	for _, count := range changedPerBatch {
		if count > 1 {
			t.Fatalf("a batch published past the claim budget: %v", changedPerBatch)
		}
	}
	for index, scene := range scenes {
		fixture.expectTitle("budgeted pass", scene, fmt.Sprintf("Budget scene %d", index))
	}
}

// A batch blocked on a library lock when the server stops gives up within
// its bounded wait, rolls back, and keeps no progress; the next pass covers
// the scenes.
func sceneTitlePassStopsWhileBlockedOnALock(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	alpha, beta := fixture.provider("alpha"), fixture.provider("beta")
	scene := fixture.scene("blocked.mp4")
	fixture.title(alpha, scene, "Blocked scene", 50, 1)
	fixture.title(beta, scene, "BLOCKED SCENE", 50, 2)
	if err := storage.WriteSceneTitleAsLegacyForTest(database, scene.ID, "BLOCKED SCENE"); err != nil {
		t.Fatal(err)
	}
	if err := storage.ForgetSceneTitleReconciliationForTest(database); err != nil {
		t.Fatal(err)
	}
	storage.SetSceneTitleLockTimeoutForTest(300 * time.Millisecond)
	t.Cleanup(func() { storage.SetSceneTitleLockTimeoutForTest(0) })
	release, err := storage.HoldLibraryIdentityLockForTest(database, fixture.library.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)

	ctx, stop := context.WithCancel(fixture.ctx)
	defer stop()
	result := make(chan error, 1)
	go func() {
		_, err := database.ReconcileUntouchedSceneProviderTitles(ctx, 0)
		result <- err
	}()
	time.Sleep(100 * time.Millisecond)
	stop()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("a pass blocked on a lock and then stopped must not report success")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("a stopped pass stayed blocked on the library lock")
	}
	if cursor, err := storage.SceneTitleCursorForTest(fixture.ctx, database); err != nil || cursor != "" {
		t.Fatalf("the blocked batch must roll back its progress: cursor %q, %v", cursor, err)
	}
	if title := fixture.sceneRow(scene).Title; title != "BLOCKED SCENE" {
		t.Fatalf("the blocked batch must roll back its titles, got %q", title)
	}
	release()
	if _, err := database.ReconcileUntouchedSceneProviderTitles(fixture.ctx, 0); err != nil {
		t.Fatal(err)
	}
	fixture.expectTitle("after the lock is released", scene, "Blocked scene")
}

func (fixture sceneClaimFixture) title(provider storage.MetadataProvider, scene storage.Scene, title string,
	authority int64, day int) {
	fixture.t.Helper()
	fixture.claim(provider, scene, sceneClaim{"title", jsonString(title), authority, 1, at(day)})
}

func (fixture sceneClaimFixture) expectTitle(label string, scene storage.Scene, want string) {
	fixture.t.Helper()
	row := fixture.sceneRow(scene)
	if row.Title != want {
		fixture.t.Fatalf("%s: title %q, want %q", label, row.Title, want)
	}
	if !row.CreatedAt.Equal(row.UpdatedAt) {
		fixture.t.Fatalf("%s: publishing a title must leave the scene untouched: %#v", label, row)
	}
}

func sceneTitleSpellingIsStable(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	alpha, beta, gamma := fixture.provider("alpha"), fixture.provider("beta"), fixture.provider("gamma")

	// Equal rank: the lowest provider key's spelling, in either write order.
	alphaFirst, betaFirst := fixture.scene("alpha-first.mp4"), fixture.scene("beta-first.mp4")
	fixture.title(alpha, alphaFirst, "Name of scene", 50, 1)
	fixture.title(beta, alphaFirst, "Name Of Scene", 50, 2)
	fixture.title(beta, betaFirst, "Name Of Scene", 50, 1)
	fixture.title(alpha, betaFirst, "Name of scene", 50, 2)
	for _, scene := range []storage.Scene{alphaFirst, betaFirst} {
		fixture.expectTitle("case-only disagreement", scene, "Name of scene")
		// Refreshes and a third spelling in any order keep it.
		fixture.title(beta, scene, "Name Of Scene", 50, 10)
		fixture.expectTitle("refreshed beta", scene, "Name of scene")
		fixture.title(gamma, scene, "NAME OF SCENE.", 50, 11)
		fixture.expectTitle("third spelling", scene, "Name of scene")
		fixture.title(alpha, scene, "Name of scene", 50, 12)
		fixture.title(beta, scene, "Name Of Scene", 50, 13)
		fixture.expectTitle("refreshed again", scene, "Name of scene")
	}

	// Quote and dash styles and trailing punctuation count as the same title.
	for index, order := range [][]storage.MetadataProvider{{alpha, beta}, {beta, alpha}} {
		scene := fixture.scene(fmt.Sprintf("punctuation-%d.mp4", index))
		spelling := map[string]string{alpha.ID: "Don't Stop - Now!", beta.ID: "Don’t stop – now"}
		for day, provider := range order {
			fixture.title(provider, scene, spelling[provider.ID], 50, day)
		}
		fixture.expectTitle("punctuation-only disagreement", scene, "Don't Stop - Now!")
	}

	// A higher-ranked claim's spelling still wins over the provider order.
	for index, order := range [][]storage.MetadataProvider{{alpha, beta}, {beta, alpha}} {
		scene := fixture.scene(fmt.Sprintf("authority-%d.mp4", index))
		for day, provider := range order {
			if provider.ID == beta.ID {
				fixture.title(beta, scene, "Name Of Scene", 90, day)
			} else {
				fixture.title(alpha, scene, "Name of scene", 10, day)
			}
		}
		fixture.expectTitle("higher authority spelling", scene, "Name Of Scene")
	}

	// A provider that changes its own spelling publishes its latest one.
	scene := fixture.scene("respelled.mp4")
	fixture.title(alpha, scene, "Name of scene", 50, 1)
	fixture.title(alpha, scene, "Name Of Scene", 50, 5)
	fixture.expectTitle("provider's own respelling", scene, "Name Of Scene")
	fixture.title(beta, scene, "name of scene", 50, 9)
	fixture.expectTitle("another provider after a respelling", scene, "Name Of Scene")
}

// Titles that differ beyond the match key resolve exactly as before: the
// best-ranked claim, so the most recent of equal-ranked claims.
func sceneTitleDisagreementIsUnchanged(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	alpha, beta, gamma := fixture.provider("alpha"), fixture.provider("beta"), fixture.provider("gamma")

	scene := fixture.scene("different.mp4")
	fixture.title(alpha, scene, "Name of scene", 50, 1)
	fixture.title(beta, scene, "Another Title", 50, 2)
	fixture.expectTitle("latest different title", scene, "Another Title")
	fixture.title(alpha, scene, "Name of scene", 50, 3)
	fixture.expectTitle("refreshed different title", scene, "Name of scene")
	fixture.title(alpha, scene, "Name of scene", 10, 20)
	fixture.title(beta, scene, "Another Title", 50, 4)
	fixture.expectTitle("a higher-ranked different title", scene, "Another Title")

	// Accents stay significant: these are different titles.
	accents := fixture.scene("accents.mp4")
	fixture.title(alpha, accents, "Chloé's Scene", 50, 1)
	fixture.title(beta, accents, "Chloe's Scene", 50, 2)
	fixture.expectTitle("accented title", accents, "Chloe's Scene")

	// The winner decides the title; only claims sharing its key pick the
	// spelling.
	mixed := fixture.scene("mixed.mp4")
	fixture.title(alpha, mixed, "Name of scene", 50, 1)
	fixture.title(beta, mixed, "Name Of Scene", 50, 2)
	fixture.title(gamma, mixed, "Something Else", 50, 3)
	fixture.expectTitle("a different latest title", mixed, "Something Else")
	fixture.title(beta, mixed, "Name Of Scene", 50, 4)
	fixture.expectTitle("back to the shared title", mixed, "Name of scene")
}

func sceneTitleManualEditWins(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	alpha, beta := fixture.provider("alpha"), fixture.provider("beta")
	scene := fixture.scene("manual.mp4")
	fixture.title(beta, scene, "Name Of Scene", 50, 1)
	if _, err := database.UpdateScene(fixture.ctx, scene.ID, storage.UpdateSceneParams{Title: "name OF scene",
		Actor: "operator"}); err != nil {
		t.Fatal(err)
	}
	fixture.title(alpha, scene, "Name of scene", 90, 2)
	fixture.title(beta, scene, "Name Of Scene", 90, 3)
	if title := fixture.sceneRow(scene).Title; title != "name OF scene" {
		t.Fatalf("an operator's title must win over every provider spelling, got %q", title)
	}
	if _, err := storage.ReconcileSceneTitlesAgainForTest(fixture.ctx, database); err != nil {
		t.Fatal(err)
	}
	if title := fixture.sceneRow(scene).Title; title != "name OF scene" {
		t.Fatalf("reconciliation must keep an operator's title, got %q", title)
	}
}

func sceneTitleBackfillIsResumableAndIdempotent(t *testing.T, database *storage.Database) {
	fixture := newSceneClaimFixture(t, database)
	alpha, beta := fixture.provider("alpha"), fixture.provider("beta")
	ctx := fixture.ctx
	if err := storage.ForgetSceneTitleReconciliationForTest(database); err != nil {
		t.Fatal(err)
	}

	// Scenes as the last-writer rule left them: beta wrote last, so they
	// show beta's spelling.
	legacy := []storage.Scene{}
	for index := range 5 {
		scene := fixture.scene(fmt.Sprintf("legacy-%d.mp4", index))
		fixture.title(alpha, scene, fmt.Sprintf("Name of scene %d", index), 50, 1)
		fixture.title(beta, scene, fmt.Sprintf("Name Of Scene %d", index), 50, 2)
		if err := storage.WriteSceneTitleAsLegacyForTest(database, scene.ID,
			fmt.Sprintf("Name Of Scene %d", index)); err != nil {
			t.Fatal(err)
		}
		legacy = append(legacy, scene)
	}
	edited := fixture.scene("edited.mp4")
	fixture.title(alpha, edited, "Name of scene", 50, 1)
	if _, err := database.UpdateScene(ctx, edited.ID, storage.UpdateSceneParams{Title: "NAME OF SCENE",
		Actor: "operator"}); err != nil {
		t.Fatal(err)
	}
	different := fixture.scene("different.mp4")
	fixture.title(alpha, different, "Name of scene", 50, 1)
	fixture.title(beta, different, "Another Title", 50, 2)

	type batch struct {
		from, to string
		changed  int
	}
	var batches []batch
	t.Cleanup(func() { storage.SetSceneTitleBatchCommittedForTest(nil) })

	// A stopped pass keeps its committed batches and resumes after them.
	stopped, stop := context.WithCancel(ctx)
	storage.SetSceneTitleBatchCommittedForTest(func(from, to string, changed int) {
		batches = append(batches, batch{from, to, changed})
		stop()
	})
	if _, err := database.ReconcileUntouchedSceneProviderTitles(stopped, 2); err == nil {
		t.Fatal("a cancelled pass must report that it stopped")
	}
	if len(batches) != 1 || batches[0].from != "" || batches[0].to == "" {
		t.Fatalf("the cancelled pass must stop after its first committed batch: %#v", batches)
	}
	firstStop := batches[0].to
	batches = nil
	storage.SetSceneTitleBatchCommittedForTest(func(from, to string, changed int) {
		batches = append(batches, batch{from, to, changed})
	})
	result, err := database.ReconcileUntouchedSceneProviderTitles(ctx, 2)
	changed := result.Changed
	if err != nil {
		t.Fatal(err)
	}
	if len(batches) == 0 || batches[0].from != firstStop {
		t.Fatalf("the next pass must resume after %q: %#v", firstStop, batches)
	}
	for index, scene := range legacy {
		fixture.expectTitle("reconciled legacy title", scene, fmt.Sprintf("Name of scene %d", index))
	}
	if changed != len(legacy) {
		t.Fatalf("the pass changed %d titles, want %d", changed, len(legacy))
	}
	if title := fixture.sceneRow(edited).Title; title != "NAME OF SCENE" {
		t.Fatalf("the pass must keep an operator's title, got %q", title)
	}
	fixture.expectTitle("different titles", different, "Another Title")

	// A finished pass is not repeated.
	batches = nil
	if result, err := database.ReconcileUntouchedSceneProviderTitles(ctx, 2); err != nil || result.Changed != 0 ||
		len(batches) != 0 {
		t.Fatalf("a finished pass ran again: changed %d, batches %#v, %v", result.Changed, batches, err)
	}

	// Run again from scratch, it writes nothing.
	if err := storage.ForgetSceneTitleReconciliationForTest(database); err != nil {
		t.Fatal(err)
	}
	if result, err := database.ReconcileUntouchedSceneProviderTitles(ctx, 2); err != nil || result.Changed != 0 ||
		len(batches) == 0 {
		t.Fatalf("a repeated pass must page every scene and change nothing: changed %d, batches %#v, %v",
			result.Changed, batches, err)
	}
	for _, item := range batches {
		if item.changed != 0 {
			t.Fatalf("a repeated pass wrote a title: %#v", batches)
		}
	}
	for index, scene := range legacy {
		fixture.expectTitle("repeated pass", scene, fmt.Sprintf("Name of scene %d", index))
	}
}
