package reducer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// R6 — JSON structural summary. Produces a shallow (depth <= 3) skeleton:
// objects expand up to depth 3, arrays are reported as length plus the field
// names of their first element, and long strings are cut at 200 characters.

// JSONSection is the structured result of R6.
type JSONSection struct {
	Lines    []string
	Overflow bool
	TopKeys  []string
	Invalid  bool
}

const (
	jsonMaxShapeLines = 90
	jsonMaxBytes      = 4 << 20
	jsonMaxStrRunes   = 200
	jsonMaxDepth      = 3
)

var reJSONTopKey = regexp.MustCompile(`^\s{0,4}"((?:[^"\\]|\\.)+)"\s*:`)

func summarizeJSON(data []byte, maxLines int) (lines []string, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	// Reject trailing non-whitespace garbage.
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return nil, false
	}
	root, isObj := v.(map[string]any)
	if isObj {
		if len(root) == 0 {
			return []string{"{} (empty object)"}, true
		}
		keys := sortedKeys(root)
		for _, k := range keys {
			emitJSONKey(&lines, k, root[k], 0, maxLines)
		}
	} else if arr, isArr := v.([]any); isArr {
		lines = append(lines, jsonArrayLine("root", arr))
	} else {
		lines = append(lines, "root: "+jsonScalar(v))
	}
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		lines = append(lines, "... (shape truncated)")
	}
	return lines, true
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	// insertion sort keeps the code dependency-free and deterministic
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

func indentOf(depth int) string {
	if depth <= 0 {
		return ""
	}
	return strings.Repeat("  ", depth)
}

func emitJSONKey(lines *[]string, key string, v any, depth int, maxLines int) {
	if len(*lines) >= maxLines {
		return
	}
	k := truncateRunes(key, 60)
	ind := indentOf(depth)
	switch val := v.(type) {
	case map[string]any:
		if len(val) == 0 {
			*lines = append(*lines, ind+k+": {}")
			return
		}
		if depth+1 >= jsonMaxDepth {
			*lines = append(*lines, fmt.Sprintf("%s%s: {object, %d keys}", ind, k, len(val)))
			return
		}
		*lines = append(*lines, fmt.Sprintf("%s%s: {object, %d keys}", ind, k, len(val)))
		for _, ck := range sortedKeys(val) {
			emitJSONKey(lines, ck, val[ck], depth+1, maxLines)
		}
	case []any:
		*lines = append(*lines, ind+jsonArrayLine(k, val))
	default:
		*lines = append(*lines, ind+k+": "+jsonScalar(val))
	}
}

func jsonArrayLine(label string, arr []any) string {
	prefix := ""
	if label != "" {
		prefix = label + ": "
	}
	if len(arr) == 0 {
		return prefix + "[]"
	}
	desc := fmt.Sprintf("[%d items]", len(arr))
	switch first := arr[0].(type) {
	case map[string]any:
		keys := sortedKeys(first)
		names := make([]string, 0, 8)
		for i, k := range keys {
			if i >= 8 {
				names = append(names, "…")
				break
			}
			names = append(names, truncateRunes(k, 30))
		}
		desc += " first: {" + strings.Join(names, ", ") + "}"
	case []any:
		desc += fmt.Sprintf(" first: [%d items]", len(first))
	default:
		s := jsonScalar(first)
		if utf8.RuneCountInString(s) > 60 {
			s = truncateRunes(s, 60) + "…"
		}
		desc += " first: " + s
	}
	return prefix + desc
}

func jsonScalar(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case string:
		n := utf8.RuneCountInString(x)
		s := x
		truncated := false
		if n > jsonMaxStrRunes {
			s = truncateRunes(x, jsonMaxStrRunes)
			truncated = true
		}
		s = strings.ReplaceAll(s, "\n", `\n`)
		s = strings.ReplaceAll(s, "\r", `\r`)
		s = strings.ReplaceAll(s, "\t", `\t`)
		s = strings.ReplaceAll(s, `"`, `\"`)
		if truncated {
			return `"` + s + `…" (` + strconv.Itoa(n) + ` chars)`
		}
		return `"` + s + `"`
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// jsonOverflowTopKeys pulls plausible top-level keys out of the buffered head
// of a JSON document that was too large to parse.
func jsonOverflowTopKeys(buf string) []string {
	seen := make(map[string]bool)
	var keys []string
	for _, line := range strings.Split(buf, "\n") {
		m := reJSONTopKey.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		k := m[1]
		if len(k) > 60 || seen[k] {
			continue
		}
		seen[k] = true
		keys = append(keys, k)
		if len(keys) >= 20 {
			break
		}
	}
	return keys
}
