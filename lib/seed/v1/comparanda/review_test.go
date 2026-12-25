package comparanda

import (
	"strings"
	"testing"
	"testing/fstest"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
)

func TestDescribe_SummaryHoldsOnlyThePapersWords(t *testing.T) {
	terms := map[string]*v1.VocabularyCreateRequest{
		"colour": {Entries: []*v1.VocabularyEntry{
			{Id: "e1", Label: "Red", Aliases: []string{"red", "scarlet"}},
			{Id: "e2", Label: "Crimson"},
		}},
	}
	fsys := fstest.MapFS{"trace.json": {Data: []byte(`{
		"atoms": {"a1": {"kind": "table", "table": 2, "at": "row 3", "text": "The sample  was\nred."}},
		"readings": {
			"r1": {"atoms": ["a1"], "value": "red"},
			"r2": {"atoms": ["a1"], "value": 12},
			"r3": {"atoms": ["a1"], "value": {"as_printed": "12.5%", "scale": "percent", "value": {"$decimal": "12.5"}}},
			"r4": {"atoms": ["a1"], "value": {"b": "crimson", "a": ["red", 3]}}
		}
	}`)}}
	var trace map[string]any
	if err := readJSON(fsys, "trace.json", &trace); err != nil {
		t.Fatal(err)
	}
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
		{name: "success - a composite reading is its as_printed", key: []any{"reading", "r3"}, wantEvidence: []string{"a1"}, want: "12.5%"},
		{name: "success - a composite reading with no as_printed is empty", key: []any{"reading", "r4"}, wantEvidence: []string{"a1"}},
		{name: "success - a vocabulary entry is its first alias", key: []any{"vocabEntry", "colour", "e1", "v1"}, want: "red"},
		{name: "success - a vocabulary entry with no alias is its label", key: []any{"vocabEntry", "colour", "e2", "v1"}, want: "Crimson"},
		{name: "success - a vocabulary entry the run does not hold is empty", key: []any{"vocabEntry", "colour", "e3", "v1"}},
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
