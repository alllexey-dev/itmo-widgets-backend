package sheets

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
)

const (
	maxConnectionBytes    = 64 << 10
	maxConnectionTabs     = 50
	maxConnectionNodes    = 256
	maxConnectionDepth    = 12
	maxConnectionArgs     = 64
	maxConnectionColumn   = 18277 // zero-based ZZZ
	maxConnectionGID      = 999999999999
	maxConnectionConstant = 1_000_000
)

var (
	connectionPeriod = regexp.MustCompile(`^[1-9][0-9]{3}-[12]$`)
	headerHash       = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func only(n *node, allowed ...string) bool {
	if n == nil || n.kind != kindObject {
		return false
	}
	for _, k := range n.keys {
		if !slices.Contains(allowed, k) {
			return false
		}
	}
	return true
}

func inRange(n *node, upper int64) bool {
	v, ok := n.int64Value()
	return ok && v >= 0 && v <= upper
}

func oneString(n *node, values ...string) bool {
	return n.isString() && slices.Contains(values, n.str)
}

func nonzeroUUID(n *node) (uuid.UUID, bool) {
	if !n.isString() {
		return uuid.Nil, false
	}
	v, ok := client.ParseUUID(n.str)
	return v, ok && v != uuid.Nil
}

// Serialize only the tree that was validated, never the submitted bytes. Format 2
// implies the account owner's ISU. No configurable identity, row number or raw label.
func connectionJSON(n *node) (json.RawMessage, bool) {
	if !only(n, "format", "sheetId", "linkId", "tabGid", "keyColumn", "choice", "formula", "official") {
		return nil, false
	}
	format, ok := n.get("format").int64Value()
	id := n.get("sheetId")
	if !ok || format != 2 || !id.isString() || len(id.str) < 20 || !sheetIDPattern.MatchString(id.str) ||
		!inRange(n.get("keyColumn"), maxConnectionColumn) || !oneString(n.get("choice"), "AUTO", "AUTO_CHECK", "MANUAL", "AI") {
		return nil, false
	}
	if link := n.get("linkId"); link != nil && !link.isNull() {
		if _, ok := nonzeroUUID(link); !ok {
			return nil, false
		}
	}
	b := formulaBudget{tabs: make(map[int64]bool)}
	if !b.tab(n.get("tabGid")) || !b.formula(n.get("formula")) {
		return nil, false
	}
	if official := n.get("official"); official != nil && !official.isNull() && !b.formula(official) {
		return nil, false
	}
	var buf bytes.Buffer
	n.encode(&buf)
	return buf.Bytes(), buf.Len() <= maxConnectionBytes
}

type formulaBudget struct {
	tabs         map[int64]bool
	nodes, cells int
}

func (b *formulaBudget) tab(n *node) bool {
	if !inRange(n, maxConnectionGID) {
		return false
	}
	gid, _ := n.int64Value()
	b.tabs[gid] = true
	return len(b.tabs) <= maxConnectionTabs
}

func (b *formulaBudget) formula(f *node) bool {
	if !only(f, "kind", "node", "blanks") {
		return false
	}
	root, blanks := f.get("node"), f.get("blanks")
	switch {
	case oneString(f.get("kind"), "direct"):
		if !oneString(root.get("op"), "cell") || blanks != nil && !blanks.isNull() {
			return false
		}
	case oneString(f.get("kind"), "computed"):
		if !oneString(blanks, "PRESERVE", "IGNORE_BLANK_INPUTS") {
			return false
		}
	default:
		return false
	}
	before := b.cells
	return b.visit(root, 1) && b.cells > before
}

// Only the fields of the particular operation may have values. The phone's
// serializer may emit null for unused fields of a StoredSheetNode.
func (b *formulaBudget) visit(n *node, depth int) bool {
	b.nodes++
	if b.nodes > maxConnectionNodes || depth > maxConnectionDepth ||
		!only(n, "op", "gid", "headerHash", "column", "value", "args", "digits") || !n.get("op").isString() {
		return false
	}
	op := n.get("op").str
	for _, k := range n.keys {
		if n.get(k).isNull() || k == "op" {
			continue
		}
		switch k {
		case "gid", "headerHash", "column":
			if op != "cell" {
				return false
			}
		case "value":
			if op != "number" {
				return false
			}
		case "digits":
			if op != "round" {
				return false
			}
		case "args":
			if op == "number" || op == "cell" {
				return false
			}
		}
	}
	lo, hi := 1, maxConnectionArgs
	switch op {
	case "cell":
		b.cells++
		hash := n.get("headerHash")
		return hash.isString() && headerHash.MatchString(hash.str) &&
			b.tab(n.get("gid")) && inRange(n.get("column"), maxConnectionColumn)
	case "number":
		v := n.get("value")
		if v == nil || v.kind != kindNumber || len(v.num) > 32 {
			return false
		}
		value, err := v.num.Float64()
		if err != nil || math.Abs(value) > maxConnectionConstant {
			return false
		}
		v.num = json.Number(strconv.FormatFloat(value, 'g', -1, 64))
		return true
	case "round":
		if !inRange(n.get("digits"), 6) {
			return false
		}
		hi = 1
	case "subtract", "divide":
		lo, hi = 2, 2
	case "sum", "multiply", "min", "max":
	default:
		return false
	}
	args, err := list(n.get("args"), lo, hi, "args")
	if err != nil {
		return false
	}
	for _, arg := range args {
		if !b.visit(arg, depth+1) {
			return false
		}
	}
	return true
}
