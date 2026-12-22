package links

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"io"
	"maps"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const minMatchPeople = 5

// ALL is measured on a sample. ISU lists only the author's flows, usually one or two of dozens, so their union says
// nothing about the rest of the subject. The sample is the students whose uploaded schedule has the subject and who
// are outside the author's flows: most users come from a few flows, and with them a sheet of the author's own flow
// would look like one of everybody. Fewer than minMatchPeople of them give no estimate.
type sheetAudience struct {
	flowID  *int64
	depth   int
	members map[int]bool
}

type sheetRosters struct {
	flows    []sheetAudience
	own      sheetIndex // members of the verified flows
	students sheetIndex // own and the students of other flows; empty without a verified flow
}

// sheetIndex finds a person of one group by any supported spelling of the name.
type sheetIndex struct {
	known  map[int]string // normalized name, or "" when there is only the number
	byName map[string]int // all supported spellings; zero for an ambiguous spelling
}

func newSheetIndex() sheetIndex {
	return sheetIndex{known: make(map[int]string), byName: make(map[string]int)}
}

func makeSheetRosters(flows []matchFlow, students []ports.FlowMember) sheetRosters {
	r := sheetRosters{own: newSheetIndex(), students: newSheetIndex()}
	full := make(map[int]ports.FlowMember)
	for _, f := range flows {
		a := sheetAudience{flowID: &f.ID, depth: f.Depth}
		if f.Members != nil {
			a.members = make(map[int]bool)
			for _, m := range f.Members {
				a.members[m.ISU] = true
			}
		}
		r.flows = append(r.flows, a)
		if len(a.members) < minMatchPeople {
			continue
		}
		for _, m := range f.Members {
			if r.own.known[m.ISU] == "" {
				r.own.add(m)
				full[m.ISU] = m
			}
		}
	}
	// Only an author ISU confirmed in a flow of the subject learns anything about its students.
	if len(r.own.known) == 0 {
		return r
	}
	// The author's flows are in the index only to tell their people from the others: a spelling that fits both is
	// nobody of the sample.
	for _, m := range full {
		r.students.add(m)
	}
	for _, m := range students {
		if !r.own.has(m.ISU) {
			r.students.add(m)
		}
	}
	return r
}

// Resolve initials against the whole group at once. Index the spellings once, so a sheet
// with many repeated surnames cannot cause a full roster scan per cell.
func (x sheetIndex) add(m ports.FlowMember) {
	name, _ := sheetName(m.Name)
	x.known[m.ISU] = name
	if name == "" {
		return
	}
	register := func(alias string) {
		if id, ok := x.byName[alias]; ok && id != m.ISU {
			x.byName[alias] = 0
		} else {
			x.byName[alias] = m.ISU
		}
	}
	short := m.NameKey
	if short == "" {
		short = ports.FlowNameKey(name)
	}
	parts := strings.Fields(name)
	for _, prefix := range []string{short, parts[0] + " " + parts[1]} {
		register(prefix)
		if len(parts) == 3 {
			initial, _ := utf8.DecodeRuneInString(parts[2])
			register(prefix + " " + string(initial))
			register(prefix + " " + parts[2])
		}
	}
}

// sheetPeople collects distinct people, not rows. Only the identity columns of each tab
// contribute to these sets; no cell contents leave the matcher.
type sheetPeople struct {
	numbers map[int]bool
	names   map[string]bool
}

type sheetColumn struct {
	sheetPeople
	idHeader, nameHeader bool
	nameParts            int
	titledNames          int
	initialsOrPatronymic int
}

func (c *sheetColumn) add(row []string, i int) {
	cell := strings.TrimSpace(row[i])
	if cell == "" || len(cell) > 256 {
		return
	}
	if len(cell) == 6 && cell[0] != '0' && digits.MatchString(cell) {
		id, _ := strconv.Atoi(cell)
		if c.numbers == nil {
			c.numbers = make(map[int]bool)
		}
		c.numbers[id] = true
		return
	}
	// ISU exports also use personnel numbers. Recognize the heading even on a tab
	// with no students from the viewer's flows, or the workbook will look too narrow.
	switch strings.Join(strings.Fields(strings.ToLower(cell)), " ") {
	case "ису", "№ ису", "номер ису", "ису №", "isu", "isu id", "isu number", "student id",
		"табельный номер", "таб. номер", "таб.номер", "таб номер", "№ таб.", "таб. №", "№ таб", "таб №":
		c.idHeader = true
		return
	case "фио", "ф.и.о.", "ф. и. о.", "фио студента", "фамилия имя отчество", "фамилия имя", "студент", "full name", "name":
		c.nameHeader = true
		return
	case "фамилия", "surname", "last name":
		c.nameHeader = true
		if i+1 < len(row) {
			switch strings.ToLower(strings.TrimSpace(row[i+1])) {
			case "имя", "first name":
				c.nameParts = 2
				if i+2 < len(row) && strings.EqualFold(strings.TrimSpace(row[i+2]), "отчество") {
					c.nameParts++
				}
			}
		}
		return
	}
	if c.nameParts > 1 {
		cell = strings.Join(row[i:min(len(row), i+c.nameParts)], " ")
	}
	if name, titled := sheetName(cell); name != "" {
		if c.names == nil {
			c.names = make(map[string]bool)
		}
		if titled && !c.names[name] {
			c.titledNames++
			parts := strings.Fields(name)
			if utf8.RuneCountInString(parts[1]) == 1 || len(parts) == 3 && patronymic(parts[2]) {
				c.initialsOrPatronymic++
			}
		}
		c.names[name] = true
	}
}

// A surname and a first name or initial, optionally followed by a patronymic or initial.
// Keep initials distinct from full names until after the rosters have disambiguated them.
func sheetName(value string) (normalized string, titled bool) {
	if len(value) > 256 {
		return "", false
	}
	parts := strings.Fields(strings.ReplaceAll(value, ".", " "))
	if len(parts) < 2 || len(parts) > 3 || utf8.RuneCountInString(parts[0]) < 2 {
		return "", false
	}
	titled = true
	for _, word := range parts {
		first, _ := utf8.DecodeRuneInString(word)
		if !unicode.IsLetter(first) {
			return "", false
		}
		titled = titled && unicode.IsUpper(first)
		for _, r := range word {
			if !unicode.IsLetter(r) && r != '-' && r != '\'' {
				return "", false
			}
		}
	}
	return strings.ReplaceAll(strings.ToLower(strings.Join(parts, " ")), "ё", "е"), titled
}

// A hint only for unlabelled, unrelated lists. Capitalization alone cannot tell five names
// from five course titles. This heuristic never restricts a labelled or corroborated column.
func patronymic(word string) bool {
	return strings.HasSuffix(word, "вич") || strings.HasSuffix(word, "вна") ||
		strings.HasSuffix(word, "ична") || word == "оглы" || word == "кызы"
}

// A header or two known people in one column identify a roster. Also recognize an unlabelled
// group of five capitalized names with initials or patronymics on at least two rows.
func (p *sheetPeople) addTab(ctx context.Context, data []byte, rosters sheetRosters, remaining *int) string {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "NOT_TABLE"
	}
	// Bound allocations for a pathological record, independently of tab order.
	// A quoted comma is not a cell. Charge only parsed fields to the shared budget.
	if bytes.Count(data, []byte(",")) > sheetMaxCells {
		return "TOO_LARGE"
	}
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = true
	var cols []sheetColumn
	for {
		if ctx.Err() != nil {
			return "TIMEOUT"
		}
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "NOT_TABLE"
		}
		*remaining -= len(row)
		if *remaining < 0 || len(row) > 4096 {
			return "TOO_LARGE"
		}
		for len(cols) < len(row) {
			cols = append(cols, sheetColumn{})
		}
		for i := range row {
			cols[i].add(row, i)
		}
	}

	for _, c := range cols {
		hits := 0
		for id := range c.numbers {
			if rosters.own.has(id) || rosters.students.has(id) {
				hits++
			}
		}
		if c.idHeader || hits >= 2 {
			maps.Copy(p.numbers, c.numbers)
		}
	}
	if len(p.numbers) == 0 {
		for _, c := range cols {
			looksLikeRoster := c.titledNames >= minMatchPeople && c.initialsOrPatronymic >= 2
			if c.nameHeader || looksLikeRoster || rosters.own.hasNames(c.names) ||
				rosters.students.hasNames(c.names) {
				maps.Copy(p.names, c.names)
			}
		}
	}
	return ""
}

func (x sheetIndex) has(id int) bool {
	_, found := x.known[id]
	return found
}

// hasNames reports two different people of the group among names.
func (x sheetIndex) hasNames(names map[string]bool) bool {
	first := 0
	for name := range names {
		if id := x.resolve(name); id != 0 {
			if first != 0 && first != id {
				return true
			}
			first = id
		}
	}
	return false
}

// A conflicting patronymic is not a match. If ISU omitted it, compare the rest only
// when that shorter spelling itself singles out one known student.
func (x sheetIndex) resolve(name string) int {
	if id, found := x.byName[name]; found {
		return id
	}
	if strings.Count(name, " ") == 2 {
		id := x.byName[name[:strings.LastIndexByte(name, ' ')]]
		if strings.Count(x.known[id], " ") == 1 {
			return id
		}
	}
	return 0
}

func unknownMatch(flows []matchFlow, reason string) []wire.LinkMatchOption {
	return makeSheetRosters(flows, nil).options(sheetPeople{}, reason)
}

// in is who of the group the sheet lists. A workbook with an ISU column uses numbers alone, even if a different tab
// has a name list. Repeated occurrences of the same student, including abbreviations, count once. unresolved are
// names of nobody in the group.
func (p sheetPeople) in(x sheetIndex) (ids map[int]bool, unresolved int) {
	if len(p.numbers) > 0 {
		return p.numbers, 0
	}
	ids = make(map[int]bool)
	for name := range p.names {
		if id := x.resolve(name); id != 0 {
			ids[id] = true
		} else {
			unresolved++
		}
	}
	return ids, unresolved
}

// The first option is ALL, then the flows in their order.
func (r sheetRosters) options(people sheetPeople, reason string) []wire.LinkMatchOption {
	byName := len(people.numbers) == 0
	ids, unresolved := people.in(r.own)
	total := len(ids) + unresolved
	switch {
	case reason != "":
	case total == 0:
		reason = "NO_PEOPLE"
	case total < minMatchPeople:
		reason = "TOO_FEW_PEOPLE"
	}
	out := make([]wire.LinkMatchOption, 0, len(r.flows)+1)
	out = append(out, r.everyone(people, total, reason))
	for _, a := range r.flows {
		matched := 0
		missingName := false
		for id := range a.members {
			if ids[id] {
				matched++
			}
			if byName && r.own.known[id] == "" {
				missingName = true
			}
		}
		option := wire.LinkMatchOption{FlowID: a.flowID, Level: "UNKNOWN"}
		size := len(a.members)
		if size >= minMatchPeople {
			option.AudienceSize = &size
		}
		switch {
		case a.members == nil && len(r.own.known) == 0 && reason != "":
			// A quota or upstream failure before any roster read still has a useful reason.
			option.Reason = &reason
		case a.members == nil:
			option.Reason = new("NO_AUDIENCE")
		case size < minMatchPeople:
			option.Reason = new("TOO_FEW_PEOPLE")
		case reason != "":
			option.Reason = &reason
		case missingName:
			option.Reason = new("NO_NAMES")
		default:
			option.Level = sheetLevel(matched, total, size)
			option.Matched, option.SheetPeople = &matched, &total
		}
		out = append(out, option)
	}
	best := -1
	for i, option := range out {
		if option.Level != "STRONG" && option.Level != "PARTIAL" {
			continue
		}
		if best < 0 || r.better(out, i, best) {
			best = i
		}
	}
	if best >= 0 {
		out[best].Suggested = true
		// ALL is not another flow even when it happens to contain the same students.
		for i := 1; i < len(out); i++ {
			if best > 0 && i != best && maps.Equal(r.flows[best-1].members, r.flows[i-1].members) {
				out[best].Tie = true
				break
			}
		}
	}
	return out
}

// everyone is the ALL option: the share of the students of other flows found in the sheet. The size of the sample is not the size of
// the subject, so without an estimate it is not given. The share of the sheet in the sample means nothing and has
// no part in the level.
func (r sheetRosters) everyone(people sheetPeople, total int, reason string) wire.LinkMatchOption {
	option := wire.LinkMatchOption{Level: "UNKNOWN"}
	if reason != "" {
		option.Reason = &reason
		return option
	}
	byName := len(people.numbers) == 0
	ids, _ := people.in(r.students)
	size, matched := 0, 0
	for id, name := range r.students.known {
		if r.own.has(id) || byName && name == "" {
			continue
		}
		size++
		if ids[id] {
			matched++
		}
	}
	if size < minMatchPeople {
		option.Reason = new("NO_AUDIENCE")
		return option
	}
	option.AudienceSize, option.Matched, option.SheetPeople = &size, &matched, &total
	switch {
	case 2*matched >= size:
		option.Level = "STRONG"
	case 5*matched >= size:
		option.Level = "PARTIAL"
	default:
		option.Level = "NONE"
	}
	return option
}

func sheetLevel(matched, sheet, audience int) string {
	inFlow := 5*matched >= 4*sheet
	inSheet := 2*matched >= audience
	switch {
	case inFlow && inSheet:
		return "STRONG"
	case inFlow || inSheet:
		return "PARTIAL"
	default:
		return "NONE"
	}
}

// Prefer the narrower scope over ALL at the same level. Within a level, maximize the two
// shares in order, then prefer the shallower flow and make the result independent of input order.
func (r sheetRosters) better(options []wire.LinkMatchOption, i, j int) bool {
	a, b := options[i], options[j]
	if a.Level != b.Level {
		return a.Level == "STRONG"
	}
	if a.FlowID == nil || b.FlowID == nil {
		return a.FlowID != nil
	}
	return cmp.Or(
		cmp.Compare(*b.Matched, *a.Matched),
		cmp.Compare(*a.AudienceSize, *b.AudienceSize),
		cmp.Compare(r.flows[i-1].depth, r.flows[j-1].depth),
		cmp.Compare(*a.FlowID, *b.FlowID),
	) < 0
}
