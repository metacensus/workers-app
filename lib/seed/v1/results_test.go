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
	"slices"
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

// withIdentifier edits a run's manifest.json to name paper's identifier.
func withIdentifier(t *testing.T, paper, identifier, scheme string) func(name string, b []byte) []byte {
	return func(name string, b []byte) []byte {
		if name != "manifest.json" {
			return b
		}
		return editManifest(t, b, func(m map[string]any) {
			m["paper_records"] = map[string]any{paper: map[string]any{"identifiers": []any{map[string]string{"kind": scheme, "value": identifier}}}}
		})
	}
}

// editManifest applies edit to a manifest.json's decoded bytes.
func editManifest(t *testing.T, b []byte, edit func(map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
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
		{name: "error - a paper with no identifier in the manifest", in: in(nil), archive: resZipEdited(t, resPaper, func(name string, b []byte) []byte {
			if name != "manifest.json" {
				return b
			}
			return editManifest(t, b, func(m map[string]any) { delete(m, "paper_records") })
		}), wantErr: seed.ErrTypeInvalid},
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
			got, err := resActivities(t, seedv1.NewMockClient(t), archives).CheckComparandaRun(context.Background(), tt.in)
			if tt.wantErr != "" {
				requireErrType(t, err, tt.wantErr)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			requireProtoEqual(t, &pb.ComparandaRunIndex{Papers: []string{resPaper}, Extracted: []string{resPaper}}, got)
		})
	}
}

// resPlan is the plan of the run of archive b, its paper under actPaperID.
func resPlan(t *testing.T, b []byte) *comparanda.Plan {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := comparanda.Read(mustSub(t, zr, resRun), actTopicID, map[string]string{resPaper: actPaperID})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// resRunInput is the input naming resRun of resKey in dpyd, edited by edit
// when it is not nil.
func resRunInput(edit func(*pb.ComparandaRunInput)) *pb.ComparandaRunInput {
	out := &pb.ComparandaRunInput{Dataset: actDataset, Key: resKey, Run: resRun, Topic: "dpyd", TopicId: actTopicID}
	if edit != nil {
		edit(out)
	}
	return out
}

// resItem is an item of resRun's key.
func resItem(kind, key, id string, o pb.Outcome) *pb.Ensured {
	return &pb.Ensured{Key: kind + "/" + resRun + "/" + key, Id: id, Outcome: o}
}

// resPaperItem is the paper item of resPaper EnsureComparandaPaper finds.
var resPaperItem = resItem("paper", resPaper, actPaperID, pb.Outcome_OUTCOME_FOUND)

// expectPublication expects user's sign-in, the publication of the identifier
// and the topic's paper, each found.
func expectPublication(t *testing.T, m *seedv1.MockClient, user string, scheme v1.Identifier_Scheme, value string) {
	t.Helper()
	actLogin(t, m, user, actToken(user))
	m.EXPECT().CreatePublication(mock.Anything, actToken(user), mock.MatchedBy(func(req *v1.PublicationCreateRequest) bool {
		return req.GetIdentifier().GetScheme() == scheme && req.GetIdentifier().GetValue() == value
	})).Return(&v1.Publication{Id: actPubID, Recorded: timestamppb.New(actNow.Add(-time.Hour))}, nil).Once()
	m.EXPECT().ListPapers(mock.Anything, actToken(user), mock.Anything).Return(&v1.PaperList{Items: []*v1.Paper{actPaperOf(actPaperID, actPubID)}}, nil).Once()
}

func TestActivities_EnsureComparandaPaper(t *testing.T) {
	sum := sha256.Sum256(resPDF)
	digest := hex.EncodeToString(sum[:])
	tok := actToken("dana")
	withFiles := func(r *pb.ComparandaRunInput) { r.Files = resFilesKey }
	withPDF := filesZip(t, map[string][]byte{resRun + "/" + resPaper + ".pdf": resPDF})
	head := []*pb.Ensured{
		resItem("publication", resPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
		resPaperItem,
	}

	tests := []struct {
		name    string
		in      *pb.ComparandaRunInput
		paper   string // resPaper when empty
		archive []byte // resZip's when nil
		files   []byte // the files archive; none at resFilesKey when nil
		setup   func(t *testing.T, m *seedv1.MockClient)
		want    []*pb.Ensured
		wantErr string
	}{
		// No call is expected: the key is refused before any.
		{name: "error - a key of no paper of the run", in: resRunInput(nil), paper: "Other_2019_1", wantErr: seed.ErrTypeInvalid},
		{
			name: "success - the publication of the run's PMID and the topic's paper are found",
			in:   resRunInput(nil),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				expectPublication(t, m, "dana", v1.Identifier_Pmid, "12345678")
			},
			want: head,
		},
		{
			name:    "success - a release's own topic records as its author",
			in:      resRunInput(func(r *pb.ComparandaRunInput) { r.Topic = "synthetic-release" }),
			archive: resZipWithTopic(t, resTopic(t)),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				expectPublication(t, m, "omar", v1.Identifier_Pmid, "12345678")
			},
			want: head,
		},
		{
			name:    "success - a paper with no PMID loads by the DOI the manifest names",
			in:      resRunInput(nil),
			paper:   resDOIPaper,
			archive: resZipEdited(t, resDOIPaper, withIdentifier(t, resDOIPaper, "10.5555/synthetic.0001", "doi")),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				expectPublication(t, m, "dana", v1.Identifier_Doi, "10.5555/synthetic.0001")
			},
			want: []*pb.Ensured{
				resItem("publication", resDOIPaper, actPubID, pb.Outcome_OUTCOME_FOUND),
				resItem("paper", resDOIPaper, actPaperID, pb.Outcome_OUTCOME_FOUND),
			},
		},
		{
			name:  "success - first load creates the version of record and uploads the PDF signed",
			in:    resRunInput(withFiles),
			files: withPDF,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				expectPublication(t, m, "dana", v1.Identifier_Pmid, "12345678")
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
			},
			want: append(slices.Clone(head),
				resItem("publication-version", resPaper, "version:a", pb.Outcome_OUTCOME_CREATED),
				resItem("publication-file", resPaper, "file:a", pb.Outcome_OUTCOME_CREATED)),
		},
		{
			name:  "success - a second load finds the version and its file and uploads nothing",
			in:    resRunInput(withFiles),
			files: withPDF,
			setup: func(t *testing.T, m *seedv1.MockClient) {
				expectPublication(t, m, "dana", v1.Identifier_Pmid, "12345678")
				m.EXPECT().ListPublicationVersions(mock.Anything, tok, mock.Anything).
					Return(&v1.PublicationVersionList{Items: []*v1.PublicationVersion{{Id: "version:a", Stage: v1.PublicationVersion_VersionOfRecord}}}, nil).Once()
				m.EXPECT().ListPublicationFiles(mock.Anything, tok, mock.Anything).
					Return(&v1.PublicationFileList{Items: []*v1.PublicationFile{
						{Id: "file:a", PublicationVersionId: "version:a", Sha256: digest},
					}}, nil).Once()
			},
			want: append(slices.Clone(head),
				resItem("publication-version", resPaper, "version:a", pb.Outcome_OUTCOME_FOUND),
				resItem("publication-file", resPaper, "file:a", pb.Outcome_OUTCOME_FOUND)),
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
			archives := keyedArchives{resKey: archive}
			if tt.files != nil {
				archives[resFilesKey] = tt.files
			}
			got, err := resActivities(t, m, archives).EnsureComparandaPaper(context.Background(), &pb.ComparandaPaperInput{Run: tt.in, Paper: cmp.Or(tt.paper, resPaper)})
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

func TestActivities_EnsureComparandaRun(t *testing.T) {
	plan := resPlan(t, resZip(t))
	vocab := plan.Vocabularies[0].GetName()
	tok := actToken("dana")
	fileItem := resItem("publication-file", resPaper, "file:a", pb.Outcome_OUTCOME_FOUND)
	withFiles := func(r *pb.ComparandaRunInput) { r.Files = resFilesKey }
	// runs expects the sign-in and the topic's runs, the load's when held is
	// not nil.
	runs := func(t *testing.T, m *seedv1.MockClient, held *v1.Run) {
		actLogin(t, m, "dana", tok)
		list := &v1.RunList{}
		if held != nil {
			list.Items = []*v1.Run{{Id: "run:other", Name: held.GetName()}, held}
		}
		m.EXPECT().ListRuns(mock.Anything, tok, &v1.RunListRequest{TopicId: actTopicID}).Return(list, nil).Once()
	}
	// vocabularies expects the run's vocabulary read, held when held is not
	// nil, and created when it is.
	vocabularies := func(m *seedv1.MockClient, held *v1.VocabularyList) {
		req := &v1.VocabularyListRequest{TopicId: actTopicID, RunId: resRunID, Name: vocab}
		if held != nil {
			m.EXPECT().ListVocabularies(mock.Anything, tok, req).Return(held, nil).Once()
			return
		}
		m.EXPECT().ListVocabularies(mock.Anything, tok, req).Return(&v1.VocabularyList{}, nil).Once()
		m.EXPECT().CreateVocabulary(mock.Anything, tok, mock.MatchedBy(func(req *v1.VocabularyCreateRequest) bool {
			return req.GetTopicId() == actTopicID && req.GetRunId() == resRunID
		})).Return(&v1.Vocabulary{Id: "vocabulary:a"}, nil).Once()
	}
	// conflict expects a held run edited by edit.
	conflict := func(edit func(*v1.Run)) func(t *testing.T, m *seedv1.MockClient) {
		return func(t *testing.T, m *seedv1.MockClient) {
			run := heldOf(plan).run
			edit(run)
			runs(t, m, run)
		}
	}
	created := []*pb.Ensured{
		resItem("run", "run", resRunID, pb.Outcome_OUTCOME_CREATED),
		resItem("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_CREATED),
	}
	found := []*pb.Ensured{
		resItem("run", "run", resRunID, pb.Outcome_OUTCOME_FOUND),
		resItem("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_FOUND),
	}

	tests := []struct {
		name    string
		in      *pb.ComparandaRunInput
		papers  []*pb.Ensured // resPaperItem when nil
		setup   func(t *testing.T, m *seedv1.MockClient)
		want    []*pb.Ensured
		wantErr string
	}{
		// No call is expected: each is refused before any.
		{name: "error - a paper of the run without an id", in: resRunInput(nil), papers: []*pb.Ensured{}, wantErr: seed.ErrTypeInvalid},
		{name: "error - a load naming files without the paper's file id", in: resRunInput(withFiles), wantErr: seed.ErrTypeInvalid},
		{
			name: "success - the input's name records a new run beside the folder's",
			in:   resRunInput(func(r *pb.ComparandaRunInput) { r.Name = "reload-2" }),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				runs(t, m, &v1.Run{Id: "run:folder", Name: plan.Run.GetName(), UserId: actUserID("dana"), Engine: plan.Run.GetEngine(), Pins: plan.Run.GetPins()})
				m.EXPECT().CreateRun(mock.Anything, tok, mock.MatchedBy(func(req *v1.RunCreateRequest) bool {
					return req.GetName() == "reload-2"
				})).Return(&v1.Run{Id: resRunID}, nil).Once()
				vocabularies(m, nil)
			},
			want: created,
		},
		{
			name: "success - first load creates the run naming each paper, then its vocabulary",
			in:   resRunInput(nil),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				runs(t, m, nil)
				m.EXPECT().CreateRun(mock.Anything, tok, mock.MatchedBy(func(req *v1.RunCreateRequest) bool {
					ps := req.GetPapers()
					return req.GetTopicId() == actTopicID && len(ps) == 1 && ps[0].GetPaperId() == actPaperID && ps[0].GetPublicationFileId() == ""
				})).Return(&v1.Run{Id: resRunID}, nil).Once()
				vocabularies(m, nil)
			},
			want: created,
		},
		{
			name:   "success - a new run names each paper's file",
			in:     resRunInput(withFiles),
			papers: []*pb.Ensured{resPaperItem, fileItem},
			setup: func(t *testing.T, m *seedv1.MockClient) {
				runs(t, m, nil)
				m.EXPECT().CreateRun(mock.Anything, tok, mock.MatchedBy(func(r *v1.RunCreateRequest) bool {
					ps := r.GetPapers()
					return len(ps) == 1 && ps[0].GetPaperId() == actPaperID && ps[0].GetPublicationFileId() == "file:a"
				})).Return(&v1.Run{Id: resRunID}, nil).Once()
				vocabularies(m, heldOf(plan).vocabularies)
			},
			want: []*pb.Ensured{
				resItem("run", "run", resRunID, pb.Outcome_OUTCOME_CREATED),
				resItem("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_FOUND),
			},
		},
		{
			name: "success - a second load finds the run and its vocabulary and creates neither",
			in:   resRunInput(nil),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				h := heldOf(plan)
				runs(t, m, h.run)
				vocabularies(m, h.vocabularies)
			},
			want: found,
		},
		{
			name:   "success - a second load naming files finds the run of each paper's file",
			in:     resRunInput(withFiles),
			papers: []*pb.Ensured{resPaperItem, fileItem},
			setup: func(t *testing.T, m *seedv1.MockClient) {
				h := heldOf(plan)
				h.run.Papers = withFile(h.run.GetPapers(), "file:a")
				runs(t, m, h.run)
				vocabularies(m, h.vocabularies)
			},
			want: found,
		},
		{
			name: "success - a sealed run's vocabulary that differs is reported, and nothing is written",
			in:   resRunInput(nil),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				h := heldOf(plan)
				h.run.Seal = &v1.Seal{}
				h.vocabularies.Items[0].Version = "other"
				runs(t, m, h.run)
				vocabularies(m, h.vocabularies)
			},
			want: []*pb.Ensured{
				resItem("run", "run", resRunID, pb.Outcome_OUTCOME_FOUND),
				resItem("vocabulary", vocab, "vocabulary:a", pb.Outcome_OUTCOME_DIFFERS),
			},
		},
		// No create is expected: the differing vocabulary is seen before any write.
		{
			name: "error - a run not yet sealed holds a vocabulary that differs",
			in:   resRunInput(nil),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				h := heldOf(plan)
				h.vocabularies.Items[0].Version = "other"
				runs(t, m, h.run)
				vocabularies(m, h.vocabularies)
			},
			wantErr: seed.ErrTypeConflict,
		},
		{name: "error - a run of the folder's name holds another engine", in: resRunInput(nil), setup: conflict(func(r *v1.Run) { r.Engine = &v1.RunEngine{} }), wantErr: seed.ErrTypeConflict},
		{name: "error - a run of the folder's name holds other papers", in: resRunInput(nil), setup: conflict(func(r *v1.Run) { r.Papers = nil }), wantErr: seed.ErrTypeConflict},
		{name: "error - a run of the folder's name names files the load does not", in: resRunInput(nil), setup: conflict(func(r *v1.Run) { r.Papers = withFile(r.GetPapers(), "file:a") }), wantErr: seed.ErrTypeConflict},
		{
			name: "error - a run of the folder's name recorded without the papers' files", in: resRunInput(withFiles), papers: []*pb.Ensured{resPaperItem, fileItem},
			setup: conflict(func(*v1.Run) {}), wantErr: seed.ErrTypeConflict,
		},
		{name: "error - a run of the folder's name holds other roles", in: resRunInput(nil), setup: conflict(func(r *v1.Run) { r.Roles = append(r.Roles, &v1.RunRole{Name: "other"}) }), wantErr: seed.ErrTypeConflict},
		{name: "error - a run of the folder's name holds other frames", in: resRunInput(nil), setup: conflict(func(r *v1.Run) { r.Frames[0].Version = "other" }), wantErr: seed.ErrTypeConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := seedv1.NewMockClient(t)
			if tt.setup != nil {
				tt.setup(t, m)
			}
			papers := tt.papers
			if papers == nil {
				papers = []*pb.Ensured{resPaperItem}
			}
			got, err := resActivities(t, m, resArchives{resZip(t)}).EnsureComparandaRun(context.Background(), &pb.ComparandaRunPapersInput{Run: tt.in, Papers: papers})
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
			requireProtoEqual(t, &pb.Loaded{Items: tt.want}, got)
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

// expectPaper expects the reads of a paper's records in the run the API holds
// as h, as user: the run found by its id, then the paper's result, read
// whole when h holds one, and its review set.
func (h heldPlan) expectPaper(m *seedv1.MockClient, user string) {
	tok := actToken(user)
	m.EXPECT().ListRuns(mock.Anything, tok, &v1.RunListRequest{TopicId: actTopicID}).Return(&v1.RunList{Items: []*v1.Run{{Id: "run:other", Name: h.run.GetName()}, h.run}}, nil).Once()
	results := &v1.ResultList{}
	if h.result != nil {
		results.Items = []*v1.ResultSummary{{Id: h.result.GetId(), PaperId: h.result.GetPaperId(), Rows: uint32(len(h.result.GetRows()))}}
		m.EXPECT().GetResult(mock.Anything, tok, &v1.ResultGetRequest{TopicId: actTopicID, RunId: resRunID, ResultId: h.result.GetId()}).Return(h.result, nil).Once()
	}
	m.EXPECT().ListResults(mock.Anything, tok, &v1.ResultListRequest{TopicId: actTopicID, RunId: resRunID, PaperId: actPaperID}).Return(results, nil).Once()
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

// resRecordsInput is the input recording resPaper's records in resRunID.
func resRecordsInput(edit func(*pb.ComparandaPaperRecordsInput)) *pb.ComparandaPaperRecordsInput {
	out := &pb.ComparandaPaperRecordsInput{Run: resRunInput(nil), Paper: resPaper, PaperId: actPaperID, RunId: resRunID}
	if edit != nil {
		edit(out)
	}
	return out
}

func TestActivities_EnsureComparandaPaperRecords(t *testing.T) {
	plan := resPlan(t, resZip(t))
	tok := actToken("dana")
	// empty expects user's sign-in, then the reads of a run holding none of
	// the paper's records.
	empty := func(t *testing.T, m *seedv1.MockClient, user string) {
		actLogin(t, m, user, actToken(user))
		h := heldOf(plan)
		h.result, h.sets = nil, &v1.ReviewSetList{}
		h.expectPaper(m, user)
	}
	// creates expects user's result, then its review set, created.
	creates := func(m *seedv1.MockClient, user string) {
		m.EXPECT().CreateResult(mock.Anything, actToken(user), mock.MatchedBy(func(req *v1.ResultCreateRequest) bool {
			return req.GetTopicId() == actTopicID && req.GetRunId() == resRunID && req.GetPaperId() == actPaperID
		})).Return(&v1.Result{Id: "result:a"}, nil).Once()
		m.EXPECT().CreateReviewSet(mock.Anything, actToken(user), mock.MatchedBy(func(req *v1.ReviewSetCreateRequest) bool {
			return req.GetTopicId() == actTopicID && req.GetRunId() == resRunID && req.GetPaperId() == actPaperID
		})).Return(&v1.ReviewSet{Id: "review-set:a"}, nil).Once()
	}
	// held expects the sign-in, then the reads of a run holding h.
	held := func(t *testing.T, m *seedv1.MockClient, h heldPlan) {
		actLogin(t, m, "dana", tok)
		h.expectPaper(m, "dana")
	}
	records := func(result, set pb.Outcome) []*pb.Ensured {
		return []*pb.Ensured{
			resItem("result", resPaper, "result:a", result),
			resItem("review-set", resPaper, "review-set:a", set),
		}
	}

	tests := []struct {
		name    string
		in      *pb.ComparandaPaperRecordsInput
		archive []byte // resZip's when nil
		setup   func(t *testing.T, m *seedv1.MockClient)
		want    []*pb.Ensured
		wantErr string
	}{
		// No call is expected: each is refused before any.
		{name: "error - no run id", in: resRecordsInput(func(r *pb.ComparandaPaperRecordsInput) { r.RunId = "" }), wantErr: seed.ErrTypeInvalid},
		{name: "error - no paper id", in: resRecordsInput(func(r *pb.ComparandaPaperRecordsInput) { r.PaperId = "" }), wantErr: seed.ErrTypeInvalid},
		{name: "error - a key the run did not extract", in: resRecordsInput(func(r *pb.ComparandaPaperRecordsInput) { r.Paper = "Other_2019_1" }), wantErr: seed.ErrTypeInvalid},
		{
			name: "success - first load creates the result, then the review set",
			in:   resRecordsInput(nil),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				empty(t, m, "dana")
				creates(m, "dana")
			},
			want: records(pb.Outcome_OUTCOME_CREATED, pb.Outcome_OUTCOME_CREATED),
		},
		{
			name:    "success - a release's own topic records as its author",
			in:      resRecordsInput(func(r *pb.ComparandaPaperRecordsInput) { r.Run.Topic = "synthetic-release" }),
			archive: resZipWithTopic(t, resTopic(t)),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				empty(t, m, "omar")
				creates(m, "omar")
			},
			want: records(pb.Outcome_OUTCOME_CREATED, pb.Outcome_OUTCOME_CREATED),
		},
		{
			name:  "success - a second load finds both records and creates neither",
			in:    resRecordsInput(nil),
			setup: func(t *testing.T, m *seedv1.MockClient) { held(t, m, heldOf(plan)) },
			want:  records(pb.Outcome_OUTCOME_FOUND, pb.Outcome_OUTCOME_FOUND),
		},
		{
			name: "success - a load cut short is completed",
			in:   resRecordsInput(nil),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				h := heldOf(plan)
				h.sets.Items = nil
				held(t, m, h)
				m.EXPECT().CreateReviewSet(mock.Anything, tok, mock.MatchedBy(func(req *v1.ReviewSetCreateRequest) bool {
					return req.GetPaperId() == actPaperID
				})).Return(&v1.ReviewSet{Id: "review-set:a"}, nil).Once()
			},
			want: records(pb.Outcome_OUTCOME_FOUND, pb.Outcome_OUTCOME_CREATED),
		},
		{
			name: "success - a sealed run's records that differ are each reported, and nothing is written",
			in:   resRecordsInput(nil),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				h := heldOf(plan)
				h.run.Seal = &v1.Seal{}
				h.result.Rows = append(h.result.Rows, &v1.ResultRow{Key: "other"})
				h.sets.Items[0].ReviewItems = append(h.sets.Items[0].ReviewItems, &v1.ReviewItem{Key: "other"})
				held(t, m, h)
			},
			want: records(pb.Outcome_OUTCOME_DIFFERS, pb.Outcome_OUTCOME_DIFFERS),
		},
		// No create is expected: the differing record is seen before any write.
		{
			name: "error - a run not yet sealed holds a record that differs",
			in:   resRecordsInput(nil),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				h := heldOf(plan)
				h.result.Rows[0].Cells = nil
				held(t, m, h)
			},
			wantErr: seed.ErrTypeConflict,
		},
		{
			name: "error - a result over the API's cap is refused as invalid",
			in:   resRecordsInput(nil),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				empty(t, m, "dana")
				m.EXPECT().CreateResult(mock.Anything, tok, mock.Anything).
					Return(nil, &seed.APIError{RPC: "CreateResult", Status: 413, Body: "too large"}).Once()
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - the topic holds no run of the id",
			in:   resRecordsInput(func(r *pb.ComparandaPaperRecordsInput) { r.RunId = "run:gone" }),
			setup: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "dana", tok)
				m.EXPECT().ListRuns(mock.Anything, tok, &v1.RunListRequest{TopicId: actTopicID}).Return(&v1.RunList{Items: []*v1.Run{heldOf(plan).run}}, nil).Once()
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
			archive := tt.archive
			if archive == nil {
				archive = resZip(t)
			}
			got, err := resActivities(t, m, resArchives{archive}).EnsureComparandaPaperRecords(context.Background(), tt.in)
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

// TestActivities_ComparandaRunWarnings holds that the run's warnings and its
// papers' records' warnings are the plan's, each reported once.
func TestActivities_ComparandaRunWarnings(t *testing.T) {
	b := resZip(t)
	plan := resPlan(t, b)
	h := heldOf(plan)
	m := seedv1.NewMockClient(t)
	actLogin(t, m, "dana", actToken("dana"))
	m.EXPECT().ListRuns(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.RunList{Items: []*v1.Run{h.run}}, nil).Once()
	m.EXPECT().ListVocabularies(mock.Anything, actToken("dana"), mock.Anything).Return(h.vocabularies, nil).Once()
	h.expectPaper(m, "dana")
	a := resActivities(t, m, resArchives{b})
	run, err := a.EnsureComparandaRun(context.Background(), &pb.ComparandaRunPapersInput{Run: resRunInput(nil), Papers: []*pb.Ensured{resPaperItem}})
	if err != nil {
		t.Fatal(err)
	}
	records, err := a.EnsureComparandaPaperRecords(context.Background(), resRecordsInput(nil))
	if err != nil {
		t.Fatal(err)
	}
	var want []*pb.Warning
	for _, w := range plan.Warnings {
		key := resRun
		if w.Paper != "" {
			key += "/" + w.Paper
		}
		want = append(want, &pb.Warning{Key: key, What: w.What, Count: uint32(w.Count)})
	}
	got := slices.Concat(run.GetWarnings(), records.GetWarnings())
	sortWarnings := func(ws []*pb.Warning) {
		slices.SortFunc(ws, func(a, b *pb.Warning) int {
			return cmp.Or(cmp.Compare(a.GetKey(), b.GetKey()), cmp.Compare(a.GetWhat(), b.GetWhat()))
		})
	}
	sortWarnings(want)
	sortWarnings(got)
	requireProtoEqual(t, &pb.Loaded{Warnings: want}, &pb.Loaded{Warnings: got})
}

// TestActivities_ComparandaCreatesNameTheirTopicAndRun holds every create a
// run's load sends to what the contract's validation needs: the topic's id
// and, but for the run itself, the run's id. Without a files archive the run
// names its papers with no publication file.
func TestActivities_ComparandaCreatesNameTheirTopicAndRun(t *testing.T) {
	b := resZip(t)
	plan := resPlan(t, b)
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
	h := heldOf(plan)
	h.result, h.sets = nil, &v1.ReviewSetList{}
	h.expectPaper(m, "dana")
	m.EXPECT().CreateResult(mock.Anything, tok, mock.Anything).RunAndReturn(func(_ context.Context, _ string, r *v1.ResultCreateRequest) (*v1.Result, error) {
		check("result", r.GetTopicId(), r.GetRunId(), true)
		return &v1.Result{Id: "result:a"}, nil
	}).Once()
	m.EXPECT().CreateReviewSet(mock.Anything, tok, mock.Anything).RunAndReturn(func(_ context.Context, _ string, r *v1.ReviewSetCreateRequest) (*v1.ReviewSet, error) {
		check("review set", r.GetTopicId(), r.GetRunId(), true)
		return &v1.ReviewSet{Id: "review-set:a"}, nil
	}).Once()
	a := resActivities(t, m, resArchives{b})
	if _, err := a.EnsureComparandaRun(context.Background(), &pb.ComparandaRunPapersInput{Run: resRunInput(nil), Papers: []*pb.Ensured{resPaperItem}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.EnsureComparandaPaperRecords(context.Background(), resRecordsInput(nil)); err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 {
		t.Fatalf("creates missing ids: %v", got)
	}
}

// TestActivities_EnsureComparandaPaperRecords_ConflictAboutNoCell holds a
// run whose sidecar has a conflict about no cell of its paper's result
// through its paper's write.
func TestActivities_EnsureComparandaPaperRecords_ConflictAboutNoCell(t *testing.T) {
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
	h := heldOf(resPlan(t, b))
	h.result, h.sets = nil, &v1.ReviewSetList{}
	h.expectPaper(m, "dana")
	held := map[string]bool{}
	m.EXPECT().CreateResult(mock.Anything, tok, mock.Anything).RunAndReturn(func(_ context.Context, _ string, r *v1.ResultCreateRequest) (*v1.Result, error) {
		for _, row := range r.GetRows() {
			held[row.GetKey()] = true
		}
		return &v1.Result{Id: "result:a"}, nil
	}).Once()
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
	if _, err := a.EnsureComparandaPaperRecords(context.Background(), resRecordsInput(nil)); err != nil {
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

func TestActivities_SealComparandaRun(t *testing.T) {
	b := resZip(t)
	plan := resPlan(t, b)
	rows := uint32(len(plan.Papers[0].Result.GetRows()))
	tok := actToken("dana")
	papers := []*pb.Ensured{resPaperItem}
	in := func(runID string, papers []*pb.Ensured) *pb.SealComparandaRunInput {
		return &pb.SealComparandaRunInput{Run: resRunInput(nil), RunId: runID, Papers: papers}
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
	// Each activity but the check stops at its first call, once the archives
	// are read.
	m.EXPECT().CreatePublication(mock.Anything, mock.Anything, mock.Anything).Return(nil, errAPIDown).Once()
	m.EXPECT().ListRuns(mock.Anything, mock.Anything, mock.Anything).Return(nil, errAPIDown).Times(3)
	a := resActivities(t, m, archives)
	ctx := context.Background()
	index := func(key string) {
		_, _ = a.IndexComparandaResults(ctx, &pb.IndexComparandaResultsInput{Key: key}) //nolint:errcheck // only the reads are counted; the files archive holds no run folder, so its index fails
	}
	run := resRunInput(func(r *pb.ComparandaRunInput) { r.Files = resFilesKey })
	papers := []*pb.Ensured{resPaperItem, resItem("publication-file", resPaper, "file:a", pb.Outcome_OUTCOME_FOUND)}
	index(resKey)
	if _, err := a.CheckComparandaRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	_, _ = a.EnsureComparandaPaper(ctx, &pb.ComparandaPaperInput{Run: run, Paper: resPaper})                                                     //nolint:errcheck // only the reads are counted
	_, _ = a.EnsureComparandaRun(ctx, &pb.ComparandaRunPapersInput{Run: run, Papers: papers})                                                    //nolint:errcheck // only the reads are counted
	_, _ = a.EnsureComparandaPaperRecords(ctx, &pb.ComparandaPaperRecordsInput{Run: run, Paper: resPaper, PaperId: actPaperID, RunId: resRunID}) //nolint:errcheck // only the reads are counted
	_, _ = a.SealComparandaRun(ctx, &pb.SealComparandaRunInput{Run: run, RunId: resRunID, Papers: papers})                                       //nolint:errcheck // only the reads are counted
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
