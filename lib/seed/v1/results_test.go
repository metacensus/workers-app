package seed_test

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/metacensus/library-api/go/contract"
	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/stretchr/testify/mock"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
	seed "github.com/metacensus/workers-app/lib/seed/v1"
	"github.com/metacensus/workers-app/lib/seed/v1/comparanda"
	seedv1 "github.com/metacensus/workers-app/mocks/seed/v1"
)

const (
	resKey   = "release/runs.zip"
	resRun   = "run-a"
	resPaper = "Synthetic_2019_12345678"
	// resDOIPaper is a paper id ending in no PMID.
	resDOIPaper = "Synthetic_2019_doi"
	resRunID    = "run:a"
)

// resWarnings are what the load of resZip reports: renaming the paper leaves
// the sidecar's legacy ids of three value items unlike what the loader rebuilds,
// and two of the certificate's keys match no item.
var resWarnings = []*pb.Warning{{
	Key:   resRun + "/" + resPaper,
	What:  "review items have no engine id this loader can rebuild, and are keyed by their legacy id",
	Count: 3,
}, {
	Key:   resRun + "/" + resPaper,
	What:  "the certificate selects items the review set does not hold",
	Count: 2,
}}

// resWarningsOf are resWarnings, of the archive's paper.
func resWarningsOf(paper string) []*pb.Warning {
	out := make([]*pb.Warning, 0, len(resWarnings))
	for _, w := range resWarnings {
		w = proto.CloneOf(w)
		w.Key = resRun + "/" + paper
		out = append(out, w)
	}
	return out
}

// withIdentifier edits a run's manifest.json to name paper's identifier.
func withIdentifier(t *testing.T, paper, identifier, scheme string) func(name string, b []byte) []byte {
	return func(name string, b []byte) []byte {
		if name != "manifest.json" {
			return b
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		m["identifiers"] = map[string]any{paper: map[string]string{"identifier": identifier, "scheme": scheme}}
		out, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
}

// resZip is an archive of one run, the synthetic run with its paper renamed
// to end in a PMID, as an engine names its papers.
func resZip(t *testing.T) []byte { return resZipOf(t, resPaper) }

// resZipOf is resZip with its paper named paper.
func resZipOf(t *testing.T, paper string) []byte { return resZipEdited(t, paper, nil) }

// resZipEdited is resZipOf with edit applied to each file's bytes, by its
// path in the run, when it is not nil.
func resZipEdited(t *testing.T, paper string, edit func(name string, b []byte) []byte) []byte {
	return filesZip(t, resFiles(t, paper, edit))
}

// resZipWithTopic is resZip with b as the release's topic.json.
func resZipWithTopic(t *testing.T, b []byte) []byte {
	files := resFiles(t, resPaper, nil)
	files["topic.json"] = b
	return filesZip(t, files)
}

// resTopic is testdata/topic.json, the topic a test release defines.
func resTopic(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/topic.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// resFiles are resZipEdited's files, by their path in the archive.
func resFiles(t *testing.T, paper string, edit func(name string, b []byte) []byte) map[string][]byte {
	t.Helper()
	src := os.DirFS("comparanda/testdata/synthetic-run")
	out := map[string][]byte{}
	err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(src, p)
		b = bytes.ReplaceAll(b, []byte("synthetic-workshop"), []byte(paper))
		name := strings.ReplaceAll(p, "synthetic-workshop", paper)
		if edit != nil {
			b = edit(name, b)
		}
		out[path.Join(resRun, name)] = b
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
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
	withTopic := func(topic string) seed.Archives { return resArchives{resZipWithTopic(t, []byte(topic))} }
	tests := []struct {
		name      string
		archives  seed.Archives
		key       string
		want      []string
		wantTopic *pb.TopicEntry
		wantErr   string
	}{
		{name: "success - names each run folder", archives: resArchives{resZip(t)}, key: resKey, want: []string{resRun}},
		{
			name: "success - names the topic the release defines", archives: resArchives{resZipWithTopic(t, resTopic(t))}, key: resKey,
			want: []string{resRun}, wantTopic: &pb.TopicEntry{Key: "synthetic-release", Author: "omar"},
		},
		{name: "error - no results bucket", key: resKey, wantErr: seed.ErrTypeInvalid},
		{name: "error - unknown key", archives: resArchives{resZip(t)}, key: "nope", wantErr: seed.ErrTypeUnknownKey},
		{name: "error - not a zip", archives: resArchives{[]byte("plain")}, key: resKey, wantErr: seed.ErrTypeInvalid},
		{name: "error - a topic.json that is not JSON", archives: withTopic(`{`), key: resKey, wantErr: seed.ErrTypeInvalid},
		{name: "error - a topic.json with an unknown field", archives: withTopic(`{"key": "t", "author": "omar", "content": {"name": "T"}, "owner": "omar"}`), key: resKey, wantErr: seed.ErrTypeInvalid},
		{name: "error - a topic.json with no name", archives: withTopic(`{"key": "t", "author": "omar", "content": {"description": "D"}}`), key: resKey, wantErr: seed.ErrTypeInvalid},
		{name: "error - a topic.json with a bad key", archives: withTopic(`{"key": "Bad Key", "author": "omar", "content": {"name": "T"}}`), key: resKey, wantErr: seed.ErrTypeInvalid},
		{name: "error - a topic.json with no author", archives: withTopic(`{"key": "t", "content": {"name": "T"}}`), key: resKey, wantErr: seed.ErrTypeInvalid},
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
			if !proto.Equal(got.GetTopic(), tt.wantTopic) {
				t.Errorf("topic = %v, want %v", got.GetTopic(), tt.wantTopic)
			}
		})
	}
}

// TestActivities_CheckComparandaRun registers no expectation on the client:
// a check makes no API call.
func TestActivities_CheckComparandaRun(t *testing.T) {
	in := func(edit func(*pb.ComparandaRunInput)) *pb.ComparandaRunInput {
		out := &pb.ComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID}
		if edit != nil {
			edit(out)
		}
		return out
	}
	withFiles := func(r *pb.ComparandaRunInput) { r.Files = resFilesKey }
	releaseTopic := func(r *pb.ComparandaRunInput) { r.Topic = "synthetic-release" }
	tests := []struct {
		name    string
		in      *pb.ComparandaRunInput
		archive []byte // resZip's when nil
		files   []byte // the files archive; none at resFilesKey when nil
		wantErr string
	}{
		{name: "error - unknown topic", in: in(func(r *pb.ComparandaRunInput) { r.Topic = "nope" }), wantErr: seed.ErrTypeUnknownKey},
		{name: "success - the topic the release defines", in: in(releaseTopic), archive: resZipWithTopic(t, resTopic(t))},
		{name: "error - the dataset's topic where the release defines its own", in: in(nil), archive: resZipWithTopic(t, resTopic(t)), wantErr: seed.ErrTypeInvalid},
		{name: "error - no topic id", in: in(func(r *pb.ComparandaRunInput) { r.TopicId = "" }), wantErr: seed.ErrTypeInvalid},
		{name: "success - a finished run the API takes whole", in: in(nil)},
		{name: "success - a files archive holding each paper's PDF", in: in(withFiles), files: filesZip(t, map[string][]byte{resRun + "/" + resPaper + ".pdf": resPDF})},
		{name: "error - unknown archive", in: in(func(r *pb.ComparandaRunInput) { r.Key = "nope" }), wantErr: seed.ErrTypeUnknownKey},
		{name: "error - a paper id ending in a year alone", in: in(nil), archive: resZipOf(t, "Smith_2019"), wantErr: seed.ErrTypeInvalid},
		{name: "error - a paper id ending in a zero-led number", in: in(nil), archive: resZipOf(t, "Synth_2026_0001"), wantErr: seed.ErrTypeInvalid},
		{name: "error - a table that does not parse", in: in(nil), archive: resZipEdited(t, resPaper, func(name string, b []byte) []byte {
			if strings.HasSuffix(name, "/batchs.jsonl") {
				return []byte("{")
			}
			return b
		}), wantErr: seed.ErrTypeInvalid},
		{name: "error - unknown files archive", in: in(withFiles), wantErr: seed.ErrTypeUnknownKey},
		{name: "error - the files archive holds no PDF of the run's paper", in: in(withFiles), files: filesZip(t, map[string][]byte{resRun + "/Other_2019_1.pdf": resPDF}), wantErr: seed.ErrTypeInvalid},
		{name: "error - a file that is not a PDF", in: in(withFiles), files: filesZip(t, map[string][]byte{resRun + "/" + resPaper + ".pdf": []byte("<html>")}), wantErr: seed.ErrTypeInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			archive := tt.archive
			if archive == nil {
				archive = resZip(t)
			}
			archives := keyedArchives{resKey: archive}
			if tt.files != nil {
				archives[resFilesKey] = tt.files
			}
			err := resActivities(t, seedv1.NewMockClient(t), archives).CheckComparandaRun(context.Background(), tt.in)
			if tt.wantErr != "" {
				requireErrType(t, err, tt.wantErr)
				return
			}
			if err != nil {
				t.Fatal(err)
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
	vocab := plan.Vocabularies[0].GetName()
	in := &pb.ComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID}

	// publication expects user's sign-in, the publication of the identifier
	// and the topic's paper.
	publication := func(user string, scheme v1.Identifier_Scheme, value string) func(t *testing.T, m *seedv1.MockClient) {
		return func(t *testing.T, m *seedv1.MockClient) {
			actLogin(t, m, user, actToken(user))
			m.EXPECT().CreatePublication(mock.Anything, actToken(user), mock.MatchedBy(func(req *v1.PublicationCreateRequest) bool {
				return req.GetIdentifier().GetScheme() == scheme && req.GetIdentifier().GetValue() == value
			})).Return(&v1.Publication{Id: actPubID, Recorded: timestamppb.New(actNow.Add(-time.Hour))}, nil).Once()
			m.EXPECT().ListPapers(mock.Anything, actToken(user), mock.Anything).Return(&v1.PaperList{Items: []*v1.Paper{actPaperOf(actPaperID, actPubID)}}, nil).Once()
		}
	}
	// paper expects the publication of the run's PMID and the topic's paper.
	paper := publication("dana", v1.Identifier_Pmid, "12345678")
	// created expects a first load's records, each created by user, after its
	// paper's.
	created := func(m *seedv1.MockClient, user string) {
		tok := actToken(user)
		m.EXPECT().ListRuns(mock.Anything, tok, mock.Anything).Return(&v1.RunList{}, nil).Once()
		m.EXPECT().CreateRun(mock.Anything, tok, mock.MatchedBy(func(req *v1.RunCreateRequest) bool {
			return req.GetTopicId() == actTopicID
		})).Return(&v1.Run{Id: resRunID}, nil).Once()
		m.EXPECT().ListVocabularies(mock.Anything, tok, mock.Anything).Return(&v1.VocabularyList{}, nil).Once()
		m.EXPECT().CreateVocabulary(mock.Anything, tok, mock.MatchedBy(func(req *v1.VocabularyCreateRequest) bool {
			return req.GetRunId() == resRunID
		})).Return(&v1.Vocabulary{Id: "vocabulary:a"}, nil).Once()
		m.EXPECT().ListResults(mock.Anything, tok, mock.Anything).Return(&v1.ResultList{}, nil).Once()
		m.EXPECT().CreateResult(mock.Anything, tok, mock.MatchedBy(func(req *v1.ResultCreateRequest) bool {
			return req.GetRunId() == resRunID && req.GetPaperId() == actPaperID
		})).Return(&v1.Result{Id: "result:a"}, nil).Once()
		m.EXPECT().ListReviewSets(mock.Anything, tok, mock.Anything).Return(&v1.ReviewSetList{}, nil).Once()
		m.EXPECT().CreateReviewSet(mock.Anything, tok, mock.MatchedBy(func(req *v1.ReviewSetCreateRequest) bool {
			return req.GetPaperId() == actPaperID
		})).Return(&v1.ReviewSet{Id: "review-set:a"}, nil).Once()
	}
	k := func(kind, key, id string, o pb.Outcome) *pb.Ensured {
		return &pb.Ensured{Key: kind + "/" + resRun + "/" + key, Id: id, Outcome: o}
	}

	tests := []struct {
		name    string
		in      *pb.ComparandaRunInput
		archive []byte // resZip's when nil
		paper   string // the archive's paper, resPaper when empty
		setup   func(t *testing.T, m *seedv1.MockClient)
		want    []*pb.Ensured
		wantErr string
	}{
		{
			name: "success - the input's name records a new run beside the folder's",
			in:   &pb.ComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID, Name: "reload-2"},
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
			},
			want: []*pb.Ensured{
				k("publication", resPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
				k("paper", resPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
				k("run", "run", resRunID, pb.Outcome_OUTCOME_CREATED),
				k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_CREATED),
				k("result", resPaper, "result:a", pb.Outcome_OUTCOME_CREATED),
				k("review-set", resPaper, "review-set:a", pb.Outcome_OUTCOME_CREATED),
			},
		},
		{
			name: "success - first load creates the run and each record but the run-wide set",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				created(m, "dana")
			},
			want: []*pb.Ensured{
				k("publication", resPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
				k("paper", resPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
				k("run", "run", resRunID, pb.Outcome_OUTCOME_CREATED),
				k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_CREATED),
				k("result", resPaper, "result:a", pb.Outcome_OUTCOME_CREATED),
				k("review-set", resPaper, "review-set:a", pb.Outcome_OUTCOME_CREATED),
			},
		},
		{
			name:    "success - a release's own topic records as its author",
			in:      &pb.ComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "synthetic-release", TopicId: actTopicID},
			archive: resZipWithTopic(t, resTopic(t)),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				publication("omar", v1.Identifier_Pmid, "12345678")(t, m)
				created(m, "omar")
			},
			want: []*pb.Ensured{
				k("publication", resPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
				k("paper", resPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
				k("run", "run", resRunID, pb.Outcome_OUTCOME_CREATED),
				k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_CREATED),
				k("result", resPaper, "result:a", pb.Outcome_OUTCOME_CREATED),
				k("review-set", resPaper, "review-set:a", pb.Outcome_OUTCOME_CREATED),
			},
		},
		{
			name:    "success - a paper with no PMID loads by the DOI the manifest names",
			in:      in,
			archive: resZipEdited(t, resDOIPaper, withIdentifier(t, resDOIPaper, "10.5555/synthetic.0001", "doi")),
			paper:   resDOIPaper,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				publication("dana", v1.Identifier_Doi, "10.5555/synthetic.0001")(t, m)
				created(m, "dana")
			},
			want: []*pb.Ensured{
				k("publication", resDOIPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
				k("paper", resDOIPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
				k("run", "run", resRunID, pb.Outcome_OUTCOME_CREATED),
				k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_CREATED),
				k("result", resDOIPaper, "result:a", pb.Outcome_OUTCOME_CREATED),
				k("review-set", resDOIPaper, "review-set:a", pb.Outcome_OUTCOME_CREATED),
			},
		},
		{
			name: "success - a second load finds every record and creates none",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				heldOf(plan).expectFound(m)
			},
			want: []*pb.Ensured{
				k("publication", resPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
				k("paper", resPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
				k("run", "run", resRunID, pb.Outcome_OUTCOME_FOUND),
				k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_FOUND),
				k("result", resPaper, "result:a", pb.Outcome_OUTCOME_FOUND),
				k("review-set", resPaper, "review-set:a", pb.Outcome_OUTCOME_FOUND),
			},
		},
		{
			name: "success - a load cut short is completed",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				h := heldOf(plan)
				h.sets.Items = nil
				h.expectFound(m)
				m.EXPECT().CreateReviewSet(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.ReviewSetCreateRequest) bool {
					return req.GetPaperId() == actPaperID
				})).Return(&v1.ReviewSet{Id: "review-set:a"}, nil).Once()
			},
			want: []*pb.Ensured{
				k("publication", resPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
				k("paper", resPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
				k("run", "run", resRunID, pb.Outcome_OUTCOME_FOUND),
				k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_FOUND),
				k("result", resPaper, "result:a", pb.Outcome_OUTCOME_FOUND),
				k("review-set", resPaper, "review-set:a", pb.Outcome_OUTCOME_CREATED),
			},
		},
		{
			name: "success - a sealed run's records that differ are each reported, and nothing is written",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				h := heldOf(plan)
				h.run.Seal = &v1.Seal{}
				h.vocabularies.Items[0].Version = "other"
				h.result.Rows = append(h.result.Rows, &v1.ResultRow{Key: "other"})
				for _, set := range h.sets.Items {
					set.ReviewItems = append(set.ReviewItems, &v1.ReviewItem{Key: "other"})
				}
				h.expectFound(m)
			},
			want: []*pb.Ensured{
				k("publication", resPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
				k("paper", resPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
				k("run", "run", resRunID, pb.Outcome_OUTCOME_FOUND),
				k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_DIFFERS),
				k("result", resPaper, "result:a", pb.Outcome_OUTCOME_DIFFERS),
				k("review-set", resPaper, "review-set:a", pb.Outcome_OUTCOME_DIFFERS),
			},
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
				m.EXPECT().ListReviewSets(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.ReviewSetList{}, nil).Once()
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
				run := heldOf(plan).run
				run.Engine = &v1.RunEngine{}
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.RunList{Items: []*v1.Run{run}}, nil).Once()
			},
			wantErr: seed.ErrTypeConflict,
		},
		{
			name: "error - a run of the folder's name holds other papers",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				run := heldOf(plan).run
				run.Papers = nil
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.RunList{Items: []*v1.Run{run}}, nil).Once()
			},
			wantErr: seed.ErrTypeConflict,
		},
		{
			name: "error - a run of the folder's name names files the load does not",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				run := heldOf(plan).run
				run.Papers = withFile(run.GetPapers(), "file:a")
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.RunList{Items: []*v1.Run{run}}, nil).Once()
			},
			wantErr: seed.ErrTypeConflict,
		},
		{
			name: "error - a run of the folder's name holds other roles",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				run := heldOf(plan).run
				run.Roles = append(run.Roles, &v1.RunRole{Name: "other"})
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.RunList{Items: []*v1.Run{run}}, nil).Once()
			},
			wantErr: seed.ErrTypeConflict,
		},
		{
			name: "error - a run of the folder's name holds other frames",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				run := heldOf(plan).run
				run.Frames[0].Version = "other"
				m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.RunList{Items: []*v1.Run{run}}, nil).Once()
			},
			wantErr: seed.ErrTypeConflict,
		},
		// No create is expected: the differing record is seen before any write.
		{
			name: "error - a run not yet sealed holds a record that differs",
			in:   in,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				h := heldOf(plan)
				h.result.Rows[0].Cells = nil
				h.expectFound(m)
			},
			wantErr: seed.ErrTypeConflict,
		},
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
				if tt.wantErr == seed.ErrTypeConflict && !strings.Contains(err.Error(), plan.Run.GetName()) {
					t.Errorf("conflict %q does not name run %s", err, plan.Run.GetName())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			requireProtoEqual(t, &pb.Loaded{Items: tt.want, Warnings: resWarningsOf(cmp.Or(tt.paper, resPaper))}, got)
		})
	}
}

// heldPlan is a plan's records as the API holds them once it is loaded.
type heldPlan struct {
	run          *v1.Run
	vocabularies *v1.VocabularyList
	result       *v1.Result
	sets         *v1.ReviewSetList // its paper's, then the run-wide one
}

func heldOf(plan *comparanda.Plan) heldPlan {
	run, v, p := plan.Run, plan.Vocabularies[0], plan.Papers[0]
	set := func(id string, r *v1.ReviewSetCreateRequest) *v1.ReviewSet {
		return &v1.ReviewSet{Id: id, TopicId: actTopicID, RunId: resRunID, PaperId: r.GetPaperId(), ReviewItems: r.GetReviewItems()}
	}
	return heldPlan{
		run: throughJSON(&v1.Run{Id: resRunID, Name: run.GetName(), UserId: actUserID("dana"), Engine: run.GetEngine(),
			Roles: run.GetRoles(), Papers: run.GetPapers(), Pins: run.GetPins(), Frames: run.GetFrames()}),
		vocabularies: throughJSON(&v1.VocabularyList{Items: []*v1.Vocabulary{{Id: "vocabulary:a", TopicId: actTopicID, RunId: resRunID,
			Name: v.GetName(), Version: v.GetVersion(), Sha256: v.GetSha256(), Closed: v.GetClosed(), Authority: v.GetAuthority(),
			Entries: v.GetEntries(), Retired: v.GetRetired()}}}),
		result: throughJSON(&v1.Result{Id: "result:a", TopicId: actTopicID, RunId: resRunID, PaperId: p.Result.GetPaperId(),
			SchemaVersion: p.Result.GetSchemaVersion(), Evidence: p.Result.GetEvidence(), Rows: p.Result.GetRows()}),
		sets: throughJSON(&v1.ReviewSetList{Items: []*v1.ReviewSet{set("review-set:a", p.ReviewSet), set("review-set:run", plan.RunWide)}}),
	}
}

// throughJSON is m as the API stores and returns it, by its JSON.
func throughJSON[M proto.Message](m M) M {
	b, err := contract.Marshal(m)
	if err != nil {
		panic(err)
	}
	out := m.ProtoReflect().New().Interface().(M)
	if err := protojson.Unmarshal(b, out); err != nil {
		panic(err)
	}
	return out
}

// expectFound expects the reads of a load whose run the API holds as h.
func (h heldPlan) expectFound(m *seedv1.MockClient) {
	tok := actToken("dana")
	m.EXPECT().ListRuns(mock.Anything, tok, mock.Anything).Return(&v1.RunList{Items: []*v1.Run{{Id: "run:other", Name: h.run.GetName()}, h.run}}, nil).Once()
	h.expectRecords(m)
}

func (h heldPlan) expectRecords(m *seedv1.MockClient) {
	tok := actToken("dana")
	m.EXPECT().ListVocabularies(mock.Anything, tok, &v1.VocabularyListRequest{TopicId: actTopicID, RunId: resRunID, Name: h.vocabularies.GetItems()[0].GetName()}).Return(h.vocabularies, nil).Once()
	results := &v1.ResultList{}
	if h.result != nil {
		results.Items = []*v1.ResultSummary{{Id: h.result.GetId(), PaperId: h.result.GetPaperId(), Rows: uint32(len(h.result.GetRows()))}}
		m.EXPECT().GetResult(mock.Anything, tok, &v1.ResultGetRequest{TopicId: actTopicID, RunId: resRunID, ResultId: h.result.GetId()}).Return(h.result, nil).Once()
	}
	m.EXPECT().ListResults(mock.Anything, tok, mock.Anything).Return(results, nil).Once()
	m.EXPECT().ListReviewSets(mock.Anything, tok, &v1.ReviewSetListRequest{TopicId: actTopicID, RunId: resRunID, PaperId: actPaperID}).
		Return(&v1.ReviewSetList{Items: h.sets.GetItems()[:min(1, len(h.sets.GetItems()))]}, nil).Once()
}

// withFile is papers as a load naming files records them, each naming id.
func withFile(papers []*v1.RunPaper, id string) []*v1.RunPaper {
	out := make([]*v1.RunPaper, 0, len(papers))
	for _, p := range papers {
		p = proto.CloneOf(p)
		p.PublicationFileId = id
		out = append(out, p)
	}
	return out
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
// id and, but for the run itself, the run's id. Without a files archive the
// run names its papers with no publication file.
func TestActivities_EnsureComparandaRun_CreatesNameTheirTopicAndRun(t *testing.T) {
	b := resZip(t)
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
	m.EXPECT().ListPapers(mock.Anything, tok, mock.Anything).Return(&v1.PaperList{Items: []*v1.Paper{actPaperOf(actPaperID, actPubID)}}, nil).Once()
	m.EXPECT().ListRuns(mock.Anything, tok, mock.Anything).Return(&v1.RunList{}, nil).Once()
	m.EXPECT().CreateRun(mock.Anything, tok, mock.Anything).RunAndReturn(func(_ context.Context, _ string, r *v1.RunCreateRequest) (*v1.Run, error) {
		check("run", r.GetTopicId(), "", false)
		if len(r.GetPapers()) == 0 {
			got = append(got, "run: no papers")
		}
		for _, p := range r.GetPapers() {
			if p.GetPublicationFileId() != "" {
				got = append(got, "run: publicationFileId is "+p.GetPublicationFileId()+" without a files archive")
			}
		}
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
	}).Once()
	a := resActivities(t, m, resArchives{b})
	in := &pb.ComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID}
	if _, err := a.EnsureComparandaRun(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 {
		t.Fatalf("creates missing ids: %v", got)
	}
}

// TestActivities_EnsureComparandaRun_ConflictAboutNoCell holds a run whose
// sidecar has a conflict about no cell of its paper's result through its
// write.
func TestActivities_EnsureComparandaRun_ConflictAboutNoCell(t *testing.T) {
	b := resZipEdited(t, resPaper, func(name string, b []byte) []byte {
		if !strings.HasSuffix(name, "formal.json") {
			return b
		}
		var trace map[string]any
		if err := json.Unmarshal(b, &trace); err != nil {
			t.Fatal(err)
		}
		trace["conflicts"] = []any{map[string]any{
			"conflict_id": "c1", "kind": "b", "claim_id": []any{"no-such-row", "material"},
			"route_ids": []any{"route:a"}, "review_item_ids": []any{"atom:label"}, "mandatory_review_item_id": "conflict:c1",
		}}
		out, err := json.Marshal(trace)
		if err != nil {
			t.Fatal(err)
		}
		return out
	})
	m := seedv1.NewMockClient(t)
	actLogin(t, m, "dana", actToken("dana"))
	tok := actToken("dana")
	m.EXPECT().CreatePublication(mock.Anything, tok, mock.Anything).Return(&v1.Publication{Id: actPubID, Recorded: timestamppb.New(actNow.Add(-time.Hour))}, nil).Once()
	m.EXPECT().ListPapers(mock.Anything, tok, mock.Anything).Return(&v1.PaperList{Items: []*v1.Paper{actPaperOf(actPaperID, actPubID)}}, nil).Once()
	m.EXPECT().ListRuns(mock.Anything, tok, mock.Anything).Return(&v1.RunList{}, nil).Once()
	m.EXPECT().CreateRun(mock.Anything, tok, mock.Anything).Return(&v1.Run{Id: resRunID}, nil).Once()
	m.EXPECT().ListVocabularies(mock.Anything, tok, mock.Anything).Return(&v1.VocabularyList{}, nil).Once()
	m.EXPECT().CreateVocabulary(mock.Anything, tok, mock.Anything).Return(&v1.Vocabulary{Id: "vocabulary:a"}, nil).Once()
	held := map[string]bool{}
	m.EXPECT().ListResults(mock.Anything, tok, mock.Anything).Return(&v1.ResultList{}, nil).Once()
	m.EXPECT().CreateResult(mock.Anything, tok, mock.Anything).RunAndReturn(func(_ context.Context, _ string, r *v1.ResultCreateRequest) (*v1.Result, error) {
		for _, row := range r.GetRows() {
			held[row.GetKey()] = true
		}
		return &v1.Result{Id: "result:a"}, nil
	}).Once()
	m.EXPECT().ListReviewSets(mock.Anything, tok, mock.Anything).Return(&v1.ReviewSetList{}, nil).Once()
	m.EXPECT().CreateReviewSet(mock.Anything, tok, mock.MatchedBy(func(r *v1.ReviewSetCreateRequest) bool {
		for _, it := range r.GetReviewItems() {
			for _, c := range it.GetCovers() {
				if !held[c.GetRowKey()] {
					return false
				}
			}
		}
		return true
	})).Return(&v1.ReviewSet{Id: "review-set:a"}, nil).Once()
	a := resActivities(t, m, resArchives{b})
	in := &pb.ComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID}
	if _, err := a.EnsureComparandaRun(context.Background(), in); err != nil {
		t.Fatalf("a run holding a conflict about no cell: %v", err)
	}
}

// resFilesKey is the files archive's key, and resPDF the run's paper's PDF.
const resFilesKey = "release/files.zip"

var resPDF = []byte("%PDF-1.7 synthetic")

// keyedArchives serves an archive by its key.
type keyedArchives map[string][]byte

func (a keyedArchives) Get(_ context.Context, key string) ([]byte, error) {
	b, ok := a[key]
	if !ok {
		return nil, seed.ErrUnknownKey
	}
	return b, nil
}

// filesZip is a files archive holding each path's bytes.
func filesZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for p, b := range files {
		w, err := zw.Create(p)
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

func TestActivities_EnsureComparandaRun_Files(t *testing.T) {
	b := resZip(t)
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := comparanda.Read(mustSub(t, zr, resRun), actTopicID, map[string]string{resPaper: actPaperID})
	if err != nil {
		t.Fatal(err)
	}
	vocab := plan.Vocabularies[0].GetName()
	sum := sha256.Sum256(resPDF)
	digest := hex.EncodeToString(sum[:])
	tok := actToken("dana")
	in := &pb.ComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID, Files: resFilesKey}
	withPDF := filesZip(t, map[string][]byte{resRun + "/" + resPaper + ".pdf": resPDF})
	filed := withFile(plan.Run.GetPapers(), "file:a")
	k := func(kind, key, id string, o pb.Outcome) *pb.Ensured {
		return &pb.Ensured{Key: kind + "/" + resRun + "/" + key, Id: id, Outcome: o}
	}

	// paper expects the publication and paper found; run, the rest of a loaded
	// run found.
	paper := func(t *testing.T, m *seedv1.MockClient) {
		actLogin(t, m, "dana", tok)
		m.EXPECT().CreatePublication(mock.Anything, tok, mock.Anything).Return(&v1.Publication{Id: actPubID, Recorded: timestamppb.New(actNow.Add(-time.Hour))}, nil).Once()
		m.EXPECT().ListPapers(mock.Anything, tok, mock.Anything).Return(&v1.PaperList{Items: []*v1.Paper{actPaperOf(actPaperID, actPubID)}}, nil).Once()
	}
	run := func(m *seedv1.MockClient) {
		h := heldOf(plan)
		h.run.Papers = filed
		h.expectFound(m)
	}
	rest := []*pb.Ensured{
		k("run", "run", resRunID, pb.Outcome_OUTCOME_FOUND),
		k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_FOUND),
		k("result", resPaper, "result:a", pb.Outcome_OUTCOME_FOUND),
		k("review-set", resPaper, "review-set:a", pb.Outcome_OUTCOME_FOUND),
	}
	head := []*pb.Ensured{
		k("publication", resPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
		k("paper", resPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
	}

	tests := []struct {
		name    string
		files   []byte // the files archive; none at resFilesKey when nil
		setup   func(t *testing.T, m *seedv1.MockClient)
		want    []*pb.Ensured
		wantErr string
	}{
		{
			name:  "success - first load creates the version of record and uploads the PDF signed",
			files: withPDF,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				m.EXPECT().ListPublicationVersions(mock.Anything, tok, &v1.PublicationVersionListRequest{PublicationId: actPubID}).
					Return(&v1.PublicationVersionList{Items: []*v1.PublicationVersion{{Id: "version:preprint", Stage: v1.PublicationVersion_AcceptedManuscript}}}, nil).Once()
				m.EXPECT().CreatePublicationVersion(mock.Anything, tok, mock.MatchedBy(func(r *v1.PublicationVersionCreateRequest) bool {
					return r.GetPublicationId() == actPubID && r.GetStage() == v1.PublicationVersion_VersionOfRecord
				})).Return(&v1.PublicationVersion{Id: "version:a"}, nil).Once()
				m.EXPECT().ListPublicationFiles(mock.Anything, tok, &v1.PublicationFileListRequest{PublicationId: actPubID}).
					Return(&v1.PublicationFileList{Items: []*v1.PublicationFile{{Id: "file:other", PublicationVersionId: "version:a", Sha256: "00"}}}, nil).Once()
				m.EXPECT().CreatePublicationFile(mock.Anything, tok, mock.MatchedBy(func(r *v1.PublicationFileCreateRequest) bool {
					return r.GetPublicationVersionId() == "version:a" && r.GetName().GetValue() == resPaper+".pdf" &&
						bytes.Equal(r.GetBytes(), resPDF)
				})).Return(&v1.PublicationFile{Id: "file:a"}, nil).Once()
				run(m)
			},
			want: append(append(head,
				k("publication-version", resPaper, "version:a", pb.Outcome_OUTCOME_CREATED),
				k("publication-file", resPaper, "file:a", pb.Outcome_OUTCOME_CREATED)), rest...),
		},
		{
			name:  "success - a second load finds the version and its file and uploads nothing",
			files: withPDF,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				m.EXPECT().ListPublicationVersions(mock.Anything, tok, mock.Anything).
					Return(&v1.PublicationVersionList{Items: []*v1.PublicationVersion{{Id: "version:a", Stage: v1.PublicationVersion_VersionOfRecord}}}, nil).Once()
				m.EXPECT().ListPublicationFiles(mock.Anything, tok, mock.Anything).
					Return(&v1.PublicationFileList{Items: []*v1.PublicationFile{
						{Id: "file:a", PublicationVersionId: "version:a", Sha256: digest},
					}}, nil).Once()
				run(m)
			},
			want: append(append(head,
				k("publication-version", resPaper, "version:a", pb.Outcome_OUTCOME_FOUND),
				k("publication-file", resPaper, "file:a", pb.Outcome_OUTCOME_FOUND)), rest...),
		},
		{
			name:  "success - a new run names each paper's file",
			files: withPDF,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				m.EXPECT().ListPublicationVersions(mock.Anything, tok, mock.Anything).
					Return(&v1.PublicationVersionList{Items: []*v1.PublicationVersion{{Id: "version:a", Stage: v1.PublicationVersion_VersionOfRecord}}}, nil).Once()
				m.EXPECT().ListPublicationFiles(mock.Anything, tok, mock.Anything).
					Return(&v1.PublicationFileList{Items: []*v1.PublicationFile{{Id: "file:a", PublicationVersionId: "version:a", Sha256: digest}}}, nil).Once()
				m.EXPECT().ListRuns(mock.Anything, tok, mock.Anything).Return(&v1.RunList{}, nil).Once()
				m.EXPECT().CreateRun(mock.Anything, tok, mock.MatchedBy(func(r *v1.RunCreateRequest) bool {
					ps := r.GetPapers()
					return len(ps) == 1 && ps[0].GetPaperId() == actPaperID && ps[0].GetPublicationFileId() == "file:a"
				})).Return(&v1.Run{Id: resRunID}, nil).Once()
				heldOf(plan).expectRecords(m)
			},
			want: append(append(head,
				k("publication-version", resPaper, "version:a", pb.Outcome_OUTCOME_FOUND),
				k("publication-file", resPaper, "file:a", pb.Outcome_OUTCOME_FOUND)),
				k("run", "run", resRunID, pb.Outcome_OUTCOME_CREATED),
				k("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_FOUND),
				k("result", resPaper, "result:a", pb.Outcome_OUTCOME_FOUND),
				k("review-set", resPaper, "review-set:a", pb.Outcome_OUTCOME_FOUND)),
		},
		{
			name:  "error - a run of the folder's name recorded without the papers' files",
			files: withPDF,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				paper(t, m)
				m.EXPECT().ListPublicationVersions(mock.Anything, tok, mock.Anything).
					Return(&v1.PublicationVersionList{Items: []*v1.PublicationVersion{{Id: "version:a", Stage: v1.PublicationVersion_VersionOfRecord}}}, nil).Once()
				m.EXPECT().ListPublicationFiles(mock.Anything, tok, mock.Anything).
					Return(&v1.PublicationFileList{Items: []*v1.PublicationFile{{Id: "file:a", PublicationVersionId: "version:a", Sha256: digest}}}, nil).Once()
				m.EXPECT().ListRuns(mock.Anything, tok, mock.Anything).Return(&v1.RunList{Items: []*v1.Run{heldOf(plan).run}}, nil).Once()
			},
			wantErr: seed.ErrTypeConflict,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := seedv1.NewMockClient(t)
			if tt.setup != nil {
				tt.setup(t, m)
			}
			archives := keyedArchives{resKey: b}
			if tt.files != nil {
				archives[resFilesKey] = tt.files
			}
			a := resActivities(t, m, archives)
			got, err := a.EnsureComparandaRun(context.Background(), in)
			if tt.wantErr != "" {
				requireErrType(t, err, tt.wantErr)
				if tt.wantErr == seed.ErrTypeConflict && !strings.Contains(err.Error(), plan.Run.GetName()) {
					t.Errorf("conflict %q does not name run %s", err, plan.Run.GetName())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			requireProtoEqual(t, &pb.Loaded{Items: tt.want, Warnings: resWarnings}, got)
		})
	}
}

func TestActivities_SealComparandaRun(t *testing.T) {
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
	tok := actToken("dana")
	papers := []*pb.Ensured{{Key: "paper/" + resRun + "/" + resPaper, Id: actPaperID, Outcome: pb.Outcome_OUTCOME_FOUND}}
	in := func(runID string, papers []*pb.Ensured) *pb.SealComparandaRunInput {
		return &pb.SealComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID, RunId: runID, Papers: papers}
	}
	// runs expects the sign-in and the topic's runs, the load's sealed when sealed is.
	runs := func(t *testing.T, m *seedv1.MockClient, sealed bool) {
		actLogin(t, m, "dana", tok)
		run := heldOf(plan).run
		if sealed {
			run.Seal = &v1.Seal{}
		}
		m.EXPECT().ListRuns(mock.Anything, tok, &v1.RunListRequest{TopicId: actTopicID}).Return(&v1.RunList{Items: []*v1.Run{{Id: "run:other"}, run}}, nil).Once()
	}
	readBack := func(m *seedv1.MockClient, items ...*v1.ResultSummary) {
		m.EXPECT().ListResults(mock.Anything, tok, &v1.ResultListRequest{TopicId: actTopicID, RunId: resRunID}).Return(&v1.ResultList{Items: items}, nil).Once()
	}
	// held expects the read of the run-wide set the API holds.
	held := func(m *seedv1.MockClient, set *v1.ReviewSet) {
		m.EXPECT().ListReviewSets(mock.Anything, tok, &v1.ReviewSetListRequest{TopicId: actTopicID, RunId: resRunID}).
			Return(&v1.ReviewSetList{Items: []*v1.ReviewSet{heldOf(plan).sets.GetItems()[0], set}}, nil).Once()
	}
	result := &v1.ResultSummary{Id: "result:a", PaperId: actPaperID, Rows: rows}
	sealed := proto.CloneOf(plan.RunWide)
	sealed.RunId = resRunID
	runWide := mock.MatchedBy(func(r *v1.ReviewSetCreateRequest) bool { return proto.Equal(sealed, r) })
	setOf := func(o pb.Outcome) *pb.Ensured {
		return &pb.Ensured{Key: "review-set/" + resRun + "/run", Id: "review-set:run", Outcome: o}
	}

	tests := []struct {
		name    string
		in      *pb.SealComparandaRunInput
		setup   func(t *testing.T, m *seedv1.MockClient)
		want    *pb.Ensured
		wantErr string
	}{
		// No call is expected: each is refused before any.
		{name: "error - no run id", in: in("", papers), wantErr: seed.ErrTypeInvalid},
		{name: "error - a paper of the run without an id", in: in(resRunID, nil), wantErr: seed.ErrTypeInvalid},
		{
			name: "success - an unsealed run is read back, then sealed",
			in:   in(resRunID, papers),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				runs(t, m, false)
				readBack(m, result)
				m.EXPECT().CreateReviewSet(mock.Anything, tok, runWide).Return(&v1.ReviewSet{Id: "review-set:run"}, nil).Once()
			},
			want: setOf(pb.Outcome_OUTCOME_CREATED),
		},
		{
			name: "success - a sealed run's set is found, and nothing is written",
			in:   in(resRunID, papers),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				runs(t, m, true)
				held(m, heldOf(plan).sets.GetItems()[1])
			},
			want: setOf(pb.Outcome_OUTCOME_FOUND),
		},
		{
			name: "success - a sealed run's set that differs is reported, and nothing is written",
			in:   in(resRunID, papers),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				runs(t, m, true)
				set := heldOf(plan).sets.GetItems()[1]
				set.ReviewItems = append(set.ReviewItems, &v1.ReviewItem{Key: "other"})
				held(m, set)
			},
			want: setOf(pb.Outcome_OUTCOME_DIFFERS),
		},
		{
			name: "error - the topic holds no run of the id",
			in:   in("run:gone", papers),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				runs(t, m, false)
			},
			wantErr: seed.ErrTypeInvalid,
		},
		// No set is created: a run whose rows disagree is never sealed.
		{
			name: "error - the read-back holds other rows than the folder",
			in:   in(resRunID, papers),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				runs(t, m, false)
				readBack(m, &v1.ResultSummary{Id: "result:a", PaperId: actPaperID, Rows: rows + 1})
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - the read-back holds fewer results than the folder's papers",
			in:   in(resRunID, papers),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				runs(t, m, false)
				readBack(m)
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - the API refuses the seal",
			in:   in(resRunID, papers),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				runs(t, m, false)
				readBack(m, result)
				m.EXPECT().CreateReviewSet(mock.Anything, tok, runWide).
					Return(nil, &seed.APIError{RPC: "CreateReviewSet", Status: 422, Body: "seal_unverified"}).Once()
			},
			wantErr: seed.ErrTypeInvalid,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := seedv1.NewMockClient(t)
			if tt.setup != nil {
				tt.setup(t, m)
			}
			got, err := resActivities(t, m, resArchives{b}).SealComparandaRun(context.Background(), tt.in)
			if tt.wantErr != "" {
				requireErrType(t, err, tt.wantErr)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			requireProtoEqual(t, tt.want, got)
		})
	}
}

// countingArchives is keyedArchives that counts each key's reads.
type countingArchives struct {
	keyedArchives
	reads map[string]int
}

func (a *countingArchives) Get(ctx context.Context, key string) ([]byte, error) {
	a.reads[key]++
	return a.keyedArchives.Get(ctx, key)
}

// TestActivities_ArchivesReadOnce holds that a run's results and files
// archives stay held between activities, so each is read once.
func TestActivities_ArchivesReadOnce(t *testing.T) {
	const thirdKey = "release/third.zip"
	archives := &countingArchives{keyedArchives: keyedArchives{resKey: resZip(t), resFilesKey: filesZip(t, map[string][]byte{resRun + "/" + resPaper + ".pdf": resPDF}), thirdKey: resZip(t)}, reads: map[string]int{}}
	m := seedv1.NewMockClient(t)
	actLogin(t, m, "dana", actToken("dana"))
	// Ensure and Seal stop at their first call, once the archives are read.
	m.EXPECT().CreatePublication(mock.Anything, mock.Anything, mock.Anything).Return(nil, errAPIDown).Once()
	m.EXPECT().ListRuns(mock.Anything, mock.Anything, mock.Anything).Return(nil, errAPIDown).Once()
	a := resActivities(t, m, archives)
	ctx := context.Background()
	index := func(key string) {
		_, _ = a.IndexComparandaResults(ctx, &pb.IndexComparandaResultsInput{Key: key}) //nolint:errcheck // only the reads are counted; the files archive holds no run folder, so its index fails
	}
	run := &pb.ComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID, Files: resFilesKey}
	index(resKey)
	if err := a.CheckComparandaRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	_, _ = a.EnsureComparandaRun(ctx, run) //nolint:errcheck // only the reads are counted
	seal := &pb.SealComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID, RunId: resRunID,
		Papers: []*pb.Ensured{{Key: "paper/" + resRun + "/" + resPaper, Id: actPaperID}}}
	_, _ = a.SealComparandaRun(ctx, seal) //nolint:errcheck // only the reads are counted
	if archives.reads[resKey] != 1 || archives.reads[resFilesKey] != 1 {
		t.Errorf("reads = %v, want each key once", archives.reads)
	}
	// A third key evicts the least recently opened; the other stays held.
	index(thirdKey)
	index(resKey)
	index(resFilesKey)
	if archives.reads[thirdKey] != 1 || archives.reads[resKey] != 1 || archives.reads[resFilesKey] != 2 {
		t.Errorf("reads after a third key = %v, want the evicted key read again and the held ones not", archives.reads)
	}
}
