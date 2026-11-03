package daemon

import (
	"slices"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/rundiff"
)

// run_diffs rides on managed_runs (plan task A10).
func TestHelloListsRunDiffsOnlyWithManagedRuns(t *testing.T) {
	if slices.Contains(helloFeatures(can{runDiffs: true}), workerws.FeatureRunDiffs) ||
		slices.Contains(helloFeatures(can{managedRuns: true}), workerws.FeatureRunDiffs) ||
		!slices.Contains(helloFeatures(can{managedRuns: true, runDiffs: true}), workerws.FeatureRunDiffs) {
		t.Fatal("run_diffs must be listed exactly with managed_runs and an executor that answers diffs")
	}
}

type diffingRuns struct {
	connection.Hooks
	s *rundiff.Server
}

func (d diffingRuns) Diffs() *rundiff.Server { return d.s }

func TestRunDiffsComeFromTheExecutor(t *testing.T) {
	s := rundiff.New(nil, discardLog())
	if runDiffs(nil) != nil || runDiffs(diffingRuns{s: s}) != s {
		t.Fatal("runDiffs must be the executor's, and nil without one")
	}
}
