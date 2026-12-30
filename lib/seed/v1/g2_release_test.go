package seed_test

import (
	"context"
	"os"
	"path"
	"slices"
	"testing"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/stretchr/testify/mock"
	"google.golang.org/protobuf/proto"

	"github.com/metacensus/workers-app/datasets"
	pb "github.com/metacensus/workers-app/gen/seed/v1"
	seed "github.com/metacensus/workers-app/lib/seed/v1"
	seedv1 "github.com/metacensus/workers-app/mocks/seed/v1"
)

const (
	g2Folder = "G2FULL1-r1"
	g2Key    = "muon-g-2-hadronic-cross-section"
	g2Author = "ethan-anderson"
	g2Name   = "Muon g−2: the hadronic e+e− cross section"
)

// g2Archive is a release of one run folder holding only the synthetic run's
// manifest.json, with testdata/g2-topic.json at its root: it names no
// papers' files.
func g2Archive(t *testing.T) resArchives {
	t.Helper()
	topic, err := os.ReadFile("testdata/g2-topic.json")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"topic.json": topic}
	files[path.Join(g2Folder, "manifest.json")] = resFiles(t, resPaper, nil)[path.Join(resRun, "manifest.json")]
	return resArchives{filesZip(t, files)}
}

func g2Activities(t *testing.T, c seed.Client, archives seed.Archives) *seed.Activities {
	t.Helper()
	ids, err := seed.NewIdentities(actSecret)
	if err != nil {
		t.Fatal(err)
	}
	a, err := seed.NewActivities(seed.ActivitiesConfig{
		Datasets:      seed.NewDatasets(datasets.FS),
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

// TestG2Release_Topic holds a second run's release to its own topic: the
// release names its run folder and its topic, the topic's author is the user
// who authors the existing topic in v0.2.0, and two loads leave one topic.
func TestG2Release_Topic(t *testing.T) {
	const version = "v0.2.0"
	archives := g2Archive(t)

	t.Run("success - the release names its run folder and its topic", func(t *testing.T) {
		got, err := g2Activities(t, seedv1.NewMockClient(t), archives).
			IndexComparandaResults(context.Background(), &pb.IndexComparandaResultsInput{Key: resKey})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.GetRuns(), []string{g2Folder}) {
			t.Errorf("runs = %v, want [%s]", got.GetRuns(), g2Folder)
		}
		if got.GetTopic().GetKey() != g2Key || got.GetTopic().GetAuthor() != g2Author {
			t.Errorf("topic = %v, want key %s by %s", got.GetTopic(), g2Key, g2Author)
		}
	})

	t.Run("success - the topic's author is the user who authors the existing topic", func(t *testing.T) {
		d, err := seed.NewDatasets(datasets.FS).Get(version)
		if err != nil {
			t.Fatal(err)
		}
		if len(d.Topics) == 0 || d.Topics[0].Author != g2Author {
			t.Fatalf("the dataset's topics = %v, want the first authored by %s", d.Topics, g2Author)
		}
		if slices.ContainsFunc(d.Topics, func(tp seed.Topic) bool { return tp.Key == g2Key }) {
			t.Errorf("the dataset holds the release's key %s", g2Key)
		}
	})

	t.Run("success - two loads find one topic of that name", func(t *testing.T) {
		m := seedv1.NewMockClient(t)
		var store []*v1.TopicSigned                  // the fake API's topics
		actLogin(t, m, g2Author, actToken(g2Author)) // the second load reuses the session
		m.EXPECT().ListTopics(mock.Anything, actToken(g2Author), mock.Anything).
			RunAndReturn(func(context.Context, string, *v1.TopicListRequest) (*v1.TopicList, error) {
				return &v1.TopicList{Items: slices.Clone(store)}, nil
			}).Twice()
		m.EXPECT().CreateTopic(mock.Anything, actToken(g2Author), mock.MatchedBy(func(req *v1.TopicCreateRequest) bool {
			return req.GetContent().GetName() == g2Name &&
				actSigned(t, g2Author, req.GetContent(), req.GetInterpretation(), req.GetUserSignature())
		})).RunAndReturn(func(_ context.Context, _ string, req *v1.TopicCreateRequest) (*v1.TopicSigned, error) {
			created := &v1.TopicSigned{Id: "topic:g2", Content: proto.Clone(req.GetContent()).(*v1.Topic), UserSignature: &v1.Signature{KeyId: actIdentity(t, g2Author).KeyID}}
			store = append(store, created)
			return created, nil
		}).Once()

		a := g2Activities(t, m, archives)
		index, err := a.IndexComparandaResults(context.Background(), &pb.IndexComparandaResultsInput{Key: resKey})
		if err != nil {
			t.Fatal(err)
		}
		in := &pb.EnsureTopicInput{Dataset: version, Key: index.GetTopic().GetKey(), Release: resKey}
		first, err := a.EnsureTopic(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		second, err := a.EnsureTopic(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if first.GetOutcome() != pb.Outcome_OUTCOME_CREATED || second.GetOutcome() != pb.Outcome_OUTCOME_FOUND || first.GetId() != second.GetId() {
			t.Errorf("loads = %v then %v, want created then found, one id", first, second)
		}
		if len(store) != 1 || store[0].GetContent().GetName() != g2Name {
			t.Errorf("topics = %v, want one named %q", store, g2Name)
		}
	})
}
