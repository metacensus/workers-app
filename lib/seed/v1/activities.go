package seed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"google.golang.org/protobuf/proto"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
)

// clockSkew is how far before a call the API's clock may read and still count
// a publication as recorded by that call.
const clockSkew = 5 * time.Second

// ActivitiesConfig is what Activities is built from; every field but Now and
// Results is required.
type ActivitiesConfig struct {
	// Datasets holds the dataset versions the worker was built with.
	Datasets *Datasets
	// Identities derives each simulated user's key and password.
	Identities *Identities
	// Client calls the API's routes.
	Client Client
	// Results reads Comparanda's result archives; nil where the worker has no
	// results bucket, and a load naming results fails.
	Results Archives
	// SigningOrigin is one of the environment's API allowed origins; every
	// signature names it.
	SigningOrigin string
	// Now is the signature time and the clock EnsurePublication reads;
	// time.Now when nil.
	Now func() time.Time
}

// Activities implements the Seed service's activities against the API: each
// writes one record of a dataset as the user the dataset names, through that
// user's session, and returns its Ensured. It is safe for concurrent use.
type Activities struct {
	datasets   *Datasets
	identities *Identities
	client     Client
	origin     string
	now        func() time.Time
	sessions   sessionCache
	archives   *archiveCache
}

var _ pb.SeedActivities = (*Activities)(nil)

// NewActivities returns the activities cfg describes. It refuses a nil field
// and a SigningOrigin that Identity.Sign refuses, so a bad origin fails when
// the worker starts and not as a retried activity.
func NewActivities(cfg ActivitiesConfig) (*Activities, error) {
	switch {
	case cfg.Datasets == nil:
		return nil, errors.New("activities: no datasets")
	case cfg.Identities == nil:
		return nil, errors.New("activities: no identities")
	case cfg.Client == nil:
		return nil, errors.New("activities: no client")
	}
	if err := checkOrigin(cfg.SigningOrigin); err != nil {
		return nil, fmt.Errorf("activities: signing origin: %w", err)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Activities{
		datasets:   cfg.Datasets,
		identities: cfg.Identities,
		client:     cfg.Client,
		origin:     cfg.SigningOrigin,
		now:        now,
		archives:   &archiveCache{archives: cfg.Results},
	}, nil
}

// checkOrigin signs a throwaway message as a throwaway identity at origin.
func checkOrigin(origin string) error {
	ids, err := NewIdentities(bytes.Repeat([]byte{1}, SecretSize))
	if err != nil {
		return err
	}
	id, err := ids.Derive("origin-check")
	if err != nil {
		return err
	}
	_, _, err = id.Sign(&v1.Topic{Name: "origin check"}, time.Unix(1, 0), origin)
	return err
}

// identity derives userKey's identity. A failure is a fault of the secret or
// the dataset, which no retry changes.
func (a *Activities) identity(userKey string) (*Identity, error) {
	id, err := a.identities.Derive(userKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return id, nil
}

// sign signs content as id at the activities' clock and origin. A failure is a
// fault of the configuration, which no retry changes.
func (a *Activities) sign(id *Identity, content proto.Message) (*v1.Interpretation, *v1.Signature, error) {
	interp, sig, err := id.Sign(content, a.now(), a.origin)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return interp, sig, nil
}

// fail is the error an activity returns for err while doing op to the record
// key: its type and retry follow activityError.
func fail(op, key string, err error) error {
	return activityError(fmt.Errorf("%s %q: %w", op, key, err))
}

func ensured(kind, key, id string, outcome pb.Outcome) *pb.Ensured {
	return &pb.Ensured{Key: kind + "/" + key, Id: id, Outcome: outcome}
}

// IndexDataset returns the keys and references of the dataset version without
// the excluded users and what depends on them, and lists what it dropped. An
// excluded key that is not one of the dataset's users is Seed.UnknownKey.
func (a *Activities) IndexDataset(_ context.Context, in *pb.IndexDatasetInput) (*pb.DatasetIndex, error) {
	ds, err := a.datasets.Get(in.GetDataset())
	if err != nil {
		return nil, fail("index dataset", in.GetDataset(), err)
	}
	index, err := ds.Index(in.GetExcludeUsers())
	if err != nil {
		return nil, fail("index dataset", in.GetDataset(), err)
	}
	return index, nil
}

// EnsureUser signs the user in with its derived password, and signs it up,
// signed by its derived key, when sign-in answers 401. It is FOUND when
// sign-in succeeds and CREATED after a sign-up; a sign-up the API answers 409
// is an email held under a key the seed secret no longer derives, and is
// Seed.Conflict. Either way the user's session is cached for the activities
// that follow.
func (a *Activities) EnsureUser(ctx context.Context, in *pb.EnsureInput) (*pb.Ensured, error) {
	out, err := a.ensureUser(ctx, in)
	if err != nil {
		return nil, fail("ensure user", in.GetKey(), err)
	}
	return out, nil
}

func (a *Activities) ensureUser(ctx context.Context, in *pb.EnsureInput) (*pb.Ensured, error) {
	ds, err := a.datasets.Get(in.GetDataset())
	if err != nil {
		return nil, err
	}
	user, err := ds.User(in.GetKey())
	if err != nil {
		return nil, err
	}
	id, err := a.identity(user.Key)
	if err != nil {
		return nil, err
	}
	outcome := pb.Outcome_OUTCOME_FOUND
	token, err := a.signIn(ctx, user, id)
	if errors.Is(err, ErrUnauthenticated) {
		outcome = pb.Outcome_OUTCOME_CREATED
		token, err = a.signUp(ctx, user, id)
	}
	if err != nil {
		return nil, err
	}
	s, err := a.establish(ctx, user.Key, token)
	if err != nil {
		return nil, err
	}
	return ensured("user", user.Key, s.userID, outcome), nil
}

// signUp creates the user's account, enrolling its derived key, and returns
// the session token.
func (a *Activities) signUp(ctx context.Context, user User, id *Identity) (string, error) {
	interp, sig, err := a.sign(id, user.Content)
	if err != nil {
		return "", err
	}
	resp, err := a.client.SignUp(ctx, &v1.SignUpRequest{
		Content:        user.Content,
		Password:       id.Password,
		Interpretation: interp,
		PublicKey:      id.PublicKey,
		UserSignature:  sig,
	})
	if err != nil {
		return "", fmt.Errorf("sign up: %w", err)
	}
	return resp.GetToken(), nil
}

// EnsureTopic lists the topics as the topic's author and matches the
// dataset's name and the author's key id; it creates the topic, signed by the
// author, only when none matches.
func (a *Activities) EnsureTopic(ctx context.Context, in *pb.EnsureInput) (*pb.Ensured, error) {
	out, err := a.ensureTopic(ctx, in)
	if err != nil {
		return nil, fail("ensure topic", in.GetKey(), err)
	}
	return out, nil
}

func (a *Activities) ensureTopic(ctx context.Context, in *pb.EnsureInput) (*pb.Ensured, error) {
	ds, err := a.datasets.Get(in.GetDataset())
	if err != nil {
		return nil, err
	}
	topic, err := ds.Topic(in.GetKey())
	if err != nil {
		return nil, err
	}
	id, err := a.identity(topic.Author)
	if err != nil {
		return nil, err
	}
	return authenticated(ctx, a, ds, topic.Author, func(s session) (*pb.Ensured, error) {
		list, err := a.client.ListTopics(ctx, s.token, &v1.TopicListRequest{})
		if err != nil {
			return nil, fmt.Errorf("list topics: %w", err)
		}
		for _, it := range list.GetItems() {
			if topicMatches(it, topic.Content, id.KeyID) {
				return ensured("topic", topic.Key, it.GetId(), pb.Outcome_OUTCOME_FOUND), nil
			}
		}
		interp, sig, err := a.sign(id, topic.Content)
		if err != nil {
			return nil, err
		}
		created, err := a.client.CreateTopic(ctx, s.token, &v1.TopicCreateRequest{
			Content: topic.Content, Interpretation: interp, UserSignature: sig,
		})
		if err != nil {
			return nil, fmt.Errorf("create topic: %w", err)
		}
		return ensured("topic", topic.Key, created.GetId(), pb.Outcome_OUTCOME_CREATED), nil
	})
}

// EnsurePublication posts the publication's DOI or PMID; the API answers the
// publication already holding either, or stores a new one. It needs only some
// authenticated session, and uses the user the input names, so a user the load
// excludes never signs in. An empty or unknown user is Seed.Invalid, before
// any call to the API.
//
// The outcome is CREATED when the answer's recorded time is not before the
// moment just before the call, less a 5 second allowance for the API's clock
// reading earlier than the worker's, and FOUND otherwise: a second run
// minutes later reads FOUND.
func (a *Activities) EnsurePublication(ctx context.Context, in *pb.EnsurePublicationInput) (*pb.Ensured, error) {
	out, err := a.ensurePublication(ctx, in)
	if err != nil {
		return nil, fail("ensure publication", in.GetKey(), err)
	}
	return out, nil
}

func (a *Activities) ensurePublication(ctx context.Context, in *pb.EnsurePublicationInput) (*pb.Ensured, error) {
	ds, err := a.datasets.Get(in.GetDataset())
	if err != nil {
		return nil, err
	}
	pub, err := ds.Publication(in.GetKey())
	if err != nil {
		return nil, err
	}
	if in.GetAsUser() == "" {
		return nil, fmt.Errorf("%w: a publication needs a user to sign in as", ErrInvalid)
	}
	if _, err := ds.User(in.GetAsUser()); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return authenticated(ctx, a, ds, in.GetAsUser(), func(s session) (*pb.Ensured, error) {
		publicationID, outcome, err := a.createPublication(ctx, s, publicationRequest(pub))
		if err != nil {
			return nil, err
		}
		return ensured("publication", pub.Key, publicationID, outcome), nil
	})
}

// createPublication posts req in session s: CREATED when the answer's
// recorded time is not before the moment just before the call, less
// clockSkew, and FOUND otherwise.
func (a *Activities) createPublication(ctx context.Context, s session, req *v1.PublicationCreateRequest) (string, pb.Outcome, error) {
	cutoff := a.now().Add(-clockSkew)
	got, err := a.client.CreatePublication(ctx, s.token, req)
	if err != nil {
		return "", 0, fmt.Errorf("create publication: %w", err)
	}
	if got.GetRecorded().AsTime().Before(cutoff) {
		return got.GetId(), pb.Outcome_OUTCOME_FOUND, nil
	}
	return got.GetId(), pb.Outcome_OUTCOME_CREATED, nil
}

// EnsurePaper lists the topic's papers as the paper's author and matches the
// one that includes the publication; it creates the paper, signed by the
// author, only when there is none.
func (a *Activities) EnsurePaper(ctx context.Context, in *pb.EnsurePaperInput) (*pb.Ensured, error) {
	out, err := a.ensurePaper(ctx, in)
	if err != nil {
		return nil, fail("ensure paper", in.GetKey(), err)
	}
	return out, nil
}

func (a *Activities) ensurePaper(ctx context.Context, in *pb.EnsurePaperInput) (*pb.Ensured, error) {
	ds, err := a.datasets.Get(in.GetDataset())
	if err != nil {
		return nil, err
	}
	paper, err := ds.Paper(in.GetKey())
	if err != nil {
		return nil, err
	}
	if in.GetTopicId() == "" || in.GetPublicationId() == "" {
		return nil, fmt.Errorf("%w: a paper needs a topic id and a publication id", ErrInvalid)
	}
	id, err := a.identity(paper.Author)
	if err != nil {
		return nil, err
	}
	return authenticated(ctx, a, ds, paper.Author, func(s session) (*pb.Ensured, error) {
		paperID, outcome, err := a.findOrCreatePaper(ctx, s, id, in.GetTopicId(), in.GetPublicationId())
		if err != nil {
			return nil, err
		}
		return ensured("paper", paper.Key, paperID, outcome), nil
	})
}

// findOrCreatePaper lists the topic's papers in session s and matches the one
// that includes the publication; it creates the paper, signed as id, only
// when there is none.
func (a *Activities) findOrCreatePaper(ctx context.Context, s session, id *Identity, topicID, publicationID string) (string, pb.Outcome, error) {
	list, err := a.client.ListPapers(ctx, s.token, &v1.PaperListRequest{TopicId: topicID})
	if err != nil {
		return "", 0, fmt.Errorf("list papers: %w", err)
	}
	for _, it := range list.GetItems() {
		if paperMatches(it, publicationID) {
			return it.GetId(), pb.Outcome_OUTCOME_FOUND, nil
		}
	}
	content := &v1.Paper{TopicId: topicID, PublicationId: publicationID}
	interp, sig, err := a.sign(id, content)
	if err != nil {
		return "", 0, err
	}
	created, err := a.client.CreatePaper(ctx, s.token, &v1.PaperCreateRequest{
		TopicId: topicID, Content: content, Interpretation: interp, UserSignature: sig,
	})
	if err != nil {
		return "", 0, fmt.Errorf("create paper: %w", err)
	}
	return created.GetId(), pb.Outcome_OUTCOME_CREATED, nil
}

// EnsureProp lists the topic's props as the prop's author and matches type,
// description and the author's key id; it creates the prop, signed by the
// author, only when none matches.
func (a *Activities) EnsureProp(ctx context.Context, in *pb.EnsurePropInput) (*pb.Ensured, error) {
	out, err := a.ensureProp(ctx, in)
	if err != nil {
		return nil, fail("ensure prop", in.GetKey(), err)
	}
	return out, nil
}

func (a *Activities) ensureProp(ctx context.Context, in *pb.EnsurePropInput) (*pb.Ensured, error) {
	ds, err := a.datasets.Get(in.GetDataset())
	if err != nil {
		return nil, err
	}
	prop, err := ds.Prop(in.GetKey())
	if err != nil {
		return nil, err
	}
	if in.GetTopicId() == "" {
		return nil, fmt.Errorf("%w: a prop needs a topic id", ErrInvalid)
	}
	id, err := a.identity(prop.Author)
	if err != nil {
		return nil, err
	}
	content := proto.Clone(prop.Content).(*v1.Prop)
	content.TopicId = in.GetTopicId()
	return authenticated(ctx, a, ds, prop.Author, func(s session) (*pb.Ensured, error) {
		list, err := a.client.ListProps(ctx, s.token, &v1.PropListRequest{TopicId: in.GetTopicId()})
		if err != nil {
			return nil, fmt.Errorf("list props: %w", err)
		}
		for _, it := range list.GetItems() {
			if propMatches(it, content, id.KeyID) {
				return ensured("prop", prop.Key, it.GetId(), pb.Outcome_OUTCOME_FOUND), nil
			}
		}
		interp, sig, err := a.sign(id, content)
		if err != nil {
			return nil, err
		}
		created, err := a.client.CreateProp(ctx, s.token, &v1.PropCreateRequest{
			TopicId: in.GetTopicId(), Content: content, Interpretation: interp, UserSignature: sig,
		})
		if err != nil {
			return nil, fmt.Errorf("create prop: %w", err)
		}
		return ensured("prop", prop.Key, created.GetId(), pb.Outcome_OUTCOME_CREATED), nil
	})
}

// SetVote reads the prop's votes as the voter and compares the voter's own to
// the dataset's; it sets the vote, signed by the voter, only when it is
// absent (CREATED) or differs (UPDATED). A vote has no id of its own, so the
// Ensured has none.
func (a *Activities) SetVote(ctx context.Context, in *pb.SetVoteInput) (*pb.Ensured, error) {
	out, err := a.setVote(ctx, in)
	if err != nil {
		return nil, fail("set vote", in.GetKey(), err)
	}
	return out, nil
}

func (a *Activities) setVote(ctx context.Context, in *pb.SetVoteInput) (*pb.Ensured, error) {
	ds, err := a.datasets.Get(in.GetDataset())
	if err != nil {
		return nil, err
	}
	vote, err := ds.Vote(in.GetKey())
	if err != nil {
		return nil, err
	}
	if in.GetTopicId() == "" || in.GetPropId() == "" {
		return nil, fmt.Errorf("%w: a vote needs a topic id and a prop id", ErrInvalid)
	}
	id, err := a.identity(vote.Voter)
	if err != nil {
		return nil, err
	}
	return authenticated(ctx, a, ds, vote.Voter, func(s session) (*pb.Ensured, error) {
		content := proto.Clone(vote.Content).(*v1.Vote)
		content.TopicId = in.GetTopicId()
		content.PropId = in.GetPropId()
		content.UserId = s.userID
		list, err := a.client.ListVotes(ctx, s.token, &v1.VoteListRequest{TopicId: in.GetTopicId(), PropId: in.GetPropId()})
		if err != nil {
			return nil, fmt.Errorf("list votes: %w", err)
		}
		outcome := pb.Outcome_OUTCOME_CREATED
		if have := voteOf(list, s.userID); have != nil {
			if voteEqual(have.GetContent(), content) {
				return ensured("vote", vote.Key, "", pb.Outcome_OUTCOME_FOUND), nil
			}
			outcome = pb.Outcome_OUTCOME_UPDATED
		}
		interp, sig, err := a.sign(id, content)
		if err != nil {
			return nil, err
		}
		if _, err := a.client.SetVote(ctx, s.token, &v1.VoteSetRequest{
			TopicId: in.GetTopicId(), PropId: in.GetPropId(), Content: content, Interpretation: interp, UserSignature: sig,
		}); err != nil {
			return nil, fmt.Errorf("set vote: %w", err)
		}
		return ensured("vote", vote.Key, "", outcome), nil
	})
}
