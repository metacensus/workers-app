package seed

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	pb "github.com/metacensus/workers-app/gen/seed/v1"
	"github.com/metacensus/workers-app/lib/seed/v1/comparanda"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/testing/protocmp"
)

func TestWarningsOf(t *testing.T) {
	ws := []comparanda.Warning{{What: "of the run", Count: 1}, {Paper: "Synth_2019_1", What: "of a paper", Count: 3}}
	ofRun := &pb.Warning{Key: "run-a", What: "of the run", Count: 1}
	ofPaper := &pb.Warning{Key: "run-a/Synth_2019_1", What: "of a paper", Count: 3}
	tests := []struct {
		name string
		keep func(comparanda.Warning) bool
		want []*pb.Warning
	}{
		{name: "success - every warning under its run's or paper's key", keep: func(comparanda.Warning) bool { return true }, want: []*pb.Warning{ofRun, ofPaper}},
		{name: "success - only those kept", keep: func(w comparanda.Warning) bool { return w.Paper != "" }, want: []*pb.Warning{ofPaper}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := warningsOf(context.Background(), "run-a", ws, tt.keep)
			if diff := cmp.Diff(tt.want, got, protocmp.Transform()); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCheckResults(t *testing.T) {
	index := &pb.DatasetIndex{Users: []string{"dana", "omar"}, Topics: []string{"dpyd"}}
	own := &pb.TopicEntry{Key: "synthetic-release", Author: "omar"}
	tests := []struct {
		name    string
		results *pb.ComparandaResults
		topic   *pb.TopicEntry // the release's; none when nil
		wantErr string
	}{
		{name: "error - a topic named beside the release's own", results: &pb.ComparandaResults{Topic: "dpyd"}, topic: own, wantErr: ErrTypeInvalid},
		{name: "error - the release's topic by a user the load does not write", results: &pb.ComparandaResults{}, topic: &pb.TopicEntry{Key: "synthetic-release", Author: "nobody"}, wantErr: ErrTypeUnknownKey},
		{name: "error - the release's topic of a key the dataset holds", results: &pb.ComparandaResults{}, topic: &pb.TopicEntry{Key: "dpyd", Author: "omar"}, wantErr: ErrTypeInvalid},
		{name: "error - a named topic the load does not write", results: &pb.ComparandaResults{Topic: "missing"}, wantErr: ErrTypeUnknownKey},
		{name: "error - run_names names no run folder", results: &pb.ComparandaResults{Topic: "dpyd", RunNames: map[string]string{"typo": "a-2"}}, wantErr: ErrTypeInvalid},
		{name: "success - the dataset's topic", results: &pb.ComparandaResults{Topic: "dpyd", RunNames: map[string]string{"a": "a-2"}}},
		{name: "success - the release's topic", results: &pb.ComparandaResults{RunNames: map[string]string{"a": "a-2"}}, topic: own},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkResults(tt.results, &pb.ComparandaResultsIndex{Runs: []string{"a", "b"}, Topic: tt.topic}, index)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var appErr *temporal.ApplicationError
			if !errors.As(err, &appErr) || appErr.Type() != tt.wantErr || !appErr.NonRetryable() {
				t.Errorf("error = %v, want a non-retryable %s", err, tt.wantErr)
			}
		})
	}
}
