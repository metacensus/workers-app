package seed

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/mail"
	"regexp"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/metacensus/library-api/go/contract"
	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"google.golang.org/protobuf/proto"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
)

// SimulatedEmailDomain is the only domain a seeded user's email may have, so
// that no real person's address enters a seed.
const SimulatedEmailDomain = "example.org"

var (
	versionPattern = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	keyPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	pmidPattern    = regexp.MustCompile(`^\d+$`)
)

// User is a simulated user; its key derives its identity.
type User struct {
	Key     string
	Content *v1.User
}

// Topic is a topic and the key of the user who creates it.
type Topic struct {
	Key, Author string
	Content     *v1.Topic
}

// Publication is a publication named by its DOI or PMID.
type Publication struct{ Key, DOI, PMID string }

// Paper is a topic's inclusion of a publication, by the author's key.
type Paper struct{ Key, Author, Topic, Publication string }

// Prop is a proposition on a topic. Content's topic id is left for the loader.
type Prop struct {
	Key, Author, Topic string
	Content            *v1.Prop
}

// Vote is a voter's position on a prop. Content's topic, prop and user ids are
// left for the loader.
type Vote struct {
	Key, Voter, Topic, Prop string
	Content                 *v1.Vote
}

// Dataset is one parsed and validated dataset version, to be read, not
// modified. Each slice is in file order.
type Dataset struct {
	Version      string
	Users        []User
	Topics       []Topic
	Publications []Publication
	Papers       []Paper
	Props        []Prop
	Votes        []Vote
}

func lookup[T any](d *Dataset, kind, key string, items []T, keyOf func(T) string) (T, error) {
	for _, it := range items {
		if keyOf(it) == key {
			return it, nil
		}
	}
	var zero T
	return zero, fmt.Errorf("%w: dataset %s has no %s %q", ErrUnknownKey, d.Version, kind, key)
}

// User returns the user with key, or ErrUnknownKey.
func (d *Dataset) User(key string) (User, error) {
	return lookup(d, "user", key, d.Users, func(u User) string { return u.Key })
}

// Topic returns the topic with key, or ErrUnknownKey.
func (d *Dataset) Topic(key string) (Topic, error) {
	return lookup(d, "topic", key, d.Topics, func(t Topic) string { return t.Key })
}

// Publication returns the publication with key, or ErrUnknownKey.
func (d *Dataset) Publication(key string) (Publication, error) {
	return lookup(d, "publication", key, d.Publications, func(p Publication) string { return p.Key })
}

// Paper returns the paper with key, or ErrUnknownKey.
func (d *Dataset) Paper(key string) (Paper, error) {
	return lookup(d, "paper", key, d.Papers, func(p Paper) string { return p.Key })
}

// Prop returns the prop with key, or ErrUnknownKey.
func (d *Dataset) Prop(key string) (Prop, error) {
	return lookup(d, "prop", key, d.Props, func(p Prop) string { return p.Key })
}

// Vote returns the vote with key, or ErrUnknownKey.
func (d *Dataset) Vote(key string) (Vote, error) {
	return lookup(d, "vote", key, d.Votes, func(v Vote) string { return v.Key })
}

// Index returns the keys and references of what a load of the dataset writes
// without the users in exclude and what depends on them, and lists what it
// dropped. The drop follows the references: an excluded user's topics, papers,
// props and votes; the papers and props on a dropped topic; the votes on a
// dropped prop or topic; and the publications whose papers are all dropped. A key
// in exclude that is not one of the dataset's users is ErrUnknownKey, so a
// misspelled rejection never loads the member.
//
// A publication's AsUser is the author of the first kept paper that includes
// it. The excluded entries come in file order, kind by kind, and name each
// dropped record once.
func (d *Dataset) Index(exclude []string) (*pb.DatasetIndex, error) {
	users := map[string]bool{}
	for _, u := range d.Users {
		users[u.Key] = true
	}
	gone := map[string]bool{}
	for _, key := range exclude {
		if !users[key] {
			return nil, fmt.Errorf("%w: dataset %s has no user %q to exclude", ErrUnknownKey, d.Version, key)
		}
		gone[key] = true
	}

	idx := &pb.DatasetIndex{}
	drop := func(kind, key string) {
		idx.Excluded = append(idx.Excluded, &pb.Ensured{Key: kind + "/" + key, Outcome: pb.Outcome_OUTCOME_EXCLUDED})
	}

	for _, u := range d.Users {
		if gone[u.Key] {
			drop("user", u.Key)
			continue
		}
		idx.Users = append(idx.Users, u.Key)
	}
	droppedTopics := map[string]bool{}
	for _, t := range d.Topics {
		if gone[t.Author] {
			droppedTopics[t.Key] = true
			drop("topic", t.Key)
			continue
		}
		idx.Topics = append(idx.Topics, t.Key)
	}

	// Papers decide which publications are kept, and whose session adds each.
	keptPapers := make([]bool, len(d.Papers))
	asUser := map[string]string{}
	for i, p := range d.Papers {
		if gone[p.Author] || droppedTopics[p.Topic] {
			continue
		}
		keptPapers[i] = true
		if _, ok := asUser[p.Publication]; !ok {
			asUser[p.Publication] = p.Author
		}
	}
	for _, p := range d.Publications {
		if author, ok := asUser[p.Key]; ok {
			idx.Publications = append(idx.Publications, &pb.PublicationEntry{Key: p.Key, AsUser: author})
			continue
		}
		drop("publication", p.Key)
	}
	for i, p := range d.Papers {
		if !keptPapers[i] {
			drop("paper", p.Key)
			continue
		}
		idx.Papers = append(idx.Papers, &pb.PaperEntry{Key: p.Key, Topic: p.Topic, Publication: p.Publication})
	}

	droppedProps := map[string]bool{}
	for _, p := range d.Props {
		if gone[p.Author] || droppedTopics[p.Topic] {
			droppedProps[p.Key] = true
			drop("prop", p.Key)
			continue
		}
		idx.Props = append(idx.Props, &pb.PropEntry{Key: p.Key, Topic: p.Topic})
	}
	for _, v := range d.Votes {
		if gone[v.Voter] || droppedTopics[v.Topic] || droppedProps[v.Prop] {
			drop("vote", v.Key)
			continue
		}
		idx.Votes = append(idx.Votes, &pb.VoteEntry{Key: v.Key, Topic: v.Topic, Prop: v.Prop})
	}
	return idx, nil
}

// Datasets reads versioned datasets from an fs.FS and keeps each parsed
// version. It is safe for concurrent use.
type Datasets struct {
	fsys  fs.FS
	mu    sync.Mutex
	cache map[string]*Dataset
}

// NewDatasets reads <version>/<kind>.json from the root of fsys, as
// datasets.FS lays them out.
func NewDatasets(fsys fs.FS) *Datasets {
	return &Datasets{fsys: fsys, cache: map[string]*Dataset{}}
}

// Get returns the named version, parsed and validated. A version that is not
// vMAJOR.MINOR.PATCH or has no directory is ErrUnknownDataset; a dataset that
// cannot be read or breaks a rule is ErrInvalid, naming every problem found.
func (s *Datasets) Get(version string) (*Dataset, error) {
	if !versionPattern.MatchString(version) {
		return nil, fmt.Errorf("%w: %q is not a version like v1.2.3", ErrUnknownDataset, version)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.cache[version]; ok {
		return d, nil
	}
	if info, err := fs.Stat(s.fsys, version); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%w: no datasets/%s", ErrUnknownDataset, version)
	}
	d, err := s.load(version)
	if err != nil {
		return nil, err
	}
	s.cache[version] = d
	return d, nil
}

// record is the envelope every file's records share.
type record struct {
	Key         string          `json:"key"`
	Author      string          `json:"author"`
	Voter       string          `json:"voter"`
	Topic       string          `json:"topic"`
	Prop        string          `json:"prop"`
	Publication string          `json:"publication"`
	DOI         string          `json:"doi"`
	PMID        string          `json:"pmid"`
	Content     json.RawMessage `json:"content"`
}

// readFile decodes one kind's file; an absent file is no records.
func (s *Datasets) readFile(version, name string, errs *[]error) []record {
	path := version + "/" + name
	b, err := fs.ReadFile(s.fsys, path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%w: %s: %v", ErrInvalid, name, err))
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var recs []record
	if err := dec.Decode(&recs); err != nil {
		*errs = append(*errs, fmt.Errorf("%w: %s: %v", ErrInvalid, name, err))
		return nil
	}
	if dec.More() {
		*errs = append(*errs, fmt.Errorf("%w: %s: data after the array", ErrInvalid, name))
	}
	return recs
}

// decode fills m from r's content; absent content is the empty message.
func decode(r record, m proto.Message) error {
	if len(r.Content) == 0 || bytes.Equal(r.Content, []byte("null")) {
		return nil
	}
	return contract.Unmarshal(r.Content, m)
}

type validator struct {
	errs []error
}

func (v *validator) fail(file, key, format string, args ...any) {
	v.errs = append(v.errs, fmt.Errorf("%w: %s %q: %s", ErrInvalid, file, key, fmt.Sprintf(format, args...)))
}

// keys checks each record's key and returns the set of those that are valid.
func (v *validator) keys(file string, recs []record) map[string]bool {
	seen := map[string]bool{}
	for _, r := range recs {
		switch {
		case r.Key == "":
			v.fail(file, r.Key, "key is empty")
		case !keyPattern.MatchString(r.Key):
			v.fail(file, r.Key, "key must match %s", keyPattern)
		case seen[r.Key]:
			v.fail(file, r.Key, "key is used twice")
		}
		seen[r.Key] = true
	}
	return seen
}

func (v *validator) ref(file, key, field, target, kind string, set map[string]bool) {
	if !set[target] {
		v.fail(file, key, "%s %q is not a %s in the dataset", field, target, kind)
	}
}

// topicOf is r as a topic, failing v where its content is not one.
func topicOf(v *validator, file string, r record) Topic {
	c := &v1.Topic{}
	if err := decode(r, c); err != nil {
		v.fail(file, r.Key, "content: %v", err)
	}
	if c.GetName() == "" {
		v.fail(file, r.Key, "content needs a name")
	}
	return Topic{Key: r.Key, Author: r.Author, Content: c}
}

func (s *Datasets) load(version string) (*Dataset, error) {
	d := &Dataset{Version: version}
	v := &validator{}
	files := map[string][]record{}
	for _, name := range []string{"users", "topics", "publications", "papers", "props", "votes"} {
		files[name] = s.readFile(version, name+".json", &v.errs)
	}
	userKeys := v.keys("users.json", files["users"])
	topicKeys := v.keys("topics.json", files["topics"])
	pubKeys := v.keys("publications.json", files["publications"])
	v.keys("papers.json", files["papers"])
	propKeys := v.keys("props.json", files["props"])
	v.keys("votes.json", files["votes"])

	for _, r := range files["users"] {
		c := &v1.User{}
		if err := decode(r, c); err != nil {
			v.fail("users.json", r.Key, "content: %v", err)
		}
		if c.GetName() == "" || c.GetEmail() == "" {
			v.fail("users.json", r.Key, "content needs a name and an email")
		} else if a, err := mail.ParseAddress(c.GetEmail()); err != nil || a.Address != c.GetEmail() || !strings.HasSuffix(strings.ToLower(a.Address), "@"+SimulatedEmailDomain) {
			v.fail("users.json", r.Key, "email %q is not at %s", c.GetEmail(), SimulatedEmailDomain)
		}
		d.Users = append(d.Users, User{Key: r.Key, Content: c})
	}
	// A topic's author also writes its TopicQuestion, as the app signs them
	// together, so excluding a member never keeps a topic without its question.
	topicAuthor := map[string]string{}
	for _, r := range files["topics"] {
		t := topicOf(v, "topics.json", r)
		v.ref("topics.json", r.Key, "author", r.Author, "user", userKeys)
		topicAuthor[r.Key] = r.Author
		d.Topics = append(d.Topics, t)
	}
	for _, r := range files["publications"] {
		if r.DOI == "" && r.PMID == "" {
			v.fail("publications.json", r.Key, "needs a doi or a pmid")
		}
		if r.PMID != "" && !pmidPattern.MatchString(r.PMID) {
			v.fail("publications.json", r.Key, "pmid %q is not digits", r.PMID)
		}
		d.Publications = append(d.Publications, Publication{Key: r.Key, DOI: r.DOI, PMID: r.PMID})
	}
	included := map[string]bool{}
	for _, r := range files["papers"] {
		v.ref("papers.json", r.Key, "author", r.Author, "user", userKeys)
		v.ref("papers.json", r.Key, "topic", r.Topic, "topic", topicKeys)
		v.ref("papers.json", r.Key, "publication", r.Publication, "publication", pubKeys)
		included[r.Publication] = true
		d.Papers = append(d.Papers, Paper{Key: r.Key, Author: r.Author, Topic: r.Topic, Publication: r.Publication})
	}
	// A publication is created in the session of a paper's author, so each one
	// is included by a paper.
	for _, r := range files["publications"] {
		if !included[r.Key] {
			v.fail("publications.json", r.Key, "no paper includes it")
		}
	}
	propTopic := map[string]string{}
	// A citation's offsets count UTF-16 code units, as a browser indexes the
	// description it highlights.
	propLen := map[string]int{}
	for _, r := range files["props"] {
		c := &v1.Prop{}
		if err := decode(r, c); err != nil {
			v.fail("props.json", r.Key, "content: %v", err)
		}
		if c.GetType() == v1.Prop_Unspecified || c.GetDescription() == "" {
			v.fail("props.json", r.Key, "content needs a type and a description")
		}
		if c.GetTopicId() != "" {
			v.fail("props.json", r.Key, "content.topicId is the loader's to fill")
		}
		v.ref("props.json", r.Key, "author", r.Author, "user", userKeys)
		v.ref("props.json", r.Key, "topic", r.Topic, "topic", topicKeys)
		if a, ok := topicAuthor[r.Topic]; ok && c.GetType() == v1.Prop_TopicQuestion && r.Author != a {
			v.fail("props.json", r.Key, "a TopicQuestion is written by its topic's author %q", a)
		}
		propTopic[r.Key] = r.Topic
		propLen[r.Key] = len(utf16.Encode([]rune(c.GetDescription())))
		d.Props = append(d.Props, Prop{Key: r.Key, Author: r.Author, Topic: r.Topic, Content: c})
	}
	voted := map[[2]string]bool{}
	for _, r := range files["votes"] {
		c := &v1.Vote{}
		if err := decode(r, c); err != nil {
			v.fail("votes.json", r.Key, "content: %v", err)
		}
		if c.GetPosition() == v1.Vote_Unspecified {
			v.fail("votes.json", r.Key, "content needs a position")
		}
		if c.GetTopicId() != "" || c.GetPropId() != "" || c.GetUserId() != "" {
			v.fail("votes.json", r.Key, "content.topicId, propId and userId are the loader's to fill")
		}
		v.ref("votes.json", r.Key, "voter", r.Voter, "user", userKeys)
		v.ref("votes.json", r.Key, "topic", r.Topic, "topic", topicKeys)
		v.ref("votes.json", r.Key, "prop", r.Prop, "prop", propKeys)
		if t, ok := propTopic[r.Prop]; ok && t != r.Topic {
			v.fail("votes.json", r.Key, "topic %q differs from the topic %q of prop %q", r.Topic, t, r.Prop)
		}
		for _, cit := range c.GetCitations() {
			if n, ok := propLen[r.Prop]; ok && (cit.GetStart() >= cit.GetEnd() || int(cit.GetEnd()) > n) {
				v.fail("votes.json", r.Key, "citation [%d,%d) is not a span of prop %q's description", cit.GetStart(), cit.GetEnd(), r.Prop)
			}
		}
		if id := [2]string{r.Voter, r.Prop}; voted[id] {
			v.fail("votes.json", r.Key, "voter %q votes on prop %q twice", r.Voter, r.Prop)
		} else {
			voted[id] = true
		}
		d.Votes = append(d.Votes, Vote{Key: r.Key, Voter: r.Voter, Topic: r.Topic, Prop: r.Prop, Content: c})
	}
	if len(v.errs) > 0 {
		return nil, errors.Join(v.errs...)
	}
	return d, nil
}
