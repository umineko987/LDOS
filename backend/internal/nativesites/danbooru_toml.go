package nativesites

import (
	"regexp"
	"strconv"
	"strings"
)

var danbooruTOMLLine = regexp.MustCompile(`^[ \t]*(?:\[([a-zA-Z0-9_.-]+)\]|([a-zA-Z0-9_.-]+)[ \t]*=[ \t]*("(?:[^"\\\x00-\x08\x0A-\x1F\x7F]|\\(?:[btnfr"\\]|u[0-9a-fA-F]{4}|U[0-9a-fA-F]{8}))*"|'[^'\x00-\x08\x0A-\x1F\x7F]*'|true|false|[-+]?(?:0|[1-9][0-9]*)))?[ \t]*(?:#.*)?$`)

// The managed auth TOML uses ordinary tables and scalar values. Reject other
// syntax instead of partially reading a file and losing its credentials.
func danbooruReadTOML(data string) (map[string]any, error) {
	root := make(map[string]any)
	tables := make(map[string]bool)
	current := root
	for line := range strings.SplitSeq(data, "\n") {
		m := danbooruTOMLLine.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		if m == nil {
			return nil, danbooruErrConfig
		}
		if table := m[1]; table != "" {
			if tables[table] {
				return nil, danbooruErrConfig
			}
			tables[table] = true
			current = danbooruTOMLTable(root, strings.Split(table, "."))
			if current == nil {
				return nil, danbooruErrConfig
			}
		}
		if key := m[2]; key != "" {
			parts := strings.Split(key, ".")
			parent := danbooruTOMLTable(current, parts[:len(parts)-1])
			key = parts[len(parts)-1]
			if _, found := parent[key]; parent == nil || key == "" || found {
				return nil, danbooruErrConfig
			}
			raw := m[3]
			switch raw[0] {
			case '"':
				value, err := strconv.Unquote(raw)
				if err != nil {
					return nil, danbooruErrConfig
				}
				parent[key] = value
			case '\'':
				parent[key] = raw[1 : len(raw)-1]
			case 't', 'f':
				parent[key] = raw == "true"
			default:
				value, err := strconv.Atoi(raw)
				if err != nil {
					return nil, danbooruErrConfig
				}
				parent[key] = value
			}
		}
	}
	return root, nil
}

func danbooruTOMLTable(root map[string]any, keys []string) map[string]any {
	for _, key := range keys {
		if key == "" {
			return nil
		}
		if _, found := root[key]; !found {
			root[key] = make(map[string]any)
		}
		root, _ = root[key].(map[string]any)
		if root == nil {
			return nil
		}
	}
	return root
}
