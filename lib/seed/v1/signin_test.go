package seed_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/metacensus/library-api/go/auth"
	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/server"
	"github.com/metacensus/library-api/go/server/routes"
	"github.com/metacensus/library-api/go/service"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"go.temporal.io/sdk/temporal"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
	seed "github.com/metacensus/workers-app/lib/seed/v1"
)

// userStore holds what library-api's service reads and writes for sign-up,
// login and GetSelf, checking each as the API's Postgres store does: an
// enrolment stands only when its key_id thumbprints the key and its signature
// verifies under the participant policy; a login only when its assertion
// verifies under the enrolled key, for the challenge the service spent. Any
// other method panics on the nil Store it embeds.
type userStore struct {
	store.Store
	policy signing.Policy

	mu      sync.Mutex
	users   map[string]*v1.UserSigned // by id
	emails  map[string]bool
	keys    map[string]string // public key by key id
	ownerOf map[string]string // user id by key id
}

var _ store.Store = (*userStore)(nil)

func newUserStore(origin string) *userStore {
	return &userStore{
		policy:  signing.ParticipantPolicy(origin),
		users:   map[string]*v1.UserSigned{},
		emails:  map[string]bool{},
		keys:    map[string]string{},
		ownerOf: map[string]string{},
	}
}

func (s *userStore) CreateAccount(_ context.Context, record *v1.UserSigned, publicKey, credentialID, userHandle string) error {
	if credentialID == "" || userHandle == "" {
		return store.InvalidContent
	}
	keyID := record.GetUserSignature().GetKeyId()
	pub, err := signing.EnrolledKey(publicKey, keyID)
	if err != nil {
		return store.InvalidContent
	}
	if err := signing.VerifyUser(pub, record.GetContent(), record.GetInterpretation(), record.GetUserSignature(), s.policy); err != nil {
		return store.SignatureInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.emails[record.GetContent().GetEmail()] || s.keys[keyID] != "" {
		return store.AlreadyExists
	}
	s.users[record.GetId()] = record
	s.emails[record.GetContent().GetEmail()] = true
	s.keys[keyID] = publicKey
	s.ownerOf[keyID] = record.GetId()
	return nil
}

func (s *userStore) Authenticate(_ context.Context, keyIDs []string, challenge []byte, assertion *v1.Signature_Assertion) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, keyID := range keyIDs {
		publicKey, ok := s.keys[keyID]
		if !ok {
			continue
		}
		pub, err := signing.DecodePublicKey(publicKey)
		if err != nil {
			return "", err
		}
		if err := signing.VerifyAssertion(pub, assertion, challenge, s.policy); err != nil {
			return "", store.Unauthenticated
		}
		return s.ownerOf[keyID], nil
	}
	return "", store.Unauthenticated
}

func (s *userStore) GetUser(_ context.Context, id string) (*v1.UserSigned, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[id]
	if !ok {
		return nil, store.NotFound
	}
	return u, nil
}

// signInFS holds one user whose content library-api's sign-up validation
// accepts.
var signInFS = fstest.MapFS{
	actDataset + "/users.json": {Data: []byte(`[
	  {"key": "dana", "content": {"name": "Dana (simulated)", "email": "dana@example.org", "country": "US"}}]`)},
}

// TestEnsureUser_LibraryAPIService runs EnsureUser over the HTTP client
// against library-api's own service handlers, so the challenge it mints and
// spends, the key it recovers from the login assertion and the sign-up it
// validates are the API's, the store beneath them checking as the API's does.
// Each load is a fresh worker: no session carries from one to the next.
func TestEnsureUser_LibraryAPIService(t *testing.T) {
	tests := []struct {
		name        string
		secrets     [][]byte // one load each, in order
		origin      string   // the worker's signing origin; the API accepts actOrigin alone
		want        []pb.Outcome
		wantErrType string // of the last load
	}{
		{
			name:    "success - a first load signs up and a second logs in",
			secrets: [][]byte{actSecret, actSecret},
			origin:  actOrigin,
			want:    []pb.Outcome{pb.Outcome_OUTCOME_CREATED, pb.Outcome_OUTCOME_FOUND},
		},
		{
			name:        "error - an origin the API does not accept fails sign-up as invalid, not as a conflict",
			secrets:     [][]byte{actSecret},
			origin:      "https://other.metacensus.example",
			wantErrType: seed.ErrTypeInvalid,
		},
		{
			name:        "error - another secret's key is refused login, and its sign-up conflicts",
			secrets:     [][]byte{actSecret, fillSecret(9)},
			origin:      actOrigin,
			want:        []pb.Outcome{pb.Outcome_OUTCOME_CREATED},
			wantErrType: seed.ErrTypeConflict,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			users := newUserStore(actOrigin)
			mux := http.NewServeMux()
			service.New(service.Config{Store: users, Sessions: auth.NewMemorySessions(), Challenges: auth.NewMemoryChallenges(auth.ChallengeConfig{})}).Register(server.StdMux{ServeMux: mux}, &server.Runtime{Prefix: routes.Prefix})
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)

			for i, secret := range tt.secrets {
				got, err := ensureUserOnce(t, srv, secret, tt.origin)
				if i < len(tt.want) {
					if err != nil {
						t.Fatalf("load %d: EnsureUser: %v", i+1, err)
					}
					if got.GetKey() != "user/dana" || got.GetOutcome() != tt.want[i] || got.GetId() == "" {
						t.Errorf("load %d: EnsureUser = %v, want user/dana %v with its id", i+1, got, tt.want[i])
					}
					continue
				}
				var appErr *temporal.ApplicationError
				if !errors.As(err, &appErr) || appErr.Type() != tt.wantErrType {
					t.Fatalf("load %d: error = %v, want type %s", i+1, err, tt.wantErrType)
				}
			}
		})
	}
}

// ensureUserOnce runs EnsureUser for dana from a fresh worker deriving its
// identities from secret and signing at origin.
func ensureUserOnce(t *testing.T, srv *httptest.Server, secret []byte, origin string) (*pb.Ensured, error) {
	t.Helper()
	client, err := seed.NewHTTPClient(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ids, err := seed.NewIdentities(secret)
	if err != nil {
		t.Fatal(err)
	}
	a, err := seed.NewActivities(seed.ActivitiesConfig{
		Datasets:      seed.NewDatasets(signInFS),
		Identities:    ids,
		Client:        client,
		SigningOrigin: origin,
	})
	if err != nil {
		t.Fatal(err)
	}
	return a.EnsureUser(context.Background(), &pb.EnsureInput{Dataset: actDataset, Key: "dana"})
}
