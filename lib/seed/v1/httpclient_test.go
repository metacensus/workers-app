package seed

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/metacensus/library-api/go/contract"
	"github.com/metacensus/library-api/go/kit"
	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/server/routes"
	"google.golang.org/protobuf/proto"
)

const (
	testTopicID = "topic:019b1d7e-52a4-7c31-9e0b-6f2d4a8c1b07"
	testPropID  = "prop:019b1d7e-52a4-7c31-9e0b-6f2d4a8c1b08"
	testToken   = "tok-123"
)

// seen is what the test server received.
type seen struct {
	hits   int
	method string
	path   string
	query  string
	auth   string
	accept string
	ctype  string
	body   []byte
}

func newTestServer(t *testing.T, status int, resp string) (*httptest.Server, *seen) {
	t.Helper()
	s := &seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits++
		s.method = r.Method
		s.path = r.URL.EscapedPath()
		s.query = r.URL.RawQuery
		s.auth = r.Header.Get("Authorization")
		s.accept = r.Header.Get("Accept")
		s.ctype = r.Header.Get("Content-Type")
		var err error
		if s.body, err = kit.ReadAll(r.Body, 1<<20); err != nil {
			t.Errorf("read request body: %v", err)
		}
		w.WriteHeader(status)
		if _, err := io.WriteString(w, resp); err != nil {
			t.Errorf("write response: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, s
}

func marshalString(t *testing.T, m proto.Message) string {
	t.Helper()
	b, err := contract.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNewHTTPClient(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		wantErr bool
	}{
		{name: "error - empty", baseURL: "", wantErr: true},
		{name: "error - no scheme", baseURL: "api.example.org", wantErr: true},
		{name: "error - relative", baseURL: "/metacensus", wantErr: true},
		{name: "error - ftp", baseURL: "ftp://api.example.org", wantErr: true},
		{name: "error - no host", baseURL: "http://", wantErr: true},
		{name: "success - http", baseURL: "http://api.app-staging.svc.cluster.local:8080"},
		{name: "success - https with trailing slash", baseURL: "https://api.example.org/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := NewHTTPClient(tt.baseURL, nil)
			if tt.wantErr {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("err = %v, want ErrInvalid", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.hc == nil || c.hc.Timeout != 2*time.Minute {
				t.Errorf("default client = %+v, want 2m timeout", c.hc)
			}
		})
	}
}

// TestHTTPClient_Manifest holds that every Client method names an RPC the
// route manifest serves, through the request and response types it declares.
func TestHTTPClient_Manifest(t *testing.T) {
	tests := []struct {
		name string
		rpc  string
	}{
		{name: "success - CreateLoginChallenge", rpc: "CreateLoginChallenge"},
		{name: "success - Login", rpc: "Login"},
		{name: "success - SignUp", rpc: "SignUp"},
		{name: "success - GetSelf", rpc: "GetSelf"},
		{name: "success - ListTopics", rpc: "ListTopics"},
		{name: "success - CreateTopic", rpc: "CreateTopic"},
		{name: "success - CreatePublication", rpc: "CreatePublication"},
		{name: "success - ListPublicationVersions", rpc: "ListPublicationVersions"},
		{name: "success - CreatePublicationVersion", rpc: "CreatePublicationVersion"},
		{name: "success - ListPublicationFiles", rpc: "ListPublicationFiles"},
		{name: "success - CreatePublicationFile", rpc: "CreatePublicationFile"},
		{name: "success - ListPapers", rpc: "ListPapers"},
		{name: "success - CreatePaper", rpc: "CreatePaper"},
		{name: "success - ListProps", rpc: "ListProps"},
		{name: "success - CreateProp", rpc: "CreateProp"},
		{name: "success - ListVotes", rpc: "ListVotes"},
		{name: "success - SetVote", rpc: "SetVote"},
		{name: "success - ListRuns", rpc: "ListRuns"},
		{name: "success - CreateRun", rpc: "CreateRun"},
		{name: "success - ListVocabularies", rpc: "ListVocabularies"},
		{name: "success - CreateVocabulary", rpc: "CreateVocabulary"},
		{name: "success - ListResults", rpc: "ListResults"},
		{name: "success - GetResult", rpc: "GetResult"},
		{name: "success - CreateResult", rpc: "CreateResult"},
		{name: "success - ListReviewSets", rpc: "ListReviewSets"},
		{name: "success - CreateReviewSet", rpc: "CreateReviewSet"},
	}
	methods := reflect.TypeOf((*Client)(nil)).Elem().NumMethod()
	if methods != len(tests) {
		t.Fatalf("Client has %d methods, table covers %d", methods, len(tests))
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, ok := reflect.TypeOf((*Client)(nil)).Elem().MethodByName(tt.rpc); !ok {
				t.Fatalf("Client has no method %s", tt.rpc)
			}
			if _, ok := routeByRPC[tt.rpc]; !ok {
				t.Fatalf("%s is not in routes.Routes", tt.rpc)
			}
		})
	}
	t.Run("error - unknown rpc", func(t *testing.T) {
		c, err := NewHTTPClient("http://127.0.0.1:1", nil)
		if err != nil {
			t.Fatal(err)
		}
		err = c.call(context.Background(), "NoSuchRPC", "", &v1.LoginRequest{}, &v1.Session{})
		if err == nil || errors.Is(err, ErrUnavailable) || errors.Is(err, ErrInvalid) {
			t.Fatalf("err = %v, want a plain error", err)
		}
	})
}

func TestHTTPClient_Call(t *testing.T) {
	sig := &v1.Signature{KeyId: "key-1"}
	tests := []struct {
		name       string
		call       func(c *HTTPClient) (proto.Message, error)
		resp       proto.Message
		wantMethod string
		wantPath   string
		wantQuery  string
		wantAuth   string
		wantBody   map[string]any // subset of the posted JSON; nil means no body
	}{
		{
			name: "success - CreateLoginChallenge sends no bearer",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.CreateLoginChallenge(context.Background(), &v1.LoginChallengeCreateRequest{})
			},
			resp:       &v1.LoginChallenge{Challenge: "Y2hhbGxlbmdl"},
			wantMethod: "POST",
			wantPath:   "/metacensus/api/v1/login-challenge",
			wantBody:   map[string]any{},
		},
		{
			name: "success - Login sends the assertion and no bearer",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.Login(context.Background(), &v1.LoginRequest{Assertion: &v1.Signature_Assertion{Signature: "sig"}})
			},
			resp:       &v1.Session{Token: "t1", ExpiresIn: 60},
			wantMethod: "POST",
			wantPath:   "/metacensus/api/v1/login",
			wantBody:   map[string]any{"assertion": map[string]any{"signature": "sig"}},
		},
		{
			name: "success - SignUp sends public key and no bearer",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.SignUp(context.Background(), &v1.SignUpRequest{
					Content: &v1.User{Name: "Ada", Email: "a@b.org"}, PublicKey: "spki",
				})
			},
			resp:       &v1.Session{Token: "t2"},
			wantMethod: "POST",
			wantPath:   "/metacensus/api/v1/signup",
			wantBody:   map[string]any{"publicKey": "spki"},
		},
		{
			name: "success - GetSelf",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.GetSelf(context.Background(), testToken, &v1.SelfGetRequest{})
			},
			resp:       &v1.UserSigned{Id: "user:1", Content: &v1.User{Name: "Ada"}},
			wantMethod: "GET",
			wantPath:   "/metacensus/api/v1/self",
			wantAuth:   "Bearer " + testToken,
		},
		{
			name: "success - ListTopics",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.ListTopics(context.Background(), testToken, &v1.TopicListRequest{})
			},
			resp:       &v1.TopicList{Items: []*v1.TopicSigned{{Id: testTopicID, Content: &v1.Topic{Name: "N"}}}},
			wantMethod: "GET",
			wantPath:   "/metacensus/api/v1/topic",
			wantAuth:   "Bearer " + testToken,
		},
		{
			name: "success - CreateTopic posts userSignature",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.CreateTopic(context.Background(), testToken, &v1.TopicCreateRequest{
					Content: &v1.Topic{Name: "N", Description: "D"}, UserSignature: sig,
				})
			},
			resp:       &v1.TopicSigned{Id: testTopicID},
			wantMethod: "POST",
			wantPath:   "/metacensus/api/v1/topic",
			wantAuth:   "Bearer " + testToken,
			wantBody:   map[string]any{"content": map[string]any{"name": "N", "description": "D"}, "userSignature": map[string]any{"keyId": "key-1"}},
		},
		{
			name: "success - CreatePublication",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.CreatePublication(context.Background(), testToken, &v1.PublicationCreateRequest{Identifier: &v1.Identifier{Scheme: v1.Identifier_Doi, Value: "10.1/x"}})
			},
			resp:       &v1.Publication{Id: "pub:1", Identifiers: []*v1.Identifier{{Scheme: v1.Identifier_Doi, Value: "10.1/x"}}},
			wantMethod: "POST",
			wantPath:   "/metacensus/api/v1/publication",
			wantAuth:   "Bearer " + testToken,
			wantBody:   map[string]any{"identifier": map[string]any{"scheme": "Doi", "value": "10.1/x"}},
		},
		{
			name: "success - ListPapers with a prefixed id",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.ListPapers(context.Background(), testToken, &v1.PaperListRequest{TopicId: testTopicID})
			},
			resp:       &v1.PaperList{Items: []*v1.Paper{{Id: "paper:1"}}},
			wantMethod: "GET",
			wantPath:   "/metacensus/api/v1/topic/" + testTopicID + "/paper",
			wantAuth:   "Bearer " + testToken,
		},
		{
			name: "success - ListPapers escapes the id",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.ListPapers(context.Background(), testToken, &v1.PaperListRequest{TopicId: "a/b c?d"})
			},
			resp:       &v1.PaperList{},
			wantMethod: "GET",
			wantPath:   "/metacensus/api/v1/topic/a%2Fb%20c%3Fd/paper",
			wantAuth:   "Bearer " + testToken,
		},
		{
			name: "success - CreatePaper",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.CreatePaper(context.Background(), testToken, &v1.PaperCreateRequest{TopicId: testTopicID, PublicationId: "pub:1"})
			},
			resp:       &v1.Paper{Id: "paper:1"},
			wantMethod: "POST",
			wantPath:   "/metacensus/api/v1/topic/" + testTopicID + "/paper",
			wantAuth:   "Bearer " + testToken,
			wantBody:   map[string]any{"topicId": testTopicID, "publicationId": "pub:1"},
		},
		{
			name: "success - ListProps",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.ListProps(context.Background(), testToken, &v1.PropListRequest{TopicId: testTopicID})
			},
			resp:       &v1.PropList{Items: []*v1.PropSigned{{Id: testPropID}}},
			wantMethod: "GET",
			wantPath:   "/metacensus/api/v1/topic/" + testTopicID + "/prop",
			wantAuth:   "Bearer " + testToken,
		},
		{
			name: "success - CreateProp",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.CreateProp(context.Background(), testToken, &v1.PropCreateRequest{
					TopicId: testTopicID, Content: &v1.Prop{TopicId: testTopicID, Description: "claim"}, UserSignature: sig,
				})
			},
			resp:       &v1.PropSigned{Id: testPropID},
			wantMethod: "POST",
			wantPath:   "/metacensus/api/v1/topic/" + testTopicID + "/prop",
			wantAuth:   "Bearer " + testToken,
			wantBody:   map[string]any{"content": map[string]any{"description": "claim"}, "userSignature": map[string]any{"keyId": "key-1"}},
		},
		{
			name: "success - ListVotes",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.ListVotes(context.Background(), testToken, &v1.VoteListRequest{TopicId: testTopicID, PropId: testPropID})
			},
			resp:       &v1.VoteList{Items: []*v1.VoteSigned{{Content: &v1.Vote{PropId: testPropID}}}},
			wantMethod: "GET",
			wantPath:   "/metacensus/api/v1/topic/" + testTopicID + "/prop/" + testPropID + "/vote",
			wantAuth:   "Bearer " + testToken,
		},
		{
			name: "success - SetVote",
			call: func(c *HTTPClient) (proto.Message, error) {
				return c.SetVote(context.Background(), testToken, &v1.VoteSetRequest{
					TopicId: testTopicID, PropId: testPropID,
					Content: &v1.Vote{TopicId: testTopicID, PropId: testPropID, Explanation: "because"}, UserSignature: sig,
				})
			},
			resp:       &v1.VoteSigned{Content: &v1.Vote{PropId: testPropID}},
			wantMethod: "POST",
			wantPath:   "/metacensus/api/v1/topic/" + testTopicID + "/prop/" + testPropID + "/vote",
			wantAuth:   "Bearer " + testToken,
			wantBody:   map[string]any{"propId": testPropID, "content": map[string]any{"explanation": "because"}, "userSignature": map[string]any{"keyId": "key-1"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, got := newTestServer(t, http.StatusOK, marshalString(t, tt.resp))
			c, err := NewHTTPClient(srv.URL, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			resp, err := tt.call(c)
			if err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(resp, tt.resp) {
				t.Errorf("response = %v, want %v", resp, tt.resp)
			}
			if got.method != tt.wantMethod || got.path != tt.wantPath || got.query != tt.wantQuery {
				t.Errorf("request = %s %s?%s, want %s %s?%s", got.method, got.path, got.query, tt.wantMethod, tt.wantPath, tt.wantQuery)
			}
			if got.auth != tt.wantAuth {
				t.Errorf("Authorization = %q, want %q", got.auth, tt.wantAuth)
			}
			if got.accept != "application/json" {
				t.Errorf("Accept = %q", got.accept)
			}
			if tt.wantBody == nil {
				if len(got.body) != 0 || got.ctype != "" {
					t.Errorf("GET sent body %q, content type %q", got.body, got.ctype)
				}
				return
			}
			if got.ctype != "application/json" {
				t.Errorf("Content-Type = %q", got.ctype)
			}
			var body map[string]any
			if err := json.Unmarshal(got.body, &body); err != nil {
				t.Fatal(err)
			}
			assertSubset(t, "body", tt.wantBody, body)
		})
	}
}

func assertSubset(t *testing.T, path string, want, got map[string]any) {
	t.Helper()
	for k, w := range want {
		g, ok := got[k]
		if !ok {
			t.Errorf("%s.%s missing from %v", path, k, got)
			continue
		}
		if wm, ok := w.(map[string]any); ok {
			gm, ok := g.(map[string]any)
			if !ok {
				t.Errorf("%s.%s = %v, want an object", path, k, g)
				continue
			}
			assertSubset(t, path+"."+k, wm, gm)
			continue
		}
		if !reflect.DeepEqual(w, g) {
			t.Errorf("%s.%s = %v, want %v", path, k, g, w)
		}
	}
}

func TestHTTPClient_Query(t *testing.T) {
	// No Client method has a query field, so the generic path is driven
	// directly over the manifest's one query route.
	tests := []struct {
		name      string
		req       *v1.HitListRequest
		wantPath  string
		wantQuery string
	}{
		{name: "success - term set", req: &v1.HitListRequest{TopicId: testTopicID, Term: "a b&c"}, wantPath: "/metacensus/api/v1/topic/" + testTopicID + "/hit", wantQuery: "term=a+b%26c"},
		{name: "success - zero term omitted", req: &v1.HitListRequest{TopicId: testTopicID}, wantPath: "/metacensus/api/v1/topic/" + testTopicID + "/hit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, got := newTestServer(t, http.StatusOK, "{}")
			c, err := NewHTTPClient(srv.URL, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			if err := c.call(context.Background(), "ListHits", testToken, tt.req, &v1.HitList{}); err != nil {
				t.Fatal(err)
			}
			if got.method != "GET" || got.path != tt.wantPath || got.query != tt.wantQuery || len(got.body) != 0 {
				t.Errorf("request = %s %s?%s body %q", got.method, got.path, got.query, got.body)
			}
		})
	}
}

func TestHTTPClient_Validation(t *testing.T) {
	tests := []struct {
		name string
		call func(c *HTTPClient) error
	}{
		{name: "error - empty topic id on list", call: func(c *HTTPClient) error {
			_, err := c.ListPapers(context.Background(), testToken, &v1.PaperListRequest{})
			return err
		}},
		{name: "error - empty prop id on vote", call: func(c *HTTPClient) error {
			_, err := c.SetVote(context.Background(), testToken, &v1.VoteSetRequest{TopicId: testTopicID})
			return err
		}},
		{name: "error - empty topic id on create", call: func(c *HTTPClient) error {
			_, err := c.CreateProp(context.Background(), testToken, &v1.PropCreateRequest{Content: &v1.Prop{}})
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, got := newTestServer(t, http.StatusOK, "{}")
			c, err := NewHTTPClient(srv.URL, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			if err := tt.call(c); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
			if got.hits != 0 {
				t.Errorf("server was hit %d times", got.hits)
			}
		})
	}
}

func TestHTTPClient_Errors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{name: "error - 400", status: 400, body: "bad", want: ErrInvalid},
		{name: "error - 422", status: 422, body: "bad", want: ErrInvalid},
		{name: "error - 401", status: 401, body: "no token", want: ErrUnauthenticated},
		{name: "error - 404", status: 404, body: "nope", want: ErrNotFound},
		{name: "error - 409", status: 409, body: "exists", want: ErrConflict},
		{name: "error - 429", status: 429, body: "slow", want: ErrUnavailable},
		{name: "error - 500", status: 500, body: "boom", want: ErrUnavailable},
		{name: "error - 503", status: 503, body: "down", want: ErrUnavailable},
		{name: "error - 403 is invalid", status: 403, body: "forbidden", want: ErrInvalid},
		{name: "error - 3xx is invalid", status: 302, body: "moved", want: ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := newTestServer(t, tt.status, tt.body)
			c, err := NewHTTPClient(srv.URL, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.ListTopics(context.Background(), testToken, &v1.TopicListRequest{})
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.RPC != "ListTopics" || apiErr.Status != tt.status || apiErr.Body != tt.body {
				t.Errorf("APIError = %+v", apiErr)
			}
		})
	}

	t.Run("error - body truncated to 512 bytes", func(t *testing.T) {
		big := make([]byte, 4096)
		for i := range big {
			big[i] = 'x'
		}
		srv, _ := newTestServer(t, 500, string(big))
		c, err := NewHTTPClient(srv.URL, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.ListTopics(context.Background(), testToken, &v1.TopicListRequest{})
		var apiErr *APIError
		if !errors.As(err, &apiErr) || len(apiErr.Body) != 512 {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("error - transport failure is unavailable", func(t *testing.T) {
		srv, _ := newTestServer(t, 200, "{}")
		c, err := NewHTTPClient(srv.URL, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		srv.Close()
		_, err = c.ListTopics(context.Background(), testToken, &v1.TopicListRequest{})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
	})

	t.Run("error - cancelled context stays the context's error", func(t *testing.T) {
		srv, _ := newTestServer(t, 200, "{}")
		c, err := NewHTTPClient(srv.URL, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = c.ListTopics(ctx, testToken, &v1.TopicListRequest{})
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnavailable) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})

	t.Run("error - undecodable 2xx body is a plain error", func(t *testing.T) {
		srv, _ := newTestServer(t, 200, "not json")
		c, err := NewHTTPClient(srv.URL, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.ListTopics(context.Background(), testToken, &v1.TopicListRequest{})
		var apiErr *APIError
		if err == nil || errors.As(err, &apiErr) || errors.Is(err, ErrUnavailable) || errors.Is(err, ErrInvalid) {
			t.Fatalf("err = %v, want a plain error", err)
		}
	})

	t.Run("error - token and request body stay out of errors", func(t *testing.T) {
		srv, _ := newTestServer(t, 500, "boom")
		c, err := NewHTTPClient(srv.URL, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Login(context.Background(), &v1.LoginRequest{Assertion: &v1.Signature_Assertion{Signature: "hunter2"}})
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Fatalf("err = %v", err)
		}
		srv.Close()
		_, err = c.CreateTopic(context.Background(), "secret-token", &v1.TopicCreateRequest{Content: &v1.Topic{Name: "hunter2"}})
		if err == nil || strings.Contains(err.Error(), "secret-token") || strings.Contains(err.Error(), "hunter2") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestHTTPClient_UnknownFields(t *testing.T) {
	tests := []struct {
		name string
		body string
		want *v1.PropSigned
	}{
		{name: "success - unknown top-level field", body: `{"id":"` + testPropID + `","somethingNew":1}`, want: &v1.PropSigned{Id: testPropID}},
		{name: "success - unknown nested field", body: `{"id":"` + testPropID + `","content":{"description":"d","authorId":"u1"}}`, want: &v1.PropSigned{Id: testPropID, Content: &v1.Prop{Description: "d"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := newTestServer(t, 200, tt.body)
			c, err := NewHTTPClient(srv.URL, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.CreateProp(context.Background(), testToken, &v1.PropCreateRequest{TopicId: testTopicID})
			if err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// TestHTTPClient_Prefix holds that the client appends the manifest's prefix.
func TestHTTPClient_Prefix(t *testing.T) {
	tests := []struct {
		name string
		base string
	}{
		{name: "success - no trailing slash", base: ""},
		{name: "success - trailing slash", base: "/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, got := newTestServer(t, 200, "{}")
			c, err := NewHTTPClient(srv.URL+tt.base, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.ListTopics(context.Background(), "", &v1.TopicListRequest{}); err != nil {
				t.Fatal(err)
			}
			if want := routes.Prefix + "/topic"; got.path != want {
				t.Errorf("path = %q, want %q", got.path, want)
			}
			if got.auth != "" {
				t.Errorf("Authorization = %q, want none for an empty token", got.auth)
			}
		})
	}
}

// TestHTTPClient_RateLimited: a 429 with a Retry-After inside the bound is
// waited out and repeated; one without, or past the bound, is returned.
func TestHTTPClient_RateLimited(t *testing.T) {
	tests := []struct {
		name       string
		retryAfter string
		limited    int // answers 429 this many times, then 200
		wantHits   int
		wantSleeps []time.Duration
		wantErr    error
	}{
		{name: "waits and succeeds", retryAfter: "7", limited: 2, wantHits: 3, wantSleeps: []time.Duration{7 * time.Second, 7 * time.Second}},
		{name: "no Retry-After is returned", limited: 1, wantHits: 1, wantErr: ErrUnavailable},
		{name: "past the bound is returned", retryAfter: "3600", limited: 1, wantHits: 1, wantErr: ErrUnavailable},
		{name: "gives up after the waits", retryAfter: "1", limited: 99, wantHits: maxRateLimitWaits + 1,
			wantSleeps: []time.Duration{time.Second, time.Second, time.Second, time.Second}, wantErr: ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hits := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits++
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Errorf("read request body: %v", err)
				}
				if hits <= tt.limited {
					if tt.retryAfter != "" {
						w.Header().Set("Retry-After", tt.retryAfter)
					}
					w.WriteHeader(http.StatusTooManyRequests)
					if _, err := io.WriteString(w, `{"error":"too many attempts; retry later","code":"rate_limited"}`); err != nil {
						t.Errorf("write response: %v", err)
					}
					return
				}
				if _, err := io.WriteString(w, marshalString(t, &v1.Session{})); err != nil {
					t.Errorf("write response: %v", err)
				}
			}))
			t.Cleanup(srv.Close)
			c, err := NewHTTPClient(srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			var slept []time.Duration
			c.sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }

			_, err = c.Login(context.Background(), &v1.LoginRequest{})
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
			if hits != tt.wantHits {
				t.Errorf("hits = %d, want %d", hits, tt.wantHits)
			}
			if !reflect.DeepEqual(slept, tt.wantSleeps) {
				t.Errorf("slept = %v, want %v", slept, tt.wantSleeps)
			}
		})
	}
}

// TestHTTPClient_RateLimitedPastDeadline: a Retry-After the context's
// deadline cannot hold is returned at once, not slept into the deadline.
func TestHTTPClient_RateLimitedPastDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	c, err := NewHTTPClient(srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.sleep = func(context.Context, time.Duration) error { t.Error("slept past the deadline"); return nil }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := c.Login(ctx, &v1.LoginRequest{}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

// TestHTTPClient_OversizedResponse: a response over its call's cap is named,
// and not retried as a decoding failure would be.
func TestHTTPClient_OversizedResponse(t *testing.T) {
	login := func(c *HTTPClient) error {
		_, err := c.Login(context.Background(), &v1.LoginRequest{})
		return err
	}
	sets := func(paperID string) func(*HTTPClient) error {
		return func(c *HTTPClient) error {
			_, err := c.ListReviewSets(context.Background(), testToken, &v1.ReviewSetListRequest{TopicId: "t", RunId: "r", PaperId: paperID})
			return err
		}
	}
	tests := []struct {
		name  string
		size  int
		call  func(*HTTPClient) error
		fails bool
	}{
		{name: "error - over the cap", size: maxResponseBody + 1, call: login, fails: true},
		{name: "error - one paper's review sets over the cap", size: maxResponseBody + 1, call: sets("p"), fails: true},
		{name: "success - a run's review sets over the cap of other calls", size: maxResponseBody + 1, call: sets("")},
		{name: "error - a run's review sets over their own", size: maxReviewSetsBody + 1, call: sets(""), fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := newTestServer(t, http.StatusOK, "{}"+strings.Repeat(" ", tt.size-2))
			c, err := NewHTTPClient(srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := tt.call(c); errors.Is(err, ErrInvalid) != tt.fails || !tt.fails && err != nil {
				t.Errorf("err = %v, want ErrInvalid: %v", err, tt.fails)
			}
		})
	}
}
