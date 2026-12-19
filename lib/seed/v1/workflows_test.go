package seed_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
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
	m.EXPECT().EnsureTopic(mock.Anything, ensureInput("dpyd")).Return(ensured("topic", "dpyd", topicID, outcome), nil).Once()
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

// execute runs the workflow name on a worker serving workerEnv, against
// activities set up by setup, and returns its result or its error. Every
// workflow is the real one, so children run for real.
func execute[Out proto.Message](t *testing.T, workerEnv pb.Environment, setup func(*mocks.MockSeedActivities), name string, input proto.Message) (Out, error) {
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
				m.EXPECT().EnsureTopic(mock.Anything, ensureInput("dpyd")).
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
				m.EXPECT().EnsureTopic(mock.Anything, ensureInput("dpyd")).Return(ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_CREATED), nil).Once()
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
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, Results: &pb.ComparandaResults{Key: "release/runs.zip", Topic: "dpyd", RunNames: map[string]string{"a": "a-2"}, Files: "release/files.zip"}},
			setup: func(m *mocks.MockSeedActivities) {
				expectUsersAndTopics(m, pb.Outcome_OUTCOME_FOUND)
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_FOUND)
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_FOUND)
				m.EXPECT().IndexComparandaResults(mock.Anything, &pb.IndexComparandaResultsInput{Key: "release/runs.zip"}).
					Return(&pb.ComparandaResultsIndex{Runs: []string{"a", "b"}}, nil).Once()
				for run, name := range map[string]string{"a": "a-2", "b": ""} {
					m.EXPECT().EnsureComparandaRun(mock.Anything, &pb.EnsureComparandaRunInput{Dataset: testDataset, Key: "release/runs.zip", Run: run, Topic: "dpyd", TopicId: topicID, Name: name, Files: "release/files.zip"}).
						Return(&pb.Loaded{Items: []*pb.Ensured{ensured("run", run+"/run", "run:"+run, pb.Outcome_OUTCOME_CREATED)}, Warnings: []*pb.Warning{{Key: run, What: "w", Count: 2}}}, nil).Once()
				}
			},
			want: func() *pb.LoadDatasetOutput {
				out := loadedDataset(pb.Outcome_OUTCOME_FOUND)
				out.Results = loaded(ensured("run", "a/run", "run:a", pb.Outcome_OUTCOME_CREATED), ensured("run", "b/run", "run:b", pb.Outcome_OUTCOME_CREATED))
				out.Results.Warnings = []*pb.Warning{{Key: "a", What: "w", Count: 2}, {Key: "b", What: "w", Count: 2}}
				return out
			}(),
		},
		{
			name:      "error - results name a topic the load does not write, and nothing is written",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, Results: &pb.ComparandaResults{Key: "release/runs.zip", Topic: "missing"}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().IndexDataset(mock.Anything, mock.Anything).Return(datasetIndex(), nil).Once()
			},
			wantErrType: seed.ErrTypeUnknownKey,
		},
		{
			name:      "error - run_names names no folder of the archive, and no run is started",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, Results: &pb.ComparandaResults{Key: "release/runs.zip", Topic: "dpyd", RunNames: map[string]string{"typo": "a-2"}}},
			setup: func(m *mocks.MockSeedActivities) {
				expectUsersAndTopics(m, pb.Outcome_OUTCOME_FOUND)
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_FOUND)
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_FOUND)
				m.EXPECT().IndexComparandaResults(mock.Anything, mock.Anything).Return(&pb.ComparandaResultsIndex{Runs: []string{"a", "b"}}, nil).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
		},
		{
			name:      "error - a run fails and the next is not started",
			workerEnv: staging,
			input:     &pb.LoadDatasetInput{Dataset: testDataset, Environment: staging, Results: &pb.ComparandaResults{Key: "release/runs.zip", Topic: "dpyd"}},
			setup: func(m *mocks.MockSeedActivities) {
				expectUsersAndTopics(m, pb.Outcome_OUTCOME_FOUND)
				expectPublicationsAndPapers(m, pb.Outcome_OUTCOME_FOUND)
				expectPropsAndVotes(m, pb.Outcome_OUTCOME_FOUND)
				m.EXPECT().IndexComparandaResults(mock.Anything, mock.Anything).Return(&pb.ComparandaResultsIndex{Runs: []string{"a", "b"}}, nil).Once()
				m.EXPECT().EnsureComparandaRun(mock.Anything, mock.MatchedBy(func(r *pb.EnsureComparandaRunInput) bool { return r.GetRun() == "a" })).
					Return(nil, failure(seed.ErrTypeInvalid)).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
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
				m.EXPECT().EnsureTopic(mock.Anything, ensureInput("dpyd")).Return(ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_CREATED), nil).Once()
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
				m.EXPECT().EnsureTopic(mock.Anything, ensureInput("dpyd")).
					Return(nil, failure(seed.ErrTypeInvalid)).Once()
			},
			wantErrType: seed.ErrTypeInvalid,
		},
		{
			name:  "success - each topic in order",
			input: &pb.LoadTopicsInput{Dataset: testDataset, Topics: []string{"dpyd", "other"}},
			setup: func(m *mocks.MockSeedActivities) {
				m.EXPECT().EnsureTopic(mock.Anything, ensureInput("dpyd")).Return(ensured("topic", "dpyd", topicID, pb.Outcome_OUTCOME_CREATED), nil).Once()
				m.EXPECT().EnsureTopic(mock.Anything, ensureInput("other")).Return(ensured("topic", "other", "topic:other", pb.Outcome_OUTCOME_FOUND), nil).Once()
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
