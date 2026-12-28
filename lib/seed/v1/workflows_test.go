package seed_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
	seed "github.com/metacensus/workers-app/lib/seed/v1"
	mocks "github.com/metacensus/workers-app/mocks/seed/v1"
)

const (
	testDataset = "v0.1.0"

	// The server ids the mocked activities mint.
	danaID    = "user:dana"
	omarID    = "user:omar"
	topicID   = "topic:dpyd"
	pubID     = "publication:pub-a"
	paperID   = "paper:pub-a-in-dpyd"
	propID    = "prop:genotype-first"
	otherProp = "prop:other"
	// releaseTopicID is the id of the topic a release defines.
	releaseTopicID = "topic:synthetic-release"
)

// ensured is a mocked activity's result for kind and key, whose id is empty
// where the record has none.
func ensured(kind, key, id string, outcome pb.Outcome) *pb.Ensured {
	return &pb.Ensured{Key: kind + "/" + key, Id: id, Outcome: outcome}
}

func loaded(items ...*pb.Ensured) *pb.Loaded { return &pb.Loaded{Items: items} }

// failure is the non-retryable error an activity fails with.
func failure(errType string) error {
	return temporal.NewNonRetryableApplicationError("boom", errType, nil)
}

func ensureInput(key string) any {
	return mock.MatchedBy(func(r *pb.EnsureInput) bool {
		return r.GetDataset() == testDataset && r.GetKey() == key
	})
}

func topicInput(key, release string) any {
	return mock.MatchedBy(func(r *pb.EnsureTopicInput) bool {
		return r.GetDataset() == testDataset && r.GetKey() == key && r.GetRelease() == release
	})
}

func paperInput(key, topicID, publicationID string) any {
	return mock.MatchedBy(func(r *pb.EnsurePaperInput) bool {
		return r.GetDataset() == testDataset && r.GetKey() == key &&
			r.GetTopicId() == topicID && r.GetPublicationId() == publicationID
	})
}

func propInput(key, topicID string) any {
	return mock.MatchedBy(func(r *pb.EnsurePropInput) bool {
		return r.GetDataset() == testDataset && r.GetKey() == key && r.GetTopicId() == topicID
	})
}

func publicationInput(key, asUser string) any {
	return mock.MatchedBy(func(r *pb.EnsurePublicationInput) bool {
		return r.GetDataset() == testDataset && r.GetKey() == key && r.GetAsUser() == asUser
	})
}

func voteInput(key, topicID, propID string) any {
	return mock.MatchedBy(func(r *pb.SetVoteInput) bool {
		return r.GetDataset() == testDataset && r.GetKey() == key &&
			r.GetTopicId() == topicID && r.GetPropId() == propID
	})
}

// datasetIndex is what the mocked IndexDataset returns for the small dataset
// the tests load: two users, a topic, a publication and its paper, a prop and
// its vote.
func datasetIndex() *pb.DatasetIndex {
	return &pb.DatasetIndex{
		Users:        []string{"dana", "omar"},
		Topics:       []string{"dpyd"},
		Publications: []*pb.PublicationEntry{{Key: "pub-a", AsUser: "dana"}},
		Papers:       []*pb.PaperEntry{{Key: "pub-a-in-dpyd", Topic: "dpyd", Publication: "pub-a"}},
		Props:        []*pb.PropEntry{{Key: "genotype-first", Topic: "dpyd"}},
		Votes:        []*pb.VoteEntry{{Key: "omar-on-genotype-first", Topic: "dpyd", Prop: "genotype-first"}},
	}
}

// expectUsersAndTopics sets the expectations of the first two children, the
// path every load that gets past them shares.
func expectUsersAndTopics(m *mocks.MockSeedActivities, outcome pb.Outcome) {
	m.EXPECT().IndexDataset(mock.Anything, &pb.IndexDatasetInput{Dataset: testDataset}).Return(datasetIndex(), nil).Once()
	m.EXPECT().EnsureUser(mock.Anything, ensureInput("dana")).Return(ensured("user", "dana", danaID, outcome), nil).Once()
	m.EXPECT().EnsureUser(mock.Anything, ensureInput("omar")).Return(ensured("user", "omar", omarID, outcome), nil).Once()
	m.EXPECT().EnsureTopic(mock.Anything, topicInput("dpyd", "")).Return(ensured("topic", "dpyd", topicID, outcome), nil).Once()
}

func expectPublicationsAndPapers(m *mocks.MockSeedActivities, outcome pb.Outcome) {
	m.EXPECT().EnsurePublication(mock.Anything, publicationInput("pub-a", "dana")).Return(ensured("publication", "pub-a", pubID, outcome), nil).Once()
	m.EXPECT().EnsurePaper(mock.Anything, paperInput("pub-a-in-dpyd", topicID, pubID)).Return(ensured("paper", "pub-a-in-dpyd", paperID, outcome), nil).Once()
}

func expectPropsAndVotes(m *mocks.MockSeedActivities, outcome pb.Outcome) {
	m.EXPECT().EnsureProp(mock.Anything, propInput("genotype-first", topicID)).Return(ensured("prop", "genotype-first", propID, outcome), nil).Once()
	m.EXPECT().SetVote(mock.Anything, voteInput("omar-on-genotype-first", topicID, propID)).Return(ensured("vote", "omar-on-genotype-first", "", outcome), nil).Once()
}

// loadedDataset is what a load onto an environment in state outcome returns.
func loadedDataset(outcome pb.Outcome) *pb.LoadDatasetOutput {
	return &pb.LoadDatasetOutput{
		Users: loaded(
			ensured("user", "dana", danaID, outcome),
			ensured("user", "omar", omarID, outcome),
		),
		Topics: loaded(ensured("topic", "dpyd", topicID, outcome)),
		Papers: loaded(
			ensured("publication", "pub-a", pubID, outcome),
			ensured("paper", "pub-a-in-dpyd", paperID, outcome),
		),
		Props: loaded(
			ensured("prop", "genotype-first", propID, outcome),
			ensured("vote", "omar-on-genotype-first", "", outcome),
		),
		Excluded: loaded(),
	}
}

// resultsKey is the release archive the results cases load.
const resultsKey = "release/runs.zip"

// runInput is the input of the child loading run of resultsKey into dpyd.
func runInput(run, name, files string) *pb.ComparandaRunInput {
	return &pb.ComparandaRunInput{Dataset: testDataset, Key: resultsKey, Run: run, Topic: "dpyd", TopicId: topicID, Name: name, Files: files}
}

// releaseRunInput is runInput into the topic the release defines.
func releaseRunInput(run string) *pb.ComparandaRunInput {
	in := runInput(run, "", "")
	in.Topic, in.TopicId = releaseTopic.GetKey(), releaseTopicID
	return in
}

// releaseTopic is the topic the release defines, in the mocked index.
var releaseTopic = &pb.TopicEntry{Key: "synthetic-release", Author: "omar"}

// runIndex is what the mocked CheckComparandaRun names: two papers, each
// extracted.
func runIndex() *pb.ComparandaRunIndex {
	return &pb.ComparandaRunIndex{Papers: []string{"p1", "p2"}, Extracted: []string{"p1", "p2"}}
}

// runPaper is the paper item the mocked EnsureComparandaPaper writes of run's
// paper.
func runPaper(run, paper string) *pb.Ensured {
	return ensured("paper", run+"/"+paper, "paper:"+paper, pb.Outcome_OUTCOME_FOUND)
}

// paperWritten is what the mocked EnsureComparandaPaper writes of run's paper.
func paperWritten(run, paper string) *pb.Loaded {
	return loaded(
		ensured("publication", run+"/"+paper, "publication:"+paper, pb.Outcome_OUTCOME_FOUND),
		runPaper(run, paper),
		ensured("publication-file", run+"/"+paper, "file:"+paper, pb.Outcome_OUTCOME_FOUND),
	)
}

// runWritten is what the mocked EnsureComparandaRun writes of run.
func runWritten(run string) *pb.Loaded {
	return &pb.Loaded{
		Items: []*pb.Ensured{
			ensured("run", run+"/run", "run:"+run, pb.Outcome_OUTCOME_CREATED),
			ensured("vocabulary", run+"/v", "vocabulary:"+run, pb.Outcome_OUTCOME_CREATED),
		},
		Warnings: []*pb.Warning{{Key: run, What: "w", Count: 2}},
	}
}

// recordsWritten is what the mocked EnsureComparandaPaperRecords writes of
// run's paper.
func recordsWritten(run, paper string) *pb.Loaded {
	return &pb.Loaded{
		Items: []*pb.Ensured{
			ensured("result", run+"/"+paper, "result:"+paper, pb.Outcome_OUTCOME_CREATED),
			ensured("review-set", run+"/"+paper, "review-set:"+paper, pb.Outcome_OUTCOME_CREATED),
		},
		Warnings: []*pb.Warning{{Key: run + "/" + paper, What: "w", Count: 1}},
	}
}

// runSealed is the run-wide set the mocked SealComparandaRun creates of run.
func runSealed(run string) *pb.Ensured {
	return ensured("review-set", run+"/run", "review-set:"+run, pb.Outcome_OUTCOME_CREATED)
}

func paperIn(in *pb.ComparandaRunInput, paper string) *pb.ComparandaPaperInput {
	return &pb.ComparandaPaperInput{Run: in, Paper: paper}
}

// runPapersIn is the write of in's run after paperWritten of each paper: its
// paper and file items.
func runPapersIn(in *pb.ComparandaRunInput, papers []string) *pb.ComparandaRunPapersInput {
	out := &pb.ComparandaRunPapersInput{Run: in}
	for _, p := range papers {
		w := paperWritten(in.GetRun(), p).GetItems()
		out.Papers = append(out.Papers, w[1], w[2])
	}
	return out
}

func recordsIn(in *pb.ComparandaRunInput, paper string) *pb.ComparandaPaperRecordsInput {
	return &pb.ComparandaPaperRecordsInput{Run: in, Paper: paper, PaperId: "paper:" + paper, RunId: "run:" + in.GetRun()}
}

// sealIn is the seal of in's run after runWritten: its run id and paper items.
func sealIn(in *pb.ComparandaRunInput, papers []string) *pb.SealComparandaRunInput {
	out := &pb.SealComparandaRunInput{Run: in, RunId: "run:" + in.GetRun()}
	for _, p := range papers {
		out.Papers = append(out.Papers, runPaper(in.GetRun(), p))
	}
	return out
}

// runLoaded is what the child of run returns once it is sealed, its papers
// runIndex's.
func runLoaded(run string) *pb.Loaded { return runLoadedOf(run, runIndex()) }

// runLoadedOf is what the child of run returns once it is sealed, its papers
// index's.
func runLoadedOf(run string, index *pb.ComparandaRunIndex) *pb.Loaded {
	out := &pb.Loaded{}
	for _, p := range index.GetPapers() {
		out.Items = append(out.Items, paperWritten(run, p).GetItems()...)
	}
	written := runWritten(run)
	out.Items = append(out.Items, written.GetItems()...)
	out.Warnings = written.GetWarnings()
	for _, p := range index.GetExtracted() {
		records := recordsWritten(run, p)
		out.Items = append(out.Items, records.GetItems()...)
		out.Warnings = append(out.Warnings, records.GetWarnings()...)
	}
	out.Items = append(out.Items, runSealed(run))
	return out
}

// protoArg matches an argument proto.Equal to want.
func protoArg[M proto.Message](want M) any {
	return mock.MatchedBy(func(got M) bool { return proto.Equal(want, got) })
}

// expectRun expects the child of in to load the papers of runIndex.
func expectRun(m *mocks.MockSeedActivities, in *pb.ComparandaRunInput) {
	expectRunOf(m, in, runIndex())
}

// expectRunOf expects the child of in to check its run, then ensure each of
// index's papers, write the run, record each extracted paper and seal it.
func expectRunOf(m *mocks.MockSeedActivities, in *pb.ComparandaRunInput, index *pb.ComparandaRunIndex) {
	run := in.GetRun()
	m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(in)).Return(index, nil).Once()
	for _, p := range index.GetPapers() {
		m.EXPECT().EnsureComparandaPaper(mock.Anything, protoArg(paperIn(in, p))).Return(paperWritten(run, p), nil).Once()
	}
	m.EXPECT().EnsureComparandaRun(mock.Anything, protoArg(runPapersIn(in, index.GetPapers()))).Return(runWritten(run), nil).Once()
	for _, p := range index.GetExtracted() {
		m.EXPECT().EnsureComparandaPaperRecords(mock.Anything, protoArg(recordsIn(in, p))).Return(recordsWritten(run, p), nil).Once()
	}
	m.EXPECT().SealComparandaRun(mock.Anything, protoArg(sealIn(in, index.GetPapers()))).Return(runSealed(run), nil).Once()
}

// newEnv is a test environment of a worker serving workerEnv, against
// activities set up by setup. Every workflow is the real one, so children run
// for real.
func newEnv(t *testing.T, workerEnv pb.Environment, setup func(*mocks.MockSeedActivities)) *testsuite.TestWorkflowEnvironment {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	activities := mocks.NewMockSeedActivities(t)
	if setup != nil {
		setup(activities)
	}
	pb.RegisterSeedActivities(env, activities)

	wf, err := seed.NewWorkflows(workerEnv)
	require.NoError(t, err)
	pb.RegisterSeedWorkflows(env, wf)
	return env
}

// execute runs the workflow name in newEnv's environment and returns its
// result or its error.
func execute[Out proto.Message](t *testing.T, workerEnv pb.Environment, setup func(*mocks.MockSeedActivities), name string, input proto.Message) (Out, error) {
	t.Helper()
	return executeIn[Out](t, newEnv(t, workerEnv, setup), name, input)
}

// executeIn runs the workflow name in env and returns its result or its error.
func executeIn[Out proto.Message](t *testing.T, env *testsuite.TestWorkflowEnvironment, name string, input proto.Message) (Out, error) {
	t.Helper()
	env.ExecuteWorkflow(name, input)
	require.True(t, env.IsWorkflowCompleted())

	var out Out
	if err := env.GetWorkflowError(); err != nil {
		return out, err
	}
	require.NoError(t, env.GetWorkflowResult(&out))
	return out, nil
}

func requireProtoEqual(t *testing.T, want, got proto.Message) {
	t.Helper()
	if !proto.Equal(want, got) {
		t.Fatalf("result differs\nwant:\n%s\ngot:\n%s", prototext.Format(want), prototext.Format(got))
	}
}

// requireErrType requires err to carry the application error type errType.
func requireErrType(t *testing.T, err error, errType string) {
	t.Helper()
	var appErr *temporal.ApplicationError
	require.True(t, errors.As(err, &appErr), "no application error in %v", err)
	assert.Equal(t, errType, appErr.Type())
	assert.True(t, appErr.NonRetryable())
}

func TestNewWorkflows(t *testing.T) {
	tests := []struct {
		name        string
		environment pb.Environment
		wantErr     bool
	}{
		{name: "success - staging", environment: pb.Environment_ENVIRONMENT_STAGING},
		{name: "success - production", environment: pb.Environment_ENVIRONMENT_PRODUCTION},
		{name: "error - unspecified", environment: pb.Environment_ENVIRONMENT_UNSPECIFIED, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wf, err := seed.NewWorkflows(tt.environment)
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, wf)
				return
			}
			require.NoError(t, err)
			assert.NotNil(t, wf)
		})
	}
}

func TestWorkflows_LoadDataset(t *testing.T) {
	staging := pb.Environment_ENVIRONMENT_STAGING
	tests := []struct {
		name        string
		workerEnv   pb.Environment
		input       *pb.LoadDatasetInput
		setup       func(*mocks.MockSeedActivities)
		want        *pb.LoadDatasetOutput
		wantErrType string
		wantErrIn   string // a part of the error's message
	}{
		{
			name:      "error - input names another environment than the worker serves",
			workerEnv: pb.Environment_ENVIRONMENT_PRODUCTION,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging},
			// No activity is expected: the mock fails the test on any call.
			wantErrType: seed.ErrTypeWrongEnvironment,
		},
		{
			name:        "error - input names no environment",
			workerEnv:   staging,
			input:       &pb.LoadDatasetInput{Dataset: testDataset},
			wantErrType: seed.ErrTypeWrongEnvironment,
		},
		{
			name:      "error - dataset version unknown",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().IndexDataset(mock.Anything, &pb.IndexDatasetInput{Dataset: testDataset}).
					Return(nil, failure(seed.ErrTypeUnknownDataset)).Once()
			},
			wantErrType: seed.ErrTypeUnknownDataset,
		},
		{
			name:      "error - a user fails and no topic is loaded",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().IndexDataset(mock.Anything, mock.Anything).Return(datasetIndex(), nil).Once()
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("dana")).
					Return(nil, failure(seed.ErrTypeConflict)).Once()
			},
			wantErrType: seed.ErrTypeConflict,
		},
		{
			name:      "error - a topic fails and neither later child starts",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().IndexDataset(mock.Anything, mock.Anything).Return(datasetIndex(), nil).Once()
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("dana")).Return(ensured("user", "dana", danaID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("omar")).Return(ensured("user", "omar", omarID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				m.EXPECT().EnsureTopic(mock.Anything, topicInput("dpyd", "")).
					Return(nil, failure(seed.ErrTypeInvalid)).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
		},
		{
			name:      "error - a publication fails and the props still load",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging},
			setup: func(m *mocks.MockSeedActivities) {
				expectUsersAndTopics(m, pb.Outcome_OUTCOME_CREATED)
				m.EXPECT().EnsurePublication(mock.Anything, publicationInput("pub-a", "dana")).
					Return(nil, failure(seed.ErrTypeInvalid)).Once()
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_CREATED)
			},
			wantErrType: seed.ErrTypeInvalid,
		},
		{
			name:      "error - a prop fails and the papers still load",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging},
			setup: func(m *mocks.MockSeedActivities) {
				expectUsersAndTopics(m, pb.Outcome_OUTCOME_CREATED)
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_CREATED)
				m.EXPECT().EnsureProp(mock.Anything, propInput("genotype-first", topicID)).
					Return(nil, failure(seed.ErrTypeConflict)).Once()
			},
			wantErrType: seed.ErrTypeConflict,
		},
		{
			name:      "error - a paper names a topic the dataset does not hold",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging},
			setup: func(m *mocks.MockSeedActivities) {
				index := datasetIndex()
				index.Papers[0].Topic = "missing"
				m.EXPECT().IndexDataset(mock.Anything, mock.Anything).Return(index, nil).Once()
				m.EXPECT().EnsureUser(mock.Anything, mock.Anything).Return(ensured("user", "dana", danaID, pb.Outcome_OUTCOME_CREATED), nil).Twice()
				m.EXPECT().EnsureTopic(mock.Anything, topicInput("dpyd", "")).Return(ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				m.EXPECT().EnsurePublication(mock.Anything, publicationInput("pub-a", "dana")).Return(ensured("publication", "pub-a", pubID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_CREATED)
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name:      "success - first run creates every record",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging},
			setup: func(m *mocks.MockSeedActivities) {
				expectUsersAndTopics(m, pb.Outcome_OUTCOME_CREATED)
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_CREATED)
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_CREATED)
			},
			want: loadedDataset(pb.Outcome_OUTCOME_CREATED),
		},
		{
			name:      "success - results load after the dataset, run by run, into the named topic, each under its input name if it has one, with the files archive",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, Results: &pb.ComparandaResults{Key: resultsKey, Topic: "dpyd", RunNames: map[string]string{"a": "a-2"}, Files: "release/files.zip"}},
			setup: func(m *mocks.MockSeedActivities) {
				expectUsersAndTopics(m, pb.Outcome_OUTCOME_FOUND)
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_FOUND)
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_FOUND)
				m.EXPECT().IndexComparandaResults(mock.Anything, &pb.IndexComparandaResultsInput{Key: resultsKey}).
					Return(&pb.ComparandaResultsIndex{Runs: []string{"a", "b"}}, nil).Once()
				expectRun(m, runInput("a", "a-2", "release/files.zip"))
				expectRun(m, runInput("b", "", "release/files.zip"))
			},
			want: func() *pb.LoadDatasetOutput {
				out := loadedDataset(pb.Outcome_OUTCOME_FOUND)
				a, b := runLoaded("a"), runLoaded("b")
				out.Results = &pb.Loaded{Items: append(a.Items, b.Items...), Warnings: append(a.Warnings, b.Warnings...)}
				return out
			}(),
		},
		{
			name:      "error - results name a topic the load does not write, and nothing is written",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, Results: &pb.ComparandaResults{Key: resultsKey, Topic: "missing"}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().IndexDataset(mock.Anything, mock.Anything).Return(datasetIndex(), nil).Once()
				m.EXPECT().IndexComparandaResults(mock.Anything, mock.Anything).Return(&pb.ComparandaResultsIndex{Runs: []string{"a", "b"}}, nil).Once()
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name:      "error - run_names names no folder of the archive, and nothing is written",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, Results: &pb.ComparandaResults{Key: resultsKey, Topic: "dpyd", RunNames: map[string]string{"typo": "a-2"}}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().IndexDataset(mock.Anything, mock.Anything).Return(datasetIndex(), nil).Once()
				m.EXPECT().IndexComparandaResults(mock.Anything, mock.Anything).Return(&pb.ComparandaResultsIndex{Runs: []string{"a", "b"}}, nil).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
		},
		{
			name:      "success - the release's topic is ensured after the dataset's, before any paper, and its runs record there",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, Results: &pb.ComparandaResults{Key: resultsKey}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().IndexDataset(mock.Anything, &pb.IndexDatasetInput{Dataset: testDataset}).Return(datasetIndex(), nil).Once()
				m.EXPECT().IndexComparandaResults(mock.Anything, &pb.IndexComparandaResultsInput{Key: resultsKey}).
					Return(&pb.ComparandaResultsIndex{Runs: []string{"a"}, Topic: releaseTopic}, nil).Once()
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("dana")).Return(ensured("user", "dana", danaID, pb.Outcome_OUTCOME_FOUND), nil).Once()
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("omar")).Return(ensured("user", "omar", omarID, pb.Outcome_OUTCOME_FOUND), nil).Once()
				dataset := m.EXPECT().EnsureTopic(mock.Anything, topicInput("dpyd", "")).Return(ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_FOUND), nil).Once()
				release := m.EXPECT().EnsureTopic(mock.Anything, topicInput("synthetic-release", resultsKey)).
					Return(ensured("topic", "synthetic-release", releaseTopicID, pb.Outcome_OUTCOME_CREATED), nil).Once().NotBefore(dataset)
				m.EXPECT().EnsurePublication(mock.Anything, publicationInput("pub-a", "dana")).Return(ensured("publication", "pub-a", pubID, pb.Outcome_OUTCOME_FOUND), nil).Once().NotBefore(release)
				m.EXPECT().EnsurePaper(mock.Anything, paperInput("pub-a-in-dpyd", topicID, pubID)).Return(ensured("paper", "pub-a-in-dpyd", paperID, pb.Outcome_OUTCOME_FOUND), nil).Once()
				m.EXPECT().EnsureProp(mock.Anything, propInput("genotype-first", topicID)).Return(ensured("prop", "genotype-first", propID, pb.Outcome_OUTCOME_FOUND), nil).Once().NotBefore(release)
				m.EXPECT().SetVote(mock.Anything, voteInput("omar-on-genotype-first", topicID, propID)).Return(ensured("vote", "omar-on-genotype-first", "", pb.Outcome_OUTCOME_FOUND), nil).Once()
				expectRun(m, releaseRunInput("a"))
			},
			want: func() *pb.LoadDatasetOutput {
				out := loadedDataset(pb.Outcome_OUTCOME_FOUND)
				out.Topics.Items = append(out.Topics.Items, ensured("topic", "synthetic-release", releaseTopicID, pb.Outcome_OUTCOME_CREATED))
				out.Results = runLoaded("a")
				return out
			}(),
		},
		{
			name:      "error - the release's topic is by a user the load does not write, and nothing is written",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, Results: &pb.ComparandaResults{Key: resultsKey}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().IndexDataset(mock.Anything, mock.Anything).Return(datasetIndex(), nil).Once()
				m.EXPECT().IndexComparandaResults(mock.Anything, mock.Anything).
					Return(&pb.ComparandaResultsIndex{Runs: []string{"a"}, Topic: &pb.TopicEntry{Key: "synthetic-release", Author: "nobody"}}, nil).Once()
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name:      "error - results name a topic beside the release's own, and nothing is written",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, Results: &pb.ComparandaResults{Key: resultsKey, Topic: "dpyd"}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().IndexDataset(mock.Anything, mock.Anything).Return(datasetIndex(), nil).Once()
				m.EXPECT().IndexComparandaResults(mock.Anything, mock.Anything).Return(&pb.ComparandaResultsIndex{Runs: []string{"a"}, Topic: releaseTopic}, nil).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
			wantErrIn:   "and release " + resultsKey + " defines its own",
		},
		{
			name:      "error - a run fails, the next still loads, and the load fails with the failed run's type, naming it",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, Results: &pb.ComparandaResults{Key: resultsKey, Topic: "dpyd"}},
			setup: func(m *mocks.MockSeedActivities) {
				expectUsersAndTopics(m, pb.Outcome_OUTCOME_FOUND)
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_FOUND)
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_FOUND)
				m.EXPECT().IndexComparandaResults(mock.Anything, mock.Anything).Return(&pb.ComparandaResultsIndex{Runs: []string{"a", "b"}}, nil).Once()
				m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(runInput("a", "", ""))).Return(nil, failure(seed.ErrTypeInvalid)).Once()
				expectRun(m, runInput("b", "", ""))
			},
			wantErrType: seed.ErrTypeInvalid,
			wantErrIn:   "1 of 2 runs of " + resultsKey + " failed: a: boom",
		},
		{
			name:      "success - excluded users reach the index and its drops are reported",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, ExcludeUsers: []string{"omar"}},
			setup: func(m *mocks.MockSeedActivities) {
				index := datasetIndex()
				index.Users = []string{"dana"}
				index.Votes = nil
				index.Excluded = []*pb.Ensured{
					ensured("user", "omar", "", pb.Outcome_OUTCOME_EXCLUDED),
					ensured("vote", "omar-on-genotype-first", "", pb.Outcome_OUTCOME_EXCLUDED),
				}
				m.EXPECT().IndexDataset(mock.Anything, mock.MatchedBy(func(r *pb.IndexDatasetInput) bool {
					return r.GetDataset() == testDataset && slices.Equal(r.GetExcludeUsers(), []string{"omar"})
				})).Return(index, nil).Once()
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("dana")).Return(ensured("user", "dana", danaID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				m.EXPECT().EnsureTopic(mock.Anything, topicInput("dpyd", "")).Return(ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_CREATED)
				m.EXPECT().EnsureProp(mock.Anything, propInput("genotype-first", topicID)).Return(ensured("prop", "genotype-first", propID, pb.Outcome_OUTCOME_CREATED), nil).Once()
			},
			want: &pb.LoadDatasetOutput{
				Users:  loaded(ensured("user", "dana", danaID, pb.Outcome_OUTCOME_CREATED)),
				Topics: loaded(ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_CREATED)),
				Papers: loaded(
					ensured("publication", "pub-a", pubID, pb.Outcome_OUTCOME_CREATED),
					ensured("paper", "pub-a-in-dpyd", paperID, pb.Outcome_OUTCOME_CREATED),
				),
				Props: loaded(ensured("prop", "genotype-first", propID, pb.Outcome_OUTCOME_CREATED)),
				Excluded: loaded(
					ensured("user", "omar", "", pb.Outcome_OUTCOME_EXCLUDED),
					ensured("vote", "omar-on-genotype-first", "", pb.Outcome_OUTCOME_EXCLUDED),
				),
			},
		},
		{
			name:      "error - an excluded key the dataset does not hold fails before any write",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, ExcludeUsers: []string{"nobody"}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().IndexDataset(mock.Anything, mock.MatchedBy(func(r *pb.IndexDatasetInput) bool {
					return slices.Equal(r.GetExcludeUsers(), []string{"nobody"})
				})).Return(nil, failure(seed.ErrTypeUnknownKey)).Once()
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name:      "success - second run finds every record",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging},
			setup: func(m *mocks.MockSeedActivities) {
				expectUsersAndTopics(m, pb.Outcome_OUTCOME_FOUND)
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_FOUND)
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_FOUND)
			},
			want: loadedDataset(pb.Outcome_OUTCOME_FOUND),
		},
		{
			name:      "success - production worker loads a production start",
			workerEnv: pb.Environment_ENVIRONMENT_PRODUCTION,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: pb.Environment_ENVIRONMENT_PRODUCTION},
			setup: func(m *mocks.MockSeedActivities) {
				expectUsersAndTopics(m, pb.Outcome_OUTCOME_UPDATED)
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_UPDATED)
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_UPDATED)
			},
			want: loadedDataset(pb.Outcome_OUTCOME_UPDATED),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := execute[*pb.LoadDatasetOutput](t, tt.workerEnv, tt.setup, pb.LoadDatasetWorkflowName, tt.input)
			if tt.wantErrType != "" {
				require.Error(t, err)
				requireErrType(t, err, tt.wantErrType)
				assert.ErrorContains(t, err, tt.wantErrIn)
				return
			}
			require.NoError(t, err)
			requireProtoEqual(t, tt.want, got)
		})
	}
}

func TestWorkflows_LoadComparandaRun(t *testing.T) {
	unavailable := temporal.NewApplicationError("api down", seed.ErrTypeUnavailable)
	in := runInput("a", "", "")
	both := []string{"p1", "p2"}
	// checked expects the check to name runIndex's papers, then each paper
	// ensured.
	checked := func(m *mocks.MockSeedActivities) {
		m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(in)).Return(runIndex(), nil).Once()
		for _, p := range both {
			m.EXPECT().EnsureComparandaPaper(mock.Anything, protoArg(paperIn(in, p))).Return(paperWritten("a", p), nil).Once()
		}
	}
	// written expects checked, then the run written.
	written := func(m *mocks.MockSeedActivities) {
		checked(m)
		m.EXPECT().EnsureComparandaRun(mock.Anything, protoArg(runPapersIn(in, both))).Return(runWritten("a"), nil).Once()
	}
	// recorded expects written, then each paper's records.
	recorded := func(m *mocks.MockSeedActivities) {
		written(m)
		for _, p := range both {
			m.EXPECT().EnsureComparandaPaperRecords(mock.Anything, protoArg(recordsIn(in, p))).Return(recordsWritten("a", p), nil).Once()
		}
	}
	// many is a run of a thousand papers, each extracted.
	many := &pb.ComparandaRunIndex{}
	for i := range 1000 {
		p := fmt.Sprintf("Synthetic_2019_%08d", i+1)
		many.Papers, many.Extracted = append(many.Papers, p), append(many.Extracted, p)
	}
	// small matches an activity input whose payload is under 512 KiB.
	small := func(in proto.Message) bool {
		p, err := converter.GetDefaultDataConverter().ToPayload(in)
		return err == nil && p.Size() < 512<<10
	}
	tests := []struct {
		name         string
		setup        func(*mocks.MockSeedActivities)
		want         *pb.Loaded
		wantErrType  string
		wantErrIn    string // a part of the error's message
		wantCanceled bool
	}{
		{
			name:  "success - checks, ensures each paper, writes the run, records each paper, then seals with the run id and paper items",
			setup: func(m *mocks.MockSeedActivities) { expectRun(m, in) },
			want:  runLoaded("a"),
		},
		{
			name: "success - a paper the run did not extract is ensured and gets no records",
			setup: func(m *mocks.MockSeedActivities) {
				expectRunOf(m, in, &pb.ComparandaRunIndex{Papers: both, Extracted: []string{"p2"}})
			},
			want: runLoadedOf("a", &pb.ComparandaRunIndex{Papers: both, Extracted: []string{"p2"}}),
		},
		{
			name: "success - a paper's records retried after the API was unavailable are written once, and every other activity runs once",
			setup: func(m *mocks.MockSeedActivities) {
				written(m)
				m.EXPECT().EnsureComparandaPaperRecords(mock.Anything, protoArg(recordsIn(in, "p1"))).Return(nil, unavailable).Once()
				m.EXPECT().EnsureComparandaPaperRecords(mock.Anything, protoArg(recordsIn(in, "p1"))).Return(recordsWritten("a", "p1"), nil).Once()
				m.EXPECT().EnsureComparandaPaperRecords(mock.Anything, protoArg(recordsIn(in, "p2"))).Return(recordsWritten("a", "p2"), nil).Once()
				m.EXPECT().SealComparandaRun(mock.Anything, protoArg(sealIn(in, both))).Return(runSealed("a"), nil).Once()
			},
			want: runLoaded("a"),
		},
		{
			name: "success - a run of a thousand papers sends each activity an input under 512 KiB",
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(in)).Return(many, nil).Once()
				m.EXPECT().EnsureComparandaPaper(mock.Anything, mock.MatchedBy(func(r *pb.ComparandaPaperInput) bool { return small(r) })).
					RunAndReturn(func(_ context.Context, r *pb.ComparandaPaperInput) (*pb.Loaded, error) {
						return paperWritten("a", r.GetPaper()), nil
					}).Times(len(many.Papers))
				m.EXPECT().EnsureComparandaRun(mock.Anything, mock.MatchedBy(func(r *pb.ComparandaRunPapersInput) bool {
					return small(r) && proto.Equal(r, runPapersIn(in, many.Papers))
				})).Return(runWritten("a"), nil).Once()
				m.EXPECT().EnsureComparandaPaperRecords(mock.Anything, mock.MatchedBy(func(r *pb.ComparandaPaperRecordsInput) bool { return small(r) })).
					RunAndReturn(func(_ context.Context, r *pb.ComparandaPaperRecordsInput) (*pb.Loaded, error) {
						return recordsWritten("a", r.GetPaper()), nil
					}).Times(len(many.Extracted))
				m.EXPECT().SealComparandaRun(mock.Anything, mock.MatchedBy(func(r *pb.SealComparandaRunInput) bool {
					return small(r) && proto.Equal(r, sealIn(in, many.Papers))
				})).Return(runSealed("a"), nil).Once()
			},
			want: runLoadedOf("a", many),
		},
		{
			name: "error - the check refuses and nothing is written",
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(in)).Return(nil, failure(seed.ErrTypeInvalid)).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
		},
		{
			name: "error - a paper fails, the next is still ensured, no run is written, and the run takes the paper's type and names it",
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(in)).Return(runIndex(), nil).Once()
				m.EXPECT().EnsureComparandaPaper(mock.Anything, protoArg(paperIn(in, "p1"))).Return(nil, failure(seed.ErrTypeConflict)).Once()
				m.EXPECT().EnsureComparandaPaper(mock.Anything, protoArg(paperIn(in, "p2"))).Return(paperWritten("a", "p2"), nil).Once()
			},
			wantErrType: seed.ErrTypeConflict,
			wantErrIn:   "seed: 1 of 2 papers of run a failed: p1: boom",
		},
		{
			name: "error - a paper's error that names it is not prefixed again",
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(in)).Return(runIndex(), nil).Once()
				m.EXPECT().EnsureComparandaPaper(mock.Anything, protoArg(paperIn(in, "p1"))).
					Return(nil, temporal.NewNonRetryableApplicationError(`ensure paper "p1": boom`, seed.ErrTypeInvalid, nil)).Once()
				m.EXPECT().EnsureComparandaPaper(mock.Anything, protoArg(paperIn(in, "p2"))).Return(nil, failure(seed.ErrTypeConflict)).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
			wantErrIn:   `seed: 2 of 2 papers of run a failed: ensure paper "p1": boom; p2: boom`,
		},
		{
			name: "error - the run write fails and no records are written",
			setup: func(m *mocks.MockSeedActivities) {
				checked(m)
				m.EXPECT().EnsureComparandaRun(mock.Anything, protoArg(runPapersIn(in, both))).Return(nil, failure(seed.ErrTypeConflict)).Once()
			},
			wantErrType: seed.ErrTypeConflict,
		},
		{
			name: "error - the write names no run id and no records are written",
			setup: func(m *mocks.MockSeedActivities) {
				checked(m)
				m.EXPECT().EnsureComparandaRun(mock.Anything, protoArg(runPapersIn(in, both))).Return(loaded(), nil).Once()
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name: "error - a paper's records fail, the next paper's are still written, and the run is not sealed",
			setup: func(m *mocks.MockSeedActivities) {
				written(m)
				m.EXPECT().EnsureComparandaPaperRecords(mock.Anything, protoArg(recordsIn(in, "p1"))).Return(nil, failure(seed.ErrTypeConflict)).Once()
				m.EXPECT().EnsureComparandaPaperRecords(mock.Anything, protoArg(recordsIn(in, "p2"))).Return(recordsWritten("a", "p2"), nil).Once()
			},
			wantErrType: seed.ErrTypeConflict,
			wantErrIn:   "seed: 1 of 2 papers of run a failed: p1: boom",
		},
		{
			name: "error - a canceled paper stops the run, and the next is not ensured",
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(in)).Return(runIndex(), nil).Once()
				m.EXPECT().EnsureComparandaPaper(mock.Anything, protoArg(paperIn(in, "p1"))).Return(nil, temporal.NewCanceledError()).Once()
			},
			wantCanceled: true,
		},
		{
			name: "error - the seal fails",
			setup: func(m *mocks.MockSeedActivities) {
				recorded(m)
				m.EXPECT().SealComparandaRun(mock.Anything, protoArg(sealIn(in, both))).Return(nil, failure(seed.ErrTypeInvalid)).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := execute[*pb.Loaded](t, pb.Environment_ENVIRONMENT_STAGING, tt.setup, pb.LoadComparandaRunWorkflowName, in)
			if tt.wantCanceled {
				require.True(t, temporal.IsCanceledError(err), "not a cancellation: %v", err)
				return
			}
			if tt.wantErrType != "" {
				require.Error(t, err)
				requireErrType(t, err, tt.wantErrType)
				assert.ErrorContains(t, err, tt.wantErrIn)
				var appErr *temporal.ApplicationError
				require.True(t, errors.As(err, &appErr))
				assert.False(t, appErr.HasDetails(), "a run's failure carries no details")
				return
			}
			require.NoError(t, err)
			requireProtoEqual(t, tt.want, got)
		})
	}
}

func TestWorkflows_LoadComparandaResults(t *testing.T) {
	topics := loaded(
		ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_FOUND),
		ensured("topic", "synthetic-release", releaseTopicID, pb.Outcome_OUTCOME_FOUND),
	)
	tests := []struct {
		name         string
		topic        *pb.TopicEntry // the release's; none when nil, and the results name dpyd
		setup        func(*mocks.MockSeedActivities)
		wantChildren []string
		want         *pb.Loaded
		wantErrType  string
		wantErrIn    string // a part of the error's message
		wantDetails  *pb.Loaded
		wantCanceled bool
	}{
		{
			name: "success - each run loads in a child named by its folder, in the archive's order",
			setup: func(m *mocks.MockSeedActivities) {
				expectRun(m, runInput("a", "", ""))
				expectRun(m, runInput("b", "", ""))
			},
			wantChildren: []string{"seed/load/results/a", "seed/load/results/b"},
			want: func() *pb.Loaded {
				a, b := runLoaded("a"), runLoaded("b")
				return &pb.Loaded{Items: append(a.Items, b.Items...), Warnings: append(a.Warnings, b.Warnings...)}
			}(),
		},
		{
			name:  "success - runs record in the topic the release defines",
			topic: releaseTopic,
			setup: func(m *mocks.MockSeedActivities) {
				expectRun(m, releaseRunInput("a"))
				expectRun(m, releaseRunInput("b"))
			},
			wantChildren: []string{"seed/load/results/a", "seed/load/results/b"},
			want: func() *pb.Loaded {
				a, b := runLoaded("a"), runLoaded("b")
				return &pb.Loaded{Items: append(a.Items, b.Items...), Warnings: append(a.Warnings, b.Warnings...)}
			}(),
		},
		{
			name: "error - a failed run does not stop the next, and the runs that loaded are the details",
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(runInput("a", "", ""))).Return(nil, failure(seed.ErrTypeInvalid)).Once()
				expectRun(m, runInput("b", "", ""))
			},
			wantChildren: []string{"seed/load/results/a", "seed/load/results/b"},
			wantErrType:  seed.ErrTypeInvalid,
			wantErrIn:    "1 of 2 runs of " + resultsKey + " failed: a: boom",
			wantDetails:  runLoaded("b"),
		},
		{
			name: "error - every run fails, and the load takes the first failure's type",
			setup: func(m *mocks.MockSeedActivities) {
				a := runInput("a", "", "")
				m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(a)).Return(&pb.ComparandaRunIndex{Papers: []string{"p1"}}, nil).Once()
				m.EXPECT().EnsureComparandaPaper(mock.Anything, protoArg(paperIn(a, "p1"))).Return(paperWritten("a", "p1"), nil).Once()
				m.EXPECT().EnsureComparandaRun(mock.Anything, protoArg(runPapersIn(a, []string{"p1"}))).Return(nil, failure(seed.ErrTypeConflict)).Once()
				m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(runInput("b", "", ""))).Return(nil, failure(seed.ErrTypeInvalid)).Once()
			},
			wantChildren: []string{"seed/load/results/a", "seed/load/results/b"},
			wantErrType:  seed.ErrTypeConflict,
			wantErrIn:    "2 of 2 runs of " + resultsKey + " failed: a: boom; b: boom",
			wantDetails:  &pb.Loaded{},
		},
		{
			name: "error - a canceled run stops the load, and the next is not started",
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().CheckComparandaRun(mock.Anything, protoArg(runInput("a", "", ""))).Return(nil, temporal.NewCanceledError()).Once()
			},
			wantChildren: []string{"seed/load/results/a"},
			wantCanceled: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newEnv(t, pb.Environment_ENVIRONMENT_STAGING, tt.setup)
			var children []string
			env.SetOnChildWorkflowStartedListener(func(info *workflow.Info, _ workflow.Context, _ converter.EncodedValues) {
				children = append(children, info.WorkflowExecution.ID)
			})
			results := &pb.ComparandaResults{Key: resultsKey, Topic: "dpyd"}
			if tt.topic != nil {
				results.Topic = ""
			}
			index := &pb.ComparandaResultsIndex{Runs: []string{"a", "b"}, Topic: tt.topic}
			input := &pb.LoadComparandaResultsInput{Dataset: testDataset, Results: results, Topics: topics, Index: index}
			got, err := executeIn[*pb.Loaded](t, env, pb.LoadComparandaResultsWorkflowName, input)
			assert.Equal(t, tt.wantChildren, children)
			if tt.wantCanceled {
				require.True(t, temporal.IsCanceledError(err), "not a cancellation: %v", err)
				return
			}
			if tt.wantErrType != "" {
				require.Error(t, err)
				requireErrType(t, err, tt.wantErrType)
				assert.ErrorContains(t, err, tt.wantErrIn)
				if tt.wantDetails != nil {
					var appErr *temporal.ApplicationError
					require.True(t, errors.As(err, &appErr))
					details := &pb.Loaded{}
					require.NoError(t, appErr.Details(details))
					requireProtoEqual(t, tt.wantDetails, details)
				}
				return
			}
			require.NoError(t, err)
			requireProtoEqual(t, tt.want, got)
		})
	}
}

func TestWorkflows_LoadUsers(t *testing.T) {
	tests := []struct {
		name        string
		input       *pb.LoadUsersInput
		setup       func(*mocks.MockSeedActivities)
		want        *pb.Loaded
		wantErrType string
	}{
		{
			name:  "error - a user fails and the next is not ensured",
			input: &pb.LoadUsersInput{Dataset: testDataset, Users: []string{"dana", "omar"}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("dana")).
					Return(nil, failure(seed.ErrTypeConflict)).Once()
			},
			wantErrType: seed.ErrTypeConflict,
		},
		{
			name:  "success - no users",
			input: &pb.LoadUsersInput{Dataset: testDataset},
			want:  &pb.Loaded{},
		},
		{
			name:  "success - each user in order",
			input: &pb.LoadUsersInput{Dataset: testDataset, Users: []string{"dana", "omar"}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("dana")).Return(ensured("user", "dana", danaID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("omar")).Return(ensured("user", "omar", omarID, pb.Outcome_OUTCOME_FOUND), nil).Once()
			},
			want: loaded(
				ensured("user", "dana", danaID, pb.Outcome_OUTCOME_CREATED),
				ensured("user", "omar", omarID, pb.Outcome_OUTCOME_FOUND),
			),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := execute[*pb.Loaded](t, pb.Environment_ENVIRONMENT_STAGING, tt.setup, pb.LoadUsersWorkflowName, tt.input)
			if tt.wantErrType != "" {
				require.Error(t, err)
				requireErrType(t, err, tt.wantErrType)
				return
			}
			require.NoError(t, err)
			requireProtoEqual(t, tt.want, got)
		})
	}
}

func TestWorkflows_LoadTopics(t *testing.T) {
	tests := []struct {
		name        string
		input       *pb.LoadTopicsInput
		setup       func(*mocks.MockSeedActivities)
		want        *pb.Loaded
		wantErrType string
	}{
		{
			name:  "error - a topic fails and the next is not ensured",
			input: &pb.LoadTopicsInput{Dataset: testDataset, Topics: []string{"dpyd", "other"}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsureTopic(mock.Anything, topicInput("dpyd", "")).
					Return(nil, failure(seed.ErrTypeInvalid)).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
		},
		{
			name:  "success - each topic in order",
			input: &pb.LoadTopicsInput{Dataset: testDataset, Topics: []string{"dpyd", "other"}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsureTopic(mock.Anything, topicInput("dpyd", "")).Return(ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				m.EXPECT().EnsureTopic(mock.Anything, topicInput("other", "")).Return(ensured("topic", "other", "topic:other", pb.Outcome_OUTCOME_FOUND), nil).Once()
			},
			want: loaded(
				ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_CREATED),
				ensured("topic", "other", "topic:other", pb.Outcome_OUTCOME_FOUND),
			),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := execute[*pb.Loaded](t, pb.Environment_ENVIRONMENT_STAGING, tt.setup, pb.LoadTopicsWorkflowName, tt.input)
			if tt.wantErrType != "" {
				require.Error(t, err)
				requireErrType(t, err, tt.wantErrType)
				return
			}
			require.NoError(t, err)
			requireProtoEqual(t, tt.want, got)
		})
	}
}

func TestWorkflows_LoadPublicationsAndPapers(t *testing.T) {
	topics := loaded(ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_CREATED))
	paper := &pb.PaperEntry{Key: "pub-a-in-dpyd", Topic: "dpyd", Publication: "pub-a"}
	tests := []struct {
		name        string
		input       *pb.LoadPublicationsAndPapersInput
		setup       func(*mocks.MockSeedActivities)
		want        *pb.Loaded
		wantErrType string
	}{
		{
			name: "error - a publication fails and no paper is ensured",
			input: &pb.LoadPublicationsAndPapersInput{
				Dataset: testDataset, Publications: []*pb.PublicationEntry{{Key: "pub-a", AsUser: "dana"}}, Papers: []*pb.PaperEntry{paper}, Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsurePublication(mock.Anything, publicationInput("pub-a", "dana")).
					Return(nil, failure(seed.ErrTypeInvalid)).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
		},
		{
			name: "error - a paper names a topic the topics do not hold",
			input: &pb.LoadPublicationsAndPapersInput{
				Dataset: testDataset, Publications: []*pb.PublicationEntry{{Key: "pub-a", AsUser: "dana"}}, Papers: []*pb.PaperEntry{paper},
				Topics: loaded(ensured("topic", "other", "topic:other", pb.Outcome_OUTCOME_CREATED)),
			},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsurePublication(mock.Anything, publicationInput("pub-a", "dana")).Return(ensured("publication", "pub-a", pubID, pb.Outcome_OUTCOME_CREATED), nil).Once()
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name: "error - a paper names a topic that carries no id",
			input: &pb.LoadPublicationsAndPapersInput{
				Dataset: testDataset, Papers: []*pb.PaperEntry{paper},
				Topics: loaded(ensured("topic", "dpyd", "", pb.Outcome_OUTCOME_CREATED)),
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name: "error - a paper names a publication this child did not ensure",
			input: &pb.LoadPublicationsAndPapersInput{
				Dataset: testDataset, Publications: []*pb.PublicationEntry{{Key: "other", AsUser: "dana"}},
				Papers: []*pb.PaperEntry{paper}, Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsurePublication(mock.Anything, publicationInput("other", "dana")).Return(ensured("publication", "other", "publication:other", pb.Outcome_OUTCOME_CREATED), nil).Once()
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name: "error - a paper fails",
			input: &pb.LoadPublicationsAndPapersInput{
				Dataset: testDataset, Publications: []*pb.PublicationEntry{{Key: "pub-a", AsUser: "dana"}}, Papers: []*pb.PaperEntry{paper}, Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsurePublication(mock.Anything, publicationInput("pub-a", "dana")).Return(ensured("publication", "pub-a", pubID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				m.EXPECT().EnsurePaper(mock.Anything, paperInput("pub-a-in-dpyd", topicID, pubID)).
					Return(nil, failure(seed.ErrTypeConflict)).Once()
			},
			wantErrType: seed.ErrTypeConflict,
		},
		{
			name: "success - each publication is ensured as the user its entry names",
			input: &pb.LoadPublicationsAndPapersInput{
				Dataset: testDataset,
				Publications: []*pb.PublicationEntry{
					{Key: "pub-a", AsUser: "omar"},
					{Key: "other", AsUser: "dana"},
				},
				Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsurePublication(mock.Anything, publicationInput("pub-a", "omar")).Return(ensured("publication", "pub-a", pubID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				m.EXPECT().EnsurePublication(mock.Anything, publicationInput("other", "dana")).Return(ensured("publication", "other", "publication:other", pb.Outcome_OUTCOME_CREATED), nil).Once()
			},
			want: loaded(
				ensured("publication", "pub-a", pubID, pb.Outcome_OUTCOME_CREATED),
				ensured("publication", "other", "publication:other", pb.Outcome_OUTCOME_CREATED),
			),
		},
		{
			name: "success - publications first, then papers given the topic's and publication's ids",
			input: &pb.LoadPublicationsAndPapersInput{
				Dataset: testDataset, Publications: []*pb.PublicationEntry{{Key: "pub-a", AsUser: "dana"}}, Papers: []*pb.PaperEntry{paper}, Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_CREATED)
			},
			want: loaded(
				ensured("publication", "pub-a", pubID, pb.Outcome_OUTCOME_CREATED),
				ensured("paper", "pub-a-in-dpyd", paperID, pb.Outcome_OUTCOME_CREATED),
			),
		},
		{
			name: "success - second run finds both",
			input: &pb.LoadPublicationsAndPapersInput{
				Dataset: testDataset, Publications: []*pb.PublicationEntry{{Key: "pub-a", AsUser: "dana"}}, Papers: []*pb.PaperEntry{paper}, Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_FOUND)
			},
			want: loaded(
				ensured("publication", "pub-a", pubID, pb.Outcome_OUTCOME_FOUND),
				ensured("paper", "pub-a-in-dpyd", paperID, pb.Outcome_OUTCOME_FOUND),
			),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := execute[*pb.Loaded](t, pb.Environment_ENVIRONMENT_STAGING, tt.setup, pb.LoadPublicationsAndPapersWorkflowName, tt.input)
			if tt.wantErrType != "" {
				require.Error(t, err)
				requireErrType(t, err, tt.wantErrType)
				return
			}
			require.NoError(t, err)
			requireProtoEqual(t, tt.want, got)
		})
	}
}

func TestWorkflows_LoadPropsAndVotes(t *testing.T) {
	topics := loaded(ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_CREATED))
	prop := &pb.PropEntry{Key: "genotype-first", Topic: "dpyd"}
	vote := &pb.VoteEntry{Key: "omar-on-genotype-first", Topic: "dpyd", Prop: "genotype-first"}
	tests := []struct {
		name        string
		input       *pb.LoadPropsAndVotesInput
		setup       func(*mocks.MockSeedActivities)
		want        *pb.Loaded
		wantErrType string
	}{
		{
			name: "error - a prop names a topic the topics do not hold",
			input: &pb.LoadPropsAndVotesInput{
				Dataset: testDataset, Props: []*pb.PropEntry{prop}, Votes: []*pb.VoteEntry{vote}, Topics: &pb.Loaded{},
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name: "error - a prop fails and no vote is set",
			input: &pb.LoadPropsAndVotesInput{
				Dataset: testDataset, Props: []*pb.PropEntry{prop}, Votes: []*pb.VoteEntry{vote}, Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsureProp(mock.Anything, propInput("genotype-first", topicID)).
					Return(nil, failure(seed.ErrTypeInvalid)).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
		},
		{
			name: "error - a vote names a topic the topics do not hold",
			input: &pb.LoadPropsAndVotesInput{
				Dataset: testDataset, Props: []*pb.PropEntry{prop},
				Votes:  []*pb.VoteEntry{{Key: "stray", Topic: "other", Prop: "genotype-first"}},
				Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsureProp(mock.Anything, propInput("genotype-first", topicID)).Return(ensured("prop", "genotype-first", propID, pb.Outcome_OUTCOME_CREATED), nil).Once()
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name: "error - a vote names a prop this child did not ensure",
			input: &pb.LoadPropsAndVotesInput{
				Dataset: testDataset, Props: []*pb.PropEntry{{Key: "other", Topic: "dpyd"}},
				Votes: []*pb.VoteEntry{vote}, Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsureProp(mock.Anything, propInput("other", topicID)).Return(ensured("prop", "other", otherProp, pb.Outcome_OUTCOME_CREATED), nil).Once()
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name: "error - a vote fails",
			input: &pb.LoadPropsAndVotesInput{
				Dataset: testDataset, Props: []*pb.PropEntry{prop}, Votes: []*pb.VoteEntry{vote}, Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsureProp(mock.Anything, propInput("genotype-first", topicID)).Return(ensured("prop", "genotype-first", propID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				m.EXPECT().SetVote(mock.Anything, voteInput("omar-on-genotype-first", topicID, propID)).
					Return(nil, failure(seed.ErrTypeInvalid)).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
		},
		{
			name: "success - props first, then votes given the topic's and prop's ids",
			input: &pb.LoadPropsAndVotesInput{
				Dataset: testDataset, Props: []*pb.PropEntry{prop}, Votes: []*pb.VoteEntry{vote}, Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_CREATED)
			},
			want: loaded(
				ensured("prop", "genotype-first", propID, pb.Outcome_OUTCOME_CREATED),
				ensured("vote", "omar-on-genotype-first", "", pb.Outcome_OUTCOME_CREATED),
			),
		},
		{
			name: "success - second run finds both",
			input: &pb.LoadPropsAndVotesInput{
				Dataset: testDataset, Props: []*pb.PropEntry{prop}, Votes: []*pb.VoteEntry{vote}, Topics: topics,
			},
			setup: func(m *mocks.MockSeedActivities) {
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_FOUND)
			},
			want: loaded(
				ensured("prop", "genotype-first", propID, pb.Outcome_OUTCOME_FOUND),
				ensured("vote", "omar-on-genotype-first", "", pb.Outcome_OUTCOME_FOUND),
			),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := execute[*pb.Loaded](t, pb.Environment_ENVIRONMENT_STAGING, tt.setup, pb.LoadPropsAndVotesWorkflowName, tt.input)
			if tt.wantErrType != "" {
				require.Error(t, err)
				requireErrType(t, err, tt.wantErrType)
				return
			}
			require.NoError(t, err)
			requireProtoEqual(t, tt.want, got)
		})
	}
}

// TestWorkflows_LoadUsersRetries holds the activities' retry policy: an API
// that stays unavailable fails the child after ten attempts rather than
// stalling the load, and one that recovers within them loads as usual.
func TestWorkflows_LoadUsersRetries(t *testing.T) {
	unavailable := temporal.NewApplicationError("api down", seed.ErrTypeUnavailable)
	tests := []struct {
		name        string
		setup       func(*mocks.MockSeedActivities)
		want        *pb.Loaded
		wantErrType string
	}{
		{
			name: "error - unavailable through every attempt",
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("dana")).Return(nil, unavailable).Times(10)
			},
			wantErrType: seed.ErrTypeUnavailable,
		},
		{
			name: "success - unavailable, then answers",
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("dana")).Return(nil, unavailable).Times(3)
				m.EXPECT().EnsureUser(mock.Anything, ensureInput("dana")).Return(ensured("user", "dana", danaID, pb.Outcome_OUTCOME_CREATED), nil).Once()
			},
			want: loaded(ensured("user", "dana", danaID, pb.Outcome_OUTCOME_CREATED)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := &pb.LoadUsersInput{Dataset: testDataset, Users: []string{"dana"}}
			got, err := execute[*pb.Loaded](t, pb.Environment_ENVIRONMENT_STAGING, tt.setup, pb.LoadUsersWorkflowName, input)
			if tt.wantErrType != "" {
				var appErr *temporal.ApplicationError
				require.True(t, errors.As(err, &appErr), "no application error in %v", err)
				assert.Equal(t, tt.wantErrType, appErr.Type())
				return
			}
			require.NoError(t, err)
			requireProtoEqual(t, tt.want, got)
		})
	}
}
