package importer

import (
	"strconv"
	"strings"
	"unicode"
)

// A JSON path carried over from another tool must mean the same thing
// to the probe's parser (internal/probe parseJSONPath) as it meant
// there. That parser reads only ".name", "[index]" and `["quoted key"]`
// steps: a wildcard, a recursive descent, a filter or a slice would
// either fail to parse here or — worse — be read as a literal key, so
// the imported check would judge something else. Paths are therefore
// validated against that subset, with bounds a health check cannot
// legitimately pass (a huge index or a path of hundreds of steps is a
// broken export, not a check), and anything outside it is reported as
// not carried over instead of being written into the configuration.
const (
	maxJSONPathLen   = 512
	maxJSONPathSteps = 64
	maxJSONIndex     = 1000000
)

// validJSONPath reports whether p is a path in the probe's subset:
// an optional "$", then ".name", "[index]" or `["key"]` steps (the
// first name may also stand bare, as in "status.code"). A leading
// dot, or a "$" glued to a name, is not such a path: the source
// tools do not read ".status" or "$status" as a direct child.
func validJSONPath(p string) bool {
	_, ok := jsonPathSteps(p)
	return ok
}

// jsonPathSteps splits p into its steps, each written canonically
// (".name" or "[index]"), or reports that p is outside the subset.
func jsonPathSteps(p string) ([]string, bool) {
	if p == "" || len(p) > maxJSONPathLen {
		return nil, false
	}
	s := p
	if strings.HasPrefix(s, "$") {
		s = s[1:]
		if s == "" || s[0] != '.' && s[0] != '[' {
			return nil, false
		}
	} else if s[0] == '.' {
		return nil, false
	}
	var steps []string
	for len(s) > 0 {
		if len(steps) >= maxJSONPathSteps {
			return nil, false
		}
		switch s[0] {
		case '.':
			s = s[1:]
			end := strings.IndexAny(s, ".[")
			if end < 0 {
				end = len(s)
			}
			if !validJSONKey(s[:end]) {
				return nil, false
			}
			steps = append(steps, "."+s[:end])
			s = s[end:]
		case '[':
			end := strings.IndexByte(s, ']')
			if end < 0 {
				return nil, false
			}
			in := s[1:end]
			s = s[end+1:]
			if len(in) >= 2 && (in[0] == '"' || in[0] == '\'') && in[len(in)-1] == in[0] {
				key := in[1 : len(in)-1]
				if key == "" || strings.ContainsAny(key, `"'\\`) || strings.ContainsFunc(key, unicode.IsControl) {
					return nil, false
				}
				if validJSONKey(key) {
					steps = append(steps, "."+key)
				} else {
					steps = append(steps, `["`+key+`"]`)
				}
				continue
			}
			n, err := strconv.Atoi(in)
			if err != nil || n < 0 || n > maxJSONIndex || strings.TrimLeft(in, "0123456789") != "" {
				return nil, false
			}
			steps = append(steps, "["+strconv.Itoa(n)+"]")
		default:
			if len(steps) > 0 {
				return nil, false
			}
			s = "." + s // a bare first name: "status.code"
		}
	}
	return steps, len(steps) > 0
}

// validJSONKey is a ".name" step's name: no wildcard, no operator or
// separator of the fuller JSONPath languages, no whitespace.
func validJSONKey(k string) bool {
	if k == "" || k == "*" {
		return false
	}
	for _, r := range k {
		if unicode.IsControl(r) || unicode.IsSpace(r) || strings.ContainsRune(`.*[]?():'",\\$`, r) {
			return false
		}
	}
	return true
}

// canonicalJSONPath writes a valid path one way ("$.status", "status"
// and `$["status"]` are the same step), for telling two checks apart.
// A path outside the subset is returned as written.
func canonicalJSONPath(p string) string {
	steps, ok := jsonPathSteps(p)
	if !ok {
		return p
	}
	return strings.Join(steps, "")
}
