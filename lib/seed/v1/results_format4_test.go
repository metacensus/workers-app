package seed_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/stretchr/testify/mock"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
	seed "github.com/metacensus/workers-app/lib/seed/v1"
	seedv1 "github.com/metacensus/workers-app/mocks/seed/v1"
)

// resZipFrom is an archive of one run, the folder at dir with its paper
// renamed to paper.
func resZipFrom(t *testing.T, dir, paper string) []byte {
	t.Helper()
	src := os.DirFS(dir)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		w, err := zw.Create(path.Join(resRun, strings.ReplaceAll(p, "synthetic-workshop", paper)))
		if err != nil {
			return err
		}
		_, err = w.Write(bytes.ReplaceAll(b, []byte("synthetic-workshop"), []byte(paper)))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestActivities_Comparanda_Format4 loads a format 4 run's paper, run and
// records onto a run that holds them, as the run with a formal record loads.
func TestActivities_Comparanda_Format4(t *testing.T) {
	b := resZipFrom(t, "comparanda/testdata/synthetic-run-4", resPaper)
	h := heldOf(resPlan(t, b))
	vocab := h.vocabularies.GetItems()[0].GetName()
	found := func(kind, key, id string) *pb.Ensured { return resItem(kind, key, id, pb.Outcome_OUTCOME_FOUND) }
	run := resRunInput(nil)
	tests := []struct {
		name  string
		setup func(m *seedv1.MockClient)
		load  func(a *seed.Activities) (*pb.Loaded, error)
		want  *pb.Loaded
	}{
		{
			name: "success - the paper is found",
			setup: func(m *seedv1.MockClient) {
				m.EXPECT().CreatePublication(mock.Anything, actToken("dana"), mock.Anything).
					Return(&v1.Publication{Id: actPubID, Recorded: timestamppb.New(actNow.Add(-time.Hour))}, nil).Once()
				m.EXPECT().ListPapers(mock.Anything, actToken("dana"), mock.Anything).
					Return(&v1.PaperList{Items: []*v1.Paper{actPaperOf(actPaperID, actPubID)}}, nil).Once()
			},
			load: func(a *seed.Activities) (*pb.Loaded, error) {
				return a.EnsureComparandaPaper(context.Background(), &pb.ComparandaPaperInput{Run: run, Paper: resPaper})
			},
			want: &pb.Loaded{Items: []*pb.Ensured{found("publication", resPaper, actPubID), resPaperItem}},
		},
		{
			name: "success - the run and its vocabulary are found",
			setup: func(m *seedv1.MockClient) {
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.RunList{Items: []*v1.Run{h.run}}, nil).Once()
				m.EXPECT().ListVocabularies(mock.Anything, actToken("dana"), mock.Anything).Return(h.vocabularies, nil).Once()
			},
			load: func(a *seed.Activities) (*pb.Loaded, error) {
				return a.EnsureComparandaRun(context.Background(), &pb.ComparandaRunPapersInput{Run: run, Papers: []*pb.Ensured{resPaperItem}})
			},
			want: &pb.Loaded{Items: []*pb.Ensured{found("run", "run", resRunID), found("vocabulary", vocab, "vocabulary:a")}},
		},
		{
			name:  "success - the paper's records are found",
			setup: func(m *seedv1.MockClient) { h.expectPaper(m, "dana") },
			load: func(a *seed.Activities) (*pb.Loaded, error) {
				return a.EnsureComparandaPaperRecords(context.Background(), resRecordsInput(nil))
			},
			want: &pb.Loaded{
				Items: []*pb.Ensured{found("result", resPaper, "result:a"), found("review-set", resPaper, "review-set:a")},
				Warnings: []*pb.Warning{{
					Key:   resRun + "/" + resPaper,
					What:  "the paper has no formal record, so its cells cite no atom and it has no review items",
					Count: 1,
				}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := seedv1.NewMockClient(t)
			actLogin(t, m, "dana", actToken("dana"))
			tt.setup(m)
			got, err := tt.load(resActivities(t, m, resArchives{b}))
			if err != nil {
				t.Fatal(err)
			}
			requireProtoEqual(t, tt.want, got)
		})
	}
}
