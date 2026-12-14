package seed

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/metacensus/workers-app/datasets"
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

func TestDataset_Index(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		check func(t *testing.T, d *Dataset)
	}{
		{name: "success - keys and references in file order", files: validFiles(), check: func(t *testing.T, d *Dataset) {
			idx := d.Index()
			if got := strings.Join(idx.GetUsers(), ","); got != "dana,omar" {
				t.Errorf("users = %s", got)
			}
			if got := strings.Join(idx.GetTopics(), ","); got != "dpyd" {
				t.Errorf("topics = %s", got)
			}
			if got := strings.Join(idx.GetPublications(), ","); got != "henricks" {
				t.Errorf("publications = %s", got)
			}
			if p := idx.GetPapers(); len(p) != 1 || p[0].GetKey() != "henricks-in-dpyd" || p[0].GetTopic() != "dpyd" || p[0].GetPublication() != "henricks" {
				t.Errorf("papers = %v", p)
			}
			if p := idx.GetProps(); len(p) != 1 || p[0].GetKey() != "genotype" || p[0].GetTopic() != "dpyd" {
				t.Errorf("props = %v", p)
			}
			if v := idx.GetVotes(); len(v) != 1 || v[0].GetKey() != "omar-on-genotype" || v[0].GetTopic() != "dpyd" || v[0].GetProp() != "genotype" {
				t.Errorf("votes = %v", v)
			}
		}},
		{name: "success - an empty dataset has an empty index", files: map[string]string{}, check: func(t *testing.T, d *Dataset) {
			if idx := d.Index(); len(idx.GetUsers())+len(idx.GetPapers())+len(idx.GetVotes()) != 0 {
				t.Errorf("index = %v", idx)
			}
		}},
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
			tt.check(t, d)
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
