// velvet-recommend-eval checks catalog ranking against independently specified
// fixture expectations. It reads no customer libraries, histories or accounts.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"

	"github.com/Velvet-Project/velvet-server/internal/recommendations"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func main() {
	path := flag.String("fixtures", "internal/recommendations/testdata/evaluation.json", "JSON evaluation cases")
	flag.Parse()
	raw, err := os.ReadFile(*path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var cases []struct {
		Name, Seed                             string
		Snapshot                               storage.RecommendationSnapshot
		ExpectedCount, MinimumStudios          int
		FirstID, FirstReason, FirstFourInclude string
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		fmt.Fprintln(os.Stderr, "invalid evaluation fixture")
		os.Exit(1)
	}
	type result struct {
		Name            string   `json:"name"`
		Passed          bool     `json:"passed"`
		Count           int      `json:"count"`
		DistinctStudios int      `json:"distinctStudios"`
		Failures        []string `json:"failures"`
	}
	results := []result{}
	failed := false
	for _, c := range cases {
		ranked := recommendations.Rank(c.Snapshot, c.Seed)
		r := result{Name: c.Name, Passed: true, Count: len(ranked), Failures: []string{}}
		studios := map[string]bool{}
		ids := []string{}
		for _, item := range ranked {
			ids = append(ids, item.Scene.ID)
			for _, studio := range item.Scene.Studios {
				studios[studio.ID] = true
			}
		}
		r.DistinctStudios = len(studios)
		if len(ranked) != c.ExpectedCount {
			r.Failures = append(r.Failures, "unexpected result count")
		}
		if len(studios) < c.MinimumStudios {
			r.Failures = append(r.Failures, "insufficient studio coverage")
		}
		if c.FirstID != "" && (len(ids) == 0 || ids[0] != c.FirstID) {
			r.Failures = append(r.Failures, "relevance ordering failed")
		}
		if c.FirstReason != "" && (len(ranked) == 0 || len(ranked[0].Reasons) == 0 || ranked[0].Reasons[0].Code != c.FirstReason) {
			r.Failures = append(r.Failures, "explanation failed")
		}
		if c.FirstFourInclude != "" && !slices.Contains(ids[:min(4, len(ids))], c.FirstFourInclude) {
			r.Failures = append(r.Failures, "exploration missing from initial results")
		}
		r.Passed = len(r.Failures) == 0
		if !r.Passed {
			failed = true
		}
		results = append(results, r)
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"algorithmVersion": recommendations.Version, "cases": results})
	if failed {
		os.Exit(1)
	}
}
