package pluginretirement

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

//go:embed manifest.json
var manifestJSON []byte

type Behavior struct {
	ID               string   `json:"id"`
	Label            string   `json:"label"`
	ObservedPackages []string `json:"observedPackages"`
	Disposition      string   `json:"disposition"`
	Replacement      string   `json:"replacement"`
	OperationIDs     []string `json:"operationIds"`
	Verification     string   `json:"verification"`
}

type Manifest struct {
	Version              string     `json:"version"`
	ObservedAt           string     `json:"observedAt"`
	StashRuntimeRequired bool       `json:"stashRuntimeRequired"`
	Behaviors            []Behavior `json:"behaviors"`
}

var (
	manifestOnce sync.Once
	manifest     Manifest
	manifestErr  error
)

func Report() Manifest {
	manifestOnce.Do(func() {
		decoder := json.NewDecoder(bytes.NewReader(manifestJSON))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&manifest); err != nil {
			manifestErr = fmt.Errorf("decode embedded plugin retirement manifest: %w", err)
			return
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			manifestErr = fmt.Errorf("decode embedded plugin retirement manifest trailer: %w", err)
			return
		}
		manifestErr = validate(manifest)
	})
	if manifestErr != nil {
		panic(manifestErr)
	}
	return clone(manifest)
}

func validate(candidate Manifest) error {
	if candidate.Version != "1" || candidate.StashRuntimeRequired {
		return fmt.Errorf("plugin retirement manifest has an unsupported contract")
	}
	if _, err := time.Parse("2006-01-02", candidate.ObservedAt); err != nil {
		return fmt.Errorf("plugin retirement manifest has an invalid observation date: %w", err)
	}
	if len(candidate.Behaviors) == 0 || len(candidate.Behaviors) > 100 {
		return fmt.Errorf("plugin retirement manifest behavior count is outside bounds")
	}
	seenIDs := make(map[string]struct{}, len(candidate.Behaviors))
	seenPackages := map[string]struct{}{}
	for _, behavior := range candidate.Behaviors {
		if !bounded(behavior.ID, 120) || !bounded(behavior.Label, 200) ||
			!bounded(behavior.Replacement, 500) || !bounded(behavior.Verification, 300) {
			return fmt.Errorf("plugin retirement behavior contains an invalid bounded field")
		}
		if _, duplicate := seenIDs[behavior.ID]; duplicate {
			return fmt.Errorf("plugin retirement behavior %q is duplicated", behavior.ID)
		}
		seenIDs[behavior.ID] = struct{}{}
		if behavior.Disposition != "native" && behavior.Disposition != "extension" && behavior.Disposition != "retired" {
			return fmt.Errorf("plugin retirement behavior %q has an invalid disposition", behavior.ID)
		}
		if len(behavior.ObservedPackages) == 0 || len(behavior.ObservedPackages) > 50 ||
			len(behavior.OperationIDs) == 0 || len(behavior.OperationIDs) > 30 {
			return fmt.Errorf("plugin retirement behavior %q has invalid evidence bounds", behavior.ID)
		}
		for _, packageID := range behavior.ObservedPackages {
			if !bounded(packageID, 160) {
				return fmt.Errorf("plugin retirement behavior %q has an invalid package ID", behavior.ID)
			}
			if _, duplicate := seenPackages[packageID]; duplicate {
				return fmt.Errorf("observed package %q has multiple dispositions", packageID)
			}
			seenPackages[packageID] = struct{}{}
		}
		seenOperations := map[string]struct{}{}
		for _, operationID := range behavior.OperationIDs {
			if !bounded(operationID, 120) {
				return fmt.Errorf("plugin retirement behavior %q has an invalid operation ID", behavior.ID)
			}
			if _, duplicate := seenOperations[operationID]; duplicate {
				return fmt.Errorf("plugin retirement behavior %q repeats operation %q", behavior.ID, operationID)
			}
			seenOperations[operationID] = struct{}{}
		}
	}
	return nil
}

func bounded(value string, maximum int) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= maximum
}

func clone(source Manifest) Manifest {
	result := source
	result.Behaviors = make([]Behavior, len(source.Behaviors))
	for index, behavior := range source.Behaviors {
		result.Behaviors[index] = behavior
		result.Behaviors[index].ObservedPackages = append([]string(nil), behavior.ObservedPackages...)
		result.Behaviors[index].OperationIDs = append([]string(nil), behavior.OperationIDs...)
	}
	return result
}
