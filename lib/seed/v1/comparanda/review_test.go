package comparanda

import (
	"encoding/json"
	"strings"
	"testing"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
)

// decode reads JSON as the loader does, numbers kept as written.
func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDescribe_SummaryHoldsOnlyThePapersWords(t *testing.T) {
	terms := map[string]*v1.VocabularyCreateRequest{
		"colour": {Entries: []*v1.VocabularyEntry{
			{Id: "e1", Label: "Red", Aliases: []string{"red", "scarlet"}},
			{Id: "e2", Label: "Crimson"},
		}},
	}
	trace := decode(t, `{
		"atoms": {"a1": {"kind": "table", "table": 2, "at": "row 3", "text": "The sample  was\nred."}},
		"readings": {
			"r1": {"atoms": ["a1"], "value": "red"},
			"r2": {"atoms": ["a1"], "value": 12},
			"r3": {"atoms": ["a1"], "value": {"b": "crimson", "a": ["red", 3]}}
		}
	}`)
	readings, atoms := mapOf(trace["readings"]), mapOf(trace["atoms"])
	tests := []struct {
		name         string
		key          []any
		wantEvidence []string
		want         string
	}{
		{name: "success - an atom is its passage, wherever it lies", key: []any{"atom", "a1"}, wantEvidence: []string{"a1"}, want: "The sample was red."},
		{name: "success - a scalar reading is as written", key: []any{"reading", "r1"}, wantEvidence: []string{"a1"}, want: "red"},
		{name: "success - a number reading is as written", key: []any{"reading", "r2"}, wantEvidence: []string{"a1"}, want: "12"},
		{name: "success - a composite reading is its values", key: []any{"reading", "r3"}, wantEvidence: []string{"a1"}, want: "red, 3, crimson"},
		{name: "success - a vocabulary entry is its first alias", key: []any{"vocabEntry", "colour", "e1", "v1"}, want: "red"},
		{name: "success - a vocabulary entry with no alias is its label", key: []any{"vocabEntry", "colour", "e2", "v1"}, want: "Crimson"},
		{name: "success - a vocabulary entry the run does not hold is empty", key: []any{"vocabEntry", "colour", "e3", "v1"}},
		{name: "success - a rule is empty", key: []any{"rule", "lib1", "rule-a", "v2"}},
		{name: "success - a value is empty", key: []any{"value", "row1", "colour", 0}},
		{name: "success - a conflict is empty", key: []any{"conflict", "value_disagreement", []any{"route:a"}}},
		{name: "success - any other kind is empty", key: []any{"other", "x"}},
	}
	r := &reviewItems{terms: terms}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			evidence, got := r.describe(tt.key, readings, atoms)
			if got != tt.want {
				t.Errorf("summary = %q, want %q", got, tt.want)
			}
			if strings.Join(evidence, ",") != strings.Join(tt.wantEvidence, ",") {
				t.Errorf("evidence = %v, want %v", evidence, tt.wantEvidence)
			}
		})
	}
}

func TestAddPaper_AConflictsSummaryIsEmpty(t *testing.T) {
	trace := decode(t, `{
		"conflicts": [{"conflict_id": "conflict:c1", "kind": "value_disagreement", "claim_id": ["row1", "colour"], "route_ids": ["route:a"]}]
	}`)
	rows := []*row{{key: "row1", entity: entityDef{Fields: []fieldDef{{Name: "colour"}}}}}
	r := newReviewItems(manifest{}, nil)
	r.addPaper("p", trace, rows, nil)
	got := r.itemsOf("p")
	if len(got) != 1 || got[0].GetKind() != "conflict" || got[0].GetSummary() != "" {
		t.Errorf("items = %v, want one conflict with no summary", got)
	}
}

func TestPlain(t *testing.T) {
	tests := []struct {
		name string
		v    any
		want string
	}{
		{name: "success - nil is empty", v: nil},
		{name: "success - a bool is as written", v: true, want: "true"},
		{name: "success - empty parts are dropped", v: []any{"a", "", []any{}}, want: "a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := plain(tt.v); got != tt.want {
				t.Errorf("plain = %q, want %q", got, tt.want)
			}
		})
	}
}
