package comparanda

import v1 "github.com/metacensus/library-api/go/metacensus/v1"

// derivations are the parts of a formal record that name the rules behind a
// cell, in the order they applied: the rule that made or confirmed its
// values, then the one that reworded them. The record's routes also name
// rules only tried on a value, and are not read.
var derivations = []string{"derivations", "normalization_derivations"}

// derivationsOf are the rules behind a row's field, citing only evidence the
// result holds. A rule the record gives no id is counted and left out.
func (l *paperLosses) derivationsOf(trace map[string]any, rowKey, field string, evidence map[string]bool) []*v1.ResultCell_Derivation {
	var out []*v1.ResultCell_Derivation
	for _, part := range derivations {
		d := mapOf(mapOf(mapOf(trace[part])[rowKey])[field])
		if d == nil {
			continue
		}
		rule := str(d["rule_id"])
		if rule == "" {
			l.noRule++
			continue
		}
		var held []string
		missing := false
		for _, k := range strs(d["atom_ids"]) {
			switch {
			case evidence[k]:
				held = append(held, k)
			case !l.atoms[k]: // those are counted already
				missing = true
			}
		}
		if missing {
			l.ruleNoAtom++
		}
		if len(mapOf(d["same_row_premises"])) > 0 {
			l.ruleOnField++
		}
		out = append(out, &v1.ResultCell_Derivation{Rule: rule, Version: str(d["rule_version"]), EvidenceKeys: held})
	}
	return out
}
