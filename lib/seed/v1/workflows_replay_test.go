package seed_test

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
	seed "github.com/metacensus/workers-app/lib/seed/v1"
)

// replayDir holds workflow histories recorded from real runs, one JSON file
// per workflow execution, parent and children alike.
const replayDir = "testdata/replay"

// TestWorkflows_Replay replays every recorded history against the workflows,
// so a change that makes a recorded run non-deterministic fails here. The
// histories are of a worker serving staging.
func TestWorkflows_Replay(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(replayDir, "*.json"))
	require.NoError(t, err)
	if len(files) == 0 {
		t.Fatalf("no recorded histories under %s", replayDir)
	}

	wf, err := seed.NewWorkflows(pb.Environment_ENVIRONMENT_STAGING)
	require.NoError(t, err)

	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			replayer := worker.NewWorkflowReplayer()
			pb.RegisterSeedWorkflows(replayer, wf)
			require.NoError(t, replayer.ReplayWorkflowHistoryFromJSONFile(log.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), file))
		})
	}
}
