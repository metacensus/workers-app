package seed

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
)

// session is one simulated user's signed-in state: the bearer token and the
// user's id, which a vote carries.
type session struct {
	token, userID string
}

// sessionCache holds each user's session by dataset key, in worker memory
// only: a token never enters a workflow's input, result or history. The zero
// value is ready to use and safe for concurrent use.
type sessionCache struct {
	mu     sync.Mutex
	byUser map[string]session
}

func (c *sessionCache) get(userKey string) (session, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.byUser[userKey]
	return s, ok
}

func (c *sessionCache) put(userKey string, s session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byUser == nil {
		c.byUser = map[string]session{}
	}
	c.byUser[userKey] = s
}

// signIn takes a fresh LoginChallenge, answers it with an assertion from id's
// key at the activities' origin, and returns the session token Login answers.
// A challenge is spent by the Login that carries it, so each call takes its
// own.
func (a *Activities) signIn(ctx context.Context, id *Identity) (string, error) {
	ch, err := a.client.CreateLoginChallenge(ctx, &v1.LoginChallengeCreateRequest{})
	if err != nil {
		return "", fmt.Errorf("create login challenge: %w", err)
	}
	challenge, err := base64.RawURLEncoding.DecodeString(ch.GetChallenge())
	if err != nil || len(challenge) == 0 {
		return "", fmt.Errorf("%w: the API answered no base64url login challenge", ErrUnavailable)
	}
	assertion, err := id.Login(challenge, a.origin)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	resp, err := a.client.Login(ctx, &v1.LoginRequest{Assertion: assertion})
	if err != nil {
		return "", fmt.Errorf("log in: %w", err)
	}
	return resp.GetToken(), nil
}

// establish asks the API who token belongs to and caches the session for
// userKey, replacing any earlier one.
func (a *Activities) establish(ctx context.Context, userKey, token string) (session, error) {
	if token == "" {
		return session{}, fmt.Errorf("%w: the API answered no session token", ErrUnavailable)
	}
	self, err := a.client.GetSelf(ctx, token, &v1.SelfGetRequest{})
	if err != nil {
		return session{}, fmt.Errorf("get self: %w", err)
	}
	if self.GetId() == "" {
		return session{}, fmt.Errorf("%w: the API answered no user id", ErrUnavailable)
	}
	s := session{token: token, userID: self.GetId()}
	a.sessions.put(userKey, s)
	return s, nil
}

// login signs the user in with its derived key, reads its id, and caches the
// session.
func (a *Activities) login(ctx context.Context, ds *Dataset, userKey string) (session, error) {
	if _, err := ds.User(userKey); err != nil {
		return session{}, err
	}
	id, err := a.identity(userKey)
	if err != nil {
		return session{}, err
	}
	token, err := a.signIn(ctx, id)
	if err != nil {
		return session{}, err
	}
	return a.establish(ctx, userKey, token)
}

// authenticated runs call with userKey's cached session, signing in first when
// there is none. When call answers ErrUnauthenticated it signs in again once
// and runs call once more, so call must be safe to run twice.
func authenticated[T any](ctx context.Context, a *Activities, ds *Dataset, userKey string, call func(session) (T, error)) (T, error) {
	var zero T
	s, ok := a.sessions.get(userKey)
	if !ok {
		var err error
		if s, err = a.login(ctx, ds, userKey); err != nil {
			return zero, err
		}
	}
	out, err := call(s)
	if !errors.Is(err, ErrUnauthenticated) {
		return out, err
	}
	if s, err = a.login(ctx, ds, userKey); err != nil {
		return zero, err
	}
	return call(s)
}
