package comparanda

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	v1 "github.com/metacensus/library-api/go/metacensus/v1"
)

func TestRead_Derivations(t *testing.T) {
	rule := func(id, version any, atoms ...any) map[string]any {
		return map[string]any{"rule_id": id, "rule_version": version, "atom_ids": atoms, "reading_ids": []any{}, "strength": "x"}
	}
	made := func(field string, d map[string]any) map[string]any {
		return map[string]any{rowKey: map[string]any{field: d}}
	}
	inline := stableID("observation", []any{"quote", "x", nil})
	tests := []struct {
		name     string
		field    string
		edit     func(trace map[string]any)
		row      func(row map[string]any) // edits the table's row, where set
		want     []*v1.ResultCell_Derivation
		evidence []string // the cell's own
		migrated string   // the version the cell's migration names, if any
		warnings []Warning
	}{
		{name: "success - a value no rule is named for", field: "label", edit: func(map[string]any) {}, evidence: []string{"counts"}},
		{
			name: "success - a computed value", field: "net_count",
			edit: func(trace map[string]any) {
				trace["derivations"] = made("net_count", rule("net", "v1", "counts", "label"))
			},
			want: []*v1.ResultCell_Derivation{{Rule: "net", Version: "v1", EvidenceKeys: []string{"counts", "label"}}},
		},
		{
			name: "success - a value one rule made and another reworded, in that order", field: "family",
			edit: func(trace map[string]any) {
				trace["normalization_derivations"] = made("family", rule("reword", "v2", "label"))
				trace["derivations"] = made("family", rule("make", "v1", "counts"))
			},
			want: []*v1.ResultCell_Derivation{{Rule: "make", Version: "v1", EvidenceKeys: []string{"counts"}}, {Rule: "reword", Version: "v2", EvidenceKeys: []string{"label"}}},
		},
		{
			name: "success - a stated value a rule confirmed keeps its own evidence", field: "yield_fraction",
			edit: func(trace map[string]any) {
				trace["derivations"] = made("yield_fraction", rule("confirm", "v1", "label"))
			},
			want:     []*v1.ResultCell_Derivation{{Rule: "confirm", Version: "v1", EvidenceKeys: []string{"label"}}},
			evidence: []string{"counts"},
		},
		{
			name: "success - a value a constant fills cites through its rule", field: "sampling_note",
			edit: func(trace map[string]any) {
				trace["derivations"] = made("sampling_note", rule("scope_constant", "v1", "counts"))
			},
			want: []*v1.ResultCell_Derivation{{Rule: "scope_constant", Version: "v1", EvidenceKeys: []string{"counts"}}},
		},
		{
			name: "error - a constant and its rule citing an atom the record lacks lose it once", field: "sampling_note",
			edit: func(trace map[string]any) {
				mapOf(mapOf(trace["scope_constants"])["constant:e13fbd95fbce79b6566d4a57"])["atom"] = "ghost"
				trace["derivations"] = made("sampling_note", rule("scope_constant", "v1", "ghost"))
			},
			want:     []*v1.ResultCell_Derivation{{Rule: "scope_constant", Version: "v1"}},
			warnings: warned("rules behind a value cite an atom the formal record does not hold, and carry no evidence for it", 1),
		},
		{
			name: "success - a constant the record lacks loses nothing its rule cites", field: "sampling_note",
			edit: func(trace map[string]any) {
				trace["scope_constants"] = map[string]any{}
				trace["derivations"] = made("sampling_note", rule("scope_constant", "v1", "counts"))
			},
			want: []*v1.ResultCell_Derivation{{Rule: "scope_constant", Version: "v1", EvidenceKeys: []string{"counts"}}},
		},
		{
			name: "error - a constant whose rule has no id keeps its evidence beside the rule that reworded it", field: "sampling_note",
			edit: func(trace map[string]any) {
				trace["derivations"] = made("sampling_note", rule(nil, "v1", "counts"))
				trace["normalization_derivations"] = made("sampling_note", rule("reword", "v1", "label"))
			},
			want:     []*v1.ResultCell_Derivation{{Rule: "reword", Version: "v1", EvidenceKeys: []string{"label"}}},
			evidence: []string{"counts"},
			warnings: warned("rules behind a value have no id, and are not carried", 1),
		},
		{
			name: "success - a constant a rule only reworded keeps its evidence", field: "sampling_note",
			edit: func(trace map[string]any) {
				trace["derivations"] = made("sampling_note", rule("reword", "v1", "label"))
			},
			want:     []*v1.ResultCell_Derivation{{Rule: "reword", Version: "v1", EvidenceKeys: []string{"label"}}},
			evidence: []string{"counts"},
		},
		{
			name: "success - a rule cites a passage only the source of a later field holds", field: "net_count",
			row: func(row map[string]any) {
				mapOf(row["src"])["sampling_note"] = map[string]any{"kind": "quote", "text": "x"}
			},
			edit: func(trace map[string]any) {
				trace["derivations"] = made("net_count", rule("net", "v1", inline))
			},
			want: []*v1.ResultCell_Derivation{{Rule: "net", Version: "v1", EvidenceKeys: []string{inline}}},
		},
		{
			name: "error - a rule citing an atom of a kind the contract lacks is not counted again", field: "net_count",
			edit: func(trace map[string]any) {
				mapOf(trace["atoms"])["odd"] = map[string]any{"kind": "other", "paper": "synthetic-workshop"}
				trace["derivations"] = made("net_count", rule("net", "v1", "odd", "counts"))
			},
			want:     []*v1.ResultCell_Derivation{{Rule: "net", Version: "v1", EvidenceKeys: []string{"counts"}}},
			warnings: warned("atoms are of a kind the contract has no evidence for, and are not carried", 1),
		},
		{
			name: "success - a rule tried and not applied is not named", field: "net_count",
			edit: func(trace map[string]any) {
				trace["derivations"] = nil
				mapOf(mapOf(trace["routes"])[rowKey])["net_count"] = []any{rule("tried", "v1", "counts")}
			},
		},
		{
			name: "success - a version the record leaves out is left out", field: "net_count",
			edit: func(trace map[string]any) { trace["derivations"] = made("net_count", rule("net", nil, "counts")) },
			want: []*v1.ResultCell_Derivation{{Rule: "net", EvidenceKeys: []string{"counts"}}},
		},
		{
			name: "error - a rule with no id is counted, and the value loads", field: "net_count",
			edit:     func(trace map[string]any) { trace["derivations"] = made("net_count", rule(nil, "v1", "counts")) },
			warnings: warned("rules behind a value have no id, and are not carried", 1),
		},
		{
			name: "success - a rule that read other columns names them sorted", field: "net_count",
			edit: func(trace map[string]any) {
				d := rule("net", "v1", "counts")
				d["same_row_premises"] = map[string]any{"tested": "3", "label": "x"}
				trace["derivations"] = made("net_count", d)
			},
			want: []*v1.ResultCell_Derivation{{Rule: "net", Version: "v1", EvidenceKeys: []string{"counts"}, Fields: []string{"label", "tested"}}},
		},
		{
			name: "success - a rule that read no other column has no fields", field: "net_count",
			edit: func(trace map[string]any) {
				d := rule("net", "v1", "counts")
				d["same_row_premises"] = map[string]any{}
				trace["derivations"] = made("net_count", d)
			},
			want: []*v1.ResultCell_Derivation{{Rule: "net", Version: "v1", EvidenceKeys: []string{"counts"}}},
		},
		{
			name: "error - a column that is no field of the entity is left out and counted", field: "net_count",
			edit: func(trace map[string]any) {
				d := rule("net", "v1", "counts")
				d["same_row_premises"] = map[string]any{"tested": "3", "ghost": "1", "phantom": "2"}
				trace["derivations"] = made("net_count", d)
			},
			want:     []*v1.ResultCell_Derivation{{Rule: "net", Version: "v1", EvidenceKeys: []string{"counts"}, Fields: []string{"tested"}}},
			warnings: warned("columns a rule read are not fields of the row's entity, and are not carried", 2),
		},
		{
			name: "success - a value a migration set loads with its version and no evidence", field: "tested",
			row: func(row map[string]any) {
				mapOf(row["src"])["tested"] = map[string]any{"kind": "migration", "rule": 2, "version": "s001"}
			},
			edit:     func(map[string]any) {},
			migrated: "s001",
		},
		{
			name: "success - a migration beside a rule keeps both and no evidence", field: "net_count",
			row: func(row map[string]any) {
				mapOf(row["src"])["net_count"] = map[string]any{"kind": "migration", "rule": 0, "version": "s001"}
			},
			edit: func(trace map[string]any) {
				trace["derivations"] = made("net_count", rule("net", "v1", "counts"))
			},
			want:     []*v1.ResultCell_Derivation{{Rule: "net", Version: "v1", EvidenceKeys: []string{"counts"}}},
			migrated: "s001",
		},
		{
			name: "error - a migration to a version the run has no frame of is left out and counted", field: "tested",
			row: func(row map[string]any) {
				mapOf(row["src"])["tested"] = map[string]any{"kind": "migration", "rule": 2, "version": "s999"}
			},
			edit:     func(map[string]any) {},
			warnings: warned("cells were set by a change to the run's columns whose version the run has no frame of, and carry no migration", 1),
		},
		{
			name: "success - a value a rule set with no passage still counts as having none", field: "tested",
			row: func(row map[string]any) {
				mapOf(row["src"])["tested"] = map[string]any{"kind": "rule", "rule_id": "other"}
			},
			edit:     func(map[string]any) {},
			warnings: warned("cells have a source that names no passage, such as a value a rule set; the value loads without evidence", 1),
		},
		{
			name: "error - evidence the result lacks is counted, and the rest cited", field: "net_count",
			edit: func(trace map[string]any) {
				trace["derivations"] = made("net_count", rule("net", "v1", "ghost", "counts"))
			},
			want:     []*v1.ResultCell_Derivation{{Rule: "net", Version: "v1", EvidenceKeys: []string{"counts"}}},
			warnings: warned("rules behind a value cite an atom the formal record does not hold, and carry no evidence for it", 1),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := exported(t)
			editJSON(t, fsys, sidecar, tt.edit)
			if tt.row != nil {
				editJSON(t, fsys, table, tt.row)
			}
			p := read(t, fsys)
			found := false
			for _, cell := range p.Papers[0].Result.GetRows()[0].GetCells() {
				if cell.GetField() != tt.field {
					continue
				}
				found = true
				same(t, "its derivations", cell.GetDerivations(), tt.want)
				if len(cell.GetValues()) == 0 {
					t.Errorf("%s lost its value", tt.field)
				}
				if got := cell.GetMigration().GetVersion(); got != tt.migrated {
					t.Errorf("the cell's migration version = %q, want %q", got, tt.migrated)
				}
				if diff := cmp.Diff(tt.evidence, cell.GetEvidenceKeys()); diff != "" {
					t.Errorf("the cell's own evidence (-want +got):\n%s", diff)
				}
			}
			if !found {
				t.Errorf("no cell of %s", tt.field)
			}
			if diff := cmp.Diff(tt.warnings, p.Warnings); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
		})
	}
}
