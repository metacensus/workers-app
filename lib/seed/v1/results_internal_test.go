package seed

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	pb "github.com/metacensus/workers-app/gen/seed/v1"
	"github.com/metacensus/workers-app/lib/seed/v1/comparanda"
	"google.golang.org/protobuf/testing/protocmp"
)

func TestWarningsOf(t *testing.T) {
	got := warningsOf("run-a", []comparanda.Warning{{What: "of the run", Count: 1}, {Paper: "Synth_2019_1", What: "of a paper", Count: 3}})
	want := []*pb.Warning{{Key: "run-a", What: "of the run", Count: 1}, {Key: "run-a/Synth_2019_1", What: "of a paper", Count: 3}}
	if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
		t.Errorf("warnings (-want +got):\n%s", diff)
	}
}
