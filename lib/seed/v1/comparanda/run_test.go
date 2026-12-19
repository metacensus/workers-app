package comparanda

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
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
// line and its engine and prompt digests are synthetic. library-api's
// contract examples were built from the same bundle, and the tests hold the
// plan's records to them.
const (
	topic = "topc:0192a642-817d-7a3e-a282-d7a282ebd482"
	paper = "papr:0192a642-817d-7a3e-a282-d7a282ebd483"
)

var fixture = os.DirFS("testdata/synthetic-run")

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

func TestRead_MatchesTheContractExamples(t *testing.T) {
	p := read(t, fixture)

	var wantRun v1.Run
	example(t, "Run", &wantRun)
	same(t, "the run's frames", p.Run.GetFrames(), wantRun.GetFrames())
	if len(p.Run.GetPapers()) != 1 || p.Run.GetPapers()[0].GetPaperId() != paper || p.Run.GetPapers()[0].GetOutcome() != v1.RunPaper_Extracted {
		t.Fatalf("papers = %v", p.Run.GetPapers())
	}
	if got, want := pinned(p.Run.GetPins()), []string{"rules state/schema/s001/rules.yaml"}; !slices.Equal(got, want) {
		t.Errorf("run pins = %v, want %v", got, want)
	}
	if got, want := pinned(p.Run.GetPapers()[0].GetPins()), []string{
		"ir state/tables/synthetic-workshop/formal.json",
		"certificate state/tables/synthetic-workshop/cert.json",
		"tables state/tables/synthetic-workshop/batchs.jsonl",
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

func TestPaperIDs_ListsTheRunsPapers(t *testing.T) {
	got, err := PaperIDs(fixture)
	if err != nil || !slices.Equal(got, []string{"synthetic-workshop"}) {
		t.Errorf("PaperIDs = %v, %v", got, err)
	}
}

// exported lays the fixture out as an engine export of its curated branch:
// that branch's summary.json, schema/ and tables/ at the folder's root, a
// paper's extraction and judge files beside them, and a lookup table held
// once in shared_lookups/ for every paper.
func exported(t *testing.T) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	state, err := fs.Sub(fixture, "state")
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
		"summary.json":       `{"branch": "curator-on", "schema_version": "s001"}`,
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
	const none = "synthetic-workshop: claims about no cell of its result are not loaded: "
	tests := []struct {
		name      string
		conflicts []any
		routes    map[string]any // row key -> field -> routes, beside the sidecar's
		bare      bool           // the row holds no value for sampling_note
		loads     bool           // the conflicts that name sampling_note load
		want      []string       // the warnings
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
			want:      []string{none + "a 1"},
		},
		{
			name:      "error - a conflict naming a row the result does not hold",
			conflicts: []any{conflictOf("a", []any{"ghost/row", "material"}, "atom:label")},
			want:      []string{none + "a 1"},
		},
		{
			name:      "error - a conflict on a held row's undeclared field",
			conflicts: []any{conflictOf("a", []any{rowKey, "nope"}, "atom:label")},
			want:      []string{none + "a 1"},
		},
		{
			name:      "error - a claim of the wrong length",
			conflicts: []any{conflictOf("a", []any{rowKey, "material", "x"}, "atom:label")},
			want:      []string{none + "a 1"},
		},
		{
			name:      "error - a conflict with no kind or claim",
			conflicts: []any{conflictOf("", nil, "atom:label")},
			want:      []string{none + "unknown 1"},
		},
		{
			name: "error - kinds are counted and sorted, beside a conflict that loads",
			conflicts: []any{
				conflictOf("x", []any{"ghost/row", "material"}, "atom:label"),
				conflictOf("b", []any{"synthetic-workshop"}, "atom:label"),
				conflictOf("a", cell, "atom:label"),
				conflictOf("b", []any{rowKey, "nope"}),
			},
			want: []string{none + "b 2, x 1"},
		},
		{
			name: "error - routes about no cell are skipped and counted",
			routes: map[string]any{
				"ghost/row": map[string]any{"material": routeOf("atom:ghost")},
				rowKey:      map[string]any{"nope": routeOf("atom:ghost"), "empty": []any{}},
			},
			want: []string{none + "route 2"},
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

func TestPlan_WholeCovers(t *testing.T) {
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
	evidence := []*v1.ResultEvidence{{Key: "a", Text: "x\x00y"}, {Key: "b", Text: "clean"}}
	if n := replaceNUL(evidence); n != 1 || evidence[0].GetText() != "x�y" || evidence[1].GetText() != "clean" {
		t.Errorf("replaceNUL = %d, %q", n, evidence[0].GetText())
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
		Mandatory: true, Summary: "a conflict"}}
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
		warnings  []string
	}{
		{
			name:      "success - the sidecar's key, its tier, its atoms the result holds",
			conflicts: []any{bareConflict("conflict:c1", "minor", cell, "label", "counts", "ghost")},
			keys:      map[string]any{"conflict:c1": []any{"conflict", "a", []any{"x"}}},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"x"}}), Kind: "conflict", Tier: "minor",
				Summary: "a conflict", Covers: covers("material"), EvidenceKeys: []string{"counts", "label"}}},
		},
		{
			name:      "success - no key in the sidecar, rebuilt from its kind and routes",
			conflicts: []any{bareConflict(rebuilt, "minor", cell)},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor",
				Summary: "a conflict", Covers: covers("material")}},
		},
		{
			name:      "success - an id no key can be rebuilt from is keyed by itself and warned about",
			conflicts: []any{bareConflict("conflict:c1", "minor", cell)},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "conflict:c1"}), Kind: "conflict", Tier: "minor",
				Summary: "a conflict", Covers: covers("material")}},
			warnings: []string{"synthetic-workshop: review item conflict:c1 has no engine id this loader can rebuild; keyed by its legacy id"},
		},
		{
			name:      "success - the item is mandatory when the sidecar lists it",
			conflicts: []any{bareConflict(rebuilt, "minor", cell)},
			mandatory: []any{rebuilt},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor",
				Mandatory: true, Summary: "a conflict", Covers: covers("material")}},
		},
		{
			name: "success - conflicts sharing an item merge their covers and atoms",
			conflicts: []any{
				bareConflict(rebuilt, "minor", cell, "label"),
				bareConflict(rebuilt, "minor", note, "counts"),
			},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor",
				Summary: "a conflict", Covers: covers("material", "sampling_note"), EvidenceKeys: []string{"counts", "label"}}},
		},
		{
			name:      "success - rebuilt from its claim and the atom it is about",
			conflicts: []any{bareConflict(stableID("conflict", byAtom[1:]...), "minor", cell, "label")},
			want: []*v1.ReviewItem{{Key: canonical(byAtom), Kind: "conflict", Tier: "minor",
				Summary: "a conflict", Covers: covers("material"), EvidenceKeys: []string{"label"}}},
		},
		{
			name: "success - rebuilt from the readings it is between",
			conflicts: []any{func() any {
				c := bareConflict(stableID("conflict", byReadings[1:]...), "minor", cell)
				c["guard_reading_ids"] = byReadings[2].([]any)[1:]
				return c
			}()},
			want: []*v1.ReviewItem{{Key: canonical(byReadings), Kind: "conflict", Tier: "minor",
				Summary: "a conflict", Covers: covers("material")}},
		},
		{
			name: "success - it covers each cell it bears on, though its claim is none",
			conflicts: []any{func() any {
				c := bareConflict(rebuilt, "minor", []any{rowKey, "nope"})
				c["witness_claim_ids"] = []any{cell, note, []any{"ghost", "material"}}
				return c
			}()},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor",
				Summary: "a conflict", Covers: covers("material", "sampling_note")}},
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
			name: "success - a conflict listing its own item loads it once",
			conflicts: []any{func() any {
				c := bareConflict(rebuilt, "minor", cell)
				c["review_item_ids"] = []any{rebuilt}
				return c
			}()},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "minor",
				Summary: "a conflict", Covers: covers("material")}},
		},
		{
			name: "success - a conflict with a mandatory item loads as it does, once",
			conflicts: []any{func() any {
				c := bareConflict(rebuilt, "major", cell, "label")
				c["mandatory_review_item_id"] = rebuilt
				return c
			}()},
			want: []*v1.ReviewItem{{Key: canonical([]any{"conflict", "a", []any{"route:a"}}), Kind: "conflict", Tier: "major",
				Mandatory: true, Summary: "a conflict", Covers: covers("material")}},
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
	const warning = "synthetic-workshop: no certificate, so selected is false on its review items because none was computed"
	tests := []struct {
		name  string
		setup func(t *testing.T, fsys fs.FS)
		want  []string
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
			want:  []string{warning},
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

func hasKey(m map[string]bool, k string) bool {
	_, ok := m[k]
	return ok
}
