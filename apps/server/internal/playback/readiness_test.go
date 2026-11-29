package playback

import "testing"

func TestMasterPreparingWaitsForTheFirstProbeValidMaster(t *testing.T) {
	t.Parallel()
	if !MasterPreparing("pending", false) || !MasterPreparing("running", false) {
		t.Fatal("a session without a master is still preparing")
	}
	if MasterPreparing("running", true) || MasterPreparing("ready", true) || MasterPreparing("failed", false) {
		t.Fatal("a published or finished session is not preparing")
	}
}
