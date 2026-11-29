package extensions

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// ClearEvidence is what the user-data plugin's stored clear generations say
// about one account, read by Core for its legacy handoff. Core's
// legacy rows predate every clear the plugin has recorded, so a category's
// legacy rows may be imported only with positive evidence that the category
// was never cleared or advanced: its generation is 0, and the account's
// tombstone does not show counters that were lost or lowered.
type ClearEvidence struct {
	// Counters are the account's stored generations; nil without a counter
	// file.
	Counters map[string]int64
	// Established reports a tombstone, whose HighWater is the highest
	// generation ever issued to the account.
	Established bool
	HighWater   int64
}

// NeverCleared reports whether the evidence shows category was never cleared
// or advanced. A tombstone without counters (lost counters) or a high-water
// mark above every counter (lost or lowered counters) shows nothing for any
// category.
func (evidence ClearEvidence) NeverCleared(category string) bool {
	if evidence.Established && evidence.Counters == nil {
		return false
	}
	highest := int64(0)
	for _, generation := range evidence.Counters {
		highest = max(highest, generation)
	}
	return evidence.HighWater <= highest && evidence.Counters[category] == 0
}

// HoldUserDataRestores runs fn while no restore of the user-data plugin's
// owned data can publish and no restore advance can run: it holds the lock
// restore publication and the advance take before the workspace lock
// (clearGenerationsMu). The legacy handoff holds it per account from its
// evidence read through its last import, so the evidence and every import
// see one snapshot of the account's counters. fn may invoke the
// plugin and read evidence (both take the workspace lock after this one, the
// same order as publication); it must not restore owned data or settle a
// restore itself.
func (registry *Registry) HoldUserDataRestores(ctx context.Context, fn func() error) error {
	// The wait honours ctx: a handoff being shut down stops waiting for a
	// restore or an advance.
	if err := lockContext(ctx, &registry.clearGenerationsMu); err != nil {
		return err
	}
	defer registry.clearGenerationsMu.Unlock()
	registry.handoffHolds.Add(1)
	return fn()
}

// UserDataClearEvidence reads the plugin's stored clear generations for the
// account actorSubject names, under the installation's workspace lock, so it
// sees what the last acknowledged invocation published. An account the plugin
// has never seen has neither file. A malformed file is an error, which the
// handoff treats as no evidence.
func (registry *Registry) UserDataClearEvidence(ctx context.Context, actorSubject string) (ClearEvidence, error) {
	actor, err := registry.extensionActor(UserDataPluginID, actorSubject, "user")
	if err != nil {
		return ClearEvidence{}, err
	}
	lock := registry.workspaceLock(UserDataPluginID)
	if err := lockContext(ctx, lock); err != nil {
		return ClearEvidence{}, err
	}
	defer lock.Unlock()
	data := filepath.Join(registry.extensionRoot(UserDataPluginID), "data")
	var evidence ClearEvidence
	counters, err := os.ReadFile(filepath.Join(data, "clear-generations", actor.ID+".json"))
	switch {
	case err == nil:
		parsed, parseErr := parseClearCounters(counters)
		if parseErr != nil {
			return ClearEvidence{}, parseErr
		}
		evidence.Counters = map[string]int64(parsed)
	case !errors.Is(err, fs.ErrNotExist):
		return ClearEvidence{}, err
	}
	tombstone, err := os.ReadFile(filepath.Join(data, "clear-generations-established", actor.ID+".json"))
	switch {
	case err == nil:
		record, parseErr := parseClearTombstone(tombstone)
		if parseErr != nil {
			return ClearEvidence{}, parseErr
		}
		evidence.Established, evidence.HighWater = true, record.HighWater
	case !errors.Is(err, fs.ErrNotExist):
		return ClearEvidence{}, err
	}
	for category := range evidence.Counters {
		if !userdata.KnownCategory(category) {
			return ClearEvidence{}, ErrInvalid
		}
	}
	return evidence, nil
}
