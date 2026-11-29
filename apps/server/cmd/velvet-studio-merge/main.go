package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func main() {
	destination := flag.String("destination", "", "studio ID to retain")
	source := flag.String("source", "", "duplicate studio ID to merge")
	apply := flag.Bool("apply", false, "perform the merge after checking website and name evidence")
	flag.Parse()
	if *destination == "" || *source == "" || *destination == *source || flag.NArg() != 0 {
		fatal(errors.New("usage: velvet-studio-merge --destination ID --source ID [--apply]"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	database, err := storage.Open(ctx, storage.Config{DSN: os.Getenv("VELVET_DATABASE_DSN")})
	if err != nil {
		fatal(err)
	}
	defer database.Close()
	destGraph, err := database.GetCatalogEntityGraph(ctx, *destination)
	if err != nil {
		fatal(err)
	}
	sourceGraph, err := database.GetCatalogEntityGraph(ctx, *source)
	if err != nil {
		fatal(err)
	}
	result := map[string]any{
		"destination": map[string]any{"id": destGraph.Entity.ID, "name": destGraph.Entity.Name,
			"sceneCount": destGraph.SceneCount, "providerAliases": destGraph.Aliases},
		"source": map[string]any{"id": sourceGraph.Entity.ID, "name": sourceGraph.Entity.Name,
			"sceneCount": sourceGraph.SceneCount, "providerAliases": sourceGraph.Aliases},
		"applied": false,
	}
	if *apply {
		merged, mergeErr := database.MergeStudiosByEvidence(ctx, *destination, *source)
		if mergeErr != nil {
			fatal(mergeErr)
		}
		result["applied"] = true
		result["mergedSceneCount"] = merged.SceneCount
		result["mergedProviderAliases"] = merged.Aliases
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	_, _ = fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
