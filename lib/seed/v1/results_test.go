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
	"github.com/metacensus/workers-app/lib/seed/v1/comparanda"
	seedv1 "github.com/metacensus/workers-app/mocks/seed/v1"
)

const (
	resKey   = "release/runs.zip"
	resRun   = "run-a"
	resPaper = "Synthetic_2019_30348537"
	resRunID = "run:a"
)

// resZip is an archive of one run, the synthetic run with its paper renamed
// to end in a PMID, as an engine names its papers.
func resZip(t *testing.T) []byte { return resZipOf(t, resPaper) }

// resZipOf is resZip with its paper named paper.
func resZipOf(t *testing.T, paper string) []byte {
	t.Helper()
	src := os.DirFS("comparanda/testdata/synthetic-run")
	out := map[string][]byte{}
	err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(src, p)
		out[strings.ReplaceAll(p, "synthetic-workshop", paper)] = bytes.ReplaceAll(b, []byte("synthetic-workshop"), []byte(paper))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for p, b := range out {
		w, err := zw.Create(path.Join(resRun, p))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// resArchives serves one archive at resKey.
type resArchives struct{ b []byte }

func (a resArchives) Get(_ context.Context, key string) ([]byte, error) {
	if key != resKey {
		return nil, seed.ErrUnknownKey
	}
	return a.b, nil
}

func resActivities(t *testing.T, c seed.Client, archives seed.Archives) *seed.Activities {
	t.Helper()
	ids, err := seed.NewIdentities(actSecret)
	if err != nil {
		t.Fatal(err)
	}
	a, err := seed.NewActivities(seed.ActivitiesConfig{
		Datasets:      seed.NewDatasets(actFS),
		Identities:    ids,
		Client:        c,
		SigningOrigin: actOrigin,
		Now:           func() time.Time { return actNow },
		Results:       archives,
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestActivities_IndexComparandaResults(t *testing.T) {
	tests := []struct {
		name     string
		archives seed.Archives
		key      string
		want     []string
		wantErr  string
	}{
		{name: "success - names each run folder", archives: resArchives{resZip(t)}, key: resKey, want: []string{resRun}},
		{name: "error - no results bucket", key: resKey, wantErr: seed.ErrTypeInvalid},
		{name: "error - unknown key", archives: resArchives{resZip(t)}, key: "nope", wantErr: seed.ErrTypeUnknownKey},
		{name: "error - not a zip", archives: resArchives{[]byte("plain")}, key: resKey, wantErr: seed.ErrTypeInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := resActivities(t, seedv1.NewMockClient(t), tt.archives)
			got, err := a.IndexComparandaResults(context.Background(), &pb.IndexComparandaResultsInput{Key: tt.key})
			if tt.wantErr != "" {
				requireErrType(t, err, tt.wantErr)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got.GetRuns(), ",") != strings.Join(tt.want, ",") {
				t.Errorf("runs = %v, want %v", got.GetRuns(), tt.want)
			}
		})
	}
}

func TestActivities_EnsureComparandaRun(t *testing.T) {
	b := resZip(t)
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := comparanda.Read(mustSub(t, zr, resRun), actTopicID, map[string]string{resPaper: actPaperID})
	if err != nil {
		t.Fatal(err)
	}
	rows := uint32(len(plan.Papers[0].Result.GetRows()))
	vocab := plan.Vocabularies[0].GetName()
	in := &pb.EnsureComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID}

	// paper expects the publication of the run's PMID and the topic's paper.
	paper := func(t *testing.T, m *seedv1.MockClient) {
		actLogin(t, m, "dana", actToken("dana"))
		m.EXPECT().CreatePublication(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.PublicationCreateRequest) bool {
			return req.GetIdentifier().GetValue() == "30348537"
		})).Return(&v1.Publication{Id: actPubID, Recorded: timestamppb.New(actNow.Add(-time.Hour))}, nil).Once()
		m.EXPECT().ListPapers(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.PaperList{Items: []*v1.PaperSigned{actPaperSigned(actPaperID, actPubID)}}, nil).Once()
	}
	readBack := func(m *seedv1.MockClient, rows uint32) {
		m.EXPECT().ListResults(mock.Anything, actToken("dana"), mock.Anything).
			Return(&v1.ResultList{Items: []*v1.ResultSummary{{Id: "result:a", PaperId: actPaperID, Rows: rows}}}, nil).Once()
	}
	k := func(kind, key, id string, o pb.Outcome) *pb.Ensured {
		return &pb.Ensured{Key: kind + "/" + resRun + "/" + key, Id: id, Outcome: o}
	}

	tests := []struct {
		name    string
		in      *pb.EnsureComparandaRunInput
		archive []byte // resZip's when nil
		setup   func(t *testing.T, m *seedv1.MockClient)
		want    []*pb.Ensured
		wantErr string
	}{
		{
			name: "success - the input's name records a new run beside the folder's",
			in:   &pb.EnsureComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID, Name: "reload-2"},
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).
					Return(&v1.RunList{Items: []*v1.Run{{Id: "run:folder", Name: plan.Run.GetName(), UserId: actUserID("dana"), Engine: plan.Run.GetEngine(), Pins: plan.Run.GetPins()}}}, nil).Once()
				m.EXPECT().CreateRun(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.RunCreateRequest) bool {
					return req.GetName() == "reload-2"
				})).Return(&v1.Run{Id: resRunID}, nil).Once()
				m.EXPECT().ListVocabularies(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.VocabularyList{}, nil).Once()
				m.EXPECT().CreateVocabulary(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.Vocabulary{Id: "vocabulary:a"}, nil).Once()
				m.EXPECT().ListResults(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.ResultList{}, nil).Once()
				m.EXPECT().CreateResult(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.Result{Id: "result:a"}, nil).Once()
				m.EXPECT().ListReviewSets(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.ReviewSetList{}, nil).Once()
				m.EXPECT().CreateReviewSet(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.ReviewSetCreateRequest) bool {
					return req.GetPaperId() == actPaperID
				})).Return(&v1.ReviewSet{Id: "review-set:a"}, nil).Once()
				m.EXPECT().CreateReviewSet(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.ReviewSetCreateRequest) bool {
					return req.GetPaperId() == ""
				})).Return(&v1.ReviewSet{Id: "review-set:run"}, nil).Once()
				readBack(m, rows)
			},
			want: []*pb.Ensured{
				k("publication", resPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
				k("paper", resPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
				k("run", "run", resRunID, pb.Outcome_OUTCOME_CREATED),
				k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_CREATED),
				k("result", resPaper, "result:a", pb.Outcome_OUTCOME_CREATED),
				k("review-set", resPaper, "review-set:a", pb.Outcome_OUTCOME_CREATED),
				k("review-set", "run", "review-set:run", pb.Outcome_OUTCOME_CREATED),
			},
		},
		{
			name: "success - first load creates the run and each record, the run-wide set last",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.RunList{}, nil).Once()
				m.EXPECT().CreateRun(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.RunCreateRequest) bool {
					return req.GetTopicId() == actTopicID
				})).Return(&v1.Run{Id: resRunID}, nil).Once()
				m.EXPECT().ListVocabularies(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.VocabularyList{}, nil).Once()
				m.EXPECT().CreateVocabulary(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.VocabularyCreateRequest) bool {
					return req.GetRunId() == resRunID
				})).Return(&v1.Vocabulary{Id: "vocabulary:a"}, nil).Once()
				m.EXPECT().ListResults(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.ResultList{}, nil).Once()
				m.EXPECT().CreateResult(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.ResultCreateRequest) bool {
					return req.GetRunId() == resRunID && req.GetPaperId() == actPaperID
				})).Return(&v1.Result{Id: "result:a"}, nil).Once()
				m.EXPECT().ListReviewSets(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.ReviewSetList{}, nil).Once()
				m.EXPECT().CreateReviewSet(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.ReviewSetCreateRequest) bool {
					return req.GetPaperId() == actPaperID
				})).Return(&v1.ReviewSet{Id: "review-set:a"}, nil).Once()
				m.EXPECT().CreateReviewSet(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.ReviewSetCreateRequest) bool {
					return req.GetPaperId() == "" && req.GetRunId() == resRunID
				})).Return(&v1.ReviewSet{Id: "review-set:run"}, nil).Once()
				readBack(m, rows)
			},
			want: []*pb.Ensured{
				k("publication", resPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
				k("paper", resPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
				k("run", "run", resRunID, pb.Outcome_OUTCOME_CREATED),
				k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_CREATED),
				k("result", resPaper, "result:a", pb.Outcome_OUTCOME_CREATED),
				k("review-set", resPaper, "review-set:a", pb.Outcome_OUTCOME_CREATED),
				k("review-set", "run", "review-set:run", pb.Outcome_OUTCOME_CREATED),
			},
		},
		{
			name: "success - a second load finds every record and creates none",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).
					Return(&v1.RunList{Items: []*v1.Run{{Id: "run:other", Name: plan.Run.GetName()}, {Id: resRunID, Name: plan.Run.GetName(), UserId: actUserID("dana"), Engine: plan.Run.GetEngine(), Pins: plan.Run.GetPins()}}}, nil).Once()
				m.EXPECT().ListVocabularies(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.VocabularyListRequest) bool {
					return req.GetName() == vocab && req.GetRunId() == resRunID
				})).Return(&v1.VocabularyList{Items: []*v1.Vocabulary{{Id: "vocabulary:a"}}}, nil).Once()
				readBack(m, rows)
				m.EXPECT().ListReviewSets(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.ReviewSetList{Items: []*v1.ReviewSet{{Id: "review-set:a"}}}, nil).Once()
				m.EXPECT().CreateReviewSet(mock.Anything, actToken("dana"), mock.Anything).Return(nil, errAPIConflict).Once()
				m.EXPECT().ListReviewSets(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.ReviewSetListRequest) bool { return req.GetPaperId() == "" })).
					Return(&v1.ReviewSetList{Items: []*v1.ReviewSet{{Id: "review-set:a", PaperId: actPaperID}, {Id: "review-set:run"}}}, nil).Once()
				readBack(m, rows)
			},
			want: []*pb.Ensured{
				k("publication", resPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
				k("paper", resPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
				k("run", "run", resRunID, pb.Outcome_OUTCOME_FOUND),
				k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_FOUND),
				k("result", resPaper, "result:a", pb.Outcome_OUTCOME_FOUND),
				k("review-set", resPaper, "review-set:a", pb.Outcome_OUTCOME_FOUND),
				k("review-set", "run", "review-set:run", pb.Outcome_OUTCOME_FOUND),
			},
		},
		{
			name: "error - the read-back holds other rows than the folder",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).
					Return(&v1.RunList{Items: []*v1.Run{{Id: resRunID, Name: plan.Run.GetName(), UserId: actUserID("dana"), Engine: plan.Run.GetEngine(), Pins: plan.Run.GetPins()}}}, nil).Once()
				m.EXPECT().ListVocabularies(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.VocabularyList{Items: []*v1.Vocabulary{{Id: "vocabulary:a"}}}, nil).Once()
				readBack(m, rows+1)
				m.EXPECT().ListReviewSets(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.ReviewSetList{Items: []*v1.ReviewSet{{Id: "review-set:a"}}}, nil).Once()
				m.EXPECT().CreateReviewSet(mock.Anything, actToken("dana"), mock.Anything).Return(nil, errAPIConflict).Once()
				m.EXPECT().ListReviewSets(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.ReviewSetList{Items: []*v1.ReviewSet{{Id: "review-set:run"}}}, nil).Once()
				readBack(m, rows+1)
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - a result over the API's cap is refused as invalid",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.RunList{}, nil).Once()
				m.EXPECT().CreateRun(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.Run{Id: resRunID}, nil).Once()
				m.EXPECT().ListVocabularies(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.VocabularyList{}, nil).Once()
				m.EXPECT().CreateVocabulary(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.Vocabulary{Id: "vocabulary:a"}, nil).Once()
				m.EXPECT().ListResults(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.ResultList{}, nil).Once()
				m.EXPECT().CreateResult(mock.Anything, actToken("dana"), mock.Anything).
					Return(nil, &seed.APIError{RPC: "CreateResult", Status: 413, Body: "too large"}).Once()
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - a run of the folder's name holds another engine",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).
					Return(&v1.RunList{Items: []*v1.Run{{Id: resRunID, Name: plan.Run.GetName(), UserId: actUserID("dana"), Engine: &v1.RunEngine{}, Pins: plan.Run.GetPins()}}}, nil).Once()
			},
			wantErr: seed.ErrTypeConflict,
		},
		// No call is expected: a paper id without its PMID fails before any write.
		{name: "error - a paper id ending in a year alone", in: in, archive: resZipOf(t, "Smith_2019"), wantErr: seed.ErrTypeInvalid},
		{name: "error - a paper id ending in a zero-led number", in: in, archive: resZipOf(t, "Synth_2026_0001"), wantErr: seed.ErrTypeInvalid},
		{name: "error - unknown topic", in: &pb.EnsureComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "nope", TopicId: actTopicID}, wantErr: seed.ErrTypeUnknownKey},
		{name: "error - no topic id", in: &pb.EnsureComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd"}, wantErr: seed.ErrTypeInvalid},
		{name: "error - unknown archive", in: &pb.EnsureComparandaRunInput{Dataset: actDataset, Key: "nope", Run: resRun, Topic: "dpyd", TopicId: actTopicID}, wantErr: seed.ErrTypeUnknownKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := seedv1.NewMockClient(t)
			if tt.setup != nil {
				tt.setup(t, m)
			}
			archive := tt.archive
			if archive == nil {
				archive = resZip(t)
			}
			a := resActivities(t, m, resArchives{archive})
			got, err := a.EnsureComparandaRun(context.Background(), tt.in)
			if tt.wantErr != "" {
				requireErrType(t, err, tt.wantErr)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			requireProtoEqual(t, &pb.Loaded{Items: tt.want}, got)
		})
	}
}

func mustSub(t *testing.T, fsys fs.FS, dir string) fs.FS {
	t.Helper()
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

// TestActivities_EnsureComparandaRun_CreatesNameTheirTopicAndRun holds every
// create the load sends to what the contract's validation needs: the topic's
// id and, but for the run itself, the run's id.
func TestActivities_EnsureComparandaRun_CreatesNameTheirTopicAndRun(t *testing.T) {
	b := resZip(t)
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := comparanda.Read(mustSub(t, zr, resRun), actTopicID, map[string]string{resPaper: actPaperID})
	if err != nil {
		t.Fatal(err)
	}
	rows := uint32(len(plan.Papers[0].Result.GetRows()))
	m := seedv1.NewMockClient(t)
	actLogin(t, m, "dana", actToken("dana"))
	tok := actToken("dana")
	var got []string
	check := func(kind, topic, run string, wantRun bool) {
		if topic != actTopicID {
			got = append(got, kind+": topicId is "+topic)
		}
		if wantRun && run != resRunID {
			got = append(got, kind+": runId is "+run)
		}
	}
	m.EXPECT().CreatePublication(mock.Anything, tok, mock.Anything).Return(&v1.Publication{Id: actPubID, Recorded: timestamppb.New(actNow.Add(-time.Hour))}, nil).Once()
	m.EXPECT().ListPapers(mock.Anything, tok, mock.Anything).Return(&v1.PaperList{Items: []*v1.PaperSigned{actPaperSigned(actPaperID, actPubID)}}, nil).Once()
	m.EXPECT().ListRuns(mock.Anything, tok, mock.Anything).Return(&v1.RunList{}, nil).Once()
	m.EXPECT().CreateRun(mock.Anything, tok, mock.Anything).RunAndReturn(func(_ context.Context, _ string, r *v1.RunCreateRequest) (*v1.Run, error) {
		check("run", r.GetTopicId(), "", false)
		return &v1.Run{Id: resRunID}, nil
	}).Once()
	m.EXPECT().ListVocabularies(mock.Anything, tok, mock.Anything).Return(&v1.VocabularyList{}, nil).Once()
	m.EXPECT().CreateVocabulary(mock.Anything, tok, mock.Anything).RunAndReturn(func(_ context.Context, _ string, r *v1.VocabularyCreateRequest) (*v1.Vocabulary, error) {
		check("vocabulary", r.GetTopicId(), r.GetRunId(), true)
		return &v1.Vocabulary{Id: "vocabulary:a"}, nil
	}).Once()
	m.EXPECT().ListResults(mock.Anything, tok, mock.Anything).Return(&v1.ResultList{}, nil).Once()
	m.EXPECT().CreateResult(mock.Anything, tok, mock.Anything).RunAndReturn(func(_ context.Context, _ string, r *v1.ResultCreateRequest) (*v1.Result, error) {
		check("result", r.GetTopicId(), r.GetRunId(), true)
		return &v1.Result{Id: "result:a"}, nil
	}).Once()
	m.EXPECT().ListReviewSets(mock.Anything, tok, mock.Anything).Return(&v1.ReviewSetList{}, nil).Once()
	m.EXPECT().CreateReviewSet(mock.Anything, tok, mock.Anything).RunAndReturn(func(_ context.Context, _ string, r *v1.ReviewSetCreateRequest) (*v1.ReviewSet, error) {
		check("review set", r.GetTopicId(), r.GetRunId(), true)
		return &v1.ReviewSet{Id: "review-set:a"}, nil
	}).Twice()
	m.EXPECT().ListResults(mock.Anything, tok, mock.Anything).
		Return(&v1.ResultList{Items: []*v1.ResultSummary{{Id: "result:a", PaperId: actPaperID, Rows: rows}}}, nil).Once()
	a := resActivities(t, m, resArchives{b})
	in := &pb.EnsureComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID}
	if _, err := a.EnsureComparandaRun(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 {
		t.Fatalf("creates missing ids: %v", got)
	}
}
