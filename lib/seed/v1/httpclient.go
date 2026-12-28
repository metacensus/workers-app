package seed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/metacensus/library-api/go/contract"
	"github.com/metacensus/library-api/go/kit"
	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/server/routes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	defaultTimeout = 2 * time.Minute
	// maxErrorBody is how much of an error response an APIError keeps.
	maxErrorBody = 512
	// maxResponseBody caps a successful response read into memory, and
	// maxReviewSetsBody one listing every review set of a run: sixteen at the
	// API's 8 MiB cap on each, and a bound on the memory a reload takes.
	maxResponseBody   = 32 << 20
	maxReviewSetsBody = 16 * 8 << 20
	// maxRateLimitWaits is how many times a call waits out a 429 before it
	// returns it, and maxRetryAfter the longest wait it takes on: a longer
	// Retry-After, or one the context's deadline cannot hold, is returned to
	// Temporal's retry policy instead.
	maxRateLimitWaits = 4
	maxRetryAfter     = 2 * time.Minute
)

// responseOptions decodes a response leniently: the API may serve a newer
// contract version than this worker pins, and a newer version may add fields.
var responseOptions = protojson.UnmarshalOptions{DiscardUnknown: true}

// routeByRPC indexes the contract's route manifest by RPC name.
var routeByRPC = func() map[string]routes.Route {
	m := make(map[string]routes.Route, len(routes.Routes))
	for _, r := range routes.Routes {
		m[r.RPC] = r
	}
	return m
}()

// APIError is a non-2xx answer from the API. Body is its first 512 bytes.
type APIError struct {
	RPC    string
	Status int
	Body   string
	// RetryAfter is a 429's Retry-After, zero when it carried none.
	RetryAfter time.Duration
}

// Error describes the answer; it holds nothing of the request.
func (e *APIError) Error() string {
	return fmt.Sprintf("seed: %s: status %d: %s", e.RPC, e.Status, e.Body)
}

// Unwrap returns the sentinel the status maps to: 400 and 422 ErrInvalid, 401
// ErrUnauthenticated, 404 ErrNotFound, 409 ErrConflict, 429 and 5xx
// ErrUnavailable, any other status ErrInvalid.
func (e *APIError) Unwrap() error {
	switch {
	case e.Status == http.StatusUnauthorized:
		return ErrUnauthenticated
	case e.Status == http.StatusNotFound:
		return ErrNotFound
	case e.Status == http.StatusConflict:
		return ErrConflict
	case e.Status == http.StatusTooManyRequests, e.Status >= 500:
		return ErrUnavailable
	default:
		return ErrInvalid
	}
}

// HTTPClient is a Client that calls the API's routes over HTTP.
type HTTPClient struct {
	base string
	hc   *http.Client
	// sleep waits d or until ctx ends; a test replaces it.
	sleep func(ctx context.Context, d time.Duration) error
}

var _ Client = (*HTTPClient)(nil)

// NewHTTPClient returns a client for the API at baseURL, an absolute http or
// https origin; routes.Prefix and each route's path are appended to it. A nil
// hc is kit.NewClient with a two minute timeout, which sends each request's
// request id to the API.
func NewHTTPClient(baseURL string, hc *http.Client) (*HTTPClient, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("%w: base URL: %v", ErrInvalid, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: base URL %q is not an absolute http(s) URL", ErrInvalid, baseURL)
	}
	if hc == nil {
		hc = kit.NewClient(defaultTimeout)
	}
	return &HTTPClient{base: strings.TrimRight(baseURL, "/"), hc: hc, sleep: sleepCtx}, nil
}

func (c *HTTPClient) CreateLoginChallenge(ctx context.Context, req *v1.LoginChallengeCreateRequest) (*v1.LoginChallenge, error) {
	resp := &v1.LoginChallenge{}
	return resp, c.call(ctx, "CreateLoginChallenge", "", req, resp)
}

func (c *HTTPClient) Login(ctx context.Context, req *v1.LoginRequest) (*v1.Session, error) {
	resp := &v1.Session{}
	return resp, c.call(ctx, "Login", "", req, resp)
}

func (c *HTTPClient) SignUp(ctx context.Context, req *v1.SignUpRequest) (*v1.Session, error) {
	resp := &v1.Session{}
	return resp, c.call(ctx, "SignUp", "", req, resp)
}

func (c *HTTPClient) GetSelf(ctx context.Context, token string, req *v1.SelfGetRequest) (*v1.UserSigned, error) {
	resp := &v1.UserSigned{}
	return resp, c.call(ctx, "GetSelf", token, req, resp)
}

func (c *HTTPClient) ListTopics(ctx context.Context, token string, req *v1.TopicListRequest) (*v1.TopicList, error) {
	resp := &v1.TopicList{}
	return resp, c.call(ctx, "ListTopics", token, req, resp)
}

func (c *HTTPClient) CreateTopic(ctx context.Context, token string, req *v1.TopicCreateRequest) (*v1.TopicSigned, error) {
	resp := &v1.TopicSigned{}
	return resp, c.call(ctx, "CreateTopic", token, req, resp)
}

func (c *HTTPClient) CreatePublication(ctx context.Context, token string, req *v1.PublicationCreateRequest) (*v1.Publication, error) {
	resp := &v1.Publication{}
	return resp, c.call(ctx, "CreatePublication", token, req, resp)
}

func (c *HTTPClient) ListPublicationVersions(ctx context.Context, token string, req *v1.PublicationVersionListRequest) (*v1.PublicationVersionList, error) {
	resp := &v1.PublicationVersionList{}
	return resp, c.call(ctx, "ListPublicationVersions", token, req, resp)
}

func (c *HTTPClient) CreatePublicationVersion(ctx context.Context, token string, req *v1.PublicationVersionCreateRequest) (*v1.PublicationVersion, error) {
	resp := &v1.PublicationVersion{}
	return resp, c.call(ctx, "CreatePublicationVersion", token, req, resp)
}

func (c *HTTPClient) ListPublicationFiles(ctx context.Context, token string, req *v1.PublicationFileListRequest) (*v1.PublicationFileList, error) {
	resp := &v1.PublicationFileList{}
	return resp, c.call(ctx, "ListPublicationFiles", token, req, resp)
}

func (c *HTTPClient) CreatePublicationFile(ctx context.Context, token string, req *v1.PublicationFileCreateRequest) (*v1.PublicationFile, error) {
	resp := &v1.PublicationFile{}
	return resp, c.call(ctx, "CreatePublicationFile", token, req, resp)
}

func (c *HTTPClient) ListPapers(ctx context.Context, token string, req *v1.PaperListRequest) (*v1.PaperList, error) {
	resp := &v1.PaperList{}
	return resp, c.call(ctx, "ListPapers", token, req, resp)
}

func (c *HTTPClient) CreatePaper(ctx context.Context, token string, req *v1.PaperCreateRequest) (*v1.Paper, error) {
	resp := &v1.Paper{}
	return resp, c.call(ctx, "CreatePaper", token, req, resp)
}

func (c *HTTPClient) ListProps(ctx context.Context, token string, req *v1.PropListRequest) (*v1.PropList, error) {
	resp := &v1.PropList{}
	return resp, c.call(ctx, "ListProps", token, req, resp)
}

func (c *HTTPClient) CreateProp(ctx context.Context, token string, req *v1.PropCreateRequest) (*v1.PropSigned, error) {
	resp := &v1.PropSigned{}
	return resp, c.call(ctx, "CreateProp", token, req, resp)
}

func (c *HTTPClient) ListVotes(ctx context.Context, token string, req *v1.VoteListRequest) (*v1.VoteList, error) {
	resp := &v1.VoteList{}
	return resp, c.call(ctx, "ListVotes", token, req, resp)
}

func (c *HTTPClient) SetVote(ctx context.Context, token string, req *v1.VoteSetRequest) (*v1.VoteSigned, error) {
	resp := &v1.VoteSigned{}
	return resp, c.call(ctx, "SetVote", token, req, resp)
}

func (c *HTTPClient) ListRuns(ctx context.Context, token string, req *v1.RunListRequest) (*v1.RunList, error) {
	resp := &v1.RunList{}
	return resp, c.call(ctx, "ListRuns", token, req, resp)
}

func (c *HTTPClient) CreateRun(ctx context.Context, token string, req *v1.RunCreateRequest) (*v1.Run, error) {
	resp := &v1.Run{}
	return resp, c.call(ctx, "CreateRun", token, req, resp)
}

func (c *HTTPClient) ListVocabularies(ctx context.Context, token string, req *v1.VocabularyListRequest) (*v1.VocabularyList, error) {
	resp := &v1.VocabularyList{}
	return resp, c.call(ctx, "ListVocabularies", token, req, resp)
}

func (c *HTTPClient) CreateVocabulary(ctx context.Context, token string, req *v1.VocabularyCreateRequest) (*v1.Vocabulary, error) {
	resp := &v1.Vocabulary{}
	return resp, c.call(ctx, "CreateVocabulary", token, req, resp)
}

func (c *HTTPClient) ListResults(ctx context.Context, token string, req *v1.ResultListRequest) (*v1.ResultList, error) {
	resp := &v1.ResultList{}
	return resp, c.call(ctx, "ListResults", token, req, resp)
}

func (c *HTTPClient) GetResult(ctx context.Context, token string, req *v1.ResultGetRequest) (*v1.Result, error) {
	resp := &v1.Result{}
	return resp, c.call(ctx, "GetResult", token, req, resp)
}

func (c *HTTPClient) CreateResult(ctx context.Context, token string, req *v1.ResultCreateRequest) (*v1.Result, error) {
	resp := &v1.Result{}
	return resp, c.call(ctx, "CreateResult", token, req, resp)
}

func (c *HTTPClient) ListReviewSets(ctx context.Context, token string, req *v1.ReviewSetListRequest) (*v1.ReviewSetList, error) {
	resp := &v1.ReviewSetList{}
	return resp, c.call(ctx, "ListReviewSets", token, req, resp)
}

func (c *HTTPClient) CreateReviewSet(ctx context.Context, token string, req *v1.ReviewSetCreateRequest) (*v1.ReviewSet, error) {
	resp := &v1.ReviewSet{}
	return resp, c.call(ctx, "CreateReviewSet", token, req, resp)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// call sends req to the route named rpc and decodes a 2xx answer into resp. A
// 429 that names a Retry-After of at most maxRetryAfter is waited out and the
// call repeated, up to maxRateLimitWaits times; any other 429 is returned.
func (c *HTTPClient) call(ctx context.Context, rpc, token string, req, resp proto.Message) error {
	for waits := 0; ; waits++ {
		err := c.send(ctx, rpc, token, req, resp)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests ||
			apiErr.RetryAfter <= 0 || apiErr.RetryAfter > maxRetryAfter || waits >= maxRateLimitWaits {
			return err
		}
		// A wait the context's deadline cannot hold is Temporal's to retry.
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= apiErr.RetryAfter {
			return err
		}
		if serr := c.sleep(ctx, apiErr.RetryAfter); serr != nil {
			return fmt.Errorf("seed: %s: %w", rpc, serr)
		}
	}
}

// send makes one request to the route named rpc.
func (c *HTTPClient) send(ctx context.Context, rpc, token string, req, resp proto.Message) error {
	route, ok := routeByRPC[rpc]
	if !ok {
		return fmt.Errorf("seed: rpc %q is not in the route manifest", rpc)
	}
	target, err := c.target(route, req)
	if err != nil {
		return err
	}

	var body io.Reader
	if route.Body == "*" {
		b, err := contract.Marshal(req)
		if err != nil {
			return fmt.Errorf("seed: %s: encode request: %w", rpc, err)
		}
		body = bytes.NewReader(b)
	}
	httpReq, err := http.NewRequestWithContext(ctx, route.Method, target, body)
	if err != nil {
		return fmt.Errorf("seed: %s: build request: %w", rpc, err)
	}
	httpReq.Header.Set("Accept", "application/json")
	if body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+token)
	}

	httpResp, err := c.hc.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("seed: %s: %w", rpc, ctx.Err())
		}
		return fmt.Errorf("%w: %s: %w", ErrUnavailable, rpc, err)
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode < 200 || httpResp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(httpResp.Body, maxErrorBody))                //nolint:errcheck,forbidigo // the status is the error; the body only adds detail, so a short read keeps what arrived, and it is already bounded
		secs, _ := strconv.Atoi(strings.TrimSpace(httpResp.Header.Get("Retry-After"))) //nolint:errcheck // a Retry-After absent or not in seconds is no wait
		return &APIError{RPC: rpc, Status: httpResp.StatusCode, Body: string(b), RetryAfter: time.Duration(max(secs, 0)) * time.Second}
	}
	limit := maxResponseBody
	if r, ok := req.(*v1.ReviewSetListRequest); ok && r.GetPaperId() == "" {
		limit = maxReviewSetsBody
	}
	b, err := kit.ReadAll(httpResp.Body, int64(limit))
	if errors.Is(err, kit.ErrTooLarge) {
		return fmt.Errorf("%w: %s: response is over %d bytes", ErrInvalid, rpc, limit)
	}
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("seed: %s: %w", rpc, ctx.Err())
		}
		return fmt.Errorf("%w: %s: read response: %w", ErrUnavailable, rpc, err)
	}
	if err := responseOptions.Unmarshal(b, resp); err != nil {
		return fmt.Errorf("seed: %s: decode response: %w", rpc, err)
	}
	return nil
}

// target is the request URL for route: each {param} filled from the request
// field of that JSON name, and for a route with no body each populated
// non-path field as a query parameter.
func (c *HTTPClient) target(route routes.Route, req proto.Message) (string, error) {
	msg := req.ProtoReflect()
	fields := msg.Descriptor().Fields()

	path := route.Path
	for _, p := range route.Params {
		fd := fields.ByJSONName(p)
		if fd == nil || fd.Kind() != protoreflect.StringKind || fd.IsList() {
			return "", fmt.Errorf("seed: %s: request has no string field %q for its path", route.RPC, p)
		}
		v := msg.Get(fd).String()
		if v == "" {
			return "", fmt.Errorf("%w: %s: %s is empty", ErrInvalid, route.RPC, p)
		}
		path = strings.ReplaceAll(path, "{"+p+"}", url.PathEscape(v))
	}
	target := c.base + route.Prefix + path

	if route.Body == "*" {
		return target, nil
	}
	q := url.Values{}
	for _, name := range route.Query {
		fd := fields.ByJSONName(name)
		if fd == nil || fd.IsList() || fd.IsMap() || fd.Message() != nil {
			return "", fmt.Errorf("seed: %s: request has no scalar field %q for its query", route.RPC, name)
		}
		if !msg.Has(fd) {
			continue
		}
		q.Set(name, fmt.Sprint(msg.Get(fd).Interface()))
	}
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	return target, nil
}
