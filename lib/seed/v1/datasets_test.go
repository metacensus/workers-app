package seed

import (
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/metacensus/workers-app/datasets"
	pb "github.com/metacensus/workers-app/gen/seed/v1"
)

const (
	usersJSON = `[
	  {"key": "dana", "content": {"name": "Dana (simulated)", "email": "dana@example.org"}},
	  {"key": "omar", "content": {"name": "Omar (simulated)", "email": "omar@example.org"}}]`
	topicsJSON = `[{"key": "dpyd", "author": "dana", "content": {"name": "DPYD"}}]`
	pubsJSON   = `[{"key": "henricks", "doi": "10.1016/x", "pmid": "30348537"}]`
	papersJSON = `[{"key": "henricks-in-dpyd", "author": "dana", "topic": "dpyd", "publication": "henricks"}]`
	propsJSON  = `[{"key": "genotype", "author": "dana", "topic": "dpyd", "content": {"type": "Statement", "description": "Genotype first."}}]`
	votesJSON  = `[{"key": "omar-on-genotype", "voter": "omar", "topic": "dpyd", "prop": "genotype", "content": {"position": "For"}}]`
)

// validFiles is a complete, valid dataset; cases override single files.
func validFiles() map[string]string {
	return map[string]string{
		"users.json": usersJSON, "topics.json": topicsJSON, "publications.json": pubsJSON,
		"papers.json": papersJSON, "props.json": propsJSON, "votes.json": votesJSON,
	}
}

// with returns validFiles with the named files replaced; "" removes a file.
func with(over map[string]string) map[string]string {
	f := validFiles()
	for k, v := range over {
		if v == "" {
			delete(f, k)
		} else {
			f[k] = v
		}
	}
	return f
}

// fsOf builds an fs.FS holding files as dataset version v1.0.0.
func fsOf(files map[string]string) fs.FS {
	m := fstest.MapFS{}
	for name, body := range files {
		m["v1.0.0/"+name] = &fstest.MapFile{Data: []byte(body)}
	}
	return m
}

func TestDatasets_Get(t *testing.T) {
	tests := []struct {
		name    string
		version string
		files   map[string]string
		wantErr error
		wantMsg []string
		check   func(t *testing.T, d *Dataset)
	}{
		{name: "error - version is not semantic", version: "latest", files: validFiles(), wantErr: ErrUnknownDataset},
		{name: "error - version traverses", version: "../v1.0.0", files: validFiles(), wantErr: ErrUnknownDataset},
		{name: "error - version has no directory", version: "v2.0.0", files: validFiles(), wantErr: ErrUnknownDataset},
		{name: "error - file is not JSON", version: "v1.0.0", files: with(map[string]string{"users.json": `{`}), wantErr: ErrInvalid, wantMsg: []string{"users.json"}},
		{name: "error - record has an unknown field", version: "v1.0.0", files: with(map[string]string{"topics.json": `[{"key":"dpyd","author":"dana","extra":1,"content":{"name":"x"}}]`}), wantErr: ErrInvalid, wantMsg: []string{"topics.json"}},
		{name: "error - content has an unknown field", version: "v1.0.0", files: with(map[string]string{"topics.json": `[{"key":"dpyd","author":"dana","content":{"name":"x","bogus":1}}]`}), wantErr: ErrInvalid, wantMsg: []string{"topics.json", "dpyd"}},
		{name: "error - key is empty", version: "v1.0.0", files: with(map[string]string{"topics.json": `[{"key":"","author":"dana","content":{"name":"x"}}]`, "papers.json": "", "props.json": "", "votes.json": ""}), wantErr: ErrInvalid, wantMsg: []string{"key is empty"}},
		{name: "error - key has capitals", version: "v1.0.0", files: with(map[string]string{"users.json": `[{"key":"Dana","content":{"name":"D","email":"d@example.org"}}]`}), wantErr: ErrInvalid, wantMsg: []string{`"Dana"`}},
		{name: "error - key repeats", version: "v1.0.0", files: with(map[string]string{"topics.json": `[{"key":"dpyd","author":"dana","content":{"name":"a"}},{"key":"dpyd","author":"dana","content":{"name":"b"}}]`}), wantErr: ErrInvalid, wantMsg: []string{"used twice"}},
		{name: "error - topic author unknown", version: "v1.0.0", files: with(map[string]string{"topics.json": `[{"key":"dpyd","author":"nobody","content":{"name":"x"}}]`}), wantErr: ErrInvalid, wantMsg: []string{`"nobody"`}},
		{name: "error - paper publication unknown", version: "v1.0.0", files: with(map[string]string{"papers.json": `[{"key":"p","author":"dana","topic":"dpyd","publication":"nope"}]`}), wantErr: ErrInvalid, wantMsg: []string{"papers.json", `"nope"`}},
		{name: "error - prop topic unknown", version: "v1.0.0", files: with(map[string]string{"props.json": `[{"key":"genotype","author":"dana","topic":"nope","content":{"type":"Statement","description":"d"}}]`, "votes.json": ""}), wantErr: ErrInvalid, wantMsg: []string{"props.json", `"nope"`}},
		{name: "error - vote prop unknown", version: "v1.0.0", files: with(map[string]string{"votes.json": `[{"key":"v","voter":"omar","topic":"dpyd","prop":"nope","content":{"position":"For"}}]`}), wantErr: ErrInvalid, wantMsg: []string{"votes.json", `"nope"`}},
		{name: "error - vote topic differs from its prop's", version: "v1.0.0", files: with(map[string]string{
			"topics.json": `[{"key":"dpyd","author":"dana","content":{"name":"a"}},{"key":"other","author":"dana","content":{"name":"b"}}]`,
			"votes.json":  `[{"key":"v","voter":"omar","topic":"other","prop":"genotype","content":{"position":"For"}}]`}), wantErr: ErrInvalid, wantMsg: []string{"differs from the topic"}},
		{name: "error - user lacks an email", version: "v1.0.0", files: with(map[string]string{"users.json": `[{"key":"dana","content":{"name":"D"}}]`, "topics.json": "", "papers.json": "", "props.json": "", "votes.json": ""}), wantErr: ErrInvalid, wantMsg: []string{"name and an email"}},
		{name: "error - user email is a real domain", version: "v1.0.0", files: with(map[string]string{"users.json": `[{"key":"dana","content":{"name":"D","email":"dana@gmail.com"}},{"key":"omar","content":{"name":"O","email":"o@example.org"}}]`}), wantErr: ErrInvalid, wantMsg: []string{"example.org"}},
		{name: "error - user email only ends in the domain", version: "v1.0.0", files: with(map[string]string{"users.json": `[{"key":"dana","content":{"name":"D","email":"dana@notexample.org"}},{"key":"omar","content":{"name":"O","email":"o@example.org"}}]`}), wantErr: ErrInvalid, wantMsg: []string{"example.org"}},
		{name: "error - topic lacks a name", version: "v1.0.0", files: with(map[string]string{"topics.json": `[{"key":"dpyd","author":"dana","content":{}}]`}), wantErr: ErrInvalid, wantMsg: []string{"needs a name"}},
		{name: "error - publication has neither doi nor pmid", version: "v1.0.0", files: with(map[string]string{"publications.json": `[{"key":"henricks"}]`}), wantErr: ErrInvalid, wantMsg: []string{"doi or a pmid"}},
		{name: "error - a TopicQuestion's author is not its topic's", version: "v1.0.0", files: with(map[string]string{"props.json": `[{"key":"q","author":"omar","topic":"dpyd","content":{"type":"TopicQuestion","description":"Q?"}}]`, "votes.json": ""}), wantErr: ErrInvalid, wantMsg: []string{"props.json", `"q"`, `"dana"`}},
		{name: "error - no paper includes a publication", version: "v1.0.0", files: with(map[string]string{"publications.json": `[{"key":"henricks","pmid":"30348537"},{"key":"orphan","pmid":"1"}]`}), wantErr: ErrInvalid, wantMsg: []string{"publications.json", `"orphan"`}},
		{name: "error - a citation ends past its prop's description", version: "v1.0.0", files: with(map[string]string{"votes.json": `[{"key":"v","voter":"omar","topic":"dpyd","prop":"genotype","content":{"position":"For","citations":[{"start":0,"end":16}]}}]`}), wantErr: ErrInvalid, wantMsg: []string{"votes.json", `"v"`, "[0,16)"}},
		{name: "error - a citation is empty", version: "v1.0.0", files: with(map[string]string{"votes.json": `[{"key":"v","voter":"omar","topic":"dpyd","prop":"genotype","content":{"position":"Against","citations":[{"start":3,"end":3}]}}]`}), wantErr: ErrInvalid, wantMsg: []string{"[3,3)"}},
		{name: "error - pmid is not digits", version: "v1.0.0", files: with(map[string]string{"publications.json": `[{"key":"henricks","pmid":"PMC123"}]`}), wantErr: ErrInvalid, wantMsg: []string{"digits"}},
		{name: "error - prop type unspecified", version: "v1.0.0", files: with(map[string]string{"props.json": `[{"key":"genotype","author":"dana","topic":"dpyd","content":{"description":"d"}}]`}), wantErr: ErrInvalid, wantMsg: []string{"type and a description"}},
		{name: "error - prop has no description", version: "v1.0.0", files: with(map[string]string{"props.json": `[{"key":"genotype","author":"dana","topic":"dpyd","content":{"type":"Statement"}}]`}), wantErr: ErrInvalid, wantMsg: []string{"type and a description"}},
		{name: "error - prop sets topicId", version: "v1.0.0", files: with(map[string]string{"props.json": `[{"key":"genotype","author":"dana","topic":"dpyd","content":{"type":"Statement","description":"d","topicId":"topic:1"}}]`}), wantErr: ErrInvalid, wantMsg: []string{"topicId"}},
		{name: "error - vote position unspecified", version: "v1.0.0", files: with(map[string]string{"votes.json": `[{"key":"v","voter":"omar","topic":"dpyd","prop":"genotype","content":{}}]`}), wantErr: ErrInvalid, wantMsg: []string{"position"}},
		{name: "error - vote sets userId", version: "v1.0.0", files: with(map[string]string{"votes.json": `[{"key":"v","voter":"omar","topic":"dpyd","prop":"genotype","content":{"position":"For","userId":"user:1"}}]`}), wantErr: ErrInvalid, wantMsg: []string{"userId"}},
		{name: "error - voter votes twice on a prop", version: "v1.0.0", files: with(map[string]string{"votes.json": `[
		  {"key":"v1","voter":"omar","topic":"dpyd","prop":"genotype","content":{"position":"For"}},
		  {"key":"v2","voter":"omar","topic":"dpyd","prop":"genotype","content":{"position":"Against"}}]`}), wantErr: ErrInvalid, wantMsg: []string{"twice"}},
		{name: "error - every problem is reported", version: "v1.0.0", files: with(map[string]string{
			"topics.json": `[{"key":"dpyd","author":"nobody","content":{}}]`,
			"votes.json":  `[{"key":"v","voter":"ghost","topic":"dpyd","prop":"genotype","content":{}}]`}), wantErr: ErrInvalid, wantMsg: []string{"needs a name", `"nobody"`, `"ghost"`, "position"}},
		{name: "success - every kind loads in file order", version: "v1.0.0", files: validFiles(), check: func(t *testing.T, d *Dataset) {
			if d.Version != "v1.0.0" || len(d.Users) != 2 || d.Users[0].Key != "dana" || d.Users[1].Key != "omar" {
				t.Fatalf("users = %+v", d.Users)
			}
			if d.Users[0].Content.GetEmail() != "dana@example.org" {
				t.Errorf("user content = %v", d.Users[0].Content)
			}
			if len(d.Topics) != 1 || d.Topics[0].Author != "dana" || d.Topics[0].Content.GetName() != "DPYD" {
				t.Errorf("topics = %+v", d.Topics)
			}
			if len(d.Publications) != 1 || d.Publications[0].DOI != "10.1016/x" || d.Publications[0].PMID != "30348537" {
				t.Errorf("publications = %+v", d.Publications)
			}
			if len(d.Papers) != 1 || d.Papers[0].Publication != "henricks" {
				t.Errorf("papers = %+v", d.Papers)
			}
			if len(d.Props) != 1 || d.Props[0].Content.GetDescription() != "Genotype first." {
				t.Errorf("props = %+v", d.Props)
			}
			if len(d.Votes) != 1 || d.Votes[0].Voter != "omar" || d.Votes[0].Content.GetPosition().String() != "For" {
				t.Errorf("votes = %+v", d.Votes)
			}
		}},
		{name: "success - absent files are none of that kind", version: "v1.0.0", files: map[string]string{"users.json": usersJSON}, check: func(t *testing.T, d *Dataset) {
			if len(d.Users) != 2 || len(d.Topics)+len(d.Publications)+len(d.Papers)+len(d.Props)+len(d.Votes) != 0 {
				t.Errorf("dataset = %+v", d)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := NewDatasets(fsOf(tt.files)).Get(tt.version)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				for _, m := range tt.wantMsg {
					if !strings.Contains(err.Error(), m) {
						t.Errorf("err = %q, want it to contain %q", err, m)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			tt.check(t, d)
		})
	}
}

func TestDatasets_Get_caches(t *testing.T) {
	tests := []struct {
		name string
	}{{name: "success - a second Get returns the parsed dataset"}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewDatasets(fsOf(validFiles()))
			a, err := s.Get("v1.0.0")
			if err != nil {
				t.Fatal(err)
			}
			b, err := s.Get("v1.0.0")
			if err != nil || a != b {
				t.Errorf("Get twice = %p, %p, %v; want one dataset", a, b, err)
			}
		})
	}
}

// reviewFiles is a dataset whose members depend on one another: dpyd is dana's
// and tpmt omar's; "shared" is included by a paper of ravi's on dpyd and one
// of lee's on tpmt; henricks only by dana's paper; kim only votes.
func reviewFiles() map[string]string {
	user := func(key string) string {
		return `{"key": "` + key + `", "content": {"name": "` + key + `", "email": "` + key + `@example.org"}}`
	}
	return map[string]string{
		"users.json": "[" + strings.Join([]string{user("dana"), user("omar"), user("lee"), user("ravi"), user("kim")}, ",") + "]",
		"topics.json": `[
		  {"key": "dpyd", "author": "dana", "content": {"name": "DPYD"}},
		  {"key": "tpmt", "author": "omar", "content": {"name": "TPMT"}}]`,
		"publications.json": `[
		  {"key": "henricks", "doi": "10.1016/x"},
		  {"key": "shared", "pmid": "1"},
		  {"key": "tpmt-only", "pmid": "2"}]`,
		"papers.json": `[
		  {"key": "henricks-in-dpyd", "author": "dana", "topic": "dpyd", "publication": "henricks"},
		  {"key": "shared-in-dpyd", "author": "ravi", "topic": "dpyd", "publication": "shared"},
		  {"key": "shared-in-tpmt", "author": "lee", "topic": "tpmt", "publication": "shared"},
		  {"key": "only-in-tpmt", "author": "lee", "topic": "tpmt", "publication": "tpmt-only"}]`,
		"props.json": `[
		  {"key": "genotype", "author": "dana", "topic": "dpyd", "content": {"type": "Statement", "description": "Genotype first."}},
		  {"key": "dosing", "author": "lee", "topic": "tpmt", "content": {"type": "Statement", "description": "Dose by genotype."}}]`,
		"votes.json": `[
		  {"key": "omar-on-genotype", "voter": "omar", "topic": "dpyd", "prop": "genotype", "content": {"position": "For"}},
		  {"key": "lee-on-genotype", "voter": "lee", "topic": "dpyd", "prop": "genotype", "content": {"position": "For"}},
		  {"key": "dana-on-dosing", "voter": "dana", "topic": "tpmt", "prop": "dosing", "content": {"position": "For"}},
		  {"key": "kim-on-dosing", "voter": "kim", "topic": "tpmt", "prop": "dosing", "content": {"position": "For"}}]`,
	}
}

func TestDataset_Index(t *testing.T) {
	type want struct {
		users, topics, publications, papers, props, votes, excluded []string
	}
	all := want{
		users:        []string{"dana", "omar", "lee", "ravi", "kim"},
		topics:       []string{"dpyd", "tpmt"},
		publications: []string{"henricks:dana", "shared:ravi", "tpmt-only:lee"},
		papers:       []string{"henricks-in-dpyd", "shared-in-dpyd", "shared-in-tpmt", "only-in-tpmt"},
		props:        []string{"genotype", "dosing"},
		votes:        []string{"omar-on-genotype", "lee-on-genotype", "dana-on-dosing", "kim-on-dosing"},
	}
	tests := []struct {
		name    string
		files   map[string]string
		exclude []string
		want    want
		wantErr error
	}{
		{name: "success - no exclusion keeps every record", files: reviewFiles(), want: all},
		{
			name: "success - a voter drops only their votes and themselves", files: reviewFiles(), exclude: []string{"kim"},
			want: want{
				users: []string{"dana", "omar", "lee", "ravi"}, topics: all.topics, publications: all.publications,
				papers: all.papers, props: all.props, votes: []string{"omar-on-genotype", "lee-on-genotype", "dana-on-dosing"},
				excluded: []string{"user/kim", "vote/kim-on-dosing"},
			},
		},
		{
			name: "success - a topic author drops the topic, what is on it and the publications only its papers include", files: reviewFiles(), exclude: []string{"dana"},
			want: want{
				users: []string{"omar", "lee", "ravi", "kim"}, topics: []string{"tpmt"},
				publications: []string{"shared:lee", "tpmt-only:lee"},
				papers:       []string{"shared-in-tpmt", "only-in-tpmt"}, props: []string{"dosing"},
				votes: []string{"kim-on-dosing"},
				excluded: []string{
					"user/dana", "topic/dpyd", "publication/henricks", "paper/henricks-in-dpyd", "paper/shared-in-dpyd",
					"prop/genotype", "vote/omar-on-genotype", "vote/lee-on-genotype", "vote/dana-on-dosing",
				},
			},
		},
		{
			name: "success - a paper author moves the publication to the next kept paper's author", files: reviewFiles(), exclude: []string{"ravi"},
			want: want{
				users: []string{"dana", "omar", "lee", "kim"}, topics: all.topics,
				publications: []string{"henricks:dana", "shared:lee", "tpmt-only:lee"},
				papers:       []string{"henricks-in-dpyd", "shared-in-tpmt", "only-in-tpmt"}, props: all.props, votes: all.votes,
				excluded: []string{"user/ravi", "paper/shared-in-dpyd"},
			},
		},
		{
			name: "success - an author of a topic, a paper and a vote drops all three", files: reviewFiles(), exclude: []string{"omar"},
			want: want{
				users: []string{"dana", "lee", "ravi", "kim"}, topics: []string{"dpyd"},
				publications: []string{"henricks:dana", "shared:ravi"},
				papers:       []string{"henricks-in-dpyd", "shared-in-dpyd"}, props: []string{"genotype"},
				votes: []string{"lee-on-genotype"},
				excluded: []string{
					"user/omar", "topic/tpmt", "publication/tpmt-only", "paper/shared-in-tpmt", "paper/only-in-tpmt",
					"prop/dosing", "vote/omar-on-genotype", "vote/dana-on-dosing", "vote/kim-on-dosing",
				},
			},
		},
		{
			name: "success - a key excluded twice is dropped once", files: reviewFiles(), exclude: []string{"kim", "kim"},
			want: want{
				users: []string{"dana", "omar", "lee", "ravi"}, topics: all.topics, publications: all.publications,
				papers: all.papers, props: all.props, votes: []string{"omar-on-genotype", "lee-on-genotype", "dana-on-dosing"},
				excluded: []string{"user/kim", "vote/kim-on-dosing"},
			},
		},
		{name: "error - an unknown key is ErrUnknownKey", files: reviewFiles(), exclude: []string{"kim", "nobody"}, wantErr: ErrUnknownKey},
		{name: "error - a topic key is not a user", files: reviewFiles(), exclude: []string{"dpyd"}, wantErr: ErrUnknownKey},
		{name: "success - an empty dataset has an empty index", files: map[string]string{}, want: want{}},
		{name: "error - an empty dataset has no user to exclude", files: map[string]string{}, exclude: []string{"dana"}, wantErr: ErrUnknownKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := fsOf(tt.files)
			if len(tt.files) == 0 {
				fsys = fstest.MapFS{"v1.0.0/.keep": &fstest.MapFile{}}
			}
			d, err := NewDatasets(fsys).Get("v1.0.0")
			if err != nil {
				t.Fatal(err)
			}
			idx, err := d.Index(tt.exclude)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Index: %v", err)
			}
			var pubs, papers, props, votes, excluded []string
			for _, p := range idx.GetPublications() {
				pubs = append(pubs, p.GetKey()+":"+p.GetAsUser())
			}
			for _, p := range idx.GetPapers() {
				papers = append(papers, p.GetKey())
			}
			for _, p := range idx.GetProps() {
				props = append(props, p.GetKey())
			}
			for _, v := range idx.GetVotes() {
				votes = append(votes, v.GetKey())
			}
			for _, e := range idx.GetExcluded() {
				if e.GetId() != "" || e.GetOutcome() != pb.Outcome_OUTCOME_EXCLUDED {
					t.Errorf("excluded entry %v is not an id-less OUTCOME_EXCLUDED", e)
				}
				excluded = append(excluded, e.GetKey())
			}
			for name, pair := range map[string][2][]string{
				"users": {idx.GetUsers(), tt.want.users}, "topics": {idx.GetTopics(), tt.want.topics},
				"publications": {pubs, tt.want.publications}, "papers": {papers, tt.want.papers},
				"props": {props, tt.want.props}, "votes": {votes, tt.want.votes},
				"excluded": {excluded, tt.want.excluded},
			} {
				if !slices.Equal(pair[0], pair[1]) {
					t.Errorf("%s = %v, want %v", name, pair[0], pair[1])
				}
			}
			// Everything the dataset holds is either loaded or dropped, once.
			total := len(d.Users) + len(d.Topics) + len(d.Publications) + len(d.Papers) + len(d.Props) + len(d.Votes)
			kept := len(idx.GetUsers()) + len(idx.GetTopics()) + len(idx.GetPublications()) + len(idx.GetPapers()) + len(idx.GetProps()) + len(idx.GetVotes())
			if kept+len(idx.GetExcluded()) != total {
				t.Errorf("kept %d + excluded %d != %d records", kept, len(idx.GetExcluded()), total)
			}
		})
	}
}

func TestDataset_User(t *testing.T) {
	d, err := NewDatasets(fsOf(validFiles())).Get("v1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		lookup  func(key string) (string, error)
		key     string
		want    string
		wantMsg string
	}{
		{name: "success - user", lookup: func(k string) (string, error) { u, err := d.User(k); return u.Key, err }, key: "omar", want: "omar"},
		{name: "success - topic", lookup: func(k string) (string, error) { u, err := d.Topic(k); return u.Key, err }, key: "dpyd", want: "dpyd"},
		{name: "success - publication", lookup: func(k string) (string, error) { u, err := d.Publication(k); return u.Key, err }, key: "henricks", want: "henricks"},
		{name: "success - paper", lookup: func(k string) (string, error) { u, err := d.Paper(k); return u.Key, err }, key: "henricks-in-dpyd", want: "henricks-in-dpyd"},
		{name: "success - prop", lookup: func(k string) (string, error) { u, err := d.Prop(k); return u.Key, err }, key: "genotype", want: "genotype"},
		{name: "success - vote", lookup: func(k string) (string, error) { u, err := d.Vote(k); return u.Key, err }, key: "omar-on-genotype", want: "omar-on-genotype"},
		{name: "error - unknown user", lookup: func(k string) (string, error) { u, err := d.User(k); return u.Key, err }, key: "nobody", wantMsg: "user"},
		{name: "error - unknown topic", lookup: func(k string) (string, error) { u, err := d.Topic(k); return u.Key, err }, key: "nope", wantMsg: "topic"},
		{name: "error - unknown publication", lookup: func(k string) (string, error) { u, err := d.Publication(k); return u.Key, err }, key: "nope", wantMsg: "publication"},
		{name: "error - unknown paper", lookup: func(k string) (string, error) { u, err := d.Paper(k); return u.Key, err }, key: "nope", wantMsg: "paper"},
		{name: "error - unknown prop", lookup: func(k string) (string, error) { u, err := d.Prop(k); return u.Key, err }, key: "nope", wantMsg: "prop"},
		{name: "error - unknown vote", lookup: func(k string) (string, error) { u, err := d.Vote(k); return u.Key, err }, key: "nope", wantMsg: "vote"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.lookup(tt.key)
			if tt.wantMsg != "" {
				if !errors.Is(err, ErrUnknownKey) {
					t.Fatalf("err = %v, want ErrUnknownKey", err)
				}
				if !strings.Contains(err.Error(), tt.wantMsg) || !strings.Contains(err.Error(), tt.key) {
					t.Errorf("err = %q, want kind %q and key %q", err, tt.wantMsg, tt.key)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

// TestEmbedded_Get gates a dataset PR: every version the image embeds loads clean.
func TestEmbedded_Get(t *testing.T) {
	entries, err := fs.ReadDir(datasets.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	type tc struct{ name, version string }
	var tests []tc
	for _, e := range entries {
		if e.IsDir() {
			tests = append(tests, tc{name: "success - " + e.Name() + " loads", version: e.Name()})
		}
	}
	if len(tests) == 0 {
		t.Fatal("datasets.FS holds no version")
	}
	s := NewDatasets(datasets.FS)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := s.Get(tt.version); err != nil {
				t.Errorf("Get(%s) = %v", tt.version, err)
			}
		})
	}
}
