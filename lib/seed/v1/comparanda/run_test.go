package comparanda

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/metacensus/library-api/go/contract"
	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
)

// testdata/synthetic-run is a run folder in the engine's layout, assembled
// from the engine's synthetic public bundle: its schema, vocabulary, rules
// and certificate files as they are, its one row as the table builder
// writes it, and a formal sidecar holding the bundle's atoms, readings and
// certificate derivations under their legacy ids. Its manifest, its one log
// line, its engine and prompt digests and the sidecar's one derivation, the
// contract example's, are synthetic. library-api's
// contract examples were built from the same bundle, and the tests hold the
// plan's records to them.
const (
	topic = "topc:0192a642-817d-7a3e-a282-d7a282ebd482"
	paper = "papr:0192a642-817d-7a3e-a282-d7a282ebd483"
)

var fixture = os.DirFS("testdata/synthetic-run")

// fixture4 is fixture as the engine's format 4 manifest lays a run out: inline
// quotes for evidence, no formal record or certificate, no rules file, and the
// judge's rows under the branch.
var fixture4 = os.DirFS("testdata/synthetic-run-4")

func read(t *testing.T, fsys fs.FS) *Plan {
	t.Helper()
	p, err := Read(fsys, topic, map[string]string{"synthetic-workshop": paper})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// example reads one of library-api's contract examples of a run's records.
func example(t *testing.T, name string, m proto.Message) {
	t.Helper()
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/metacensus/library-api")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	dir, err := cmd.Output()
	if err != nil {
		t.Fatalf("locate library-api: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(dir)), "go", "contract", "testdata", "run", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.Unmarshal(b, m); err != nil {
		t.Fatal(err)
	}
}

// same fails unless got equals the contract's example want.
func same(t *testing.T, what string, got, want any, opts ...cmp.Option) {
	t.Helper()
	if diff := cmp.Diff(want, got, append(opts, protocmp.Transform())...); diff != "" {
		t.Errorf("%s differs (-want +got):\n%s", what, diff)
	}
}

// items compares a set's items as the contract's examples hold them: a
// summary is words for a person, and covers have no order.
var items = cmp.Options{
	protocmp.IgnoreFields(&v1.ReviewItem{}, "summary"),
	protocmp.SortRepeated(func(a, b *v1.ReviewItem_Claim) bool { return a.GetRowKey()+a.GetField() < b.GetRowKey()+b.GetField() }),
	cmpopts.SortSlices(func(a, b *v1.ReviewItem) bool { return a.GetKey() < b.GetKey() }),
}

func pinned(pins []*v1.RunPin) (out []string) {
	for _, p := range pins {
		out = append(out, p.GetRole()+" "+p.GetName())
	}
	return out
}

// A loaded result holds what the API accepts: a rule names only fields of its
// row's entity in the result's frame, a migration names a frame of the run, and
// a migration's cell has no evidence of its own.
func TestRead_ResultsPassTheAPIsRefusals(t *testing.T) {
	fsys := exported(t)
	editJSON(t, fsys, table, func(row map[string]any) {
		mapOf(row["src"])["tested"] = map[string]any{"kind": "migration", "rule": 2, "version": "s001"}
	})
	editJSON(t, fsys, sidecar, func(trace map[string]any) {
		mapOf(mapOf(mapOf(trace["derivations"])[rowKey])["net_count"])["same_row_premises"] = map[string]any{"tested": "3", "ghost": "1"}
	})
	p := read(t, fsys)

	frames := map[string]*v1.RunFrame{}
	for _, fr := range p.Run.GetFrames() {
		frames[fr.GetVersion()] = fr
	}
	var fieldsSeen, migrationsSeen int
	for _, paper := range p.Papers {
		res := paper.Result
		fields := map[string]map[string]bool{}
		for _, e := range frames[res.GetSchemaVersion()].GetEntities() {
			fields[e.GetName()] = map[string]bool{}
			for _, f := range e.GetFields() {
				fields[e.GetName()][f.GetName()] = true
			}
		}
		for _, row := range res.GetRows() {
			for _, cell := range row.GetCells() {
				for _, d := range cell.GetDerivations() {
					for _, f := range d.GetFields() {
						fieldsSeen++
						if !fields[row.GetEntity()][f] {
							t.Errorf("%s.%s: rule %s names %q, which is no field of %s", row.GetKey(), cell.GetField(), d.GetRule(), f, row.GetEntity())
						}
					}
				}
				if m := cell.GetMigration(); m != nil {
					migrationsSeen++
					if frames[m.GetVersion()] == nil {
						t.Errorf("%s.%s: migration to %q, which is no frame of the run", row.GetKey(), cell.GetField(), m.GetVersion())
					}
					if len(cell.GetEvidenceKeys()) > 0 {
						t.Errorf("%s.%s: a migration beside evidence %v", row.GetKey(), cell.GetField(), cell.GetEvidenceKeys())
					}
				}
			}
		}
	}
	if fieldsSeen == 0 || migrationsSeen == 0 {
		t.Errorf("the fixture exercised %d rule fields and %d migrations, want some of each", fieldsSeen, migrationsSeen)
	}
}

func TestRead_MatchesTheContractExamples(t *testing.T) {
	p := read(t, fixture)

	var wantRun v1.Run
	example(t, "Run", &wantRun)
	same(t, "the run's frames", p.Run.GetFrames(), wantRun.GetFrames())
	if len(p.Run.GetPapers()) != 1 || p.Run.GetPapers()[0].GetPaperId() != paper || p.Run.GetPapers()[0].GetOutcome() != v1.RunPaper_Extracted {
		t.Fatalf("papers = %v", p.Run.GetPapers())
	}
	if got, want := pinned(p.Run.GetPins()), []string{"rules branches/curator-on/schema/s001/rules.yaml"}; !slices.Equal(got, want) {
		t.Errorf("run pins = %v, want %v", got, want)
	}
	if got, want := pinned(p.Run.GetPapers()[0].GetPins()), []string{
		"ir branches/curator-on/tables/synthetic-workshop/formal.json",
		"certificate branches/curator-on/tables/synthetic-workshop/cert.json",
		"tables branches/curator-on/tables/synthetic-workshop/batchs.jsonl",
	}; !slices.Equal(got, want) {
		t.Fatalf("paper pins = %v, want %v", got, want)
	}
	// The certificate and rules are the bundle's, so their digests are the example's.
	same(t, "the certificate's digest", p.Run.GetPapers()[0].GetPins()[1].GetSha256(), wantRun.GetPapers()[0].GetPins()[1].GetSha256())
	same(t, "the rules' digest", p.Run.GetPins()[0].GetSha256(), wantRun.GetPins()[0].GetSha256())

	if len(p.Vocabularies) != 1 || len(p.Papers) != 1 {
		t.Fatalf("%d vocabularies and %d papers, want one of each", len(p.Vocabularies), len(p.Papers))
	}
	var vocab, wantVocab v1.Vocabulary
	reencode(t, p.Vocabularies[0], &vocab)
	example(t, "Vocabulary", &wantVocab)
	same(t, "the vocabulary", &vocab, &wantVocab, protocmp.IgnoreFields(&v1.Vocabulary{}, "id", "recorded", "topic_id", "run_id"))

	var result, wantResult v1.Result
	reencode(t, p.Papers[0].Result, &result)
	example(t, "Result", &wantResult)
	same(t, "the result", &result, &wantResult, protocmp.IgnoreFields(&v1.Result{}, "id", "recorded", "topic_id", "run_id", "paper_id"))

	var wantSet v1.ReviewSet
	example(t, "ReviewSet", &wantSet)
	if p.Papers[0].ReviewSet.GetPaperId() != paper {
		t.Errorf("the paper's set names %q", p.Papers[0].ReviewSet.GetPaperId())
	}
	same(t, "the paper's review items", p.Papers[0].ReviewSet.GetReviewItems(), wantSet.GetReviewItems(), items)

	var wantWide v1.ReviewSet
	example(t, "ReviewSet-run-wide", &wantWide)
	wide := p.RunWide.GetReviewItems()
	if p.RunWide.GetPaperId() != "" || len(wide) == 0 {
		t.Fatalf("the run-wide set names %q and holds %d items", p.RunWide.GetPaperId(), len(wide))
	}
	// The fixture's one log line names no paper, so it joins the run-wide set.
	n := len(wide) - 1
	if wide[n].GetKind() != "low_confidence" {
		t.Fatalf("last run-wide item = %v, want the log's", wide[n])
	}
	same(t, "the run-wide review items", wide[:n], wantWide.GetReviewItems(), items)
}

// reencode carries a create request into its record by its JSON, as the API
// does with the fields they share.
func reencode(t *testing.T, from, to proto.Message) {
	t.Helper()
	b, err := contract.Marshal(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.Unmarshal(b, to); err != nil {
		t.Fatal(err)
	}
}

// withFailedPaper adds to fsys's manifest a paper the run failed to extract.
func withFailedPaper(t *testing.T, fsys fs.FS) fs.FS {
	t.Helper()
	editJSON(t, fsys, "manifest.json", func(m map[string]any) {
		m["papers"] = []any{"synthetic-workshop", failedPaper}
		m["failed_papers"] = map[string]any{failedPaper: map[string]any{"status": "failed", "reason": "no tables"}}
	})
	return fsys
}

const failedPaper = "Failed_2019_1"

func TestReadRun(t *testing.T) {
	tests := []struct {
		name string
		fsys fs.FS
		want []RunPaper
	}{
		{name: "success - the engine's layout", fsys: fixture, want: []RunPaper{{Key: "synthetic-workshop", Extracted: true}}},
		{name: "success - format 4's layout", fsys: fixture4, want: []RunPaper{{Key: "synthetic-workshop", Extracted: true}}},
		{name: "success - an export", fsys: exported(t), want: []RunPaper{{Key: "synthetic-workshop", Extracted: true}}},
		{
			name: "success - a paper the run failed",
			fsys: withFailedPaper(t, exported(t)),
			want: []RunPaper{{Key: "synthetic-workshop", Extracted: true}, {Key: failedPaper}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ReadRun(tt.fsys)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, got.Papers); diff != "" {
				t.Errorf("Papers (-want +got):\n%s", diff)
			}
			plan, err := Read(tt.fsys, topic, map[string]string{"synthetic-workshop": paper, failedPaper: paper})
			if err != nil {
				t.Fatal(err)
			}
			same(t, "Identity", got.Identity, plan.Run, protocmp.IgnoreFields(&v1.RunCreateRequest{}, "topic_id", "papers"))
			same(t, "Vocabularies", got.Vocabularies, plan.Vocabularies)
		})
	}
}

func TestReadPaper(t *testing.T) {
	fsys := withFailedPaper(t, exported(t))
	run, err := ReadRun(fsys)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Read(fsys, topic, map[string]string{"synthetic-workshop": paper, failedPaper: paper})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		key     string
		wantErr string
	}{
		{name: "success - an extracted paper", key: "synthetic-workshop"},
		{name: "error - a paper the run failed", key: failedPaper, wantErr: `the run extracted no paper "Failed_2019_1"`},
		{name: "error - no paper of the run", key: "Other_2019_2", wantErr: `the run extracted no paper "Other_2019_2"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := run.ReadPaper(tt.key)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ReadPaper = %v, want it to name %s", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			same(t, "Result", got.Result, plan.Papers[0].Result, protocmp.IgnoreFields(&v1.ResultCreateRequest{}, "paper_id"))
			same(t, "Pins", got.Pins, plan.Run.GetPapers()[0].GetPins())
			if got.Result.GetPaperId() != "" {
				t.Errorf("Result names paper %q, which is the plan's", got.Result.GetPaperId())
			}
		})
	}
}

// TestPlan_ChangesNoRead: the loader plans a run under the engine's ids
// before it writes and under the topic's after, from one read, and the
// second plan is the first's but for the ids.
func TestPlan_ChangesNoRead(t *testing.T) {
	fsys := exported(t).(fstest.MapFS)
	editJSON(t, fsys, table, func(row map[string]any) { row["sampling_note"] = "a\x00b" })
	editJSON(t, fsys, sidecar, func(trace map[string]any) { mapOf(mapOf(trace["atoms"])["label"])["text"] = "AL\x0010" })
	const store = "schema/s001/vocab/material.yaml"
	fsys[store] = &fstest.MapFile{Data: []byte(strings.Replace(string(fsys[store].Data), "label: ", "label: \"a\\0b\" # ", 1))}
	run, err := ReadRun(fsys)
	if err != nil {
		t.Fatal(err)
	}
	p, err := run.ReadPaper("synthetic-workshop")
	if err != nil {
		t.Fatal(err)
	}
	read := []*Paper{p}
	first, err := run.Plan(topic, map[string]string{"synthetic-workshop": "synthetic-workshop"}, read)
	if err != nil {
		t.Fatal(err)
	}
	second, err := run.Plan(topic, map[string]string{"synthetic-workshop": paper}, read)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Warnings) == 0 {
		t.Fatal("the plan warns of no NUL, so the test changes nothing a plan replaces")
	}
	ids := protocmp.IgnoreFields(&v1.RunPaper{}, "paper_id")
	papers := cmp.Options{ids, protocmp.IgnoreFields(&v1.ResultCreateRequest{}, "paper_id"), protocmp.IgnoreFields(&v1.ReviewSetCreateRequest{}, "paper_id")}
	same(t, "the second plan", second, first, papers)
	if !replaceNUL(proto.Clone(p.Result).ProtoReflect()) {
		t.Error("the read's result holds no NUL once planned")
	}
}

func TestIdentifiers(t *testing.T) {
	const pmidPaper = "Other_2019_12345678"
	named := func(identifiers map[string]any) func(map[string]any) {
		return func(m map[string]any) { m["identifiers"] = identifiers }
	}
	entry := func(identifier, scheme string) map[string]any {
		return map[string]any{"identifier": identifier, "scheme": scheme}
	}
	listed := func(entries ...map[string]any) func(map[string]any) {
		return func(m map[string]any) {
			m["format"] = formatFour
			m["code"] = map[string]any{"source_state": "clean"}
			list := []any{}
			for _, e := range entries {
				list = append(list, e)
			}
			m["paper_records"] = map[string]any{"synthetic-workshop": map[string]any{"identifiers": list}}
		}
	}
	kind := func(kind, value string) map[string]any {
		return map[string]any{"kind": kind, "value": value}
	}
	tests := []struct {
		name    string
		edit    func(manifest map[string]any)
		want    map[string]*v1.Identifier
		wantErr string
	}{
		{
			name: "success - format 4's listed DOI",
			edit: listed(kind("doi", "10.5555/synthetic.0001")),
			want: map[string]*v1.Identifier{"synthetic-workshop": {Scheme: v1.Identifier_Doi, Value: "10.5555/synthetic.0001"}},
		},
		{
			name: "success - format 4's first listed of several",
			edit: listed(kind("pmcid", "PMC1234567"), kind("doi", "10.5555/synthetic.0001")),
			want: map[string]*v1.Identifier{"synthetic-workshop": {Scheme: v1.Identifier_Pmcid, Value: "PMC1234567"}},
		},
		{
			name: "success - format 4's empty list, by the PMID the id ends in",
			edit: func(m map[string]any) {
				listed(kind("doi", "10.5555/synthetic.0001"))(m)
				m["papers"] = []any{"synthetic-workshop", pmidPaper}
				m["paper_records"].(map[string]any)[pmidPaper] = map[string]any{"identifiers": []any{}}
			},
			want: map[string]*v1.Identifier{
				"synthetic-workshop": {Scheme: v1.Identifier_Doi, Value: "10.5555/synthetic.0001"},
				pmidPaper:            {Scheme: v1.Identifier_Pmid, Value: "12345678"},
			},
		},
		{name: "error - format 4's empty list and no PMID", edit: listed(), wantErr: `paper "synthetic-workshop" has no identifier`},
		{name: "error - format 4's unknown kind", edit: listed(kind("isbn", "x")), wantErr: `identifier "x" of scheme "isbn"`},
		{name: "error - format 4's empty value", edit: listed(kind("doi", "")), wantErr: `identifier "" of scheme "doi"`},
		{
			name: "success - a DOI the manifest names",
			edit: named(map[string]any{"synthetic-workshop": entry("10.5555/synthetic.0001", "doi")}),
			want: map[string]*v1.Identifier{"synthetic-workshop": {Scheme: v1.Identifier_Doi, Value: "10.5555/synthetic.0001"}},
		},
		{
			name: "success - an arXiv ID the manifest names",
			edit: named(map[string]any{"synthetic-workshop": entry("2401.01234v2", "arxiv")}),
			want: map[string]*v1.Identifier{"synthetic-workshop": {Scheme: v1.Identifier_Arxiv, Value: "2401.01234v2"}},
		},
		{
			name: "success - a PMCID the manifest names",
			edit: named(map[string]any{"synthetic-workshop": entry("PMC1234567", "pmcid")}),
			want: map[string]*v1.Identifier{"synthetic-workshop": {Scheme: v1.Identifier_Pmcid, Value: "PMC1234567"}},
		},
		{
			name: "success - a paper the manifest names none for, by the PMID its id ends in",
			edit: func(m map[string]any) {
				m["papers"] = []any{"synthetic-workshop", pmidPaper}
				m["identifiers"] = map[string]any{"synthetic-workshop": entry("10.5555/synthetic.0001", "doi")}
			},
			want: map[string]*v1.Identifier{
				"synthetic-workshop": {Scheme: v1.Identifier_Doi, Value: "10.5555/synthetic.0001"},
				pmidPaper:            {Scheme: v1.Identifier_Pmid, Value: "12345678"},
			},
		},
		{name: "error - a paper with no identifier and no PMID", edit: func(map[string]any) {}, wantErr: `paper "synthetic-workshop" has no identifier`},
		{name: "error - a scheme the API does not hold", edit: named(map[string]any{"synthetic-workshop": entry("x", "isbn")}), wantErr: `scheme "isbn"`},
		{name: "error - a scheme with no identifier", edit: named(map[string]any{"synthetic-workshop": map[string]any{"scheme": "doi"}}), wantErr: `identifier "" of scheme "doi"`},
		{
			name: "error - two papers sharing an identifier",
			edit: func(m map[string]any) {
				m["papers"] = []any{"synthetic-workshop", pmidPaper}
				m["identifiers"] = map[string]any{"synthetic-workshop": entry("12345678", "pmid")}
			},
			wantErr: `papers "synthetic-workshop" and "Other_2019_12345678" share Pmid 12345678`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t)
			editJSON(t, fsys, "manifest.json", tt.edit)
			run, err := ReadRun(fsys)
			if err != nil {
				t.Fatal(err)
			}
			got, err := run.Identifiers()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Identifiers = %v, want it to name %s", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			same(t, "Identifiers", got, tt.want)
		})
	}
}

// exported lays the fixture out as an engine export of its curated branch:
// that branch's summary.json, schema/ and tables/ at the folder's root, a
// paper's extraction and judge files beside them, and a lookup table held
// once in shared_lookups/ for every paper.
func exported(t *testing.T) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	state, err := fs.Sub(fixture, "branches/curator-on")
	if err != nil {
		t.Fatal(err)
	}
	err = fs.WalkDir(state, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(state, name)
		out[name] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := fs.ReadFile(fixture, "manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"manifest.json":      string(manifest),
		"formal-replay.json": `{}`,
		"extractions/synthetic-workshop/extract.py": "\n",
		"extractions/synthetic-workshop/check.json": `{"ok": true}`,
		"judge/synthetic-workshop.jsonl":            "",
		"shared_lookups/material.jsonl":             `{"material": "foil"}` + "\n",
		"shared_lookups_manifest.json":              `{"files": {"material.jsonl": {}}}`,
	} {
		out[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return out
}

func TestRead_ReadsAnExportedBranch(t *testing.T) {
	want := read(t, fixture)
	got := read(t, exported(t))
	pins := protocmp.IgnoreFields(&v1.RunCreateRequest{}, "pins")
	paperPins := protocmp.IgnoreFields(&v1.RunPaper{}, "pins")
	same(t, "the exported run", got.Run, want.Run, pins, paperPins)
	same(t, "its vocabularies", got.Vocabularies, want.Vocabularies)
	same(t, "its paper's result", got.Papers[0].Result, want.Papers[0].Result)
	same(t, "its paper's review set", got.Papers[0].ReviewSet, want.Papers[0].ReviewSet)

	if roles := pinned(got.Run.GetPins()); !slices.Contains(roles, "replay formal-replay.json") {
		t.Errorf("run pins = %v, want the formal replay's", roles)
	}
	if roles, want := pinned(got.Run.GetPapers()[0].GetPins()), []string{
		"ir tables/synthetic-workshop/formal.json",
		"certificate tables/synthetic-workshop/cert.json",
		"tables tables/synthetic-workshop/batchs.jsonl",
		"extractor extractions/synthetic-workshop/extract.py",
		"check extractions/synthetic-workshop/check.json",
		"judge judge/synthetic-workshop.jsonl",
		"tables shared_lookups/material.jsonl",
	}; !slices.Equal(roles, want) {
		t.Errorf("paper pins = %v, want %v", roles, want)
	}
}

func TestRead_AConflictsMandatoryItemIsMandatory(t *testing.T) {
	fsys := exported(t)
	const sidecar = "tables/synthetic-workshop/formal.json"
	var trace map[string]any
	if err := json.Unmarshal(fsys.(fstest.MapFS)[sidecar].Data, &trace); err != nil {
		t.Fatal(err)
	}
	if len(strs(trace["mandatory_items"])) != 0 {
		t.Fatal("the fixture lists mandatory items; the test needs a sidecar that lists none")
	}
	trace["conflicts"] = []any{map[string]any{
		"conflict_id":              "c1",
		"claim_id":                 []any{"synthetic-workshop/batch/b3da6f9b1269", "material"},
		"kind":                     "value_disagreement",
		"route_ids":                []any{"route:a", "route:b"},
		"review_item_ids":          []any{"atom:label"},
		"mandatory_review_item_id": "conflict:c1",
	}}
	b, err := json.Marshal(trace)
	if err != nil {
		t.Fatal(err)
	}
	fsys.(fstest.MapFS)[sidecar] = &fstest.MapFile{Data: b}

	mandatory := map[string]bool{}
	for _, it := range read(t, fsys).Papers[0].ReviewSet.GetReviewItems() {
		mandatory[it.GetKey()] = it.GetMandatory()
	}
	conflict := canonical([]any{"conflict", "value_disagreement", []any{"route:a", "route:b"}})
	if got, ok := mandatory[conflict]; !ok || !got {
		t.Errorf("the conflict's item %s: held %v, mandatory %v; want held and mandatory", conflict, ok, got)
	}
	if atom := canonical([]any{"atom", "label"}); !hasKey(mandatory, atom) || mandatory[atom] {
		t.Errorf("%s: held %v, mandatory %v; want held and not mandatory", atom, hasKey(mandatory, atom), mandatory[atom])
	}
}

// unheld is the warning for certificate keys that match no review item.
const unheld = "the certificate selects items the review set does not hold"

// warned is the warnings of the fixture's paper that are n of what.
func warned(what string, n int) []Warning {
	return []Warning{{Paper: "synthetic-workshop", What: what, Count: n}}
}

const (
	rowKey  = "synthetic-workshop/batch/b3da6f9b1269"
	sidecar = "tables/synthetic-workshop/formal.json"
)

// editJSON rewrites the JSON document of the exported fixture at name.
func editJSON(t *testing.T, fsys fs.FS, name string, edit func(map[string]any)) {
	t.Helper()
	var doc map[string]any
	d := json.NewDecoder(strings.NewReader(string(fsys.(fstest.MapFS)[name].Data)))
	d.UseNumber()
	if err := d.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	edit(doc)
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	fsys.(fstest.MapFS)[name] = &fstest.MapFile{Data: append(b, '\n')}
}

// conflictOf is a sidecar conflict of kind about claim, listing premises.
func conflictOf(kind string, claim []any, premises ...any) map[string]any {
	return map[string]any{
		"conflict_id": "c-" + kind, "claim_id": claim, "kind": kind,
		"route_ids": []any{"route:" + kind}, "review_item_ids": premises,
		"mandatory_review_item_id": "conflict:" + kind,
	}
}

// routeOf is a viable route of a claim, listing premises.
func routeOf(premises ...any) []any {
	return []any{map[string]any{"viable": true, "route_id": "route:r", "review_item_ids": premises}}
}

func TestRead_ConflictsAboutNoCellLoadNothing(t *testing.T) {
	cell := []any{rowKey, "material"}
	const none = "claims about no cell of its result are not loaded: "
	tests := []struct {
		name      string
		conflicts []any
		routes    map[string]any // row key -> field -> routes, beside the sidecar's
		bare      bool           // the row holds no value for sampling_note
		loads     bool           // the conflicts that name sampling_note load
		want      []Warning      // the warnings
	}{
		{name: "success - a conflict on a cell loads", conflicts: []any{conflictOf("a", cell, "atom:label")}},
		{
			name:      "success - a conflict on a declared field the row holds no value for loads",
			conflicts: []any{conflictOf("a", []any{rowKey, "sampling_note"}, "atom:label")},
			bare:      true,
			loads:     true,
		},
		{
			name:      "error - a conflict naming the paper",
			conflicts: []any{conflictOf("a", []any{"synthetic-workshop"}, "atom:label")},
			want:      warned(none+"a 1", 1),
		},
		{
			name:      "error - a conflict naming a row the result does not hold",
			conflicts: []any{conflictOf("a", []any{"ghost/row", "material"}, "atom:label")},
			want:      warned(none+"a 1", 1),
		},
		{
			name:      "error - a conflict on a held row's undeclared field",
			conflicts: []any{conflictOf("a", []any{rowKey, "nope"}, "atom:label")},
			want:      warned(none+"a 1", 1),
		},
		{
			name:      "error - a claim of the wrong length",
			conflicts: []any{conflictOf("a", []any{rowKey, "material", "x"}, "atom:label")},
			want:      warned(none+"a 1", 1),
		},
		{
			name:      "error - a conflict with no kind or claim",
			conflicts: []any{conflictOf("", nil, "atom:label")},
			want:      warned(none+"unknown 1", 1),
		},
		{
			name: "error - kinds are counted and sorted, beside a conflict that loads",
			conflicts: []any{
				conflictOf("x", []any{"ghost/row", "material"}, "atom:label"),
				conflictOf("b", []any{"synthetic-workshop"}, "atom:label"),
				conflictOf("a", cell, "atom:label"),
				conflictOf("b", []any{rowKey, "nope"}),
			},
			want: warned(none+"b 2, x 1", 3),
		},
		{
			name:      "error - a conflict with neither an id nor a mandatory item",
			conflicts: []any{bareConflict("", "minor", cell)},
			want:      warned("conflicts have neither an id nor a mandatory item, and load no item of their own: a 1", 1),
		},
		{
			name: "error - routes about no cell are skipped and counted",
			routes: map[string]any{
				"ghost/row": map[string]any{"material": routeOf("atom:ghost")},
				rowKey:      map[string]any{"nope": routeOf("atom:ghost"), "empty": []any{}},
			},
			want: warned(none+"route 2", 2),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			build := func(conflicts []any, routes map[string]any) *Plan {
				fsys := exported(t)
				if tt.bare {
					editJSON(t, fsys, "tables/synthetic-workshop/batchs.jsonl", func(row map[string]any) { delete(row, "sampling_note") })
				}
				editJSON(t, fsys, sidecar, func(trace map[string]any) {
					// A premise only a claim that is no cell names, listed
					// as mandatory, still makes no item.
					trace["mandatory_items"] = []any{"atom:label", "atom:ghost"}
					trace["conflicts"] = conflicts
					all := mapOf(trace["routes"])
					for row, fields := range routes {
						if all[row] == nil {
							all[row] = map[string]any{}
						}
						for field, rs := range fields.(map[string]any) {
							all[row].(map[string]any)[field] = rs
						}
					}
					trace["routes"] = all
				})
				return read(t, fsys)
			}
			// The paper loads as it does without the claims that are no cell.
			var kept []any
			for _, c := range tt.conflicts {
				if claim := strs(mapOf(c)["claim_id"]); len(claim) == 2 && claim[0] == rowKey && (claim[1] == "material" || tt.loads) {
					kept = append(kept, c)
				}
			}
			want, got := build(kept, nil), build(tt.conflicts, tt.routes)
			same(t, "the paper's review items", got.Papers[0].ReviewSet.GetReviewItems(), want.Papers[0].ReviewSet.GetReviewItems(), items)
			same(t, "the run-wide review items", got.RunWide.GetReviewItems(), want.RunWide.GetReviewItems(), items)
			if diff := cmp.Diff(tt.want, got.Warnings); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
			if tt.loads {
				found := slices.ContainsFunc(got.Papers[0].ReviewSet.GetReviewItems(), func(it *v1.ReviewItem) bool {
					return slices.ContainsFunc(it.GetCovers(), func(c *v1.ReviewItem_Claim) bool { return c.GetField() == "sampling_note" })
				})
				if !found {
					t.Error("no item covers the declared field the row holds no value for")
				}
			}
		})
	}
}

// withVisits declares a visit entity under batch in the plan's frame, and
// adds rows to its result.
func withVisits(rows ...*v1.ResultRow) func(*Plan) {
	return func(p *Plan) {
		f := p.Run.Frames[0]
		f.Entities = append(f.Entities, &v1.RunFrame_Entity{Name: "visit", Parent: "batch"})
		p.Papers[0].Result.Rows = append(p.Papers[0].Result.Rows, rows...)
	}
}

func TestPlan_WholeCoversAndParents(t *testing.T) {
	covering := func(row, field string) *v1.ReviewItem {
		return &v1.ReviewItem{Key: "k", Kind: "conflict", Covers: []*v1.ReviewItem_Claim{{RowKey: row, Field: field}}}
	}
	tests := []struct {
		name    string
		mutate  func(p *Plan)
		wantErr string
	}{
		{name: "success - the plan as read", mutate: func(*Plan) {}},
		{
			name: "error - an item covers a row no result holds",
			mutate: func(p *Plan) {
				p.Papers[0].ReviewSet.ReviewItems = append(p.Papers[0].ReviewSet.ReviewItems, covering("ghost", "material"))
			},
			wantErr: "covers a row or field",
		},
		{
			name: "error - an item covers a field its row's entity does not declare",
			mutate: func(p *Plan) {
				p.Papers[0].ReviewSet.ReviewItems = append(p.Papers[0].ReviewSet.ReviewItems, covering(rowKey, "nope"))
			},
			wantErr: "covers a row or field",
		},
		{
			name:    "error - a run-wide item covers a cell no result holds",
			mutate:  func(p *Plan) { p.RunWide.ReviewItems = append(p.RunWide.ReviewItems, covering("ghost", "material")) },
			wantErr: "covers a row or field",
		},
		{
			name: "error - a paper's item covers another paper's row",
			mutate: func(p *Plan) {
				other := proto.Clone(p.Papers[0].Result).(*v1.ResultCreateRequest)
				other.Rows = []*v1.ResultRow{{Entity: "batch", Key: "other"}}
				p.Papers = append(p.Papers, PaperRecords{Result: other, ReviewSet: &v1.ReviewSetCreateRequest{}})
				p.Papers[0].ReviewSet.ReviewItems = append(p.Papers[0].ReviewSet.ReviewItems, covering("other", "material"))
			},
			wantErr: "covers a row or field",
		},
		{
			name: "error - a row another paper's result holds",
			mutate: func(p *Plan) {
				p.Papers = append(p.Papers, PaperRecords{Result: proto.Clone(p.Papers[0].Result).(*v1.ResultCreateRequest), ReviewSet: &v1.ReviewSetCreateRequest{}})
			},
			wantErr: "twice",
		},
		{
			name:   "success - a child of its entity's parent",
			mutate: withVisits(&v1.ResultRow{Entity: "visit", Key: "v1", ParentKey: rowKey}),
		},
		{
			name:    "error - a child with no parent",
			mutate:  withVisits(&v1.ResultRow{Entity: "visit", Key: "v1"}),
			wantErr: "follows no parent row",
		},
		{
			name:    "error - a child of a row of another entity",
			mutate:  withVisits(&v1.ResultRow{Entity: "visit", Key: "v1", ParentKey: rowKey}, &v1.ResultRow{Entity: "visit", Key: "v2", ParentKey: "v1"}),
			wantErr: "follows no parent row",
		},
		{
			name:    "error - a root row with a parent",
			mutate:  withVisits(&v1.ResultRow{Entity: "batch", Key: "b2", ParentKey: rowKey}),
			wantErr: "follows no parent row",
		},
		{
			name:    "error - a row comes before its parent",
			mutate:  withVisits(&v1.ResultRow{Entity: "visit", Key: "v1", ParentKey: "b2"}, &v1.ResultRow{Entity: "batch", Key: "b2"}),
			wantErr: "follows no parent row",
		},
		{
			name: "error - a row names a parent the result does not hold",
			mutate: func(p *Plan) {
				r := p.Papers[0].Result
				r.Rows = append(r.Rows, &v1.ResultRow{Entity: "batch", Key: "child", ParentKey: "ghost"})
			},
			wantErr: "follows no parent row",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := read(t, fixture)
			tt.mutate(p)
			err := p.whole()
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("whole = %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("whole = %v, want it to hold %q", err, tt.wantErr)
			}
		})
	}
}

func TestRead_Refusals(t *testing.T) {
	if _, err := Read(fixture, topic, map[string]string{"other": paper}); err == nil || !strings.Contains(err.Error(), "synthetic-workshop") {
		t.Errorf("a paper with no topic paper: %v, want it named", err)
	}

	p := read(t, fixture)
	p.Vocabularies[0].Entries = append(p.Vocabularies[0].Entries, &v1.VocabularyEntry{Id: "x", Label: strings.Repeat("x", recordMaxBody)})
	if err := p.whole(); err == nil || !strings.Contains(err.Error(), "over its cap") {
		t.Errorf("a vocabulary over the cap: %v", err)
	}

	p = read(t, fixture)
	p.Vocabularies = nil
	if err := p.whole(); err == nil || !strings.Contains(err.Error(), "does not hold") {
		t.Errorf("a frame's vocabulary missing: %v", err)
	}
}

func TestReplaceNUL(t *testing.T) {
	quantity := func(s string) *v1.ValueQuantity {
		return &v1.ValueQuantity{AsPrinted: s, Lower: &v1.ValueBound{AsPrinted: s}}
	}
	tests := []struct {
		name    string
		m, want proto.Message
		held    bool
	}{
		{name: "success - none is left as it is", m: &v1.ResultEvidence{Key: "a", Text: "x"}, want: &v1.ResultEvidence{Key: "a", Text: "x"}},
		{name: "success - evidence", m: &v1.ResultEvidence{Text: "x\x00y", At: "\x00"}, want: &v1.ResultEvidence{Text: "x\uFFFDy", At: "\uFFFD"}, held: true},
		{
			name: "success - each string a cell holds",
			m: &v1.ResultCell{EvidenceKeys: []string{"a\x00", "b"}, Values: []*v1.Value{
				{Text: "x\x00"}, {Term: &v1.ValueTerm{Printed: "\x00x"}}, {Quantity: quantity("1\x00")}, {Text: "clean"},
			}},
			want: &v1.ResultCell{EvidenceKeys: []string{"a\uFFFD", "b"}, Values: []*v1.Value{
				{Text: "x\uFFFD"}, {Term: &v1.ValueTerm{Printed: "\uFFFDx"}}, {Quantity: quantity("1\uFFFD")}, {Text: "clean"},
			}},
			held: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if held := replaceNUL(tt.m.ProtoReflect()); held != tt.held {
				t.Errorf("replaceNUL = %v, want %v", held, tt.held)
			}
			same(t, "the message", tt.m, tt.want)
		})
	}
}

// table and visits are the tables of the fixture's entity and of the one
// addVisits declares under it.
const (
	table  = "tables/synthetic-workshop/batchs.jsonl"
	visits = "tables/synthetic-workshop/visits.jsonl"
)

// addVisits declares an entity under the exported fixture's own, and gives
// it one row.
func addVisits(fsys fstest.MapFS) {
	const schema = "schema/s001/schema.yaml"
	fsys[schema] = &fstest.MapFile{Data: []byte(strings.Replace(string(fsys[schema].Data), "schema: synthetic",
		"- name: visit\n  parent: batch\n  key: [when]\n  fields:\n  - name: when\n    type: string\nschema: synthetic", 1))}
	fsys[visits] = &fstest.MapFile{Data: []byte(`{"visit_id": "v1", "batch_id": "` + rowKey + `", "when": "x"}` + "\n")}
}

func TestRead_RefusesWhatTheAPIWouldRefuseLate(t *testing.T) {
	missing := func(reason string) func(*testing.T, fstest.MapFS) {
		return func(t *testing.T, fsys fstest.MapFS) {
			editJSON(t, fsys, table, func(row map[string]any) { row["sampling_note"] = map[string]any{"missing": reason} })
		}
	}
	tests := []struct {
		name    string
		setup   func(t *testing.T, fsys fstest.MapFS)
		wantErr string
	}{
		{name: "success - a missing value with one of its field's reasons", setup: missing("not_reported")},
		{name: "error - a missing value with another reason", setup: missing("other"), wantErr: `reason "other"`},
		{name: "error - a missing value with no reason", setup: missing(""), wantErr: `reason ""`},
		{
			name: "error - a list's missing value with another reason",
			setup: func(t *testing.T, fsys fstest.MapFS) {
				addNotes(t, fsys, []any{"x", map[string]any{"missing": "other"}})
			},
			wantErr: `"notes" as missing for the reason "other"`,
		},
		{
			name: "error - a row given twice",
			setup: func(_ *testing.T, fsys fstest.MapFS) {
				fsys[table] = &fstest.MapFile{Data: slices.Repeat(fsys[table].Data, 2)}
			},
			wantErr: "twice",
		},
		{name: "success - a row under its parent", setup: func(_ *testing.T, fsys fstest.MapFS) { addVisits(fsys) }},
		{
			name: "error - rows whose parent has no table file",
			setup: func(_ *testing.T, fsys fstest.MapFS) {
				addVisits(fsys)
				delete(fsys, table)
			},
			wantErr: `no table file of its parent "batch"`,
		},
		{
			name: "error - no entity has a table file",
			setup: func(_ *testing.T, fsys fstest.MapFS) {
				addVisits(fsys)
				delete(fsys, table)
				delete(fsys, visits)
			},
			wantErr: "no table file of any entity",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t).(fstest.MapFS)
			tt.setup(t, fsys)
			_, err := Read(fsys, topic, map[string]string{"synthetic-workshop": paper})
			if (err != nil) != (tt.wantErr != "") || err != nil && !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Read = %v, want an error naming %q", err, tt.wantErr)
			}
		})
	}
}

func TestRead_NULsAreReplacedAndCounted(t *testing.T) {
	const what = " hold a NUL character, which the API's store cannot hold; each is written as U+FFFD"
	const note = `{"kind": "low_confidence", "note": "x"}` + "\n"
	tests := []struct {
		name  string
		setup func(t *testing.T, fsys fstest.MapFS)
		want  []Warning
	}{
		{name: "success - none", setup: func(*testing.T, fstest.MapFS) {}},
		{
			name: "error - in two values, one of them also a term's printed label",
			setup: func(t *testing.T, fsys fstest.MapFS) {
				editJSON(t, fsys, table, func(row map[string]any) { row["sampling_note"], row["printed_material"] = "a\x00b\x00", "\x00" })
			},
			want: warned("cells"+what, 3),
		},
		{
			name: "error - in a passage's text, which its review item's summary holds",
			setup: func(t *testing.T, fsys fstest.MapFS) {
				editJSON(t, fsys, sidecar, func(trace map[string]any) { mapOf(mapOf(trace["atoms"])["label"])["text"] = "AL\x0010" })
			},
			want: append(warned("evidence passages"+what, 1), warned("review items"+what, 1)...),
		},
		{
			name: "error - in a reading's value, which its review item's summary holds",
			setup: func(t *testing.T, fsys fstest.MapFS) {
				editJSON(t, fsys, sidecar, func(trace map[string]any) {
					mapOf(mapOf(mapOf(trace["readings"])["yield"])["value"])["as_printed"] = "33\x00%"
				})
			},
			want: warned("review items"+what, 1),
		},
		{
			name: "error - in a vocabulary",
			setup: func(_ *testing.T, fsys fstest.MapFS) {
				const store = "schema/s001/vocab/material.yaml"
				fsys[store] = &fstest.MapFile{Data: []byte(strings.Replace(string(fsys[store].Data), "label: ", "label: \"a\\0b\" # ", 1))}
			},
			want: []Warning{{What: "vocabularies" + what, Count: 1}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t).(fstest.MapFS)
			fsys["logs/review.jsonl"] = &fstest.MapFile{Data: []byte(note)}
			tt.setup(t, fsys)
			p := read(t, fsys)
			if diff := cmp.Diff(tt.want, p.Warnings); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
			requests := []proto.Message{p.Run, p.Papers[0].Result, p.Papers[0].ReviewSet, p.RunWide, p.Vocabularies[0]}
			for _, m := range requests {
				if replaceNUL(m.ProtoReflect()) {
					t.Errorf("the plan's %s holds a NUL", m.ProtoReflect().Descriptor().Name())
				}
			}
		})
	}
}

// TestPlan_WholeMeasuresABodyWithItsIDs: a folder is read once before its
// ids are known, and what it refuses then is what it refuses with them.
func TestPlan_WholeMeasuresABodyWithItsIDs(t *testing.T) {
	size := func(m proto.Message) int {
		b, err := contract.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return len(b)
	}
	const uuid = "0192a642-817d-7a3e-a282-d7a282ebd483"
	tests := []struct {
		name  string
		limit int
		body  func(p *Plan) proto.Message
		pad   func(p *Plan, s string)
		fill  func(p *Plan) // the ids the loader fills in
	}{
		{
			name: "the run", limit: runMaxBody,
			body: func(p *Plan) proto.Message { return p.Run },
			pad:  func(p *Plan, s string) { p.Run.Engine.Version += s },
			fill: func(p *Plan) { p.Run.Papers[0].PublicationFileId = "file:" + uuid },
		},
		{
			name: "the run, for its papers' file ids alone", limit: runMaxBody,
			body: func(p *Plan) proto.Message {
				p.Run.TopicId, p.Run.Papers[0].PaperId = idPlace, idPlace
				return p.Run
			},
			pad:  func(p *Plan, s string) { p.Run.Engine.Version += s },
			fill: func(p *Plan) { p.Run.Papers[0].PublicationFileId = "file:" + uuid },
		},
		{
			name: "a vocabulary", limit: recordMaxBody,
			body: func(p *Plan) proto.Message { return p.Vocabularies[0] },
			pad:  func(p *Plan, s string) { p.Vocabularies[0].Authority += s },
			fill: func(p *Plan) { p.Vocabularies[0].TopicId, p.Vocabularies[0].RunId = topic, "run:"+uuid },
		},
		{
			name: "a result", limit: recordMaxBody,
			body: func(p *Plan) proto.Message { return p.Papers[0].Result },
			pad:  func(p *Plan, s string) { p.Papers[0].Result.Evidence[0].Text += s },
			fill: func(p *Plan) { p.Papers[0].Result.TopicId, p.Papers[0].Result.RunId = topic, "run:"+uuid },
		},
		{
			name: "a review set", limit: recordMaxBody,
			body: func(p *Plan) proto.Message { return p.Papers[0].ReviewSet },
			pad:  func(p *Plan, s string) { p.Papers[0].ReviewSet.ReviewItems[0].Summary += s },
			fill: func(p *Plan) { p.Papers[0].ReviewSet.RunId = "run:" + uuid },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := read(t, fixture)
			if err := p.whole(); err != nil {
				t.Fatal(err)
			}
			tt.pad(p, strings.Repeat("x", tt.limit-size(tt.body(p))))
			if n := size(tt.body(p)); n != tt.limit {
				t.Fatalf("the body is %d bytes, want its cap of %d", n, tt.limit)
			}
			if err := p.whole(); err == nil || !strings.Contains(err.Error(), "over its cap") {
				t.Errorf("without its ids: %v, want it over its cap", err)
			}
			tt.fill(p)
			if n := size(tt.body(p)); n <= tt.limit {
				t.Errorf("with its ids it is %d bytes, want it over %d", n, tt.limit)
			}
		})
	}
}

// notes is a list field the fixture's schema lacks: addNotes declares it and
// gives the row value.
func addNotes(t *testing.T, fsys fs.FS, value any) {
	t.Helper()
	schema := "schema/s001/schema.yaml"
	data := string(fsys.(fstest.MapFS)[schema].Data)
	fsys.(fstest.MapFS)[schema] = &fstest.MapFile{Data: []byte(strings.Replace(data, "  key:\n", "  - description: notes\n    name: notes\n    type: list\n  key:\n", 1))}
	editJSON(t, fsys, "tables/synthetic-workshop/batchs.jsonl", func(row map[string]any) { row["notes"] = value })
}

func TestRead_AListFieldNotAListIsOneValue(t *testing.T) {
	text := func(s string) *v1.Value { return &v1.Value{Kind: v1.Value_Text, Text: s} }
	tests := []struct {
		name  string
		value any
		want  []*v1.Value
	}{
		{name: "success - a list is its values", value: []any{"x", "y"}, want: []*v1.Value{text("x"), text("y")}},
		{name: "success - a missing value keeps its reason", value: map[string]any{"missing": "not_reported"}, want: []*v1.Value{{Kind: v1.Value_Missing, Missing: "not_reported"}}},
		{name: "success - a bare string is one value", value: "x", want: []*v1.Value{text("x")}},
		{name: "success - a null is no value", value: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t)
			addNotes(t, fsys, tt.value)
			var got []*v1.Value
			for _, cell := range read(t, fsys).Papers[0].Result.GetRows()[0].GetCells() {
				if cell.GetField() == "notes" {
					got = cell.GetValues()
				}
			}
			same(t, "the notes' values", got, tt.want)
		})
	}
}

// bareConflict is a sidecar conflict that names no mandatory item.
func bareConflict(id, tier string, claim []any, atoms ...any) map[string]any {
	return map[string]any{
		"conflict_id": id, "claim_id": claim, "kind": "a", "tier": tier,
		"route_ids":            []any{"route:a"},
		"conflicting_premises": map[string]any{"atom_ids": atoms},
	}
}

func TestRead_AConflictWithNoMandatoryItemLoadsAsAnItem(t *testing.T) {
	cell, note := []any{rowKey, "material"}, []any{rowKey, "sampling_note"}
	rebuilt := stableID("conflict", "a", []any{"route:a"})
	byAtom := []any{"conflict", "a", []any{rowKey, "material", "label"}}
	byReadings := []any{"conflict", "a", []any{"partition", "disjoint"}}
	major := bareConflict(rebuilt, "major", cell)
	major["mandatory_review_item_id"] = rebuilt
	mixed := []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "major",
		Mandatory: true}}
	covers := func(fields ...string) (out []*v1.ReviewItem_Claim) {
		for _, f := range fields {
			out = append(out, &v1.ReviewItem_Claim{RowKey: rowKey, Field: f})
		}
		return out
	}
	mixed[0].Covers = covers("material")
	tests := []struct {
		name      string
		conflicts []any
		keys      map[string]any // the sidecar's review_item_keys
		mandatory []any
		want      []*v1.ReviewItem
		warnings  []Warning
	}{
		{
			name:      "success - the sidecar's key, its tier, its atoms the result holds",
			conflicts: []any{bareConflict("conflict:c1", "minor", cell, "label", "counts", "ghost")},
			keys:      map[string]any{"conflict:c1": []any{"conflict", "a", []any{"x"}}},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"x"}}), Kind: "conflict", Tier: "minor",
				Covers: covers("material"), EvidenceKeys: []string{"counts", "label"}}},
			warnings: warned("review items cite evidence the result does not hold, and drop those citations", 1),
		},
		{
			name:      "success - no key in the sidecar, rebuilt from its kind and routes",
			conflicts: []any{bareConflict(rebuilt, "minor", cell)},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor",
				Covers: covers("material")}},
		},
		{
			name:      "success - an id no key can be rebuilt from is keyed by itself and warned about",
			conflicts: []any{bareConflict("conflict:c1", "minor", cell)},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "conflict:c1"}), Kind: "conflict", Tier: "minor",
				Covers: covers("material")}},
			warnings: warned("review items have no engine id this loader can rebuild, and are keyed by their legacy id", 1),
		},
		{
			name:      "success - the item is mandatory when the sidecar lists it",
			conflicts: []any{bareConflict(rebuilt, "minor", cell)},
			mandatory: []any{rebuilt},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor",
				Mandatory: true, Covers: covers("material")}},
		},
		{
			name: "success - conflicts sharing an item merge their covers and atoms",
			conflicts: []any{
				bareConflict(rebuilt, "minor", cell, "label"),
				bareConflict(rebuilt, "minor", note, "counts"),
			},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor",
				Covers: covers("material", "sampling_note"), EvidenceKeys: []string{"counts", "label"}}},
		},
		{
			name:      "success - rebuilt from its claim and the atom it is about",
			conflicts: []any{bareConflict(stableID("conflict", byAtom[1:]...), "minor", cell, "label")},
			want: []*v1.ReviewItem{{Key: canonical(byAtom), Kind: "conflict", Tier: "minor",
				Covers: covers("material"), EvidenceKeys: []string{"label"}}},
		},
		{
			name: "success - rebuilt from the readings it is between",
			conflicts: []any{func() any {
				c := bareConflict(stableID("conflict", byReadings[1:]...), "minor", cell)
				c["guard_reading_ids"] = byReadings[2].([]any)[1:]
				return c
			}()},
			want: []*v1.ReviewItem{{Key: canonical(byReadings), Kind: "conflict", Tier: "minor",
				Covers: covers("material")}},
		},
		{
			name: "success - it covers each cell it bears on, though its claim is none",
			conflicts: []any{func() any {
				c := bareConflict(rebuilt, "minor", []any{rowKey, "nope"})
				c["witness_claim_ids"] = []any{cell, note, []any{"ghost", "material"}, []any{"ghost", "material"}}
				return c
			}()},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor",
				Covers: covers("material", "sampling_note")}},
			warnings: warned("claims about no cell of its result are not loaded: a 2", 2),
		},
		{
			name: "success - a conflict with no claim covers what it bears on, and loses none",
			conflicts: []any{func() any {
				c := bareConflict(rebuilt, "minor", nil)
				c["claim_id"], c["witness_claim_ids"] = nil, []any{cell}
				return c
			}()},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor",
				Covers: covers("material")}},
		},
		{
			name:      "success - the conflict that makes a shared item mandatory settles its tier, before",
			conflicts: []any{major, bareConflict(rebuilt, "minor", cell)},
			want:      mixed,
		},
		{
			name:      "success - the conflict that makes a shared item mandatory settles its tier, after",
			conflicts: []any{bareConflict(rebuilt, "minor", cell), major},
			want:      mixed,
		},
		{
			name: "success - a mandatory conflict with no tier leaves the one its item has",
			conflicts: []any{bareConflict(rebuilt, "major", cell), func() any {
				c := bareConflict(rebuilt, "", cell)
				c["mandatory_review_item_id"] = rebuilt
				return c
			}()},
			want: mixed,
		},
		{
			name: "success - a mandatory conflict leaves the tier of another it lists",
			conflicts: []any{bareConflict(rebuilt, "minor", cell), func() any {
				c := conflictOf("b", cell, rebuilt)
				c["tier"] = "major"
				return c
			}()},
			want: []*v1.ReviewItem{
				{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor", Covers: covers("material")},
				{Key: canonical([]any{"conflict", "b", []any{"route:b"}}), Kind: "conflict", Tier: "major", Mandatory: true, Covers: covers("material")},
			},
		},
		{
			name: "success - a conflict listing its own item loads it once",
			conflicts: []any{func() any {
				c := bareConflict(rebuilt, "minor", cell)
				c["review_item_ids"] = []any{rebuilt}
				return c
			}()},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor",
				Covers: covers("material")}},
		},
		{
			name: "success - a conflict with a mandatory item loads as it does, once",
			conflicts: []any{func() any {
				c := bareConflict(rebuilt, "major", cell, "label")
				c["mandatory_review_item_id"] = rebuilt
				return c
			}()},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "major",
				Mandatory: true, Covers: covers("material")}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t)
			editJSON(t, fsys, sidecar, func(trace map[string]any) {
				trace["conflicts"] = tt.conflicts
				trace["mandatory_items"] = tt.mandatory
				if tt.keys != nil {
					trace["review_item_keys"] = tt.keys
				}
			})
			got := read(t, fsys)
			var conflicts []*v1.ReviewItem
			for _, it := range got.Papers[0].ReviewSet.GetReviewItems() {
				if it.GetKind() == "conflict" {
					conflicts = append(conflicts, it)
				}
			}
			same(t, "the conflict items", conflicts, tt.want)
			if diff := cmp.Diff(tt.warnings, got.Warnings); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRead_APaperWithNoCertificateIsWarnedAbout(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, fsys fs.FS)
		want  []Warning
	}{
		{name: "success - a certificate file is held", setup: func(*testing.T, fs.FS) {}},
		{
			name: "success - the sidecar holds the selection",
			setup: func(t *testing.T, fsys fs.FS) {
				delete(fsys.(fstest.MapFS), "tables/synthetic-workshop/cert.json")
				editJSON(t, fsys, sidecar, func(trace map[string]any) { trace["selection"] = map[string]any{"selected_items": []any{}} })
			},
		},
		{
			name:  "error - no certificate anywhere",
			setup: func(_ *testing.T, fsys fs.FS) { delete(fsys.(fstest.MapFS), "tables/synthetic-workshop/cert.json") },
			want:  warned("no certificate, so selected is false on its review items because none was computed", 1),
		},
		{
			name: "error - a certificate file that holds no selection",
			setup: func(_ *testing.T, fsys fs.FS) {
				fsys.(fstest.MapFS)["tables/synthetic-workshop/cert.json"] = &fstest.MapFile{Data: []byte(`{"selection": null}`)}
			},
			want: warned("no certificate, so selected is false on its review items because none was computed", 1),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t)
			tt.setup(t, fsys)
			if diff := cmp.Diff(tt.want, read(t, fsys).Warnings); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRead_ASelectionTheReviewSetDoesNotHoldIsWarnedAbout(t *testing.T) {
	tests := []struct {
		name    string
		version string  // the vocabulary entry's version in the certificate
		extra   [][]any // keys the certificate also selects, no item of the set
		inTrace bool    // the sidecar holds the extra keys too
		held    bool    // the vocabulary entry's item is selected
		want    []Warning
	}{
		{name: "success - every selected key is held", version: "v001", held: true},
		{name: "error - a vocabulary entry selected at another version", version: "v000", want: warned(unheld, 1)},
		{
			name: "error - two keys no item holds are counted", version: "v001", held: true,
			extra: [][]any{{"atom", "ghost"}, {"rule", "ghost", "ghost", "v1"}}, want: warned(unheld, 2),
		},
		{
			name: "error - a key in two places of the certificate is counted once", version: "v001", held: true,
			extra: [][]any{{"atom", "ghost"}}, inTrace: true, want: warned(unheld, 1),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t)
			var extra []any
			for _, k := range tt.extra {
				extra = append(extra, k)
			}
			selecting := func(doc map[string]any) {
				sel := mapOf(doc["selection"])
				items, _ := sel["selected_items"].([]any)
				for _, it := range items {
					if k, ok := it.([]any); ok && len(k) == 4 && k[0] == "vocabEntry" {
						k[3] = tt.version
					}
				}
				sel["selected_items"] = append(items, extra...)
			}
			editJSON(t, fsys, "tables/synthetic-workshop/cert.json", selecting)
			if tt.inTrace {
				editJSON(t, fsys, sidecar, func(trace map[string]any) {
					trace["selection"] = map[string]any{"selected_items": extra}
				})
			}
			got := read(t, fsys)
			if diff := cmp.Diff(tt.want, got.Warnings); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
			for _, it := range got.Papers[0].ReviewSet.GetReviewItems() {
				if it.GetKind() == "vocabEntry" && it.GetSelected() != tt.held {
					t.Errorf("%s: selected %v, want %v", it.GetKey(), it.GetSelected(), tt.held)
				}
			}
		})
	}
}

// folder is the fixture as a run folder in memory, to edit.
func folder(t *testing.T, fsys fs.FS) fstest.MapFS {
	t.Helper()
	out := fstest.MapFS{}
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(fsys, name)
		out[name] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRead_RefusesAManifestOfAnotherFormatOrAnUnfinishedRun(t *testing.T) {
	tests := []struct {
		name    string
		edit    func(manifest map[string]any)
		wantErr string
	}{
		{name: "success - a finished run of the format", edit: func(map[string]any) {}},
		{name: "error - a run that is not finished", edit: func(m map[string]any) { m["status"] = "other" }, wantErr: `status "other"`},
		{name: "error - a manifest with no status", edit: func(m map[string]any) { delete(m, "status") }, wantErr: `status ""`},
		{name: "error - another format", edit: func(m map[string]any) { m["format"] = "comparanda-method-manifest/2" }, wantErr: `format "comparanda-method-manifest/2"`},
		{
			name:    "error - a later format whose fields differ in type",
			edit:    func(m map[string]any) { m["format"], m["code"] = "comparanda-method-manifest/5", "abc" },
			wantErr: `format "comparanda-method-manifest/5"`,
		},
		{name: "error - a manifest with no format", edit: func(m map[string]any) { delete(m, "format") }, wantErr: `format ""`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t)
			editJSON(t, fsys, "manifest.json", tt.edit)
			_, readErr := Read(fsys, topic, map[string]string{"synthetic-workshop": paper})
			_, runErr := ReadRun(fsys)
			for what, err := range map[string]error{"Read": readErr, "ReadRun": runErr} {
				switch {
				case tt.wantErr == "" && err != nil:
					t.Errorf("%s = %v", what, err)
				case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
					t.Errorf("%s = %v, want it to name %s", what, err, tt.wantErr)
				}
			}
		})
	}
}

func TestReadManifest_Modified(t *testing.T) {
	tests := []struct {
		name    string
		fsys    fs.FS
		edit    func(m map[string]any)
		want    bool
		wantErr string
	}{
		{name: "success - format 1's clean source", fsys: fixture},
		{
			name: "success - format 1's edited source",
			fsys: fixture,
			edit: func(m map[string]any) { m["code"].(map[string]any)["git_dirty_src"] = true },
			want: true,
		},
		{name: "success - format 4's clean source", fsys: fixture4},
		{
			name:    "error - format 4's unknown state",
			fsys:    fixture4,
			edit:    func(m map[string]any) { m["code"].(map[string]any)["source_state"] = "other" },
			wantErr: `source_state "other"`,
		},
		{
			name:    "error - format 4's empty state",
			fsys:    fixture4,
			edit:    func(m map[string]any) { delete(m["code"].(map[string]any), "source_state") },
			wantErr: `source_state ""`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := folder(t, tt.fsys)
			if tt.edit != nil {
				editJSON(t, fsys, "manifest.json", tt.edit)
			}
			m, err := readManifest(fsys)
			switch {
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("readManifest = %v, want it to name %s", err, tt.wantErr)
			case tt.wantErr == "" && err != nil:
				t.Fatal(err)
			case tt.wantErr == "" && m.modified != tt.want:
				t.Errorf("modified = %v, want %v", m.modified, tt.want)
			}
			if run, err := ReadRun(fsys); tt.wantErr == "" && (err != nil || run.Identity.GetEngine().GetModified() != tt.want) {
				t.Errorf("ReadRun = %v, %v, want Modified %v", run, err, tt.want)
			}
		})
	}
}

func TestRead_ReadsFormat4(t *testing.T) {
	p := read(t, fixture4)
	if len(p.Papers) != 1 {
		t.Fatalf("papers = %d, want 1", len(p.Papers))
	}
	if diff := cmp.Diff(warned("the paper has no formal record, so its cells cite no atom and it has no review items", 1), p.Warnings); diff != "" {
		t.Errorf("warnings (-want +got):\n%s", diff)
	}
	evidence := p.Papers[0].Result.GetEvidence()
	if len(evidence) != 2 || evidence[0].GetKind() != v1.ResultEvidence_Quote || evidence[1].GetKind() != v1.ResultEvidence_Quote {
		t.Errorf("evidence = %v, want two inline quotes", evidence)
	}
	want := []string{
		"tables branches/curator-on/tables/synthetic-workshop/batchs.jsonl",
		"judge branches/curator-on/judge/synthetic-workshop.jsonl",
	}
	if got := pinned(p.Run.GetPapers()[0].GetPins()); !slices.Equal(got, want) {
		t.Errorf("pins = %v, want %v", got, want)
	}
}

func TestRead_RefusesAFinishedRunWithNoSavedCuratedState(t *testing.T) {
	tests := []struct {
		name  string
		setup func(fsys fstest.MapFS)
		fails bool
	}{
		{name: "success - the curated branch saved its summary", setup: func(fstest.MapFS) {}},
		{
			name:  "error - the curated branch saved no summary",
			setup: func(fsys fstest.MapFS) { delete(fsys, "branches/curator-on/summary.json") },
			fails: true,
		},
		{
			name: "error - only the tables before curation are held",
			setup: func(fsys fstest.MapFS) {
				for name, f := range fsys {
					if rest, ok := strings.CutPrefix(name, "branches/curator-on/"); ok && rest != "summary.json" {
						fsys["state/"+rest] = f
					}
					if strings.HasPrefix(name, "branches/") {
						delete(fsys, name)
					}
				}
			},
			fails: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := folder(t, fixture)
			tt.setup(fsys)
			_, readErr := Read(fsys, topic, map[string]string{"synthetic-workshop": paper})
			_, runErr := ReadRun(fsys)
			for what, err := range map[string]error{"Read": readErr, "ReadRun": runErr} {
				if (err != nil) != tt.fails || err != nil && !strings.Contains(err.Error(), "summary.json") {
					t.Errorf("%s = %v, want an error naming summary.json: %v", what, err, tt.fails)
				}
			}
		})
	}
}

func TestRead_RefusesAnExportOfAnythingButTheWholeCuratedState(t *testing.T) {
	summary := func(s string) func(*testing.T, fstest.MapFS) {
		return func(_ *testing.T, fsys fstest.MapFS) { fsys["summary.json"] = &fstest.MapFile{Data: []byte(s)} }
	}
	noTables := func(status string, failed map[string]any) func(*testing.T, fstest.MapFS) {
		return func(t *testing.T, fsys fstest.MapFS) {
			for name := range fsys {
				if strings.HasPrefix(name, "tables/") {
					delete(fsys, name)
				}
			}
			editJSON(t, fsys, "manifest.json", func(m map[string]any) {
				m["papers_status"] = map[string]any{"synthetic-workshop": map[string]any{"extract": status}}
				m["failed_papers"] = failed
			})
		}
	}
	status := func(status any, failed map[string]any) func(*testing.T, fstest.MapFS) {
		return func(t *testing.T, fsys fstest.MapFS) {
			editJSON(t, fsys, "manifest.json", func(m map[string]any) {
				m["papers_status"] = map[string]any{"synthetic-workshop": map[string]any{"extract": status}}
				m["failed_papers"] = failed
			})
		}
	}
	tests := []struct {
		name    string
		setup   func(t *testing.T, fsys fstest.MapFS)
		wantErr string
	}{
		{name: "success - a paper of no status has tables", setup: status(nil, nil)},
		{name: "error - a paper whose status is a failure has tables", setup: status("failed", nil), wantErr: "holds tables of it"},
		{name: "error - a paper among the failed has tables", setup: status("passed", map[string]any{"synthetic-workshop": map[string]any{"status": "failed"}}), wantErr: "holds tables of it"},
		{name: "success - the curated branch, named without its schema version", setup: summary(`{"branch": "curator-on"}`)},
		{name: "success - a paper that failed has no tables", setup: noTables("failed", nil)},
		{name: "success - a paper that failed after its extraction has no tables", setup: noTables("passed", map[string]any{"synthetic-workshop": map[string]any{"status": "failed"}})},
		{name: "error - no summary", setup: func(_ *testing.T, fsys fstest.MapFS) { delete(fsys, "summary.json") }, wantErr: "summary.json"},
		{name: "error - another branch", setup: summary(`{"branch": "other", "schema_version": "s001"}`), wantErr: `branch "other"`},
		{name: "error - a summary that names no branch", setup: summary(`{}`), wantErr: `branch ""`},
		{name: "error - a paper the run extracted has no tables", setup: noTables("passed", nil), wantErr: "holds no tables of it"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t)
			tt.setup(t, fsys.(fstest.MapFS))
			_, readErr := Read(fsys, topic, map[string]string{"synthetic-workshop": paper})
			_, runErr := ReadRun(fsys)
			for what, err := range map[string]error{"Read": readErr, "ReadRun": runErr} {
				if (err != nil) != (tt.wantErr != "") || err != nil && !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("%s = %v, want an error naming %q", what, err, tt.wantErr)
				}
			}
		})
	}
}

func TestRead_RefusesAFormalRecordOfAnotherFormat(t *testing.T) {
	tests := []struct {
		name, format string
		fails        bool
	}{
		{name: "success - a format it reads", format: "f4-ir-v3"},
		{name: "error - another", format: "other", fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t)
			editJSON(t, fsys, sidecar, func(trace map[string]any) { trace["formal_ir_version"] = tt.format })
			_, err := Read(fsys, topic, map[string]string{"synthetic-workshop": paper})
			if (err != nil) != tt.fails || err != nil && (!strings.Contains(err.Error(), `"other"`) || !strings.Contains(err.Error(), "f4-ir-v3")) {
				t.Errorf("Read = %v, want an error naming both formats: %v", err, tt.fails)
			}
		})
	}
}

func TestRead_ReviewLog(t *testing.T) {
	const start = `{"branch": "curator-on", "step": "branch", "phase": "start", "resume": 1}` + "\n" +
		`{"branch": "curator-on", "step": "branch", "phase": "start", "resume": 2}` + "\n" +
		`{"branch": "curator-on", "step": "branch", "phase": "other", "resume": 3}` + "\n" +
		`{"branch": "side", "step": "branch", "phase": "start", "resume": 4}` + "\n"
	outside := func(n int) []Warning {
		return []Warning{{What: "log lines are of another branch or an earlier attempt, and are not loaded", Count: n}}
	}
	tests := []struct {
		name, events, log string
		paper, run        []string // the notes of the items loaded
		want              []Warning
	}{
		{name: "success - the final branch's last attempt, its paper's and the run's", events: start,
			log: `{"kind": "low_confidence", "branch": "curator-on", "resume": 2, "paper": "synthetic-workshop", "note": "a"}
{"kind": "apply_conflict", "branch": "curator-on", "resume": 2, "note": "b"}`,
			paper: []string{"a"}, run: []string{"b"}},
		{name: "success - a line of no branch loads whatever its attempt", events: start, log: `{"kind": "low_confidence", "resume": 1, "note": "a"}`, run: []string{"a"}},
		{name: "success - an earlier attempt and another branch are no part of the final state", events: start,
			log: `{"kind": "low_confidence", "branch": "curator-on", "resume": 1, "note": "a"}
{"kind": "low_confidence", "branch": "side", "resume": 4, "note": "b"}`, want: outside(2)},
		{name: "success - a failed request loads unless another line says why", events: start,
			log: `{"kind": "curator_failed", "request_id": "r1", "note": "a"}
{"kind": "apply_conflict", "step": "other", "request_id": "r1", "note": "b"}
{"kind": "curator_failed", "request_id": "r2", "note": "c"}
{"kind": "relabel_flag", "note": "d"}`,
			run: []string{"b", "c", "d"}, want: []Warning{{What: "log lines are not loaded: curator_failed", Count: 1}}},
		{name: "success - another step's line of the request, or another branch's, does not say why it failed", events: start,
			log: `{"kind": "oversize_request", "step": "other", "branch": "curator-on", "resume": 2, "request_id": "r1", "note": "a"}
{"kind": "curator_failed", "branch": "curator-on", "resume": 2, "request_id": "r1", "note": "b"}
{"kind": "apply_conflict", "request_id": "r2", "note": "c"}
{"kind": "curator_failed", "branch": "curator-on", "resume": 2, "request_id": "r2", "note": "d"}`,
			run: []string{"a", "b", "c", "d"}},
		{name: "success - an oversize request of no step says why it failed", events: start,
			log: `{"kind": "oversize_request", "branch": "curator-on", "resume": 2, "request_id": "r1", "note": "a"}
{"kind": "curator_failed", "branch": "curator-on", "resume": 2, "request_id": "r1", "note": "b"}`,
			run: []string{"a"}, want: []Warning{{What: "log lines are not loaded: curator_failed", Count: 1}}},
		{name: "success - lines of no request id are no one request's", events: start,
			log: `{"kind": "apply_conflict", "note": "a"}
{"kind": "curator_failed", "note": "b"}`, run: []string{"a", "b"}},
		{name: "success - a run never resumed", events: `{"branch": "curator-on", "step": "branch", "phase": "start"}`,
			log: `{"kind": "low_confidence", "branch": "curator-on", "note": "a"}`, run: []string{"a"}},
		{name: "success - a line logged twice is one item", events: start,
			log: `{"kind": "low_confidence", "ts": 1, "note": "a"}
{"kind": "low_confidence", "ts": 2, "note": "a"}`, run: []string{"a"}},
		{name: "error - other kinds are counted by kind", events: start,
			log: `{"kind": "x"}
{"kind": "y", "branch": "curator-on", "resume": 2}
{"kind": "x", "branch": "curator-on", "resume": 1}
{"kind": "x"}`,
			want: append([]Warning{{What: "log lines are not loaded: x", Count: 2}, {What: "log lines are not loaded: y", Count: 1}}, outside(1)...)},
		{name: "error - no event says which attempt is the last", log: `{"kind": "low_confidence", "branch": "curator-on", "note": "a"}
{"kind": "low_confidence", "branch": "curator-on", "resume": 1, "note": "b"}`, run: []string{"a"}, want: outside(1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t).(fstest.MapFS)
			fsys["logs/review.jsonl"] = &fstest.MapFile{Data: []byte(tt.log + "\n")}
			fsys["logs/events.jsonl"] = &fstest.MapFile{Data: []byte(tt.events)}
			got := read(t, fsys)
			notes := func(set *v1.ReviewSetCreateRequest) (out []string) {
				for _, it := range set.GetReviewItems() {
					var line struct{ Note string }
					if json.Unmarshal([]byte(it.GetKey()), &line) == nil && line.Note != "" {
						out = append(out, line.Note)
					}
				}
				return out
			}
			if p, r := notes(got.Papers[0].ReviewSet), notes(got.RunWide); !slices.Equal(p, tt.paper) || !slices.Equal(r, tt.run) {
				t.Errorf("loaded %v of the paper and %v of the run, want %v and %v", p, r, tt.paper, tt.run)
			}
			if diff := cmp.Diff(tt.want, got.Warnings); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
		})
	}
}

func TestWarn(t *testing.T) {
	var ws []Warning
	warn(&ws, "", "a", 0)
	warn(&ws, "p", "a", 2)
	warn(&ws, "q", "a", 1)
	warn(&ws, "p", "a", 3)
	warn(&ws, "p", "b", 1)
	want := []Warning{{Paper: "p", What: "a", Count: 5}, {Paper: "q", What: "a", Count: 1}, {Paper: "p", What: "b", Count: 1}}
	if diff := cmp.Diff(want, ws); diff != "" {
		t.Errorf("warnings (-want +got):\n%s", diff)
	}
}

func TestPinner_GlobReturnsABadPattern(t *testing.T) {
	p := &pinner{fsys: fstest.MapFS{}, seen: map[string]bool{}}
	if err := p.glob("tables", "tables/[/*.jsonl"); !errors.Is(err, path.ErrBadPattern) {
		t.Errorf("glob = %v, want %v", err, path.ErrBadPattern)
	}
}

func TestEntityDef_Undeclared(t *testing.T) {
	e := entityDef{Name: "visit", Parent: "batch", Fields: []fieldDef{{Name: "when"}}}
	row := map[string]any{"visit_id": 1, "batch_id": 1, "paper": 1, "src": 1, "when": 1, "b": 1, "a": 1}
	if got, want := e.undeclared(row), []string{"a", "b"}; !slices.Equal(got, want) {
		t.Errorf("undeclared = %v, want %v", got, want)
	}
}

func TestRead_EvidenceThatCannotBeCarriedIsCounted(t *testing.T) {
	const (
		unsupported = "atoms are of a kind the contract has no evidence for, and are not carried"
		noAtom      = "cells cite an atom the formal record does not hold, and carry no evidence for it"
		noPassage   = "cells have a source that names no passage, such as a value a rule set; the value loads without evidence"
		dropped     = "review items cite evidence the result does not hold, and drop those citations"
	)
	source := func(field string, src any) func(*testing.T, fs.FS) {
		return func(t *testing.T, fsys fs.FS) {
			editJSON(t, fsys, "tables/synthetic-workshop/batchs.jsonl", func(row map[string]any) { mapOf(row["src"])[field] = src })
		}
	}
	odd := func(t *testing.T, fsys fs.FS) {
		editJSON(t, fsys, sidecar, func(trace map[string]any) {
			mapOf(trace["atoms"])["odd"] = map[string]any{"kind": "other", "paper": "synthetic-workshop"}
		})
	}
	constant := func(value map[string]any) func(*testing.T, fs.FS) {
		return func(t *testing.T, fsys fs.FS) {
			editJSON(t, fsys, sidecar, func(trace map[string]any) {
				mapOf(trace["scope_constants"])["constant:e13fbd95fbce79b6566d4a57"] = value
			})
		}
	}
	reading := func(atoms ...any) func(*testing.T, fs.FS) {
		return func(t *testing.T, fsys fs.FS) {
			editJSON(t, fsys, sidecar, func(trace map[string]any) {
				mapOf(trace["readings"])["note"].(map[string]any)["atoms"] = atoms
			})
			constant(map[string]any{"reading": "note"})(t, fsys)
		}
	}
	route := func(premises ...any) func(*testing.T, fs.FS) {
		return func(t *testing.T, fsys fs.FS) {
			editJSON(t, fsys, sidecar, func(trace map[string]any) {
				mapOf(mapOf(trace["routes"])[rowKey])["material"].([]any)[0].(map[string]any)["review_item_ids"] = premises
			})
		}
	}
	tests := []struct {
		name     string
		setup    []func(*testing.T, fs.FS)
		want     []Warning
		evidence map[string][]string // a field's evidence keys, where it matters
	}{
		{
			name: "error - an item with no engine id is counted once, however many cells cite it",
			setup: []func(*testing.T, fs.FS){func(t *testing.T, fsys fs.FS) {
				editJSON(t, fsys, sidecar, func(trace map[string]any) {
					for _, choices := range mapOf(mapOf(trace["routes"])[rowKey]) {
						mapOf(choices.([]any)[0])["review_item_ids"] = []any{"rule:unknown"}
					}
				})
			}},
			// The edit points every route at one item no key rebuilds, so six of the
			// certificate's keys match no item.
			want: slices.Concat(warned("review items have no engine id this loader can rebuild, and are keyed by their legacy id", 1), warned(unheld, 6)),
		},
		{name: "success - nothing lost, nothing warned", evidence: map[string][]string{"sampling_note": {"counts"}, "label": {"counts"}}},
		{name: "error - an atom of a kind the contract lacks", setup: []func(*testing.T, fs.FS){odd}, want: warned(unsupported, 1)},
		{
			name:  "error - a cell and an item citing that atom are not counted again",
			setup: []func(*testing.T, fs.FS){odd, source("label", map[string]any{"kind": "atom", "atom_id": "odd"}), route("atom:odd")},
			want:  warned(unsupported, 1),
		},
		{
			name:  "error - a cell citing an atom the sidecar lacks",
			setup: []func(*testing.T, fs.FS){source("label", map[string]any{"kind": "atom", "atom_id": "ghost"})},
			want:  warned(noAtom, 1), evidence: map[string][]string{"label": nil},
		},
		{
			name:  "error - a scope constant citing an atom the sidecar lacks",
			setup: []func(*testing.T, fs.FS){constant(map[string]any{"atom": "ghost"})},
			want:  warned(noAtom, 1), evidence: map[string][]string{"sampling_note": nil},
		},
		{
			name:  "error - a scope constant naming a reading the sidecar lacks",
			setup: []func(*testing.T, fs.FS){constant(map[string]any{"reading": "ghost"})},
			want:  warned(noAtom, 1), evidence: map[string][]string{"sampling_note": nil},
		},
		{
			name: "error - a field bound to a scope constant the sidecar lacks",
			setup: []func(*testing.T, fs.FS){func(t *testing.T, fsys fs.FS) {
				editJSON(t, fsys, sidecar, func(trace map[string]any) { trace["scope_constants"] = map[string]any{} })
			}},
			want: warned(noAtom, 1), evidence: map[string][]string{"sampling_note": nil},
		},
		{
			name:     "success - a scope constant given as a reading cites that reading's atoms",
			setup:    []func(*testing.T, fs.FS){reading("counts", "label")},
			evidence: map[string][]string{"sampling_note": {"counts", "label"}},
		},
		{
			name:     "error - a reading's atom the sidecar lacks is counted, the others cited",
			setup:    []func(*testing.T, fs.FS){reading("counts", "ghost")},
			want:     warned(noAtom, 1),
			evidence: map[string][]string{"sampling_note": {"counts"}},
		},
		{
			name:  "error - a source of a kind that names no passage",
			setup: []func(*testing.T, fs.FS){source("tested", map[string]any{"kind": "rule", "rule_id": "migrate"})},
			want:  warned(noPassage, 1), evidence: map[string][]string{"tested": nil},
		},
		{name: "error - an item citing evidence the result lacks", setup: []func(*testing.T, fs.FS){route("atom:ghost")}, want: append(warned(dropped, 1), warned("review items have no engine id this loader can rebuild, and are keyed by their legacy id", 1)...)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t)
			for _, setup := range tt.setup {
				setup(t, fsys)
			}
			got := read(t, fsys)
			if diff := cmp.Diff(tt.want, got.Warnings); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
			for _, cell := range got.Papers[0].Result.GetRows()[0].GetCells() {
				if want, ok := tt.evidence[cell.GetField()]; ok && !slices.Equal(cell.GetEvidenceKeys(), want) {
					t.Errorf("%s cites %v, want %v", cell.GetField(), cell.GetEvidenceKeys(), want)
				}
			}
		})
	}
}

func TestRead_WhatTheFolderLacksIsWarnedAbout(t *testing.T) {
	const (
		noRecord  = "the paper has no formal record, so its cells cite no atom and it has no review items"
		noTable   = "declared entities have no table file, so no rows of theirs load"
		undeclare = "values are in columns no entity declares, and are not loaded: batch.extra, batch.other"
	)
	tests := []struct {
		name  string
		setup func(t *testing.T, fsys fstest.MapFS)
		want  []Warning
	}{
		{name: "success - files that are no entity's table are no missing tables", setup: func(_ *testing.T, fsys fstest.MapFS) {
			for _, name := range []string{"tables/synthetic-workshop/extra.jsonl", "tables/synthetic-workshop/material.jsonl"} {
				fsys[name] = &fstest.MapFile{Data: []byte(`{"material": "foil"}` + "\n")}
			}
		}},
		{
			name:  "error - no formal record",
			setup: func(_ *testing.T, fsys fstest.MapFS) { delete(fsys, sidecar) },
			want:  warned(noRecord, 1),
		},
		{
			name: "error - one of the declared entities has no table file",
			setup: func(_ *testing.T, fsys fstest.MapFS) {
				addVisits(fsys)
				delete(fsys, visits)
			},
			want: warned(noTable, 1),
		},
		{
			name: "error - columns the entity does not declare",
			setup: func(t *testing.T, fsys fstest.MapFS) {
				editJSON(t, fsys, "tables/synthetic-workshop/batchs.jsonl", func(row map[string]any) {
					row["extra"], row["other"] = "x", "y"
				})
			},
			want: warned(undeclare, 2),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t)
			tt.setup(t, fsys.(fstest.MapFS))
			if diff := cmp.Diff(tt.want, read(t, fsys).Warnings); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
		})
	}
}

func hasKey(m map[string]bool, k string) bool {
	_, ok := m[k]
	return ok
}
