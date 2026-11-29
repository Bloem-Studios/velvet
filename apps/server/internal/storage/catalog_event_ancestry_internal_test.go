package storage

import "testing"

// Upgrade fixtures remove migration history to reconstruct an older release.
// Remove the new column too, matching that release's real schema.
func removeCatalogEventAncestryForUpgrade(t *testing.T, database *Database) {
	t.Helper()
	if _, err := database.sql.Exec(`ALTER TABLE catalog_event_outbox DROP COLUMN trace_json`); err != nil {
		t.Fatal(err)
	}
	removeMetadataProviderHoldForUpgrade(t, database)
}

// removeMetadataProviderHoldForUpgrade removes the later hold column, which
// every release before it lacked.
func removeMetadataProviderHoldForUpgrade(t *testing.T, database *Database) {
	t.Helper()
	if _, err := database.sql.Exec(`ALTER TABLE metadata_providers DROP COLUMN hold_until`); err != nil {
		t.Fatal(err)
	}
}
