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
	"github.com/metacensus/workers-app/lib/seed/v1/comparanda"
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

func TestActivities_EnsureComparandaRun_Format4(t *testing.T) {
	b := resZipFrom(t, "comparanda/testdata/synthetic-run-4", resPaper)
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := comparanda.Read(mustSub(t, zr, resRun), actTopicID, map[string]string{resPaper: actPaperID})
	if err != nil {
		t.Fatal(err)
	}
	k := func(kind, key, id string) *pb.Ensured {
		return &pb.Ensured{Key: kind + "/" + resRun + "/" + key, Id: id, Outcome: pb.Outcome_OUTCOME_FOUND}
	}
	tests := []struct {
		name string
		want *pb.Loaded
	}{
		{
			name: "success - a format 4 run loads as a format 1 run does",
			want: &pb.Loaded{
				Items: []*pb.Ensured{
					k("publication", resPaper, actPubID),
					k("paper", resPaper, actPaperID),
					k("run", "run", resRunID),
					k("vocabulary", plan.Vocabularies[0].GetName(), "vocabulary:a"),
					k("result", resPaper, "result:a"),
					k("review-set", resPaper, "review-set:a"),
					k("review-set", "run", "review-set:run"),
				},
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
			m.EXPECT().CreatePublication(mock.Anything, actToken("dana"), mock.Anything).
				Return(&v1.Publication{Id: actPubID, Recorded: timestamppb.New(actNow.Add(-time.Hour))}, nil).Once()
			m.EXPECT().ListPapers(mock.Anything, actToken("dana"), mock.Anything).
				Return(&v1.PaperList{Items: []*v1.Paper{actPaperOf(actPaperID, actPubID)}}, nil).Once()
			h := heldOf(plan)
			h.expectFound(m)
			m.EXPECT().ListResults(mock.Anything, actToken("dana"), mock.Anything).
				Return(&v1.ResultList{Items: []*v1.ResultSummary{{Id: "result:a", PaperId: actPaperID, Rows: uint32(len(plan.Papers[0].Result.GetRows()))}}}, nil).Once()
			a := resActivities(t, m, resArchives{b})
			got, err := a.EnsureComparandaRun(context.Background(),
				&pb.EnsureComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID})
			if err != nil {
				t.Fatal(err)
			}
			requireProtoEqual(t, tt.want, got)
		})
	}
}
