package seed

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
)

// Workflows are seed.v1's workflows, run by a worker that serves one
// environment. The environment is the worker's, injected at start (P1); a
// LoadDatasetInput only asserts it.
type Workflows struct {
	environment pb.Environment
}

var _ pb.SeedWorkflows = (*Workflows)(nil)

// NewWorkflows returns the workflows of a worker serving environment, which
// must name one.
func NewWorkflows(environment pb.Environment) (*Workflows, error) {
	if environment == pb.Environment_ENVIRONMENT_UNSPECIFIED {
		return nil, fmt.Errorf("seed: the worker's environment is unspecified")
	}
	return &Workflows{environment: environment}, nil
}

// LoadDataset constructs the parent workflow.
func (w *Workflows) LoadDataset(_ workflow.Context, in *pb.LoadDatasetWorkflowInput) (pb.LoadDatasetWorkflow, error) {
	return &loadDataset{environment: w.environment, req: in.Req}, nil
}

// LoadUsers constructs the workflow that ensures each user.
func (w *Workflows) LoadUsers(_ workflow.Context, in *pb.LoadUsersWorkflowInput) (pb.LoadUsersWorkflow, error) {
	return &loadUsers{req: in.Req}, nil
}

// LoadTopics constructs the workflow that ensures each topic.
func (w *Workflows) LoadTopics(_ workflow.Context, in *pb.LoadTopicsWorkflowInput) (pb.LoadTopicsWorkflow, error) {
	return &loadTopics{req: in.Req}, nil
}

// LoadPublicationsAndPapers constructs the workflow that ensures each
// publication, then each paper.
func (w *Workflows) LoadPublicationsAndPapers(_ workflow.Context, in *pb.LoadPublicationsAndPapersWorkflowInput) (pb.LoadPublicationsAndPapersWorkflow, error) {
	return &loadPublicationsAndPapers{req: in.Req}, nil
}

// LoadPropsAndVotes constructs the workflow that ensures each prop, then sets
// each vote.
func (w *Workflows) LoadPropsAndVotes(_ workflow.Context, in *pb.LoadPropsAndVotesWorkflowInput) (pb.LoadPropsAndVotesWorkflow, error) {
	return &loadPropsAndVotes{req: in.Req}, nil
}

// LoadComparandaResults constructs the workflow that records each run of a
// results archive.
func (w *Workflows) LoadComparandaResults(_ workflow.Context, in *pb.LoadComparandaResultsWorkflowInput) (pb.LoadComparandaResultsWorkflow, error) {
	return &loadComparandaResults{req: in.Req}, nil
}

// LoadComparandaRun constructs the workflow that checks, records, then seals
// one run of a results archive.
func (w *Workflows) LoadComparandaRun(_ workflow.Context, in *pb.LoadComparandaRunWorkflowInput) (pb.LoadComparandaRunWorkflow, error) {
	return &loadComparandaRun{req: in.Req}, nil
}

type loadDataset struct {
	environment pb.Environment
	req         *pb.LoadDatasetInput
}

// Execute loads users, then topics, the release's among them when it defines
// one, then publications-and-papers beside props-and-votes, waiting on both,
// then Comparanda's results when the input names them, and returns every
// outcome, with the records the index dropped as excluded. A start for
// another environment than the worker's fails before any activity or child,
// and results the load cannot record fail before any write.
func (l *loadDataset) Execute(ctx workflow.Context) (*pb.LoadDatasetOutput, error) {
	if got := l.req.GetEnvironment(); got != l.environment {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("seed: start names environment %s; this worker serves %s", got, l.environment),
			ErrTypeWrongEnvironment, nil)
	}
	dataset := l.req.GetDataset()

	index, err := pb.IndexDataset(ctx, &pb.IndexDatasetInput{Dataset: dataset, ExcludeUsers: l.req.GetExcludeUsers()})
	if err != nil {
		return nil, err
	}
	results := l.req.GetResults()
	var release *pb.ComparandaResultsIndex
	if results != nil {
		if release, err = pb.IndexComparandaResults(ctx, &pb.IndexComparandaResultsInput{Key: results.GetKey()}); err != nil {
			return nil, err
		}
		if err := checkResults(results, release, index); err != nil {
			return nil, err
		}
	}
	users, err := pb.LoadUsersChild(ctx, &pb.LoadUsersInput{Dataset: dataset, Users: index.GetUsers()})
	if err != nil {
		return nil, err
	}
	topics, err := pb.LoadTopicsChild(ctx, &pb.LoadTopicsInput{Dataset: dataset, Topics: index.GetTopics()})
	if err != nil {
		return nil, err
	}
	if topic := release.GetTopic(); topic != nil {
		ensured, err := pb.EnsureTopic(ctx, &pb.EnsureTopicInput{Dataset: dataset, Key: topic.GetKey(), Release: results.GetKey()})
		if err != nil {
			return nil, err
		}
		topics.Items = append(topics.Items, ensured)
	}

	papersRun, err := pb.LoadPublicationsAndPapersChildAsync(ctx, &pb.LoadPublicationsAndPapersInput{
		Dataset:      dataset,
		Publications: index.GetPublications(),
		Papers:       index.GetPapers(),
		Topics:       topics,
	})
	if err != nil {
		return nil, err
	}
	propsRun, err := pb.LoadPropsAndVotesChildAsync(ctx, &pb.LoadPropsAndVotesInput{
		Dataset: dataset,
		Props:   index.GetProps(),
		Votes:   index.GetVotes(),
		Topics:  topics,
	})
	if err != nil {
		return nil, err
	}
	// Both children are awaited, so one's failure leaves the other's writes
	// finished.
	papers, papersErr := papersRun.Get(ctx)
	props, propsErr := propsRun.Get(ctx)
	if papersErr != nil {
		return nil, papersErr
	}
	if propsErr != nil {
		return nil, propsErr
	}
	out := &pb.LoadDatasetOutput{Users: users, Topics: topics, Papers: papers, Props: props, Excluded: &pb.Loaded{Items: index.GetExcluded()}}
	// After the dataset's papers, so the run's papers find them.
	if results != nil {
		if out.Results, err = pb.LoadComparandaResultsChild(ctx, &pb.LoadComparandaResultsInput{Dataset: dataset, Results: results, Topics: topics, Index: release}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// checkResults refuses, non-retryably, results the load cannot record, read
// from the dataset's index and the release's.
func checkResults(results *pb.ComparandaResults, release *pb.ComparandaResultsIndex, index *pb.DatasetIndex) error {
	refuse := func(errType, format string, args ...any) error {
		return temporal.NewNonRetryableApplicationError("seed: "+fmt.Sprintf(format, args...), errType, nil)
	}
	switch topic := release.GetTopic(); {
	case topic != nil && results.GetTopic() != "":
		return refuse(ErrTypeInvalid, "results name topic %q, and release %s defines its own", results.GetTopic(), results.GetKey())
	case topic != nil && !slices.Contains(index.GetUsers(), topic.GetAuthor()):
		return refuse(ErrTypeUnknownKey, "release %s's topic %q is by %q, whom this load does not write", results.GetKey(), topic.GetKey(), topic.GetAuthor())
	case topic != nil && slices.Contains(index.GetTopics(), topic.GetKey()):
		return refuse(ErrTypeInvalid, "release %s defines topic %q, which the dataset holds", results.GetKey(), topic.GetKey())
	case topic == nil && !slices.Contains(index.GetTopics(), results.GetTopic()):
		return refuse(ErrTypeUnknownKey, "results name topic %q, which this load does not write", results.GetTopic())
	}
	//workflowcheck:ignore the keys are sorted, so every replay names the same missing folder
	folders := slices.Sorted(maps.Keys(results.GetRunNames()))
	for _, folder := range folders {
		if !slices.Contains(release.GetRuns(), folder) {
			return refuse(ErrTypeInvalid, "run_names names %q, no run folder of %s", folder, results.GetKey())
		}
	}
	return nil
}

type loadComparandaResults struct {
	req *pb.LoadComparandaResultsInput
}

// Execute loads each run the input's index names in turn, in a child of its
// own, in the release's topic, else the one the results name. A failed run
// does not stop the next; once every run is done, the load fails if any did,
// with the first failure's type and the runs that loaded as its details.
func (l *loadComparandaResults) Execute(ctx workflow.Context) (*pb.Loaded, error) {
	results, index := l.req.GetResults(), l.req.GetIndex()
	topic := cmp.Or(index.GetTopic().GetKey(), results.GetTopic())
	topicID, err := idOf(l.req.GetTopics(), "topic", topic)
	if err != nil {
		return nil, err
	}
	loaded := &pb.Loaded{}
	var failed []string
	var firstType string
	for _, run := range index.GetRuns() {
		got, err := pb.LoadComparandaRunChild(ctx, &pb.ComparandaRunInput{
			Dataset: l.req.GetDataset(),
			Key:     results.GetKey(),
			Run:     run,
			Topic:   topic,
			TopicId: topicID,
			Name:    results.GetRunNames()[run],
			Files:   results.GetFiles(),
		})
		if temporal.IsCanceledError(err) {
			return nil, err
		}
		if err != nil {
			// The run's own error, not the child's wrapping of it.
			errType, msg := ErrTypeUnavailable, err.Error()
			var appErr *temporal.ApplicationError
			if errors.As(err, &appErr) {
				errType, msg = appErr.Type(), appErr.Message()
			}
			failed = append(failed, run+": "+msg)
			firstType = cmp.Or(firstType, errType)
			continue
		}
		loaded.Items = append(loaded.Items, got.GetItems()...)
		loaded.Warnings = append(loaded.Warnings, got.GetWarnings()...)
	}
	if len(failed) > 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("seed: %d of %d runs of %s failed: %s", len(failed), len(index.GetRuns()), results.GetKey(), strings.Join(failed, "; ")),
			firstType, nil, loaded)
	}
	return loaded, nil
}

type loadComparandaRun struct {
	req *pb.ComparandaRunInput
}

// Execute checks the run, records it, then seals it with the run id and
// papers the record names.
func (l *loadComparandaRun) Execute(ctx workflow.Context) (*pb.Loaded, error) {
	if err := pb.CheckComparandaRun(ctx, l.req); err != nil {
		return nil, err
	}
	written, err := pb.EnsureComparandaRun(ctx, l.req)
	if err != nil {
		return nil, err
	}
	run := l.req.GetRun()
	runID, err := idOf(written, "run", run+"/run")
	if err != nil {
		return nil, err
	}
	in := &pb.SealComparandaRunInput{
		Dataset: l.req.GetDataset(),
		Key:     l.req.GetKey(),
		Run:     run,
		Topic:   l.req.GetTopic(),
		TopicId: l.req.GetTopicId(),
		RunId:   runID,
	}
	for _, item := range written.GetItems() {
		if strings.HasPrefix(item.GetKey(), "paper/"+run+"/") {
			in.Papers = append(in.Papers, item)
		}
	}
	sealed, err := pb.SealComparandaRun(ctx, in)
	if err != nil {
		return nil, err
	}
	written.Items = append(written.Items, sealed)
	return written, nil
}

type loadUsers struct{ req *pb.LoadUsersInput }

// Execute ensures each user in order.
func (l *loadUsers) Execute(ctx workflow.Context) (*pb.Loaded, error) {
	loaded := &pb.Loaded{}
	for _, user := range l.req.GetUsers() {
		ensured, err := pb.EnsureUser(ctx, &pb.EnsureInput{Dataset: l.req.GetDataset(), Key: user})
		if err != nil {
			return nil, err
		}
		loaded.Items = append(loaded.Items, ensured)
	}
	return loaded, nil
}

type loadTopics struct{ req *pb.LoadTopicsInput }

// Execute ensures each topic in order.
func (l *loadTopics) Execute(ctx workflow.Context) (*pb.Loaded, error) {
	loaded := &pb.Loaded{}
	for _, topic := range l.req.GetTopics() {
		ensured, err := pb.EnsureTopic(ctx, &pb.EnsureTopicInput{Dataset: l.req.GetDataset(), Key: topic})
		if err != nil {
			return nil, err
		}
		loaded.Items = append(loaded.Items, ensured)
	}
	return loaded, nil
}

type loadPublicationsAndPapers struct {
	req *pb.LoadPublicationsAndPapersInput
}

// Execute ensures each publication as the user its entry names, then each
// paper in the topic and publication its entry names.
func (l *loadPublicationsAndPapers) Execute(ctx workflow.Context) (*pb.Loaded, error) {
	dataset := l.req.GetDataset()
	loaded := &pb.Loaded{}
	for _, publication := range l.req.GetPublications() {
		ensured, err := pb.EnsurePublication(ctx, &pb.EnsurePublicationInput{Dataset: dataset, Key: publication.GetKey(), AsUser: publication.GetAsUser()})
		if err != nil {
			return nil, err
		}
		loaded.Items = append(loaded.Items, ensured)
	}
	for _, paper := range l.req.GetPapers() {
		topicID, err := idOf(l.req.GetTopics(), "topic", paper.GetTopic())
		if err != nil {
			return nil, err
		}
		publicationID, err := idOf(loaded, "publication", paper.GetPublication())
		if err != nil {
			return nil, err
		}
		ensured, err := pb.EnsurePaper(ctx, &pb.EnsurePaperInput{
			Dataset:       dataset,
			Key:           paper.GetKey(),
			TopicId:       topicID,
			PublicationId: publicationID,
		})
		if err != nil {
			return nil, err
		}
		loaded.Items = append(loaded.Items, ensured)
	}
	return loaded, nil
}

type loadPropsAndVotes struct{ req *pb.LoadPropsAndVotesInput }

// Execute ensures each prop in the topic its entry names, then sets each vote
// on the prop and topic its entry names.
func (l *loadPropsAndVotes) Execute(ctx workflow.Context) (*pb.Loaded, error) {
	dataset := l.req.GetDataset()
	loaded := &pb.Loaded{}
	for _, prop := range l.req.GetProps() {
		topicID, err := idOf(l.req.GetTopics(), "topic", prop.GetTopic())
		if err != nil {
			return nil, err
		}
		ensured, err := pb.EnsureProp(ctx, &pb.EnsurePropInput{Dataset: dataset, Key: prop.GetKey(), TopicId: topicID})
		if err != nil {
			return nil, err
		}
		loaded.Items = append(loaded.Items, ensured)
	}
	for _, vote := range l.req.GetVotes() {
		topicID, err := idOf(l.req.GetTopics(), "topic", vote.GetTopic())
		if err != nil {
			return nil, err
		}
		propID, err := idOf(loaded, "prop", vote.GetProp())
		if err != nil {
			return nil, err
		}
		ensured, err := pb.SetVote(ctx, &pb.SetVoteInput{
			Dataset: dataset,
			Key:     vote.GetKey(),
			TopicId: topicID,
			PropId:  propID,
		})
		if err != nil {
			return nil, err
		}
		loaded.Items = append(loaded.Items, ensured)
	}
	return loaded, nil
}

// idOf is the server id loaded holds for the dataset key of a kind, matching
// an Ensured whose key is kind+"/"+key. A key loaded does not hold, or holds
// without an id, is a non-retryable ErrTypeUnknownKey.
func idOf(loaded *pb.Loaded, kind, key string) (string, error) {
	want := kind + "/" + key
	for _, item := range loaded.GetItems() {
		if item.GetKey() != want {
			continue
		}
		if item.GetId() == "" {
			break
		}
		return item.GetId(), nil
	}
	return "", temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("seed: no server id for %s", want), ErrTypeUnknownKey, nil)
}
