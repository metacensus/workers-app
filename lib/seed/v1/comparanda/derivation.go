package comparanda

import v1 "github.com/metacensus/library-api/go/metacensus/v1"

// ruleParts are the parts of a formal record that name the rules behind a
// cell, in the order the engine's checker runs them: the rule that made or
// confirmed its values, then the one that reworded them. The record's routes
// also name rules only tried on a value, and are not read.
var ruleParts = []string{"derivations", "normalization_derivations"}

// constantRule is the engine's rule that fills a value from a scope constant.
const constantRule = "scope_constant"

// ruleOf is what a part of the formal record holds of the rule behind a row's
// field, or nil.
func ruleOf(trace map[string]any, part, rowKey, field string) map[string]any {
	return mapOf(mapOf(mapOf(trace[part])[rowKey])[field])
}

// derivationsOf are the rules behind a row's field, citing only evidence the
// result holds.
func (l *paperLosses) derivationsOf(trace map[string]any, rowKey, field string, evidence map[string]*v1.ResultEvidence) []*v1.ResultCell_Derivation {
	var out []*v1.ResultCell_Derivation
	for _, part := range ruleParts {
		d := ruleOf(trace, part, rowKey, field)
		if d == nil {
			continue
		}
		rule := str(d["rule_id"])
		if rule == "" {
			l.noRule++
			continue
		}
		if len(mapOf(d["same_row_premises"])) > 0 {
			l.ruleOnField++
		}
		out = append(out, &v1.ResultCell_Derivation{
			Rule: rule, Version: str(d["rule_version"]), EvidenceKeys: l.carried(strs(d["atom_ids"]), evidence, &l.ruleNoAtom),
		})
	}
	return out
}
