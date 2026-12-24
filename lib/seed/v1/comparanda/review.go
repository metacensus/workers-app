package comparanda

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path"
	"slices"
	"strings"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
)

// reviewItems gathers a run's review items: each premise once in the run,
// with every cell it supports, in its paper's set or, for one that spans
// papers, in the run-wide set.
type reviewItems struct {
	libraryVersion string
	terms          map[string]*v1.VocabularyCreateRequest // store field -> vocabulary
	byKey          map[string]*pending
	logged         map[string][]*v1.ReviewItem // paper ("" for the run) -> items
	warnings       []Warning
}

type pending struct {
	item   *v1.ReviewItem
	paper  string // "" for an item of the run-wide set
	covers map[[2]string]bool
}

// paperLocal kinds name a premise within one paper; any other spans papers.
var paperLocal = map[string]bool{"atom": true, "reading": true, "value": true, "conflict": true}

func newReviewItems(m manifest, terms map[string]*v1.VocabularyCreateRequest) *reviewItems {
	r := &reviewItems{terms: terms, byKey: map[string]*pending{}, logged: map[string][]*v1.ReviewItem{}}
	if m.Inputs.FormalRules != nil {
		r.libraryVersion = m.Inputs.FormalRules.Version
	}
	return r
}

// addPaper adds the items of one paper's formal sidecar: the review items of
// every viable route of its claims, and of its conflicts. An item is
// mandatory when the sidecar lists it or a conflict names it as its
// mandatory item. selected holds the keys the paper's certificate chose; one
// that matches no item of the paper's set is counted in a warning, and no key
// is matched across vocabulary versions.
// A claim that is no row of the paper and field its entity declares is
// skipped and counted.
func (r *reviewItems) addPaper(paper string, trace map[string]any, rows []*row, selected map[string]bool) {
	keys := r.engineKeys(trace, rows)
	weights := mapOf(trace["review_item_weights"])
	mandatory := map[string]bool{}
	for _, id := range strs(trace["mandatory_items"]) {
		mandatory[id] = true
	}
	readings, atoms := mapOf(trace["readings"]), mapOf(trace["atoms"])

	declared := map[string]map[string]bool{} // row key -> the fields its entity declares
	for _, rw := range rows {
		declared[rw.key] = map[string]bool{}
		for _, f := range rw.entity.Fields {
			declared[rw.key][f.Name] = true
		}
	}
	matched := map[string]bool{}  // selected keys an item of the set holds
	elsewhere := map[string]int{} // kind -> claims that are no cell
	nameless := map[string]int{}  // kind -> conflicts that name no item of their own

	get := func(legacy string) *pending {
		key, rebuilt := keys[legacy]
		if !rebuilt {
			kind, _, _ := strings.Cut(legacy, ":")
			key = []any{kind, legacy}
		}
		kind := str(key[0])
		owner := ""
		if paperLocal[kind] {
			owner = paper
		}
		id0 := canonical(key)
		id := id0
		if p, ok := r.byKey[id]; ok && p.paper != owner {
			// One paper-local id in two papers: the run-wide key names the paper.
			id = canonical(map[string]any{"paper": paper, "item": key})
		}
		p, ok := r.byKey[id]
		if !ok {
			p = &pending{paper: owner, covers: map[[2]string]bool{}, item: &v1.ReviewItem{Key: id, Kind: kind}}
			p.item.EvidenceKeys, p.item.Summary = r.describe(key, readings, atoms)
			if owner == "" {
				p.item.EvidenceKeys = nil
			}
			r.byKey[id] = p
			if !rebuilt {
				warn(&r.warnings, paper, "review items have no engine id this loader can rebuild, and are keyed by their legacy id", 1)
			}
		}
		if s, ok := weights[legacy].(json.Number); ok {
			if n, err := s.Int64(); err == nil && n >= 0 && n <= math.MaxUint32 {
				p.item.Seconds = uint32(n)
			}
		}
		p.item.Mandatory = p.item.Mandatory || mandatory[legacy]
		p.item.Selected = p.item.Selected || selected[id0]
		matched[id0] = true
		return p
	}

	routes := mapOf(trace["routes"])
	for _, rowKey := range sortedKeys(routes) {
		fields := mapOf(routes[rowKey])
		for _, field := range sortedKeys(fields) {
			choices, _ := fields[field].([]any)
			for _, c := range choices {
				route := mapOf(c)
				if viable, ok := route["viable"].(bool); ok && !viable {
					continue
				}
				if !declared[rowKey][field] {
					elsewhere["route"]++
					continue
				}
				for _, legacy := range strs(route["review_item_ids"]) {
					get(legacy).covers[[2]string{rowKey, field}] = true
				}
			}
		}
	}
	conflicts, _ := trace["conflicts"].([]any)
	for _, c := range conflicts {
		conflict := mapOf(c)
		conflictKind := cmp.Or(str(conflict["kind"]), "unknown")
		var cells [][2]string // its claim, and every other it bears on
		claims, _ := conflict["witness_claim_ids"].([]any)
		if claim := conflict["claim_id"]; claim != nil || len(claims) == 0 {
			claims = append([]any{claim}, claims...)
		}
		claimed := map[string]bool{}
		for _, claim := range claims {
			id := canonical(claim)
			if claimed[id] {
				continue
			}
			claimed[id] = true
			if cell := strs(claim); len(cell) == 2 && declared[cell[0]][cell[1]] {
				cells = append(cells, [2]string{cell[0], cell[1]})
			} else {
				elsewhere[conflictKind]++
			}
		}
		if len(cells) == 0 {
			continue
		}
		ids := strs(conflict["review_item_ids"])
		m := str(conflict["mandatory_review_item_id"])
		own := ""
		if m != "" {
			ids = append(ids, m)
		} else if own = str(conflict["conflict_id"]); own == "" {
			nameless[conflictKind]++
		} else if !slices.Contains(ids, own) {
			ids = append(ids, own)
		}
		for _, legacy := range ids {
			p := get(legacy)
			// A conflict that names the item as mandatory settles its tier.
			if p.item.Kind == "conflict" && (legacy == m || legacy == own && p.item.Tier == "") {
				p.item.Tier = cmp.Or(str(conflict["tier"]), p.item.Tier)
			}
			if legacy == own && p.item.Kind == "conflict" {
				p.item.EvidenceKeys = mergeKeys(p.item.EvidenceKeys, premiseAtoms(conflict))
				if p.item.Summary == legacy+" conflict" {
					p.item.Summary = str(conflict["kind"]) + " conflict"
				}
			}
			p.item.Mandatory = p.item.Mandatory || (m != "" && legacy == m)
			for _, c := range cells {
				p.covers[c] = true
			}
		}
	}
	unmatched := 0
	for key := range selected {
		if !matched[key] {
			unmatched++
		}
	}
	warn(&r.warnings, paper, "the certificate selects items the review set does not hold, and they are not loaded", unmatched)
	r.warnKinds(paper, "claims about no cell of its result are not loaded: ", elsewhere)
	r.warnKinds(paper, "conflicts have neither an id nor a mandatory item, and load no item of their own: ", nameless)
}

// warnKinds warns of what with each kind's count, and their sum.
func (r *reviewItems) warnKinds(paper, what string, counts map[string]int) {
	n := 0
	var kinds []string
	for _, kind := range sortedKeys(counts) {
		n += counts[kind]
		kinds = append(kinds, fmt.Sprintf("%s %d", kind, counts[kind]))
	}
	warn(&r.warnings, paper, what+strings.Join(kinds, ", "), n)
}

// addLogged adds an item of logs/review.jsonl to paper's set, or to the
// run-wide set for "".
func (r *reviewItems) addLogged(paper string, item *v1.ReviewItem) {
	r.logged[paper] = append(r.logged[paper], item)
}

// engineKeys maps each legacy review-item id of a paper's sidecar to the
// engine's id: the sidecar's own map where it has one, else rebuilt as the
// engine builds it.
func (r *reviewItems) engineKeys(trace map[string]any, rows []*row) map[string][]any {
	keys := map[string][]any{}
	for ref := range mapOf(trace["atoms"]) {
		keys["atom:"+ref] = []any{"atom", ref}
	}
	for ref := range mapOf(trace["readings"]) {
		keys["reading:"+ref] = []any{"reading", ref}
	}
	for _, rw := range rows {
		for _, f := range rw.entity.Fields {
			raw, ok := rw.values[f.Name]
			if !ok {
				continue
			}
			n := 1
			if list, ok := raw.([]any); f.Type == "list" && ok {
				n = len(list)
			}
			for offset := range n {
				keys[stableID("value", rw.key, f.Name, offset)] = []any{"value", rw.key, f.Name, offset}
			}
		}
	}
	for _, fields := range mapOf(trace["routes"]) {
		for _, choices := range mapOf(fields) {
			list, _ := choices.([]any)
			for _, c := range list {
				route := mapOf(c)
				id, version := str(route["rule_id"]), str(route["rule_version"])
				if id != "" && r.libraryVersion != "" {
					keys[stableID("rule", r.libraryVersion, id, version)] = []any{"rule", r.libraryVersion, id, version}
				}
				for _, legacy := range strs(route["review_item_ids"]) {
					if rest, ok := strings.CutPrefix(legacy, "vocab_entry:"); ok {
						field, entry, _ := strings.Cut(rest, ":")
						if at := strings.LastIndex(entry, "@"); at >= 0 {
							keys[legacy] = []any{"vocabEntry", field, entry[:at], entry[at+1:]}
						}
					}
				}
			}
		}
	}
	conflicts, _ := trace["conflicts"].([]any)
	for _, c := range conflicts {
		conflict := mapOf(c)
		if m := str(conflict["mandatory_review_item_id"]); m != "" {
			keys[m] = []any{"conflict", conflict["kind"], conflict["route_ids"]}
			continue
		}
		id := str(conflict["conflict_id"])
		for _, parts := range conflictParts(conflict, mapOf(trace["readings"])) {
			if stableID("conflict", conflict["kind"], parts) == id {
				keys[id] = []any{"conflict", conflict["kind"], parts}
			}
		}
	}
	for legacy, key := range mapOf(trace["review_item_keys"]) {
		if k, ok := key.([]any); ok && len(k) > 0 {
			keys[legacy] = k
		}
	}
	return keys
}

// conflictParts are what the engine may have identified a conflict by beside
// its kind: its routes, its claim with one atom, or the readings it is
// between after their kind. The one that hashes to its id is the engine's.
func conflictParts(conflict, readings map[string]any) [][]any {
	routes, _ := conflict["route_ids"].([]any)
	parts := [][]any{append([]any{}, routes...)}
	claim, _ := conflict["claim_id"].([]any)
	for _, atom := range premiseAtoms(conflict) {
		parts = append(parts, append(slices.Clone(claim), atom))
	}
	if between, _ := conflict["guard_reading_ids"].([]any); len(between) > 0 {
		kind := mapOf(readings[str(between[0])])["kind"]
		parts = append(parts, append([]any{kind}, between...))
	}
	return parts
}

// premiseAtoms are the atoms a conflict's premises name.
func premiseAtoms(conflict map[string]any) []string {
	return strs(mapOf(conflict["conflicting_premises"])["atom_ids"])
}

func mergeKeys(a, b []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(slices.Concat(a, b))))
}

// describe is an item's evidence keys and its summary for a person.
func (r *reviewItems) describe(key []any, readings, atoms map[string]any) ([]string, string) {
	parts := key[1:]
	at := func(i int) string {
		if i < len(parts) {
			return text(parts[i])
		}
		return ""
	}
	switch str(key[0]) {
	case "atom":
		ref := at(0)
		a := mapOf(atoms[ref])
		quoted := compact(str(a["text"]))
		if kind := str(a["kind"]); kind != "quote" {
			where := strings.Join(nonEmpty(kind+" "+text(a[kind]), str(a["at"])), ", ")
			return []string{ref}, where + ": " + quoted
		}
		return []string{ref}, "the passage " + quoted
	case "reading":
		ref := at(0)
		reading := mapOf(readings[ref])
		return strs(reading["atoms"]), ref + " = " + pyJSON(reading["value"])
	case "rule":
		return nil, fmt.Sprintf("rule %s %s of %s", at(1), at(2), at(0))
	case "vocabEntry":
		field, id, version := at(0), at(1), at(2)
		printed := id
		if v := r.terms[field]; v != nil {
			for _, e := range v.GetEntries() {
				if e.GetId() == id {
					printed = firstOf(firstOfList(e.GetAliases()), e.GetLabel())
				}
			}
		}
		return nil, fmt.Sprintf("%s is %s %s at %s", compact(printed), field, id, version)
	case "value":
		return nil, at(1) + " as extracted"
	case "conflict":
		return nil, at(0) + " conflict"
	}
	return nil, compact(key)
}

// itemsOf is paper's set, or the run-wide set for "": its formal items
// ordered by key, as the engine orders its selection, then its logged ones.
func (r *reviewItems) itemsOf(paper string) []*v1.ReviewItem {
	out := []*v1.ReviewItem{}
	for _, id := range sortedKeys(r.byKey) {
		p := r.byKey[id]
		if p.paper != paper {
			continue
		}
		claims := make([][2]string, 0, len(p.covers))
		for c := range p.covers {
			claims = append(claims, c)
		}
		slices.SortFunc(claims, func(a, b [2]string) int {
			return strings.Compare(a[0]+"\x00"+a[1], b[0]+"\x00"+b[1])
		})
		p.item.Covers = nil
		for _, c := range claims {
			p.item.Covers = append(p.item.Covers, &v1.ReviewItem_Claim{RowKey: c[0], Field: c[1]})
		}
		out = append(out, p.item)
	}
	return append(out, r.logged[paper]...)
}

// certificateSelection is the set of item keys a paper's certificate chose
// for the smallest set of judgments, as canonical JSON, and whether the run
// holds a certificate with one for the paper; where it does not the set is
// empty.
func certificateSelection(fsys fs.FS, dir, pdir, paper string, trace map[string]any) (map[string]bool, bool, error) {
	selected := map[string]bool{}
	certified := trace["selection"] != nil
	add := func(selection any) {
		items, _ := mapOf(selection)["selected_items"].([]any)
		for _, item := range items {
			selected[canonical(item)] = true
		}
	}
	add(trace["selection"])
	for _, path := range []string{path.Join(pdir, "cert.json"), path.Join(dir, "extractions", paper, "cert.json")} {
		var cert map[string]any
		err := readJSON(fsys, path, &cert)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		certified = certified || cert["selection"] != nil
		add(cert["selection"])
	}
	return selected, certified, nil
}

// loggedItem is a line of logs/review.jsonl and the paper it names.
type loggedItem struct {
	paper string
	item  *v1.ReviewItem
}

// actionable are the kinds of log line that leave something for a person to
// settle; every other records what the run did.
var actionable = map[string]bool{
	"low_confidence": true, "oversize_request": true, "schema_change_held": true, "apply_conflict": true,
	"relabel_flag": true, requestFailed: true,
}

// requestFailed is logged for every request left unsettled, beside the line
// of a kind in failureCauses that says why, where there is one.
const requestFailed = "curator_failed"

var failureCauses = map[string]bool{"oversize_request": true, "apply_conflict": true}

// reviewLog is what the run logged for a person, in the order it wrote them,
// and its lines that are not loaded.
type reviewLog struct {
	items   []loggedItem
	others  map[string]int // by kind
	outside int            // of another branch, or an earlier attempt
}

// readReviewLog reads dir's review.jsonl as the engine does for its own
// summary: the lines of no branch, and those the final branch's last attempt
// wrote.
func readReviewLog(fsys fs.FS, dir string) (reviewLog, error) {
	out := reviewLog{others: map[string]int{}}
	lines, err := readJSONL(fsys, path.Join(dir, "review.jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	events, err := readJSONL(fsys, path.Join(dir, "events.jsonl"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return out, err
	}
	attempt := canonical(nil)
	for _, e := range events {
		if e["branch"] == curatorBranch && e["step"] == "branch" && e["phase"] == "start" {
			attempt = canonical(e["resume"])
		}
	}
	lines = slices.DeleteFunc(lines, func(rec map[string]any) bool {
		branch := str(rec["branch"])
		gone := branch != "" && (branch != curatorBranch || canonical(rec["resume"]) != attempt)
		if gone {
			out.outside++
		}
		return gone
	})
	request := func(rec map[string]any) [2]string { return [2]string{str(rec["branch"]), str(rec["request_id"])} }
	explained := map[[2]string]bool{} // requests whose failure another line explains
	for _, rec := range lines {
		// An oversize_request that names a step is that step's, not the curator's.
		ofStep := rec["kind"] == "oversize_request" && rec["step"] != nil
		if failureCauses[str(rec["kind"])] && !ofStep && str(rec["request_id"]) != "" {
			explained[request(rec)] = true
		}
	}
	seen := map[string]bool{}
	for _, rec := range lines {
		kind := str(rec["kind"])
		if !actionable[kind] || kind == requestFailed && explained[request(rec)] {
			out.others[kind]++
			continue
		}
		delete(rec, "ts")
		delete(rec, "resume")
		key := canonical(rec)
		if seen[key] {
			continue
		}
		seen[key] = true
		item := &v1.ReviewItem{Key: key, Kind: kind, Summary: truncate(canonical(maps(rec, "kind")), 1000)}
		out.items = append(out.items, loggedItem{paper: str(rec["paper"]), item: item})
	}
	return out, nil
}

// pyJSON is v as the engine's Python prints it: ", " and ": " between parts.
func pyJSON(v any) string {
	switch x := v.(type) {
	case map[string]any:
		parts := make([]string, 0, len(x))
		for _, k := range sortedKeys(x) {
			parts = append(parts, compact(k)+": "+pyJSON(x[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case []any:
		parts := make([]string, 0, len(x))
		for _, item := range x {
			parts = append(parts, pyJSON(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return compact(v)
}

func firstOfList(s []string) string {
	if len(s) > 0 {
		return s[0]
	}
	return ""
}
