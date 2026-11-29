package storage

import "testing"

func TestAdmissionLaneMatchesTheWorkerListRule(t *testing.T) {
	t.Parallel()
	cases := []struct {
		assetType, request, parameters, want string
	}{
		{"thumbnail", `{"interactive":false}`, `{}`, AdmissionLaneInteractive},
		{"thumbnail", `{"interactive":true}`, `{"recipeVersion":"provider-studio-logo-v1"}`, AdmissionLaneInteractive},
		{"thumbnail", `{}`, `{"recipeVersion":"provider-studio-logo-v1"}`, AdmissionLaneBackground},
		{"thumbnail", `{}`, `{"recipeVersion":""}`, AdmissionLaneInteractive},
		{string(SeekAssetFingerprint), `{}`, `{}`, AdmissionLaneFingerprint},
		{string(SeekAssetFingerprint), `{"interactive":true}`, `{}`, AdmissionLaneInteractive},
		{"preview", `{}`, `{}`, AdmissionLaneBackground},
	}
	for _, tc := range cases {
		if got := AdmissionLane(tc.assetType, tc.request, tc.parameters); got != tc.want {
			t.Fatalf("%s %s %s lane = %s, want %s", tc.assetType, tc.request, tc.parameters, got, tc.want)
		}
	}
}
