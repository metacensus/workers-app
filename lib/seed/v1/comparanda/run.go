// Package comparanda reads a finished Comparanda run's folder into the
// requests that record it through library-api's run routes: its Run, each
// Vocabulary, each paper's Result and ReviewSet, and last the run-wide
// ReviewSet. ReadRun reads what is the run's, ReadPaper what is one paper's,
// and Plan composes the two. A folder is the engine's own, with its finished
// curated branch under branches/, or an export of one branch, which holds
// that branch's summary.json, schema/ and tables/ at its root.
package comparanda

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/metacensus/library-api/go/contract"
	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"go.yaml.in/yaml/v3"
	"golang.org/x/text/unicode/norm"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// engineName is the engine whose run folders this reads.
const engineName = "comparanda-dev"

// curatorBranch is the branch whose saved state is a finished run's output.
const curatorBranch = "curator-on"

// Plan is every request one run folder becomes, in the order the API takes
// them. Each request's run id is left for the loader, once CreateRun answers.
type Plan struct {
	Run          *v1.RunCreateRequest
	Vocabularies []*v1.VocabularyCreateRequest
	Papers       []PaperRecords
	// RunWide is posted last: it completes the run.
	RunWide *v1.ReviewSetCreateRequest
	// Warnings are what the folder holds that the contract takes only in part.
	Warnings []Warning
}

// Warning is something the folder holds that the contract takes only in
// part, counted: for the run when Paper is empty, else for that engine paper.
type Warning struct {
	Paper string
	What  string
	Count int
}

// warn adds count of what to ws, to the count of an earlier warning of the
// same paper and words, and nothing for none.
func warn(ws *[]Warning, paper, what string, count int) {
	if count <= 0 {
		return
	}
	for i := range *ws {
		if w := &(*ws)[i]; w.Paper == paper && w.What == what {
			w.Count += count
			return
		}
	}
	*ws = append(*ws, Warning{Paper: paper, What: what, Count: count})
}

// PaperRecords are one extracted paper's result and review set.
type PaperRecords struct {
	Result    *v1.ResultCreateRequest
	ReviewSet *v1.ReviewSetCreateRequest
}

// The run folder's manifest.json, as far as a record reads it, of format 1 or
// format 4. The two differ in how code states whether the source was edited
// (git_dirty_src or source_state, which readManifest folds into modified), and
// in where each carries a paper's identifiers (identifiers or paper_records)
// and in what format 4 leaves out, inputs.formal_rules, optional here.
type manifest struct {
	Format  string `json:"format"`
	Status  string `json:"status"`
	RunID   string `json:"run_id"`
	RunName string `json:"run_name"`
	Code    struct {
		GitSHA        string `json:"git_sha"`
		GitDirtySrc   bool   `json:"git_dirty_src"`
		SourceState   string `json:"source_state"`
		SrcTreeSHA256 string `json:"src_tree_sha256"`
	} `json:"code"`
	Prompts map[string]map[string]string `json:"prompts"`
	Models  map[string]struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
		Thinking string `json:"thinking"`
	} `json:"models"`
	Papers []string `json:"papers"`
	// Identifiers are format 1's papers' publication identifiers, by paper
	// id; a paper whose bundle named none is absent.
	Identifiers map[string]struct {
		Identifier string `json:"identifier"`
		Scheme     string `json:"scheme"`
	} `json:"identifiers"`
	// PaperRecords are format 4's per-paper records, by paper id, of which
	// this reads each paper's identifiers.
	PaperRecords map[string]struct {
		Identifiers []struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		} `json:"identifiers"`
	} `json:"paper_records"`
	Inputs struct {
		Bundles     map[string]string `json:"bundles"`
		Seeds       map[string]string `json:"seeds"`
		Authorities map[string]string `json:"authorities"`
		FormalRules *struct {
			Version string `json:"version"`
		} `json:"formal_rules"`
	} `json:"inputs"`
	Schema map[string]struct {
		Version string `json:"version"`
	} `json:"schema"`
	PapersStatus map[string]map[string]any `json:"papers_status"`
	FailedPapers map[string]struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"failed_papers"`

	// modified is whether the engine's source differed from its commit.
	modified bool
}

const (
	formatOne  = "comparanda-method-manifest/1"
	formatFour = "comparanda-method-manifest/4"
	finished   = "finished"
)

// manifestFormats are the manifest formats this reads.
var manifestFormats = []string{formatOne, formatFour}

// sourceStates are the values of format 4's code.source_state this reads, each
// with whether the source was modified.
var sourceStates = map[string]bool{"clean": false}

// formalFormats are the formats of formal.json this reads, beside a record
// that names none.
var formalFormats = []string{"f4-ir-v1", "f4-ir-v2", "f4-ir-v3"}

// readManifest reads the folder's manifest.json, which must be of a format
// this reads, format 1 or format 4, and of a finished run: any other would state
// something false. The format is decoded alone first, so a format whose fields
// differ is refused by its name.
func readManifest(fsys fs.FS) (*manifest, error) {
	var head struct{ Format string }
	if err := readJSON(fsys, "manifest.json", &head); err != nil {
		return nil, err
	}
	if !slices.Contains(manifestFormats, head.Format) {
		return nil, fmt.Errorf("manifest.json has format %q, not one of %q", head.Format, manifestFormats)
	}
	var m manifest
	if err := readJSON(fsys, "manifest.json", &m); err != nil {
		return nil, err
	}
	if m.Status != finished {
		return nil, fmt.Errorf("manifest.json has status %q, not %q", m.Status, finished)
	}
	if m.Format == formatOne {
		m.modified = m.Code.GitDirtySrc
		return &m, nil
	}
	modified, ok := sourceStates[m.Code.SourceState]
	if !ok {
		return nil, fmt.Errorf("manifest.json has source_state %q, not one of %q", m.Code.SourceState, slices.Sorted(maps.Keys(sourceStates)))
	}
	m.modified = modified
	return &m, nil
}

// A schema.yaml: its entities and their fields.
type schemaFile struct {
	Version  string      `yaml:"version"`
	Entities []entityDef `yaml:"entities"`
}

type entityDef struct {
	Name   string     `yaml:"name"`
	Table  string     `yaml:"table"`
	Parent string     `yaml:"parent"`
	Key    []string   `yaml:"key"`
	Fields []fieldDef `yaml:"fields"`
}

func (e entityDef) table() string {
	if e.Table != "" {
		return e.Table
	}
	return e.Name + "s"
}

func (e entityDef) idColumn() string { return e.Name + "_id" }

// undeclared are the columns of a row of e's table that nothing declares:
// not its fields, its ids, its paper or its sources.
func (e entityDef) undeclared(values map[string]any) []string {
	known := map[string]bool{e.idColumn(): true, "paper": true, "src": true}
	if e.Parent != "" {
		known[e.Parent+"_id"] = true
	}
	for _, f := range e.Fields {
		known[f.Name] = true
	}
	var out []string
	for _, c := range sortedKeys(values) {
		if !known[c] {
			out = append(out, c)
		}
	}
	return out
}

type fieldDef struct {
	Name           string   `yaml:"name"`
	Type           string   `yaml:"type"`
	Description    string   `yaml:"description"`
	Required       bool     `yaml:"required"`
	MissingReasons []string `yaml:"missing_reasons"`
	FieldMode      string   `yaml:"field_mode"`
	PrintedField   string   `yaml:"printed_field"`
	Vocabulary     *struct {
		Mode           string `yaml:"mode"`
		Authority      string `yaml:"authority"`
		Store          string `yaml:"store"`
		AuthorityTable string `yaml:"authority_table"`
	} `yaml:"vocabulary"`
	Computed *struct {
		FromField string `yaml:"from_field"`
		Via       string `yaml:"via"`
	} `yaml:"computed"`
}

func (f fieldDef) mode() string { return firstOf(f.FieldMode, "free") }

// derived is true for a field whose value the run computed, which cites no
// evidence of its own.
func (f fieldDef) derived() bool {
	return f.Computed != nil || f.mode() == "computed" || f.mode() == "read"
}

// loaded is one schema version, read from its folder.
type loaded struct {
	fsys   fs.FS
	dir    string
	file   schemaFile
	vocabs map[string]string // store key -> vocabulary name
}

// vocabularyOf is the name of the vocabulary f's values are entries of, or "".
func (l *loaded) vocabularyOf(f fieldDef) string {
	if f.Vocabulary == nil {
		return ""
	}
	return l.vocabs[storeKey(f)]
}

// storeKey identifies a field's store: the engine shares one store between
// the fields of one name.
func storeKey(f fieldDef) string { return f.Name }

func loadSchema(fsys fs.FS, dir string) (*loaded, error) {
	b, err := readFile(fsys, path.Join(dir, "schema.yaml"))
	if err != nil {
		return nil, err
	}
	l := &loaded{fsys: fsys, dir: dir, vocabs: map[string]string{}}
	if err := yaml.Unmarshal(b, &l.file); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	if len(l.file.Entities) == 0 {
		return nil, fmt.Errorf("%s: the schema declares no entities, so its rows have no tables", dir)
	}
	// A vocabulary is named as its first field names it: "batch.material".
	for _, e := range l.file.Entities {
		for _, f := range e.Fields {
			if f.Vocabulary == nil {
				continue
			}
			if _, ok := l.vocabs[storeKey(f)]; !ok {
				l.vocabs[storeKey(f)] = e.Name + "." + f.Name
			}
		}
	}
	return l, nil
}

func (l *loaded) frame() (*v1.RunFrame, error) {
	digest, err := fileDigest(l.fsys, path.Join(l.dir, "schema.yaml"))
	if err != nil {
		return nil, err
	}
	fr := &v1.RunFrame{Version: l.file.Version, Sha256: digest}
	for _, e := range l.file.Entities {
		ent := &v1.RunFrame_Entity{Name: e.Name, Parent: e.Parent, Key: e.Key}
		for _, f := range e.Fields {
			field := &v1.RunFrame_Field{
				Name: f.Name, Type: f.Type, Description: f.Description, Mode: f.mode(), Required: f.Required,
				Vocabulary: l.vocabularyOf(f), PrintedField: f.PrintedField, MissingReasons: missingReasons(f),
			}
			if f.Computed != nil {
				field.Computed = &v1.RunFrame_Computed{FromField: f.Computed.FromField, Via: f.Computed.Via}
			}
			ent.Fields = append(ent.Fields, field)
		}
		fr.Entities = append(fr.Entities, ent)
	}
	return fr, nil
}

// missingReasons are the reasons a Missing value of f may give: the engine's
// default unless the schema names them.
func missingReasons(f fieldDef) []string {
	if f.MissingReasons != nil {
		return f.MissingReasons
	}
	return []string{"not_reported", "not_applicable"}
}

// identifierSchemes are the manifest's identifier schemes, as the API names them.
var identifierSchemes = map[string]v1.Identifier_Scheme{
	"doi":   v1.Identifier_Doi,
	"pmid":  v1.Identifier_Pmid,
	"pmcid": v1.Identifier_Pmcid,
	"arxiv": v1.Identifier_Arxiv,
}

// paperPMID is the PMID a paper id ends in, after its author and year:
// "Author_2019_31234567".
var paperPMID = regexp.MustCompile(`^.+_\d{4}_([1-9]\d{0,8})$`)

// Identifiers are the publication identifiers of the run's papers, by key:
// the one the manifest names, else the PMID the key ends in. Format 1 names
// one in identifiers; format 4 lists them in the paper's paper_records entry,
// and the first listed is the paper's, in the list's own order. A paper with
// neither is an error, as are two sharing one, and so is a listed kind the
// API does not hold or an empty value.
func (r *Run) Identifiers() (map[string]*v1.Identifier, error) {
	out := make(map[string]*v1.Identifier, len(r.Papers))
	byIdentifier := make(map[string]string, len(r.Papers))
	for _, rp := range r.Papers {
		p := rp.Key
		var id *v1.Identifier
		named, err := r.named(p)
		if err != nil {
			return nil, err
		}
		if named != nil {
			id = named
		} else if pmid := paperPMID.FindStringSubmatch(p); pmid != nil {
			id = &v1.Identifier{Scheme: v1.Identifier_Pmid, Value: pmid[1]}
		} else {
			return nil, fmt.Errorf("paper %q has no identifier in manifest.json and ends in no author, year and PMID", p)
		}
		key := id.GetScheme().String() + " " + id.GetValue()
		if other, ok := byIdentifier[key]; ok {
			return nil, fmt.Errorf("papers %q and %q share %s", other, p, key)
		}
		out[p], byIdentifier[key] = id, p
	}
	return out, nil
}

// named is the identifier the manifest gives paper p, nil when it gives none.
func (r *Run) named(p string) (*v1.Identifier, error) {
	type entry struct{ value, scheme string }
	var entries []entry
	if r.m.Format == formatFour {
		for _, e := range r.m.PaperRecords[p].Identifiers {
			entries = append(entries, entry{e.Value, e.Kind})
		}
	} else if e, ok := r.m.Identifiers[p]; ok {
		entries = append(entries, entry{e.Identifier, e.Scheme})
	}
	var first *v1.Identifier
	for _, e := range entries {
		scheme, known := identifierSchemes[e.scheme]
		if !known || e.value == "" {
			return nil, fmt.Errorf("manifest.json names paper %q's identifier %q of scheme %q, and needs one of doi, pmid, pmcid or arxiv", p, e.value, e.scheme)
		}
		if first == nil {
			first = &v1.Identifier{Scheme: scheme, Value: e.value}
		}
	}
	return first, nil
}

// listPapers are the papers the manifest lists, then any others tablesDir
// holds tables for, and which of them it holds tables for. A paper the run
// extracted whose tables are gone is an error, as is one that failed and has
// tables: either would be recorded as the other.
func listPapers(fsys fs.FS, m *manifest, tablesDir string) ([]string, map[string]bool, error) {
	extracted := map[string]bool{}
	if entries, err := fs.ReadDir(fsys, tablesDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				extracted[e.Name()] = true
			}
		}
	}
	for _, paper := range sortedKeys(m.PapersStatus) {
		_, failed := m.FailedPapers[paper]
		if m.PapersStatus[paper]["extract"] == "passed" && !failed && !extracted[paper] {
			return nil, nil, fmt.Errorf("the run extracted %q, and %s holds no tables of it", paper, tablesDir)
		}
	}
	for _, paper := range sortedKeys(extracted) {
		_, failed := m.FailedPapers[paper]
		status := m.PapersStatus[paper]["extract"]
		if failed || status != nil && status != "passed" {
			return nil, nil, fmt.Errorf("the run failed to extract %q, and %s holds tables of it", paper, tablesDir)
		}
	}
	listed := slices.Clone(m.Papers)
	for _, paper := range sortedKeys(extracted) {
		if !slices.Contains(listed, paper) {
			listed = append(listed, paper)
		}
	}
	return listed, extracted, nil
}

// Run is a run folder's run-level read: its manifest, the state the run
// ended in, the run's identity, its vocabularies and its papers. ReadPaper
// reads each extracted paper, and Plan composes the reads into the requests
// that record the run.
type Run struct {
	// Identity is the run's name, engine, roles, frames and run-wide pins;
	// its topic and its papers are each plan's.
	Identity *v1.RunCreateRequest
	// Vocabularies are the run's vocabularies as it ended: one per store a
	// frame field names.
	Vocabularies []*v1.VocabularyCreateRequest
	// Papers are every paper the run was given, then any it holds tables for.
	Papers []RunPaper

	fsys     fs.FS
	m        *manifest
	stateDir string
	current  *loaded
	terms    map[string]*v1.VocabularyCreateRequest // store field -> vocabulary
	shared   []string                               // the lookup tables shared_lookups/ holds
	log      reviewLog
}

// RunPaper is one of a run's papers.
type RunPaper struct {
	// Key is the paper's id as the engine names it.
	Key string
	// Extracted is whether the run holds the paper's tables, which only
	// ReadPaper reads.
	Extracted bool
}

// ReadRun reads the run-level files of the run folder at the root of fsys. A
// folder readManifest, chooseState or listPapers refuses is an error.
func ReadRun(fsys fs.FS) (*Run, error) {
	const dir = "."
	m, err := readManifest(fsys)
	if err != nil {
		return nil, err
	}
	stateDir, version, err := chooseState(fsys, dir, m)
	if err != nil {
		return nil, err
	}
	versions, err := schemaVersions(fsys, stateDir)
	if err != nil {
		return nil, err
	}
	r := &Run{fsys: fsys, m: m, stateDir: stateDir, terms: map[string]*v1.VocabularyCreateRequest{}}
	var frames []*v1.RunFrame
	for _, v := range versions {
		l, err := loadSchema(fsys, path.Join(stateDir, "schema", v))
		if err != nil {
			return nil, err
		}
		fr, err := l.frame()
		if err != nil {
			return nil, err
		}
		frames = append(frames, fr)
		if v == version {
			r.current = l
		}
	}
	if r.current == nil {
		return nil, fmt.Errorf("%s holds no schema %q", stateDir, version)
	}

	listed, extracted, err := listPapers(fsys, m, path.Join(stateDir, "tables"))
	if err != nil {
		return nil, err
	}
	for _, paper := range listed {
		r.Papers = append(r.Papers, RunPaper{Key: paper, Extracted: extracted[paper]})
	}

	r.Identity = &v1.RunCreateRequest{
		Name: firstOf(m.RunName, m.RunID),
		Engine: &v1.RunEngine{
			Name: engineName, Version: m.Code.GitSHA, Modified: m.modified,
			SourceSha256: prefixed(m.Code.SrcTreeSHA256),
		},
		Frames: frames,
	}
	for _, role := range sortedKeys(m.Models) {
		route := m.Models[role]
		rr := &v1.RunRole{Name: role, PromptSha256: prefixed(m.Prompts[role]["composed"])}
		if route.Provider != "" || route.Model != "" {
			rr.Model = &v1.Model{Provider: route.Provider, Name: route.Model, Effort: route.Thinking}
		}
		r.Identity.Roles = append(r.Identity.Roles, rr)
	}
	if r.shared, err = sharedLookups(fsys, dir); err != nil {
		return nil, err
	}
	if r.Identity.Pins, err = runPins(fsys, dir, stateDir, versions, m); err != nil {
		return nil, err
	}

	for _, e := range r.current.file.Entities {
		for _, f := range e.Fields {
			name := e.Name + "." + f.Name
			if f.Vocabulary == nil || r.current.vocabs[storeKey(f)] != name {
				continue
			}
			var v *v1.VocabularyCreateRequest
			// As the engine does, an authority table wins over a store.
			if f.Vocabulary.AuthorityTable != "" {
				v, err = readAuthorityTable(fsys, r.current.dir, f, name)
			} else {
				v, err = readVocabulary(fsys, path.Join(r.current.dir, f.Vocabulary.Store), name, f.Vocabulary.Mode == "closed", f.Vocabulary.Authority)
			}
			if err != nil {
				return nil, err
			}
			r.Vocabularies = append(r.Vocabularies, v)
			r.terms[f.Name] = v
		}
	}
	if r.log, err = readReviewLog(fsys, path.Join(dir, "logs")); err != nil {
		return nil, err
	}
	return r, nil
}

// Paper is one extracted paper's read: its result, the files the run wrote
// for it, and what its folder holds that the records carry only in part.
type Paper struct {
	// Key is the paper's key among the run's papers.
	Key string
	// Result is the paper's result; its topic, run and paper ids are each
	// plan's.
	Result *v1.ResultCreateRequest
	// Pins digest the files the run wrote for the paper.
	Pins []*v1.RunPin
	// Warnings are the paper's own; Plan adds those of its review set.
	Warnings []Warning

	trace    map[string]any // the paper's formal record; nil where it has none
	rows     []*row
	selected map[string]bool // the item keys its certificate chose
	lost     *paperLosses
}

// ReadPaper reads the files the run wrote for its extracted paper of the
// key. A key of no paper the run extracted is an error.
func (r *Run) ReadPaper(key string) (*Paper, error) {
	const dir = "."
	if !slices.Contains(r.Papers, RunPaper{Key: key, Extracted: true}) {
		return nil, fmt.Errorf("the run extracted no paper %q", key)
	}
	p := &Paper{Key: key}
	var err error
	if p.Pins, err = paperPins(r.fsys, dir, r.stateDir, key, r.shared); err != nil {
		return nil, err
	}
	pdir := path.Join(r.stateDir, "tables", key)
	if err := readJSON(r.fsys, path.Join(pdir, "formal.json"), &p.trace); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if v := p.trace["formal_ir_version"]; v != nil && !slices.Contains(formalFormats, fmt.Sprint(v)) {
		return nil, fmt.Errorf("the formal record of %s has format %q, not one of %q", key, fmt.Sprint(v), formalFormats)
	}
	if p.Result, p.rows, p.lost, err = readResult(r.fsys, pdir, key, r.current, r.Identity.GetFrames(), p.trace); err != nil {
		return nil, err
	}
	if p.trace == nil {
		p.lost.noAtom = 0 // the missing record is the loss
		warn(&p.Warnings, key, "the paper has no formal record, so its cells cite no atom and it has no review items", 1)
	} else {
		var certified bool
		if p.selected, certified, err = certificateSelection(r.fsys, dir, pdir, key, p.trace); err != nil {
			return nil, err
		}
		if !certified {
			warn(&p.Warnings, key, "no certificate, so selected is false on its review items because none was computed", 1)
		}
	}
	p.lost.warnings(&p.Warnings, key)
	return p, nil
}

// Read reads the run folder at the root of fsys into the requests that
// record it in the topic: ReadRun, ReadPaper of each extracted paper, then
// Plan.
func Read(fsys fs.FS, topicID string, papers map[string]string) (*Plan, error) {
	r, err := ReadRun(fsys)
	if err != nil {
		return nil, err
	}
	var read []*Paper
	for _, rp := range r.Papers {
		if !rp.Extracted {
			continue
		}
		p, err := r.ReadPaper(rp.Key)
		if err != nil {
			return nil, err
		}
		read = append(read, p)
	}
	return r.Plan(topicID, papers, read)
}

// Plan composes the run's read and the reads of its extracted papers into
// the requests that record it in the topic: a paper's review set holds what
// its paper alone claims, and the run-wide set what spans papers. papers maps
// each of the run's keys to the topic's paper id. A paper the reads lack is an
// error, as is a plan the API would refuse only at its end, once records it
// cannot take back are written. Plan changes no read, so one read plans more
// than once.
func (r *Run) Plan(topicID string, papers map[string]string, read []*Paper) (*Plan, error) {
	byKey := make(map[string]*Paper, len(read))
	for _, p := range read {
		byKey[p.Key] = p
	}
	p := &Plan{Run: proto.CloneOf(r.Identity)}
	p.Run.TopicId = topicID
	var reads []*Paper // in the run's order
	extracted := map[string]bool{}
	for _, rp := range r.Papers {
		id, ok := papers[rp.Key]
		if !ok {
			return nil, fmt.Errorf("the run's paper %q has no paper of the topic", rp.Key)
		}
		out := &v1.RunPaper{PaperId: id, InputSha256: prefixed(r.m.Inputs.Bundles[rp.Key]), Outcome: v1.RunPaper_Extracted}
		if rp.Extracted {
			pr := byKey[rp.Key]
			if pr == nil {
				return nil, fmt.Errorf("the plan has no read of the run's paper %q", rp.Key)
			}
			out.Pins = pr.Pins
			reads = append(reads, pr)
			extracted[rp.Key] = true
		} else {
			out.Outcome, out.Reason = v1.RunPaper_Failed, failedReason(r.m, rp.Key)
		}
		p.Run.Papers = append(p.Run.Papers, out)
	}
	for _, v := range r.Vocabularies {
		p.Vocabularies = append(p.Vocabularies, proto.CloneOf(v))
	}

	// Results and review sets, paper by paper, then the run-wide set.
	rs := newReviewItems(*r.m, r.terms)
	for _, pr := range reads {
		p.Warnings = append(p.Warnings, pr.Warnings...)
		if pr.trace != nil {
			rs.addPaper(pr.Key, pr.trace, pr.rows, pr.selected)
		}
		res := proto.CloneOf(pr.Result)
		res.PaperId = papers[pr.Key]
		p.Papers = append(p.Papers, PaperRecords{Result: res})
	}
	for _, kind := range sortedKeys(r.log.others) {
		warn(&p.Warnings, "", "log lines are not loaded: "+kind, r.log.others[kind])
	}
	warn(&p.Warnings, "", "log lines are of another branch or an earlier attempt, and are not loaded", r.log.outside)
	for _, l := range r.log.items {
		paper := l.paper
		if !extracted[paper] {
			paper = ""
		}
		rs.addLogged(paper, l.item)
	}
	for i, pr := range reads {
		// An item shows only evidence its paper's result holds.
		held := map[string]bool{}
		for _, e := range p.Papers[i].Result.GetEvidence() {
			held[e.GetKey()] = true
		}
		items, dropped := rs.itemsOf(pr.Key), 0
		for _, item := range items {
			item.EvidenceKeys = slices.DeleteFunc(item.EvidenceKeys, func(k string) bool {
				gone := !held[k]
				if gone && !pr.lost.atoms[k] { // those are counted already
					dropped++
				}
				return gone
			})
		}
		warn(&p.Warnings, pr.Key, "review items cite evidence the result does not hold, and drop those citations", dropped)
		p.Papers[i].ReviewSet = &v1.ReviewSetCreateRequest{TopicId: topicID, PaperId: papers[pr.Key], ReviewItems: items}

		var cells []*v1.ResultCell
		for _, row := range p.Papers[i].Result.GetRows() {
			cells = append(cells, row.GetCells()...)
		}
		replaceNULs(&p.Warnings, pr.Key, "evidence passages", p.Papers[i].Result.GetEvidence())
		replaceNULs(&p.Warnings, pr.Key, "cells", cells)
		replaceNULs(&p.Warnings, pr.Key, "review items", items)
	}
	p.RunWide = &v1.ReviewSetCreateRequest{TopicId: topicID, ReviewItems: rs.itemsOf("")}
	replaceNULs(&p.Warnings, "", "review items", p.RunWide.GetReviewItems())
	replaceNULs(&p.Warnings, "", "vocabularies", p.Vocabularies)
	p.Warnings = append(p.Warnings, rs.warnings...)
	return p, p.whole()
}

// The API's caps on a request body: service-api-standard takes a run's
// results, vocabularies and review sets up to recordMaxBody, and every other
// body, CreateRun's among them, up to library-api's default.
const (
	recordMaxBody = 8 << 20
	runMaxBody    = 1 << 20
)

// idPlace is as long as any id the API gives, and stands for each a request
// may carry when a body is measured: Plan may run before the ids are known, or
// whether the load names files.
var idPlace = strings.Repeat("x", 64)

func withIDs(b proto.Message) proto.Message {
	b = proto.Clone(b)
	switch b := b.(type) {
	case *v1.RunCreateRequest:
		b.TopicId = idPlace
		for _, p := range b.Papers {
			p.PaperId, p.PublicationFileId = idPlace, idPlace
		}
	case *v1.VocabularyCreateRequest:
		b.TopicId, b.RunId = idPlace, idPlace
	case *v1.ResultCreateRequest:
		b.TopicId, b.RunId, b.PaperId = idPlace, idPlace, idPlace
	case *v1.ReviewSetCreateRequest:
		b.TopicId, b.RunId, b.PaperId = idPlace, idPlace, idPlace
	}
	return b
}

// whole is an error for a plan the server would refuse only at its end, once
// records it cannot take back are written: a vocabulary a frame names and the
// plan lacks, which makes the run-wide set incomplete, a row, a value or an
// item that parentsHeld, valuesHeld or coversHeld refuses, or a body over its
// cap once its ids are filled in.
func (p *Plan) whole() error {
	held := map[string]bool{}
	for _, v := range p.Vocabularies {
		held[v.GetName()] = true
	}
	for _, f := range p.Run.GetFrames() {
		for _, e := range f.GetEntities() {
			for _, field := range e.GetFields() {
				if name := field.GetVocabulary(); name != "" && !held[name] {
					return fmt.Errorf("frame %s names vocabulary %s, which the run folder does not hold as the run ended", f.GetVersion(), name)
				}
			}
		}
	}
	if err := p.parentsHeld(); err != nil {
		return err
	}
	if err := p.valuesHeld(); err != nil {
		return err
	}
	if err := p.coversHeld(); err != nil {
		return err
	}
	bodies := []proto.Message{p.RunWide}
	for _, v := range p.Vocabularies {
		bodies = append(bodies, v)
	}
	for _, r := range p.Papers {
		bodies = append(bodies, r.Result, r.ReviewSet)
	}
	var over []string
	check := func(b proto.Message, limit int) error {
		doc, err := contract.Marshal(withIDs(b))
		if err != nil {
			return err
		}
		if len(doc) > limit {
			over = append(over, fmt.Sprintf("%s of %d bytes, over its cap of %d", b.ProtoReflect().Descriptor().Name(), len(doc), limit))
		}
		return nil
	}
	if err := check(p.Run, runMaxBody); err != nil {
		return err
	}
	for _, b := range bodies {
		if err := check(b, recordMaxBody); err != nil {
			return err
		}
	}
	if len(over) > 0 {
		return fmt.Errorf("%d requests are over the API's cap on a request body: %s", len(over), strings.Join(over, ", "))
	}
	return nil
}

// parentsHeld is an error for a result row whose parent is not an earlier row
// of its result, of the entity its own names as its parent.
func (p *Plan) parentsHeld() error {
	type entity struct{ version, name string }
	parents := map[entity]string{}
	for _, f := range p.Run.GetFrames() {
		for _, e := range f.GetEntities() {
			parents[entity{f.GetVersion(), e.GetName()}] = e.GetParent()
		}
	}
	for _, r := range p.Papers {
		seen := map[string]string{} // row key -> its entity
		for _, row := range r.Result.GetRows() {
			want := parents[entity{r.Result.GetSchemaVersion(), row.GetEntity()}]
			got, held := seen[row.GetParentKey()]
			if got != want || (row.GetParentKey() != "" && !held) {
				return fmt.Errorf("row %q of entity %q follows no parent row of entity %q", row.GetKey(), row.GetEntity(), want)
			}
			seen[row.GetKey()] = row.GetEntity()
		}
	}
	return nil
}

// valuesHeld is an error for a row key the run holds twice, in one result or
// two, and for a missing value whose reason its field does not give.
func (p *Plan) valuesHeld() error {
	type field struct{ version, entity, name string }
	reasons := map[field][]string{}
	for _, f := range p.Run.GetFrames() {
		for _, e := range f.GetEntities() {
			for _, d := range e.GetFields() {
				reasons[field{f.GetVersion(), e.GetName(), d.GetName()}] = d.GetMissingReasons()
			}
		}
	}
	seen := map[string]bool{}
	for _, r := range p.Papers {
		for _, row := range r.Result.GetRows() {
			if seen[row.GetKey()] {
				return fmt.Errorf("the run holds row %q twice", row.GetKey())
			}
			seen[row.GetKey()] = true
			for _, cell := range row.GetCells() {
				given := reasons[field{r.Result.GetSchemaVersion(), row.GetEntity(), cell.GetField()}]
				for _, v := range cell.GetValues() {
					if v.GetKind() == v1.Value_Missing && (v.GetMissing() == "" || !slices.Contains(given, v.GetMissing())) {
						return fmt.Errorf("row %q gives %q as missing for the reason %q, not one of its field's %q", row.GetKey(), cell.GetField(), v.GetMissing(), given)
					}
				}
			}
		}
	}
	return nil
}

// coversHeld is an error for a review item covering a row its paper's result,
// or for the run-wide set any result, does not hold, or a field the row's
// entity does not declare.
func (p *Plan) coversHeld() error {
	type entity struct{ version, name string }
	fields := map[entity]map[string]bool{}
	for _, f := range p.Run.GetFrames() {
		for _, e := range f.GetEntities() {
			key := entity{f.GetVersion(), e.GetName()}
			fields[key] = map[string]bool{}
			for _, field := range e.GetFields() {
				fields[key][field.GetName()] = true
			}
		}
	}
	check := func(set *v1.ReviewSetCreateRequest, declared map[string]map[string]bool) error {
		for _, item := range set.GetReviewItems() {
			for _, c := range item.GetCovers() {
				if !declared[c.GetRowKey()][c.GetField()] {
					return fmt.Errorf("a %s review item covers a row or field its results do not hold", item.GetKind())
				}
			}
		}
		return nil
	}
	all := map[string]map[string]bool{} // row key -> its entity's fields
	for _, r := range p.Papers {
		own := map[string]map[string]bool{}
		for _, row := range r.Result.GetRows() {
			own[row.GetKey()] = fields[entity{r.Result.GetSchemaVersion(), row.GetEntity()}]
			all[row.GetKey()] = own[row.GetKey()]
		}
		if err := check(r.ReviewSet, own); err != nil {
			return err
		}
	}
	return check(p.RunWide, all)
}

// replaceNULs replaces the NUL characters of each of ms, which are what, and
// warns of how many held one.
func replaceNULs[M proto.Message](ws *[]Warning, paper, what string, ms []M) {
	n := 0
	for _, m := range ms {
		if replaceNUL(m.ProtoReflect()) {
			n++
		}
	}
	warn(ws, paper, what+" hold a NUL character, which the API's store cannot hold; each is written as U+FFFD", n)
}

// replaceNUL writes each NUL character of m's strings as U+FFFD, as a
// Postgres jsonb string cannot hold one, and is whether m held one.
func replaceNUL(m protoreflect.Message) bool {
	held := false
	clean := func(fd protoreflect.FieldDescriptor, v protoreflect.Value) protoreflect.Value {
		switch {
		case fd.Message() != nil:
			held = replaceNUL(v.Message()) || held
		case fd.Kind() == protoreflect.StringKind && strings.ContainsRune(v.String(), 0):
			held = true
			return protoreflect.ValueOfString(strings.ReplaceAll(v.String(), "\x00", "\uFFFD"))
		}
		return v
	}
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if !fd.IsList() {
			m.Set(fd, clean(fd, v))
			return true
		}
		for i := range v.List().Len() {
			v.List().Set(i, clean(fd, v.List().Get(i)))
		}
		return true
	})
	return held
}

// chooseState is the folder holding the run's final state and its schema
// version: the curated branch's saved state, which a finished run always
// holds. A run folder exported as one branch's state holds that branch's
// summary.json, schema/ and tables/ at its root. A folder with neither is an
// error.
func chooseState(fsys fs.FS, dir string, m *manifest) (string, string, error) {
	pick := func(rel, branch string) (string, string, error) {
		stateDir := path.Join(dir, rel)
		version := m.Schema[branch].Version
		if version == "" {
			vs, err := schemaVersions(fsys, stateDir)
			if err != nil {
				return "", "", err
			}
			if len(vs) == 0 {
				return "", "", fmt.Errorf("%s holds no schema version", stateDir)
			}
			version = vs[len(vs)-1]
		}
		return stateDir, version, nil
	}
	branch := path.Join("branches", curatorBranch)
	if _, err := fs.Stat(fsys, path.Join(dir, branch, "summary.json")); err == nil {
		return pick(branch, curatorBranch)
	}
	var exported struct {
		Branch        string `json:"branch"`
		SchemaVersion string `json:"schema_version"`
	}
	if _, err := fs.Stat(fsys, path.Join(dir, "schema")); err == nil {
		err := readJSON(fsys, path.Join(dir, "summary.json"), &exported)
		switch {
		case err == nil && exported.Branch != curatorBranch:
			return "", "", fmt.Errorf("summary.json is of branch %q, not %q", exported.Branch, curatorBranch)
		case err == nil && exported.SchemaVersion != "":
			return dir, exported.SchemaVersion, nil
		case err == nil:
			return pick(".", curatorBranch)
		case !errors.Is(err, fs.ErrNotExist):
			return "", "", err
		}
	}
	return "", "", fmt.Errorf("the run is finished but holds no summary.json of its %s branch, under %s or at the root of an export", curatorBranch, branch)
}

// schemaVersions are the state's schema versions in the order the run
// adopted them.
func schemaVersions(fsys fs.FS, stateDir string) ([]string, error) {
	entries, err := fs.ReadDir(fsys, path.Join(stateDir, "schema"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if _, err := fs.Stat(fsys, path.Join(stateDir, "schema", e.Name(), "schema.yaml")); e.IsDir() && err == nil {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

func failedReason(m *manifest, paper string) string {
	if f, ok := m.FailedPapers[paper]; ok {
		return firstOf(f.Reason, f.Status, "failed its extraction gate")
	}
	if s, ok := m.PapersStatus[paper]["extract"].(string); ok && s != "" {
		return "extract: " + s
	}
	return "not extracted"
}

// pinner digests files of the run folder, each once, named relative to it.
type pinner struct {
	fsys fs.FS
	seen map[string]bool
	out  []*v1.RunPin
}

func (p *pinner) glob(role, pattern string) error {
	matches, err := fs.Glob(p.fsys, pattern)
	if err != nil {
		return err
	}
	sort.Strings(matches)
	for _, rel := range matches {
		if p.seen[rel] {
			continue
		}
		digest, err := fileDigest(p.fsys, rel)
		if err != nil {
			return err
		}
		p.seen[rel] = true
		p.out = append(p.out, &v1.RunPin{Role: role, Name: rel, Sha256: digest})
	}
	return nil
}

// runPins digests the run-wide files no record holds: its rules, seeds,
// authority tables and its replay of the formal rules. A schema's and a
// vocabulary's digests are their records'.
func runPins(fsys fs.FS, dir, stateDir string, versions []string, m *manifest) ([]*v1.RunPin, error) {
	p := &pinner{fsys: fsys, seen: map[string]bool{}}
	for _, v := range versions {
		sdir := path.Join(stateDir, "schema", v)
		if err := p.glob("rules", path.Join(sdir, "rules.yaml")); err != nil {
			return nil, err
		}
		if err := p.glob("authority", path.Join(sdir, "authorities", "*")); err != nil {
			return nil, err
		}
	}
	if err := p.glob("replay", path.Join(dir, "formal-replay.json")); err != nil {
		return nil, err
	}
	// Inputs the run read from outside its folder, by the digests it recorded.
	for _, in := range []struct {
		role, folder string
		files        map[string]string
	}{{"seed", "seeds", m.Inputs.Seeds}, {"authority", "authorities", m.Inputs.Authorities}} {
		for _, name := range sortedKeys(in.files) {
			if digest := prefixed(in.files[name]); digest != "" {
				p.out = append(p.out, &v1.RunPin{Role: in.role, Name: in.folder + "/" + name, Sha256: digest})
			}
		}
	}
	return p.out, nil
}

// paperPins digests what the run wrote for one paper: its formal records,
// its certificate, its tables, its extraction program and the extractor's
// check of it, and its judge's rows. shared are the lookup tables an export
// holds once for every paper, in shared_lookups/.
func paperPins(fsys fs.FS, dir, stateDir, paper string, shared []string) ([]*v1.RunPin, error) {
	p := &pinner{fsys: fsys, seen: map[string]bool{}}
	pdir := path.Join(stateDir, "tables", paper)
	edir := path.Join(dir, "extractions", paper)
	for _, g := range []struct{ role, pattern string }{
		{"ir", path.Join(pdir, "formal.json")},
		{"ir", path.Join(edir, "formal.json")},
		{"certificate", path.Join(pdir, "cert.json")},
		{"certificate", path.Join(edir, "cert.json")},
		{"tables", path.Join(pdir, "*.jsonl")},
		{"extractor", path.Join(edir, "extract.py")},
		{"check", path.Join(edir, "check.json")},
		{"judge", path.Join(dir, "judge", paper+".jsonl")},
		{"judge", path.Join(stateDir, "judge", paper+".jsonl")},
	} {
		if err := p.glob(g.role, g.pattern); err != nil {
			return nil, err
		}
	}
	for _, name := range shared {
		if _, err := fs.Stat(fsys, path.Join(pdir, name)); err == nil {
			continue // the paper's own copy is pinned among its tables
		}
		if err := p.glob("tables", path.Join(dir, "shared_lookups", name)); err != nil {
			return nil, err
		}
	}
	return p.out, nil
}

// sharedLookups are the lookup tables shared_lookups_manifest.json says an
// export holds once, in shared_lookups/, for each of its papers' tables.
func sharedLookups(fsys fs.FS, dir string) ([]string, error) {
	var m struct {
		Files map[string]json.RawMessage `json:"files"`
	}
	err := readJSON(fsys, path.Join(dir, "shared_lookups_manifest.json"), &m)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := sortedKeys(m.Files)
	for _, name := range names {
		if path.Base(name) != name {
			return nil, fmt.Errorf("shared_lookups_manifest.json names %q, which is not a file of shared_lookups/", name)
		}
	}
	return names, nil
}

// entryKeys are the keys an entry has in a store file; any other is an
// attribute.
var entryKeys = map[string]bool{"id": true, "label": true, "scope": true, "excludes": true, "status": true, "authority": true,
	"aliases": true, "broader": true, "components": true, "defined_from": true, "introduced_in": true, "history": true}

// readVocabulary reads one store file (vocab/<field>.yaml): its live entries
// and its retired ids.
func readVocabulary(fsys fs.FS, path, name string, closed bool, authority string) (*v1.VocabularyCreateRequest, error) {
	b, err := readFile(fsys, path)
	if err != nil {
		return nil, err
	}
	var store struct {
		Version string           `yaml:"version"`
		Entries []map[string]any `yaml:"entries"`
		Retired []struct {
			OldID         string   `yaml:"old_id"`
			Reason        string   `yaml:"reason"`
			Version       string   `yaml:"version"`
			ReplacedBy    string   `yaml:"replaced_by"`
			Consider      []string `yaml:"consider"`
			TargetField   string   `yaml:"target_field"`
			MigrationRule string   `yaml:"migration_rule"`
		} `yaml:"retired"`
	}
	if err := yaml.Unmarshal(b, &store); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	v := &v1.VocabularyCreateRequest{Name: name, Version: store.Version, Sha256: digestOf(b), Closed: closed, Authority: authority}
	for _, raw := range store.Entries {
		e := &v1.VocabularyEntry{
			Id: str(raw["id"]), Label: str(raw["label"]), Scope: str(raw["scope"]), Excludes: str(raw["excludes"]),
			Broader: str(raw["broader"]), Aliases: strs(raw["aliases"]), Components: strs(raw["components"]),
			Authority: authorityOf(raw["authority"]),
		}
		switch firstOf(str(raw["status"]), "active") {
		case "active":
			e.Status = v1.VocabularyEntry_Active
		case "provisional":
			e.Status = v1.VocabularyEntry_Provisional
		default:
			continue // a retired entry is in the retired list
		}
		for _, k := range sortedKeys(raw) {
			if !entryKeys[k] {
				e.Attributes = append(e.Attributes, &v1.VocabularyEntry_Attribute{Name: k, Value: text(raw[k])})
			}
		}
		v.Entries = append(v.Entries, e)
	}
	for _, r := range store.Retired {
		v.Retired = append(v.Retired, &v1.Vocabulary_Retired{
			OldId: r.OldID, Reason: r.Reason, Version: r.Version, ReplacedBy: r.ReplacedBy,
			Consider: r.Consider, TargetField: r.TargetField, MigrationRule: r.MigrationRule,
		})
	}
	return v, nil
}

// authorityOf is an entry's mapping to a standard: its source, and every
// other key of the engine's mapping as an attribute.
func authorityOf(raw any) *v1.VocabularyEntry_Authority {
	a, ok := raw.(map[string]any)
	if !ok || len(a) == 0 {
		return nil
	}
	source := firstOf(str(a["source"]), str(a["name"]))
	out := &v1.VocabularyEntry_Authority{Source: source}
	for _, k := range sortedKeys(a) {
		if (k == "source" || k == "name") && str(a[k]) == source {
			continue
		}
		out.Attributes = append(out.Attributes, &v1.VocabularyEntry_Attribute{Name: k, Value: text(a[k])})
	}
	return out
}

// readAuthorityTable builds a closed vocabulary from its authority table, as
// the engine does on load: an entry per term, its id under the table's id
// scheme, then the curator's aliases from vocab/<field>.closed-aliases.yaml.
func readAuthorityTable(fsys fs.FS, schemaDir string, f fieldDef, name string) (*v1.VocabularyCreateRequest, error) {
	file := path.Join(schemaDir, f.Vocabulary.AuthorityTable)
	b, err := readFile(fsys, file)
	if err != nil {
		return nil, err
	}
	var table struct {
		Standard struct {
			Name    string `yaml:"name"`
			Version string `yaml:"version"`
		} `yaml:"standard"`
		IDScheme string `yaml:"id_scheme"`
		Terms    []struct {
			Code       string         `yaml:"code"`
			Label      string         `yaml:"label"`
			Definition string         `yaml:"definition"`
			Excludes   string         `yaml:"excludes"`
			Broader    string         `yaml:"broader"`
			Attributes map[string]any `yaml:"attributes"`
			Synonyms   []struct {
				Text string `yaml:"text"`
			} `yaml:"synonyms"`
		} `yaml:"terms"`
	}
	if err := yaml.Unmarshal(b, &table); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	termID := func(code, label string) string {
		if table.IDScheme == "code" {
			return code
		}
		return slugify(label)
	}
	labels := map[string]string{}
	for _, t := range table.Terms {
		labels[t.Code] = t.Label
	}
	v := &v1.VocabularyCreateRequest{Name: name, Version: "v001", Sha256: digestOf(b), Closed: true, Authority: f.Vocabulary.Authority}
	byID := map[string]*v1.VocabularyEntry{}
	for _, t := range table.Terms {
		e := &v1.VocabularyEntry{
			Id: termID(t.Code, t.Label), Label: t.Label, Status: v1.VocabularyEntry_Active,
			Scope: strings.TrimSpace(t.Definition), Excludes: strings.TrimSpace(t.Excludes),
			Authority: &v1.VocabularyEntry_Authority{Source: table.Standard.Name, Attributes: []*v1.VocabularyEntry_Attribute{
				{Name: "code", Value: t.Code}, {Name: "version", Value: table.Standard.Version},
			}},
		}
		if t.Broader != "" {
			e.Broader = termID(t.Broader, labels[t.Broader])
		}
		seen := map[string]bool{normalizeLabel(t.Label): true}
		for _, s := range t.Synonyms {
			if key := normalizeLabel(s.Text); !seen[key] {
				seen[key] = true
				e.Aliases = append(e.Aliases, s.Text)
			}
		}
		for _, k := range sortedKeys(t.Attributes) {
			e.Attributes = append(e.Attributes, &v1.VocabularyEntry_Attribute{Name: k, Value: text(t.Attributes[k])})
		}
		v.Entries = append(v.Entries, e)
		byID[e.Id] = e
	}
	aliases := path.Join(schemaDir, "vocab", f.Name+".closed-aliases.yaml")
	if ab, err := readFile(fsys, aliases); err == nil {
		var replay struct {
			Version string `yaml:"version"`
			Aliases []struct {
				ID    string `yaml:"id"`
				Alias string `yaml:"alias"`
			} `yaml:"aliases"`
		}
		if err := yaml.Unmarshal(ab, &replay); err != nil {
			return nil, fmt.Errorf("%s: %w", aliases, err)
		}
		v.Version = firstOf(replay.Version, v.Version)
		for _, a := range replay.Aliases {
			if e := byID[a.ID]; e != nil && !slices.Contains(e.Aliases, a.Alias) {
				e.Aliases = append(e.Aliases, a.Alias)
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range v.Entries {
		sort.Strings(e.Aliases)
	}
	return v, nil
}

var (
	whitespace = regexp.MustCompile(`\s+`)
	nonSlug    = regexp.MustCompile(`[^a-z0-9]+`)
	// dashes are folded to "-", as the engine's label key folds them.
	dashes = strings.NewReplacer("‐", "-", "‑", "-", "‒", "-", "–", "-", "—", "-", "―", "-", "−", "-", "﹘", "-", "﹣", "-", "－", "-")
)

// normalizeLabel is the engine's lookup key for a label: NFKC, dashes folded,
// case folded, whitespace collapsed.
func normalizeLabel(s string) string {
	s = dashes.Replace(norm.NFKC.String(s))
	return strings.TrimSpace(whitespace.ReplaceAllString(strings.ToLower(s), " "))
}

// slugify is the engine's slug id: the label's key, ASCII-folded, each run
// of anything but a-z and 0-9 one "_".
func slugify(label string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(normalizeLabel(label)) {
		if r < unicode.MaxASCII {
			b.WriteRune(r)
		}
	}
	return strings.Trim(nonSlug.ReplaceAllString(b.String(), "_"), "_")
}
