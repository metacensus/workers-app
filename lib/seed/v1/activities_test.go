package seed_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
	seed "github.com/metacensus/workers-app/lib/seed/v1"
	seedv1 "github.com/metacensus/workers-app/mocks/seed/v1"
)

const (
	actDataset    = "v1.0.0"
	actBadDataset = "v2.0.0"
	actNoUsers    = "v3.0.0"
	actOrigin     = "https://app.metacensus.example"

	actTopicID = "topic:dpyd"
	actPubID   = "publication:pub-a"
	actPaperID = "paper:pub-a-in-dpyd"
	actPropID  = "prop:genotype"
)

var (
	actNow    = time.Date(2026, 12, 13, 9, 30, 0, 0, time.UTC)
	actSecret = bytes.Repeat([]byte{7}, seed.SecretSize)
)

// actFS holds the datasets the activities read: v1.0.0 is complete, v2.0.0
// breaks a rule, v3.0.0 has a publication and no user.
var actFS = fstest.MapFS{
	actDataset + "/users.json": {Data: []byte(`[
	  {"key": "dana", "content": {"name": "Dana (simulated)", "email": "dana@example.org"}},
	  {"key": "omar", "content": {"name": "Omar (simulated)", "email": "omar@example.org"}}]`)},
	actDataset + "/topics.json": {Data: []byte(`[
	  {"key": "dpyd", "author": "dana", "content": {"name": "DPYD", "description": "Dose and toxicity."}}]`)},
	actDataset + "/publications.json": {Data: []byte(`[{"key": "pub-a", "doi": "10.1016/x", "pmid": "12345678"}]`)},
	actDataset + "/papers.json": {Data: []byte(`[
	  {"key": "pub-a-in-dpyd", "author": "dana", "topic": "dpyd", "publication": "pub-a"}]`)},
	actDataset + "/props.json": {Data: []byte(`[
	  {"key": "genotype", "author": "dana", "topic": "dpyd", "content": {"type": "Statement", "description": "Genotype first."}}]`)},
	actDataset + "/votes.json": {Data: []byte(`[
	  {"key": "omar-on-genotype", "voter": "omar", "topic": "dpyd", "prop": "genotype", "content": {"position": "For", "explanation": "Simulated."}}]`)},

	actBadDataset + "/users.json": {Data: []byte(`not json`)},

	actNoUsers + "/publications.json": {Data: []byte(`[{"key": "pub-a", "doi": "10.1016/x", "pmid": "12345678"}]`)},
}

// The API's failures, as the HTTP client reports them.
var (
	errAPIDown         = &seed.APIError{RPC: "Test", Status: 503, Body: "down"}
	errAPIInvalid      = &seed.APIError{RPC: "Test", Status: 400, Body: "invalid"}
	errAPIUnauthorized = &seed.APIError{RPC: "Test", Status: 401, Body: "unauthorized"}
	errAPINotFound     = &seed.APIError{RPC: "Test", Status: 404, Body: "not found"}
	errAPIConflict     = &seed.APIError{RPC: "Test", Status: 409, Body: "conflict"}
)

// What the dataset's records hold, with the ids the loader fills in.
var (
	actDana = &v1.User{Name: "Dana (simulated)", Email: "dana@example.org"}

	actTopic = &v1.Topic{Name: "DPYD", Description: "Dose and toxicity."}

	// actReleaseTopic is testdata/topic.json's content.
	actReleaseTopic = &v1.Topic{Name: "Synthetic release topic", Description: "A topic only a test release defines."}

	actPaper = &v1.Paper{TopicId: actTopicID, PublicationId: actPubID}

	actProp = &v1.Prop{TopicId: actTopicID, Type: v1.Prop_Statement, Description: "Genotype first."}
)

func actVote(position v1.Vote_Position) *v1.Vote {
	return &v1.Vote{TopicId: actTopicID, PropId: actPropID, UserId: actUserID("omar"), Position: position, Explanation: "Simulated."}
}

func actToken(user string) string  { return "token-" + user }
func actUserID(user string) string { return "user:" + user }

func actIdentity(t *testing.T, user string) *seed.Identity {
	t.Helper()
	ids, err := seed.NewIdentities(actSecret)
	if err != nil {
		t.Fatalf("NewIdentities: %v", err)
	}
	id, err := ids.Derive(user)
	if err != nil {
		t.Fatalf("Derive(%q): %v", user, err)
	}
	return id
}

// actSigned reports whether sig is user's participant signature over content
// at the fixed clock, as the API verifies it.
func actSigned(t *testing.T, user string, content proto.Message, interp *v1.Interpretation, sig *v1.Signature) bool {
	t.Helper()
	id := actIdentity(t, user)
	pub, err := signing.DecodePublicKey(id.PublicKey)
	if err != nil {
		t.Errorf("DecodePublicKey: %v", err)
		return false
	}
	if sig.GetKeyId() != id.KeyID || !sig.GetTime().AsTime().Equal(actNow) {
		return false
	}
	return signing.VerifyUser(pub, content, interp, sig, signing.ParticipantPolicy(actOrigin)) == nil
}

func newActivities(t *testing.T, c seed.Client, now func() time.Time) *seed.Activities {
	t.Helper()
	ids, err := seed.NewIdentities(actSecret)
	if err != nil {
		t.Fatalf("NewIdentities: %v", err)
	}
	if now == nil {
		now = func() time.Time { return actNow }
	}
	a, err := seed.NewActivities(seed.ActivitiesConfig{
		Datasets:      seed.NewDatasets(actFS),
		Identities:    ids,
		Client:        c,
		SigningOrigin: actOrigin,
		Now:           now,
	})
	if err != nil {
		t.Fatalf("NewActivities: %v", err)
	}
	return a
}

// actChallenge is the login challenge the mocked API mints.
var actChallenge = bytes.Repeat([]byte{0xc4}, 32)

// actLoginRequest matches a login as user: an assertion over actChallenge
// that stands under user's derived key, as the API's Login verifies it.
func actLoginRequest(t *testing.T, user string) any {
	return mock.MatchedBy(func(req *v1.LoginRequest) bool {
		pub, err := signing.DecodePublicKey(actIdentity(t, user).PublicKey)
		if err != nil {
			t.Errorf("DecodePublicKey: %v", err)
			return false
		}
		return signing.VerifyAssertion(pub, req.GetAssertion(), actChallenge, signing.ParticipantPolicy(actOrigin)) == nil
	})
}

// actChallenged expects one LoginChallenge minted, then the Login of user
// over it, whose answer the caller sets.
func actChallenged(t *testing.T, m *seedv1.MockClient, user string) *seedv1.MockClient_Login_Call {
	t.Helper()
	m.EXPECT().CreateLoginChallenge(mock.Anything, mock.Anything).
		Return(&v1.LoginChallenge{Challenge: base64.RawURLEncoding.EncodeToString(actChallenge)}, nil).Once()
	return m.EXPECT().Login(mock.Anything, actLoginRequest(t, user))
}

// actLogin expects one sign-in of user, answered with token, and the read of
// its id.
func actLogin(t *testing.T, m *seedv1.MockClient, user, token string) {
	t.Helper()
	actChallenged(t, m, user).Return(&v1.Session{Token: token}, nil).Once()
	m.EXPECT().GetSelf(mock.Anything, token, mock.Anything).Return(&v1.UserSigned{Id: actUserID(user)}, nil).Once()
}

func actTopicSigned(t *testing.T, id, name, author string) *v1.TopicSigned {
	return &v1.TopicSigned{Id: id, Content: &v1.Topic{Name: name}, UserSignature: &v1.Signature{KeyId: actIdentity(t, author).KeyID}}
}

func actPaperOf(id, publicationID string) *v1.Paper {
	return &v1.Paper{Id: id, TopicId: actTopicID, PublicationId: publicationID}
}

func actPropSigned(t *testing.T, id string, typ v1.Prop_Type, description, author string) *v1.PropSigned {
	return &v1.PropSigned{Id: id, Content: &v1.Prop{TopicId: actTopicID, Type: typ, Description: description}, UserSignature: &v1.Signature{KeyId: actIdentity(t, author).KeyID}}
}

func actVoteSigned(content *v1.Vote) *v1.VoteSigned {
	return &v1.VoteSigned{Content: content}
}

var actRemoved = &v1.Removal{UserId: "user:admin"}

func actCreated(kind, key, id string) *pb.Ensured {
	return &pb.Ensured{Key: kind + "/" + key, Id: id, Outcome: pb.Outcome_OUTCOME_CREATED}
}

func actFound(kind, key, id string) *pb.Ensured {
	return &pb.Ensured{Key: kind + "/" + key, Id: id, Outcome: pb.Outcome_OUTCOME_FOUND}
}

// actRun calls one activity.
type actRun func(*seed.Activities) (*pb.Ensured, error)

func actEnsureUser(dataset, key string) actRun {
	return func(a *seed.Activities) (*pb.Ensured, error) {
		return a.EnsureUser(context.Background(), &pb.EnsureInput{Dataset: dataset, Key: key})
	}
}

func actEnsureTopic(dataset, key string) actRun { return actEnsureReleaseTopic(dataset, key, "") }

func actEnsureReleaseTopic(dataset, key, release string) actRun {
	return func(a *seed.Activities) (*pb.Ensured, error) {
		return a.EnsureTopic(context.Background(), &pb.EnsureTopicInput{Dataset: dataset, Key: key, Release: release})
	}
}

func actEnsurePublication(dataset, key, asUser string) actRun {
	return func(a *seed.Activities) (*pb.Ensured, error) {
		return a.EnsurePublication(context.Background(), &pb.EnsurePublicationInput{Dataset: dataset, Key: key, AsUser: asUser})
	}
}

func actEnsurePaper(dataset, key, topicID, publicationID string) actRun {
	return func(a *seed.Activities) (*pb.Ensured, error) {
		return a.EnsurePaper(context.Background(), &pb.EnsurePaperInput{Dataset: dataset, Key: key, TopicId: topicID, PublicationId: publicationID})
	}
}

func actEnsureProp(dataset, key, topicID string) actRun {
	return func(a *seed.Activities) (*pb.Ensured, error) {
		return a.EnsureProp(context.Background(), &pb.EnsurePropInput{Dataset: dataset, Key: key, TopicId: topicID})
	}
}

func actSetVote(dataset, key, topicID, propID string) actRun {
	return func(a *seed.Activities) (*pb.Ensured, error) {
		return a.SetVote(context.Background(), &pb.SetVoteInput{Dataset: dataset, Key: key, TopicId: topicID, PropId: propID})
	}
}

// actCase is one activity call against a double of the API.
type actCase struct {
	name      string
	call      actRun
	now       func() time.Time // the fixed clock when nil
	archives  seed.Archives    // the results bucket, at the fixed clock; none when nil
	setupMock func(t *testing.T, m *seedv1.MockClient)
	want      *pb.Ensured
	wantErr   string // the application error type; empty for success
}

// runActCases runs each case on fresh activities over a fresh double. An
// error must be an application error of the case's type, retryable only when
// that type is Seed.Unavailable.
func runActCases(t *testing.T, tests []actCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := seedv1.NewMockClient(t)
			if tt.setupMock != nil {
				tt.setupMock(t, m)
			}
			a := newActivities(t, m, tt.now)
			if tt.archives != nil {
				a = resActivities(t, m, tt.archives)
			}
			got, err := tt.call(a)
			if tt.wantErr != "" {
				var appErr *temporal.ApplicationError
				if !errors.As(err, &appErr) {
					t.Fatalf("error = %v (%T), want an application error of type %s", err, err, tt.wantErr)
				}
				if appErr.Type() != tt.wantErr {
					t.Errorf("error type = %q, want %q (%v)", appErr.Type(), tt.wantErr, err)
				}
				if want := tt.wantErr != seed.ErrTypeUnavailable; appErr.NonRetryable() != want {
					t.Errorf("NonRetryable = %v, want %v", appErr.NonRetryable(), want)
				}
				if got != nil {
					t.Errorf("result = %v, want none beside an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !proto.Equal(got, tt.want) {
				t.Errorf("result = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewActivities(t *testing.T) {
	ids, err := seed.NewIdentities(actSecret)
	if err != nil {
		t.Fatalf("NewIdentities: %v", err)
	}
	tests := []struct {
		name    string
		mutate  func(*seed.ActivitiesConfig)
		wantErr bool
	}{
		{name: "error - no datasets", mutate: func(c *seed.ActivitiesConfig) { c.Datasets = nil }, wantErr: true},
		{name: "error - no identities", mutate: func(c *seed.ActivitiesConfig) { c.Identities = nil }, wantErr: true},
		{name: "error - no client", mutate: func(c *seed.ActivitiesConfig) { c.Client = nil }, wantErr: true},
		{name: "error - no signing origin", mutate: func(c *seed.ActivitiesConfig) { c.SigningOrigin = "" }, wantErr: true},
		{name: "error - signing origin without a scheme", mutate: func(c *seed.ActivitiesConfig) { c.SigningOrigin = "app.metacensus.example" }, wantErr: true},
		{name: "error - signing origin not http or https", mutate: func(c *seed.ActivitiesConfig) { c.SigningOrigin = "ftp://app.metacensus.example" }, wantErr: true},
		{name: "error - signing origin with a path", mutate: func(c *seed.ActivitiesConfig) { c.SigningOrigin = actOrigin + "/topics" }, wantErr: true},
		{name: "success - clock defaults to time.Now", mutate: func(c *seed.ActivitiesConfig) { c.Now = nil }},
		{name: "success - injected clock", mutate: func(c *seed.ActivitiesConfig) { c.Now = func() time.Time { return actNow } }},
		{name: "success - origin with a port", mutate: func(c *seed.ActivitiesConfig) { c.SigningOrigin = "http://localhost:5173" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := seed.ActivitiesConfig{
				Datasets:      seed.NewDatasets(actFS),
				Identities:    ids,
				Client:        seedv1.NewMockClient(t),
				SigningOrigin: actOrigin,
			}
			tt.mutate(&cfg)
			got, err := seed.NewActivities(cfg)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("NewActivities = %v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewActivities: %v", err)
			}
			if got == nil {
				t.Fatal("NewActivities returned no activities and no error")
			}
		})
	}
}

func TestActivities_IndexDataset(t *testing.T) {
	tests := []struct {
		name        string
		dataset     string
		exclude     []string
		want        *pb.DatasetIndex
		wantErrType string
	}{
		{name: "error - unknown dataset", dataset: "v9.9.9", wantErrType: seed.ErrTypeUnknownDataset},
		{name: "error - dataset breaks a rule", dataset: actBadDataset, wantErrType: seed.ErrTypeInvalid},
		{
			name: "success - keys and references", dataset: actDataset,
			want: &pb.DatasetIndex{
				Users:        []string{"dana", "omar"},
				Topics:       []string{"dpyd"},
				Publications: []*pb.PublicationEntry{{Key: "pub-a", AsUser: "dana"}},
				Papers:       []*pb.PaperEntry{{Key: "pub-a-in-dpyd", Topic: "dpyd", Publication: "pub-a"}},
				Props:        []*pb.PropEntry{{Key: "genotype", Topic: "dpyd"}},
				Votes:        []*pb.VoteEntry{{Key: "omar-on-genotype", Topic: "dpyd", Prop: "genotype"}},
			},
		},
		{
			name: "success - an excluded voter and their votes are dropped", dataset: actDataset, exclude: []string{"omar"},
			want: &pb.DatasetIndex{
				Users:        []string{"dana"},
				Topics:       []string{"dpyd"},
				Publications: []*pb.PublicationEntry{{Key: "pub-a", AsUser: "dana"}},
				Papers:       []*pb.PaperEntry{{Key: "pub-a-in-dpyd", Topic: "dpyd", Publication: "pub-a"}},
				Props:        []*pb.PropEntry{{Key: "genotype", Topic: "dpyd"}},
				Excluded: []*pb.Ensured{
					{Key: "user/omar", Outcome: pb.Outcome_OUTCOME_EXCLUDED},
					{Key: "vote/omar-on-genotype", Outcome: pb.Outcome_OUTCOME_EXCLUDED},
				},
			},
		},
		{name: "error - excluded key is not a user", dataset: actDataset, exclude: []string{"nobody"}, wantErrType: seed.ErrTypeUnknownKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newActivities(t, seedv1.NewMockClient(t), nil)
			got, err := a.IndexDataset(context.Background(), &pb.IndexDatasetInput{Dataset: tt.dataset, ExcludeUsers: tt.exclude})
			if tt.wantErrType != "" {
				var appErr *temporal.ApplicationError
				if !errors.As(err, &appErr) {
					t.Fatalf("error = %v (%T), want an application error of type %s", err, err, tt.wantErrType)
				}
				if appErr.Type() != tt.wantErrType || !appErr.NonRetryable() {
					t.Errorf("error = type %q, NonRetryable %v; want type %q, non-retryable", appErr.Type(), appErr.NonRetryable(), tt.wantErrType)
				}
				return
			}
			if err != nil {
				t.Fatalf("IndexDataset: %v", err)
			}
			if !proto.Equal(got, tt.want) {
				t.Errorf("index = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestActivities_EnsureUser(t *testing.T) {
	signUp := func(t *testing.T, m *seedv1.MockClient, result *v1.Session, err error) {
		t.Helper()
		actChallenged(t, m, "dana").Return(nil, errAPIUnauthorized).Once()
		m.EXPECT().SignUp(mock.Anything, mock.MatchedBy(func(req *v1.SignUpRequest) bool {
			id := actIdentity(t, "dana")
			return proto.Equal(req.GetContent(), actDana) &&
				req.GetPublicKey() == id.PublicKey &&
				req.GetCredentialId() == id.CredentialID() &&
				req.GetUserHandle() == id.UserHandle() &&
				actSigned(t, "dana", req.GetContent(), req.GetInterpretation(), req.GetUserSignature())
		})).Return(result, err).Once()
	}
	tests := []actCase{
		{name: "error - unknown dataset", call: actEnsureUser("v9.9.9", "dana"), wantErr: seed.ErrTypeUnknownDataset},
		{name: "error - unknown key", call: actEnsureUser(actDataset, "nobody"), wantErr: seed.ErrTypeUnknownKey},
		{
			name: "success - signed up already", call: actEnsureUser(actDataset, "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) { actLogin(t, m, "dana", actToken("dana")) },
			want:      actFound("user", "dana", actUserID("dana")),
		},
		{
			name: "success - signs up when sign-in answers 401", call: actEnsureUser(actDataset, "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				signUp(t, m, &v1.Session{Token: actToken("dana")}, nil)
				m.EXPECT().GetSelf(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.UserSigned{Id: actUserID("dana")}, nil).Once()
			},
			want: actCreated("user", "dana", actUserID("dana")),
		},
		{
			name: "error - login challenge unavailable", call: actEnsureUser(actDataset, "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				m.EXPECT().CreateLoginChallenge(mock.Anything, mock.Anything).Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - login challenge not base64url", call: actEnsureUser(actDataset, "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				m.EXPECT().CreateLoginChallenge(mock.Anything, mock.Anything).Return(&v1.LoginChallenge{Challenge: "not base64!"}, nil).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - login challenge empty", call: actEnsureUser(actDataset, "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				m.EXPECT().CreateLoginChallenge(mock.Anything, mock.Anything).Return(&v1.LoginChallenge{}, nil).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - sign-in unavailable", call: actEnsureUser(actDataset, "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "dana").Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - sign-in invalid", call: actEnsureUser(actDataset, "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "dana").Return(nil, errAPIInvalid).Once()
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - sign-up conflicts with an email under another key", call: actEnsureUser(actDataset, "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) { signUp(t, m, nil, errAPIConflict) },
			wantErr:   seed.ErrTypeConflict,
		},
		{
			name: "error - sign-up invalid", call: actEnsureUser(actDataset, "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) { signUp(t, m, nil, errAPIInvalid) },
			wantErr:   seed.ErrTypeInvalid,
		},
		{
			name: "error - sign-up unavailable", call: actEnsureUser(actDataset, "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) { signUp(t, m, nil, errAPIDown) },
			wantErr:   seed.ErrTypeUnavailable,
		},
		{
			name: "error - get self unavailable", call: actEnsureUser(actDataset, "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "dana").Return(&v1.Session{Token: actToken("dana")}, nil).Once()
				m.EXPECT().GetSelf(mock.Anything, actToken("dana"), mock.Anything).Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
	}
	runActCases(t, tests)
}

func TestActivities_EnsureTopic(t *testing.T) {
	listTopics := func(m *seedv1.MockClient, items ...*v1.TopicSigned) {
		m.EXPECT().ListTopics(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.TopicList{Items: items}, nil).Once()
	}
	createTopic := func(t *testing.T, m *seedv1.MockClient, result *v1.TopicSigned, err error) {
		t.Helper()
		m.EXPECT().CreateTopic(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.TopicCreateRequest) bool {
			return proto.Equal(req.GetContent(), actTopic) &&
				actSigned(t, "dana", req.GetContent(), req.GetInterpretation(), req.GetUserSignature())
		})).Return(result, err).Once()
	}
	login := func(t *testing.T, m *seedv1.MockClient) { actLogin(t, m, "dana", actToken("dana")) }
	release := resArchives{resZipWithTopic(t, resTopic(t))}
	ensureRelease := actEnsureReleaseTopic(actDataset, "synthetic-release", resKey)

	tests := []actCase{
		{name: "error - unknown dataset", call: actEnsureTopic("v9.9.9", "dpyd"), wantErr: seed.ErrTypeUnknownDataset},
		{name: "error - unknown key", call: actEnsureTopic(actDataset, "nobody"), wantErr: seed.ErrTypeUnknownKey},
		{name: "error - a key that is not the release's topic", call: actEnsureReleaseTopic(actDataset, "dpyd", resKey), archives: release, wantErr: seed.ErrTypeInvalid},
		{name: "error - unknown release", call: actEnsureReleaseTopic(actDataset, "synthetic-release", "nope"), archives: release, wantErr: seed.ErrTypeUnknownKey},
		{name: "error - no results bucket", call: ensureRelease, wantErr: seed.ErrTypeInvalid},
		{
			name: "success - topic already there", call: actEnsureTopic(actDataset, "dpyd"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listTopics(m,
					actTopicSigned(t, "topic:other", "Other", "dana"),
					actTopicSigned(t, "topic:imposter", "DPYD", "omar"),
					&v1.TopicSigned{Id: "topic:removed", Content: nil, Removal: actRemoved, UserSignature: &v1.Signature{KeyId: actIdentity(t, "dana").KeyID}},
					actTopicSigned(t, actTopicID, "DPYD", "dana"),
				)
			},
			want: actFound("topic", "dpyd", actTopicID),
		},
		{
			name: "success - creates the topic when no record matches", call: actEnsureTopic(actDataset, "dpyd"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				removed := actTopicSigned(t, "topic:removed", "DPYD", "dana")
				removed.Removal = actRemoved
				listTopics(m,
					actTopicSigned(t, "topic:other", "Other", "dana"),
					actTopicSigned(t, "topic:imposter", "DPYD", "omar"),
					removed,
				)
				createTopic(t, m, &v1.TopicSigned{Id: actTopicID}, nil)
			},
			want: actCreated("topic", "dpyd", actTopicID),
		},
		{
			name: "success - creates the release's topic, signed by its author", call: ensureRelease, archives: release,
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "omar", actToken("omar"))
				m.EXPECT().ListTopics(mock.Anything, actToken("omar"), mock.Anything).
					Return(&v1.TopicList{Items: []*v1.TopicSigned{actTopicSigned(t, "topic:imposter", actReleaseTopic.GetName(), "dana")}}, nil).Once()
				m.EXPECT().CreateTopic(mock.Anything, actToken("omar"), mock.MatchedBy(func(req *v1.TopicCreateRequest) bool {
					return proto.Equal(req.GetContent(), actReleaseTopic) &&
						actSigned(t, "omar", req.GetContent(), req.GetInterpretation(), req.GetUserSignature())
				})).Return(&v1.TopicSigned{Id: "topic:release"}, nil).Once()
			},
			want: actCreated("topic", "synthetic-release", "topic:release"),
		},
		{
			name: "success - finds the release's topic by its name and author", call: ensureRelease, archives: release,
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "omar", actToken("omar"))
				m.EXPECT().ListTopics(mock.Anything, actToken("omar"), mock.Anything).Return(&v1.TopicList{Items: []*v1.TopicSigned{
					actTopicSigned(t, "topic:imposter", actReleaseTopic.GetName(), "dana"),
					actTopicSigned(t, "topic:release", actReleaseTopic.GetName(), "omar"),
				}}, nil).Once()
			},
			want: actFound("topic", "synthetic-release", "topic:release"),
		},
		{
			name: "error - sign-in unavailable", call: actEnsureTopic(actDataset, "dpyd"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "dana").Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - list unavailable", call: actEnsureTopic(actDataset, "dpyd"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				m.EXPECT().ListTopics(mock.Anything, actToken("dana"), mock.Anything).Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - create invalid", call: actEnsureTopic(actDataset, "dpyd"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listTopics(m)
				createTopic(t, m, nil, errAPIInvalid)
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - create conflicts", call: actEnsureTopic(actDataset, "dpyd"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listTopics(m)
				createTopic(t, m, nil, errAPIConflict)
			},
			wantErr: seed.ErrTypeConflict,
		},
		{
			name: "error - create unavailable", call: actEnsureTopic(actDataset, "dpyd"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listTopics(m)
				createTopic(t, m, nil, errAPIDown)
			},
			wantErr: seed.ErrTypeUnavailable,
		},
	}
	runActCases(t, tests)
}

func TestActivities_EnsurePublication(t *testing.T) {
	login := func(t *testing.T, m *seedv1.MockClient) { actLogin(t, m, "dana", actToken("dana")) }
	createPublication := func(m *seedv1.MockClient, result *v1.Publication, err error) {
		m.EXPECT().CreatePublication(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.PublicationCreateRequest) bool {
			return req.GetIdentifier().GetScheme() == v1.Identifier_Pmid && req.GetIdentifier().GetValue() == "12345678"
		})).Return(result, err).Once()
	}
	recordedAt := func(at time.Time) *v1.Publication {
		return &v1.Publication{Id: actPubID, Recorded: timestamppb.New(at)}
	}

	tests := []actCase{
		{name: "error - unknown dataset", call: actEnsurePublication("v9.9.9", "pub-a", "dana"), wantErr: seed.ErrTypeUnknownDataset},
		{name: "error - unknown key", call: actEnsurePublication(actDataset, "nobody", "dana"), wantErr: seed.ErrTypeUnknownKey},
		{name: "error - no user to sign in as", call: actEnsurePublication(actDataset, "pub-a", ""), wantErr: seed.ErrTypeInvalid},
		{name: "error - user to sign in as is not the dataset's", call: actEnsurePublication(actDataset, "pub-a", "nobody"), wantErr: seed.ErrTypeInvalid},
		{name: "error - dataset has no user to sign in as", call: actEnsurePublication(actNoUsers, "pub-a", "dana"), wantErr: seed.ErrTypeInvalid},
		{
			name: "success - signed in as the user the input names", call: actEnsurePublication(actDataset, "pub-a", "omar"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "omar", actToken("omar"))
				m.EXPECT().CreatePublication(mock.Anything, actToken("omar"), mock.MatchedBy(func(req *v1.PublicationCreateRequest) bool {
					return req.GetIdentifier().GetScheme() == v1.Identifier_Pmid && req.GetIdentifier().GetValue() == "12345678"
				})).Return(recordedAt(actNow), nil).Once()
			},
			want: actCreated("publication", "pub-a", actPubID),
		},
		{
			name: "success - recorded by this call", call: actEnsurePublication(actDataset, "pub-a", "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				createPublication(m, recordedAt(actNow), nil)
			},
			want: actCreated("publication", "pub-a", actPubID),
		},
		{
			name: "success - recorded by an API clock 5 seconds behind", call: actEnsurePublication(actDataset, "pub-a", "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				createPublication(m, recordedAt(actNow.Add(-5*time.Second)), nil)
			},
			want: actCreated("publication", "pub-a", actPubID),
		},
		{
			name: "success - recorded just beyond the clock allowance", call: actEnsurePublication(actDataset, "pub-a", "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				createPublication(m, recordedAt(actNow.Add(-5*time.Second-time.Millisecond)), nil)
			},
			want: actFound("publication", "pub-a", actPubID),
		},
		{
			name: "success - recorded by an earlier run", call: actEnsurePublication(actDataset, "pub-a", "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				createPublication(m, recordedAt(actNow.Add(-time.Hour)), nil)
			},
			want: actFound("publication", "pub-a", actPubID),
		},
		{
			name: "success - no recorded time reads as found", call: actEnsurePublication(actDataset, "pub-a", "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				createPublication(m, &v1.Publication{Id: actPubID}, nil)
			},
			want: actFound("publication", "pub-a", actPubID),
		},
		{
			name: "error - sign-in unavailable", call: actEnsurePublication(actDataset, "pub-a", "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "dana").Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - provider does not know the publication", call: actEnsurePublication(actDataset, "pub-a", "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				createPublication(m, nil, errAPINotFound)
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - DOI and PMID name different works", call: actEnsurePublication(actDataset, "pub-a", "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				createPublication(m, nil, errAPIInvalid)
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - create unavailable", call: actEnsurePublication(actDataset, "pub-a", "dana"),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				createPublication(m, nil, errAPIDown)
			},
			wantErr: seed.ErrTypeUnavailable,
		},
	}
	runActCases(t, tests)
}

func TestActivities_EnsurePaper(t *testing.T) {
	login := func(t *testing.T, m *seedv1.MockClient) { actLogin(t, m, "dana", actToken("dana")) }
	listPapers := func(m *seedv1.MockClient, items ...*v1.Paper) {
		m.EXPECT().ListPapers(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.PaperListRequest) bool {
			return req.GetTopicId() == actTopicID
		})).Return(&v1.PaperList{Items: items}, nil).Once()
	}
	createPaper := func(t *testing.T, m *seedv1.MockClient, result *v1.Paper, err error) {
		t.Helper()
		m.EXPECT().CreatePaper(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.PaperCreateRequest) bool {
			return req.GetTopicId() == actTopicID && req.GetPublicationId() == actPubID
		})).Return(result, err).Once()
	}

	tests := []actCase{
		{name: "error - unknown dataset", call: actEnsurePaper("v9.9.9", "pub-a-in-dpyd", actTopicID, actPubID), wantErr: seed.ErrTypeUnknownDataset},
		{name: "error - unknown key", call: actEnsurePaper(actDataset, "nobody", actTopicID, actPubID), wantErr: seed.ErrTypeUnknownKey},
		{name: "error - no topic id", call: actEnsurePaper(actDataset, "pub-a-in-dpyd", "", actPubID), wantErr: seed.ErrTypeInvalid},
		{name: "error - no publication id", call: actEnsurePaper(actDataset, "pub-a-in-dpyd", actTopicID, ""), wantErr: seed.ErrTypeInvalid},
		{
			name: "success - paper already there", call: actEnsurePaper(actDataset, "pub-a-in-dpyd", actTopicID, actPubID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listPapers(m, actPaperOf("paper:other", "publication:other"), actPaperOf(actPaperID, actPubID))
			},
			want: actFound("paper", "pub-a-in-dpyd", actPaperID),
		},
		{
			name: "success - creates the paper when none is of the publication", call: actEnsurePaper(actDataset, "pub-a-in-dpyd", actTopicID, actPubID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listPapers(m, actPaperOf("paper:other", "publication:other"))
				createPaper(t, m, &v1.Paper{Id: actPaperID}, nil)
			},
			want: actCreated("paper", "pub-a-in-dpyd", actPaperID),
		},
		{
			name: "error - sign-in unavailable", call: actEnsurePaper(actDataset, "pub-a-in-dpyd", actTopicID, actPubID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "dana").Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - list unavailable", call: actEnsurePaper(actDataset, "pub-a-in-dpyd", actTopicID, actPubID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				m.EXPECT().ListPapers(mock.Anything, actToken("dana"), mock.Anything).Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - create invalid", call: actEnsurePaper(actDataset, "pub-a-in-dpyd", actTopicID, actPubID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listPapers(m)
				createPaper(t, m, nil, errAPIInvalid)
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - create conflicts", call: actEnsurePaper(actDataset, "pub-a-in-dpyd", actTopicID, actPubID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listPapers(m)
				createPaper(t, m, nil, errAPIConflict)
			},
			wantErr: seed.ErrTypeConflict,
		},
		{
			name: "error - create unavailable", call: actEnsurePaper(actDataset, "pub-a-in-dpyd", actTopicID, actPubID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listPapers(m)
				createPaper(t, m, nil, errAPIDown)
			},
			wantErr: seed.ErrTypeUnavailable,
		},
	}
	runActCases(t, tests)
}

func TestActivities_EnsureProp(t *testing.T) {
	login := func(t *testing.T, m *seedv1.MockClient) { actLogin(t, m, "dana", actToken("dana")) }
	listProps := func(m *seedv1.MockClient, items ...*v1.PropSigned) {
		m.EXPECT().ListProps(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.PropListRequest) bool {
			return req.GetTopicId() == actTopicID
		})).Return(&v1.PropList{Items: items}, nil).Once()
	}
	createProp := func(t *testing.T, m *seedv1.MockClient, result *v1.PropSigned, err error) {
		t.Helper()
		m.EXPECT().CreateProp(mock.Anything, actToken("dana"), mock.MatchedBy(func(req *v1.PropCreateRequest) bool {
			return req.GetTopicId() == actTopicID && proto.Equal(req.GetContent(), actProp) &&
				actSigned(t, "dana", req.GetContent(), req.GetInterpretation(), req.GetUserSignature())
		})).Return(result, err).Once()
	}
	// nonMatching are records that each differ from the dataset's prop in one
	// field the match reads.
	nonMatching := func(t *testing.T) []*v1.PropSigned {
		removed := actPropSigned(t, "prop:removed", v1.Prop_Statement, "Genotype first.", "dana")
		removed.Removal = actRemoved
		return []*v1.PropSigned{
			actPropSigned(t, "prop:type", v1.Prop_TopicQuestion, "Genotype first.", "dana"),
			actPropSigned(t, "prop:text", v1.Prop_Statement, "Genotype later.", "dana"),
			actPropSigned(t, "prop:author", v1.Prop_Statement, "Genotype first.", "omar"),
			removed,
		}
	}

	tests := []actCase{
		{name: "error - unknown dataset", call: actEnsureProp("v9.9.9", "genotype", actTopicID), wantErr: seed.ErrTypeUnknownDataset},
		{name: "error - unknown key", call: actEnsureProp(actDataset, "nobody", actTopicID), wantErr: seed.ErrTypeUnknownKey},
		{name: "error - no topic id", call: actEnsureProp(actDataset, "genotype", ""), wantErr: seed.ErrTypeInvalid},
		{
			name: "success - prop already there", call: actEnsureProp(actDataset, "genotype", actTopicID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listProps(m, append(nonMatching(t), actPropSigned(t, actPropID, v1.Prop_Statement, "Genotype first.", "dana"))...)
			},
			want: actFound("prop", "genotype", actPropID),
		},
		{
			name: "success - creates the prop when no record matches", call: actEnsureProp(actDataset, "genotype", actTopicID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listProps(m, nonMatching(t)...)
				createProp(t, m, &v1.PropSigned{Id: actPropID}, nil)
			},
			want: actCreated("prop", "genotype", actPropID),
		},
		{
			name: "error - sign-in unavailable", call: actEnsureProp(actDataset, "genotype", actTopicID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "dana").Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - topic not found", call: actEnsureProp(actDataset, "genotype", actTopicID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				m.EXPECT().ListProps(mock.Anything, actToken("dana"), mock.Anything).Return(nil, errAPINotFound).Once()
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - list unavailable", call: actEnsureProp(actDataset, "genotype", actTopicID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				m.EXPECT().ListProps(mock.Anything, actToken("dana"), mock.Anything).Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - create invalid", call: actEnsureProp(actDataset, "genotype", actTopicID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listProps(m)
				createProp(t, m, nil, errAPIInvalid)
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - create conflicts", call: actEnsureProp(actDataset, "genotype", actTopicID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listProps(m)
				createProp(t, m, nil, errAPIConflict)
			},
			wantErr: seed.ErrTypeConflict,
		},
		{
			name: "error - create unavailable", call: actEnsureProp(actDataset, "genotype", actTopicID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listProps(m)
				createProp(t, m, nil, errAPIDown)
			},
			wantErr: seed.ErrTypeUnavailable,
		},
	}
	runActCases(t, tests)
}

func TestActivities_SetVote(t *testing.T) {
	login := func(t *testing.T, m *seedv1.MockClient) { actLogin(t, m, "omar", actToken("omar")) }
	listVotes := func(m *seedv1.MockClient, items ...*v1.VoteSigned) {
		m.EXPECT().ListVotes(mock.Anything, actToken("omar"), mock.MatchedBy(func(req *v1.VoteListRequest) bool {
			return req.GetTopicId() == actTopicID && req.GetPropId() == actPropID
		})).Return(&v1.VoteList{Items: items}, nil).Once()
	}
	setVote := func(t *testing.T, m *seedv1.MockClient, err error) {
		t.Helper()
		m.EXPECT().SetVote(mock.Anything, actToken("omar"), mock.MatchedBy(func(req *v1.VoteSetRequest) bool {
			return req.GetTopicId() == actTopicID && req.GetPropId() == actPropID &&
				proto.Equal(req.GetContent(), actVote(v1.Vote_For)) &&
				actSigned(t, "omar", req.GetContent(), req.GetInterpretation(), req.GetUserSignature())
		})).Return(&v1.VoteSigned{}, err).Once()
	}
	// others is a vote of another user, which never matches the voter's.
	others := actVoteSigned(&v1.Vote{TopicId: actTopicID, PropId: actPropID, UserId: actUserID("dana"), Position: v1.Vote_Against})

	tests := []actCase{
		{name: "error - unknown dataset", call: actSetVote("v9.9.9", "omar-on-genotype", actTopicID, actPropID), wantErr: seed.ErrTypeUnknownDataset},
		{name: "error - unknown key", call: actSetVote(actDataset, "nobody", actTopicID, actPropID), wantErr: seed.ErrTypeUnknownKey},
		{name: "error - no topic id", call: actSetVote(actDataset, "omar-on-genotype", "", actPropID), wantErr: seed.ErrTypeInvalid},
		{name: "error - no prop id", call: actSetVote(actDataset, "omar-on-genotype", actTopicID, ""), wantErr: seed.ErrTypeInvalid},
		{
			name: "success - vote already as the dataset holds it", call: actSetVote(actDataset, "omar-on-genotype", actTopicID, actPropID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listVotes(m, others, actVoteSigned(actVote(v1.Vote_For)))
			},
			want: actFound("vote", "omar-on-genotype", ""),
		},
		{
			name: "success - sets the vote when the voter has none", call: actSetVote(actDataset, "omar-on-genotype", actTopicID, actPropID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listVotes(m, others)
				setVote(t, m, nil)
			},
			want: actCreated("vote", "omar-on-genotype", ""),
		},
		{
			name: "success - a removed vote counts as none", call: actSetVote(actDataset, "omar-on-genotype", actTopicID, actPropID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				removed := actVoteSigned(actVote(v1.Vote_For))
				removed.Removal = actRemoved
				listVotes(m, removed)
				setVote(t, m, nil)
			},
			want: actCreated("vote", "omar-on-genotype", ""),
		},
		{
			name: "success - sets the vote again when its position differs", call: actSetVote(actDataset, "omar-on-genotype", actTopicID, actPropID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listVotes(m, others, actVoteSigned(actVote(v1.Vote_Against)))
				setVote(t, m, nil)
			},
			want: &pb.Ensured{Key: "vote/omar-on-genotype", Outcome: pb.Outcome_OUTCOME_UPDATED},
		},
		{
			name: "success - sets the vote again when its explanation differs", call: actSetVote(actDataset, "omar-on-genotype", actTopicID, actPropID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				changed := actVote(v1.Vote_For)
				changed.Explanation = "Another reason."
				listVotes(m, actVoteSigned(changed))
				setVote(t, m, nil)
			},
			want: &pb.Ensured{Key: "vote/omar-on-genotype", Outcome: pb.Outcome_OUTCOME_UPDATED},
		},
		{
			name: "error - sign-in unavailable", call: actSetVote(actDataset, "omar-on-genotype", actTopicID, actPropID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "omar").Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - list unavailable", call: actSetVote(actDataset, "omar-on-genotype", actTopicID, actPropID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				m.EXPECT().ListVotes(mock.Anything, actToken("omar"), mock.Anything).Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - set invalid", call: actSetVote(actDataset, "omar-on-genotype", actTopicID, actPropID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listVotes(m)
				setVote(t, m, errAPIInvalid)
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - set conflicts", call: actSetVote(actDataset, "omar-on-genotype", actTopicID, actPropID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listVotes(m)
				setVote(t, m, errAPIConflict)
			},
			wantErr: seed.ErrTypeConflict,
		},
		{
			name: "error - set unavailable", call: actSetVote(actDataset, "omar-on-genotype", actTopicID, actPropID),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				login(t, m)
				listVotes(m)
				setVote(t, m, errAPIDown)
			},
			wantErr: seed.ErrTypeUnavailable,
		},
	}
	runActCases(t, tests)
}

// TestActivities_Sessions holds how activities share a user's session and
// recover from a token the API stops accepting.
func TestActivities_Sessions(t *testing.T) {
	matchingTopic := func(t *testing.T) *v1.TopicList {
		return &v1.TopicList{Items: []*v1.TopicSigned{actTopicSigned(t, actTopicID, "DPYD", "dana")}}
	}
	twice := func(first, second actRun) actRun {
		return func(a *seed.Activities) (*pb.Ensured, error) {
			if _, err := first(a); err != nil {
				return nil, err
			}
			return second(a)
		}
	}
	topic := actEnsureTopic(actDataset, "dpyd")

	tests := []actCase{
		{
			name: "success - the second activity of a user reuses its session", call: twice(topic, topic),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "dana", actToken("dana"))
				m.EXPECT().ListTopics(mock.Anything, actToken("dana"), mock.Anything).Return(matchingTopic(t), nil).Twice()
			},
			want: actFound("topic", "dpyd", actTopicID),
		},
		{
			name: "success - the session EnsureUser makes serves the activities after it", call: twice(actEnsureUser(actDataset, "dana"), topic),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "dana", actToken("dana"))
				m.EXPECT().ListTopics(mock.Anything, actToken("dana"), mock.Anything).Return(matchingTopic(t), nil).Once()
			},
			want: actFound("topic", "dpyd", actTopicID),
		},
		{
			name: "success - a user's session is not another's", call: twice(topic, actSetVote(actDataset, "omar-on-genotype", actTopicID, actPropID)),
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "dana", actToken("dana"))
				m.EXPECT().ListTopics(mock.Anything, actToken("dana"), mock.Anything).Return(matchingTopic(t), nil).Once()
				actLogin(t, m, "omar", actToken("omar"))
				m.EXPECT().ListVotes(mock.Anything, actToken("omar"), mock.Anything).Return(&v1.VoteList{Items: []*v1.VoteSigned{
					actVoteSigned(actVote(v1.Vote_For)),
				}}, nil).Once()
			},
			want: actFound("vote", "omar-on-genotype", ""),
		},
		{
			name: "success - signs in again once on 401 and runs the call again", call: topic,
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "dana", "token-old")
				m.EXPECT().ListTopics(mock.Anything, "token-old", mock.Anything).Return(nil, errAPIUnauthorized).Once()
				actLogin(t, m, "dana", "token-new")
				m.EXPECT().ListTopics(mock.Anything, "token-new", mock.Anything).Return(matchingTopic(t), nil).Once()
			},
			want: actFound("topic", "dpyd", actTopicID),
		},
		{
			name: "success - a 401 on the create signs in again and finds the topic its first try made", call: topic,
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "dana", "token-old")
				m.EXPECT().ListTopics(mock.Anything, "token-old", mock.Anything).Return(&v1.TopicList{}, nil).Once()
				m.EXPECT().CreateTopic(mock.Anything, "token-old", mock.Anything).Return(nil, errAPIUnauthorized).Once()
				actLogin(t, m, "dana", "token-new")
				m.EXPECT().ListTopics(mock.Anything, "token-new", mock.Anything).Return(matchingTopic(t), nil).Once()
			},
			want: actFound("topic", "dpyd", actTopicID),
		},
		{
			name: "error - 401 again after signing in again", call: topic,
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "dana", "token-old")
				m.EXPECT().ListTopics(mock.Anything, "token-old", mock.Anything).Return(nil, errAPIUnauthorized).Once()
				actLogin(t, m, "dana", "token-new")
				m.EXPECT().ListTopics(mock.Anything, "token-new", mock.Anything).Return(nil, errAPIUnauthorized).Once()
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - sign-in refused", call: topic,
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "dana").Return(nil, errAPIUnauthorized).Once()
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - signing in again unavailable", call: topic,
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "dana", "token-old")
				m.EXPECT().ListTopics(mock.Anything, "token-old", mock.Anything).Return(nil, errAPIUnauthorized).Once()
				actChallenged(t, m, "dana").Return(nil, errAPIDown).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - sign-in answers no token", call: topic,
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "dana").Return(&v1.Session{}, nil).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
		{
			name: "error - get self answers no user id", call: topic,
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "dana").Return(&v1.Session{Token: actToken("dana")}, nil).Once()
				m.EXPECT().GetSelf(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.UserSigned{}, nil).Once()
			},
			wantErr: seed.ErrTypeUnavailable,
		},
	}
	runActCases(t, tests)
}

// TestActivities_Sign holds that a signature the API cannot be sent fails the
// activity without a retry and without a write.
func TestActivities_Sign(t *testing.T) {
	zero := func() time.Time { return time.Time{} }
	tests := []actCase{
		{
			name: "error - clock reads zero at sign-up", call: actEnsureUser(actDataset, "dana"), now: zero,
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actChallenged(t, m, "dana").Return(nil, errAPIUnauthorized).Once()
			},
			wantErr: seed.ErrTypeInvalid,
		},
		{
			name: "error - clock reads zero at create", call: actEnsureTopic(actDataset, "dpyd"), now: zero,
			setupMock: func(t *testing.T, m *seedv1.MockClient) {
				actLogin(t, m, "dana", actToken("dana"))
				m.EXPECT().ListTopics(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.TopicList{}, nil).Once()
			},
			wantErr: seed.ErrTypeInvalid,
		},
	}
	runActCases(t, tests)
}

// TestActivities_Concurrent holds that activities of one user running at once
// share the session cache safely; run it under -race.
func TestActivities_Concurrent(t *testing.T) {
	tests := []struct {
		name    string
		callers int
	}{
		{name: "success - activities of one user at once", callers: 16},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := seedv1.NewMockClient(t)
			m.EXPECT().CreateLoginChallenge(mock.Anything, mock.Anything).
				Return(&v1.LoginChallenge{Challenge: base64.RawURLEncoding.EncodeToString(actChallenge)}, nil).Maybe()
			m.EXPECT().Login(mock.Anything, actLoginRequest(t, "dana")).Return(&v1.Session{Token: actToken("dana")}, nil).Maybe()
			m.EXPECT().GetSelf(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.UserSigned{Id: actUserID("dana")}, nil).Maybe()
			m.EXPECT().ListTopics(mock.Anything, actToken("dana"), mock.Anything).Return(&v1.TopicList{Items: []*v1.TopicSigned{
				actTopicSigned(t, actTopicID, "DPYD", "dana"),
			}}, nil).Times(tt.callers)
			a := newActivities(t, m, nil)

			var wg sync.WaitGroup
			errs := make(chan error, tt.callers)
			for range tt.callers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					got, err := actEnsureTopic(actDataset, "dpyd")(a)
					if err == nil && !proto.Equal(got, actFound("topic", "dpyd", actTopicID)) {
						err = errors.New("unexpected result " + got.String())
					}
					errs <- err
				}()
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
}
