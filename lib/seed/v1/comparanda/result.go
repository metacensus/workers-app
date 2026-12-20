package comparanda

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
)

// row is one entity row as the result holds it, kept for the review set.
type row struct {
	entity entityDef
	key    string
	values map[string]any
}

// paperLosses is what one paper's folder holds that its result and review
// items cannot carry, counted.
type paperLosses struct {
	atoms            map[string]bool // atoms of a kind the contract has no evidence for
	noAtom           int
	noPassage        int
	noTable          int
	noRule           int
	ruleNoAtom       int
	ruleNoField      int
	migrationNoFrame int
	columns          map[string]int // values in each column no entity declares
}

// warnings adds the losses to ws as the paper's.
func (l *paperLosses) warnings(ws *[]Warning, paper string) {
	warn(ws, paper, "atoms are of a kind the contract has no evidence for, and are not carried", len(l.atoms))
	warn(ws, paper, "cells cite an atom the formal record does not hold, and carry no evidence for it", l.noAtom)
	warn(ws, paper, "rules behind a value have no id, and are not carried", l.noRule)
	warn(ws, paper, "rules behind a value cite an atom the formal record does not hold, and carry no evidence for it", l.ruleNoAtom)
	warn(ws, paper, "columns a rule read are not fields of the row's entity, and are not carried", l.ruleNoField)
	warn(ws, paper, "cells were set by a change to the run's columns whose version the run has no frame of, and carry no migration", l.migrationNoFrame)
	warn(ws, paper, "cells have a source that names no passage, such as a value a rule set; the value loads without evidence", l.noPassage)
	warn(ws, paper, "declared entities have no table file, so no rows of theirs load", l.noTable)
	var names []string
	n := 0
	for _, c := range sortedKeys(l.columns) {
		names, n = append(names, c), n+l.columns[c]
	}
	if len(names) > 10 {
		names = append(names[:10], fmt.Sprintf("and %d more", len(names)-10))
	}
	warn(ws, paper, "values are in columns no entity declares, and are not loaded: "+strings.Join(names, ", "), n)
}

// readResult reads one paper's entity tables and its formal sidecar into
// its Result.
func readResult(fsys fs.FS, pdir, paper, paperID string, l *loaded, frames []*v1.RunFrame, trace map[string]any) (*v1.ResultCreateRequest, []*row, *paperLosses, error) {
	res := &v1.ResultCreateRequest{PaperId: paperID, SchemaVersion: l.file.Version}
	lost := &paperLosses{atoms: map[string]bool{}, columns: map[string]int{}}
	evidence := map[string]*v1.ResultEvidence{}
	for ref, raw := range mapOf(trace["atoms"]) {
		a := mapOf(raw)
		if ap := str(a["paper"]); ap != "" && ap != paper {
			continue
		}
		if ev := evidenceOf(ref, a); ev != nil {
			evidence[ref] = ev
		} else {
			lost.atoms[ref] = true
		}
	}
	constants := mapOf(trace["scope_constants"])
	scoped := mapOf(trace["scope_constant_bindings"])
	readings := mapOf(trace["readings"])

	var rows []*row
	noFile := map[string]bool{}
	for _, e := range l.file.Entities {
		lines, err := readJSONL(fsys, path.Join(pdir, e.table()+".jsonl"))
		if errors.Is(err, fs.ErrNotExist) {
			lost.noTable++
			noFile[e.Name] = true
			continue
		}
		if err != nil {
			return nil, nil, nil, err
		}
		if len(lines) > 0 && noFile[e.Parent] {
			return nil, nil, nil, fmt.Errorf("%s holds rows of %q and no table file of its parent %q", pdir, e.Name, e.Parent)
		}
		for _, values := range lines {
			for _, c := range e.undeclared(values) {
				lost.columns[e.Name+"."+c]++
			}
			r := &row{entity: e, key: str(values[e.idColumn()]), values: values}
			out := &v1.ResultRow{Entity: e.Name, Key: r.key}
			if e.Parent != "" {
				out.ParentKey = str(values[e.Parent+"_id"])
			}
			src := mapOf(values["src"])
			for _, f := range e.Fields {
				raw, ok := values[f.Name]
				if !ok {
					continue
				}
				source := mapOf(src[f.Name])
				cell := &v1.ResultCell{Field: f.Name}
				items, printed := []any{raw}, []any{source["printed"]}
				// A list field holding anything but a list, {"missing": reason}
				// for one, is one value.
				if list, ok := raw.([]any); f.Type == "list" && ok {
					items = list
					printed, _ = source["printed"].([]any)
				}
				for i, item := range items {
					var pt any
					if i < len(printed) {
						pt = printed[i]
					}
					if pt == nil && f.PrintedField != "" && f.Type != "list" {
						pt = values[f.PrintedField]
					}
					if item == nil || item == "" {
						continue // no value; the server refuses an empty one
					}
					cell.Values = append(cell.Values, valueOf(item, l.vocabularyOf(f), str(pt)))
				}
				var cited []string
				switch {
				case str(source["kind"]) == "migration":
					// The change set the value and the run records no passage for it.
					if v := str(source["version"]); slices.ContainsFunc(frames, func(fr *v1.RunFrame) bool { return fr.GetVersion() == v }) {
						cell.Migration = &v1.ResultCell_Migration{Version: v}
					} else {
						lost.migrationNoFrame++
					}
				case source != nil && !f.derived():
					key, ev := citationOf(source)
					if ev != nil && evidence[key] == nil {
						evidence[key] = ev
					}
					if cited = nonEmpty(key); cited == nil {
						lost.noPassage++
					}
				case source == nil && ruleOf(trace, ruleParts[0], r.key, f.Name)["rule_id"] != constantRule:
					// A value that rule filled cites through it.
					if bound := str(mapOf(scoped[r.key])[f.Name]); bound != "" {
						if cited = scopeAtoms(mapOf(constants[bound]), readings); len(cited) == 0 {
							lost.noAtom++
						}
					}
				}
				cell.EvidenceKeys = lost.carried(cited, evidence, &lost.noAtom)
				out.Cells = append(out.Cells, cell)
			}
			rows = append(rows, r)
			res.Rows = append(res.Rows, out)
		}
	}
	if lost.noTable == len(l.file.Entities) {
		return nil, nil, nil, fmt.Errorf("%s holds no table file of any entity the schema declares", pdir)
	}
	for _, key := range sortedKeys(evidence) {
		res.Evidence = append(res.Evidence, evidence[key])
	}
	for i, r := range rows {
		for _, cell := range res.Rows[i].GetCells() {
			cell.Derivations = lost.derivationsOf(trace, r, cell.GetField(), evidence)
		}
	}
	return res, rows, lost, nil
}

// scopeAtoms are the atoms a scope constant rests on: its own, or those of
// the reading it names.
func scopeAtoms(constant, readings map[string]any) []string {
	if reading, ok := constant["reading"]; ok {
		return strs(mapOf(readings[str(reading)])["atoms"])
	}
	return nonEmpty(str(constant["atom"]))
}

// carried are the keys of cited the result holds evidence for. Citing any it
// does not, other than an atom already counted as of a kind the contract
// lacks, adds one to lost.
func (l *paperLosses) carried(cited []string, evidence map[string]*v1.ResultEvidence, lost *int) []string {
	var held []string
	missing := false
	for _, k := range cited {
		switch {
		case evidence[k] != nil:
			held = append(held, k)
		case !l.atoms[k]:
			missing = true
		}
	}
	if missing {
		*lost++
	}
	return held
}

// citationOf is the evidence key a row's source names, and the evidence
// itself when the source carries it inline rather than naming an atom.
func citationOf(source map[string]any) (string, *v1.ResultEvidence) {
	kind := str(source["kind"])
	if kind == "atom" {
		return str(source["atom_id"]), nil
	}
	if kind != "quote" && kind != "table" && kind != "figure" {
		return "", nil
	}
	content := str(source["text"])
	if kind != "quote" {
		content = text(source[kind])
	}
	// The engine's own key for an inline source: stable_id("observation", (kind, content, at)).
	key := stableID("observation", []any{kind, content, source["at"]})
	return key, evidenceOf(key, source)
}

func evidenceOf(key string, a map[string]any) *v1.ResultEvidence {
	ev := &v1.ResultEvidence{Key: key, At: str(a["at"]), Text: str(a["text"])}
	switch str(a["kind"]) {
	case "quote":
		ev.Kind = v1.ResultEvidence_Quote
	case "table":
		ev.Kind, ev.Ref = v1.ResultEvidence_Table, text(a["table"])
	case "figure":
		ev.Kind, ev.Ref = v1.ResultEvidence_Figure, text(a["figure"])
	default:
		return nil
	}
	return ev
}

// valueOf is one value as the contract holds it; vocabulary is the field's,
// printed the label as the paper printed it.
func valueOf(raw any, vocabulary, printed string) *v1.Value {
	switch v := raw.(type) {
	case map[string]any:
		if reason, ok := v["missing"]; ok && len(v) == 1 {
			return &v1.Value{Kind: v1.Value_Missing, Missing: str(reason)}
		}
		if req, ok := v["request"].(map[string]any); ok {
			return &v1.Value{Kind: v1.Value_Term, Term: &v1.ValueTerm{Vocabulary: vocabulary, Printed: str(req["printed_text"])}}
		}
		if _, ok := v["as_printed"]; ok {
			q := &v1.ValueQuantity{AsPrinted: str(v["as_printed"]), Scale: str(v["scale"]), Value: decimal(v["value"])}
			if b, ok := v["lower"].(map[string]any); ok {
				q.Lower = &v1.ValueBound{AsPrinted: str(b["as_printed"]), Value: decimal(b["value"])}
			}
			if b, ok := v["upper"].(map[string]any); ok {
				q.Upper = &v1.ValueBound{AsPrinted: str(b["as_printed"]), Value: decimal(b["value"])}
			}
			return &v1.Value{Kind: v1.Value_Quantity, Quantity: q}
		}
	case string:
		if vocabulary != "" {
			return &v1.Value{Kind: v1.Value_Term, Term: &v1.ValueTerm{Vocabulary: vocabulary, Id: v, Printed: printed}}
		}
		return &v1.Value{Kind: v1.Value_Text, Text: v}
	case json.Number:
		return &v1.Value{Kind: v1.Value_Number, Number: v.String()}
	case bool:
		return &v1.Value{Kind: v1.Value_Flag, Flag: v}
	}
	// A shape the contract has no kind for is kept as its JSON text.
	return &v1.Value{Kind: v1.Value_Text, Text: text(raw)}
}

// decimal is a number as its decimal lexeme; the IR's wire form
// {"$decimal": "33.3"} included.
func decimal(raw any) string {
	switch v := raw.(type) {
	case json.Number:
		return v.String()
	case map[string]any:
		return str(v["$decimal"])
	case string:
		return v
	}
	return ""
}
