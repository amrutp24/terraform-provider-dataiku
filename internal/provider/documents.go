package provider

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Helpers for resources that manage some of the fields of a settings document
// DSS owns, where the configuration names the fields as a JSON object and
// everything it does not name is left alone.

// mergeDocument lays the configured fields over the document an instance
// holds. Objects are merged key by key, so naming one field of a nested object
// leaves its neighbours as they are. Anything else replaces what was there,
// lists included: a list has no keys to merge on. A null removes the field.
func mergeDocument(document, configured map[string]any) {
	for key, value := range configured {
		if value == nil {
			delete(document, key)
			continue
		}
		wanted, isObject := value.(map[string]any)
		if !isObject {
			document[key] = value
			continue
		}
		existing, ok := document[key].(map[string]any)
		if !ok {
			existing = map[string]any{}
			document[key] = existing
		}
		mergeDocument(existing, wanted)
	}
}

// projectDocument reads from a document exactly the fields a configured
// object names, in the same shape. It is what lets a refresh report drift on
// the fields Terraform manages without also reporting every field it does not.
// A field the document does not have reads as null, which is also how a field
// the configuration asked to remove is spelled.
func projectDocument(document, shape map[string]any) map[string]any {
	out := make(map[string]any, len(shape))
	for key, value := range shape {
		nested, isObject := value.(map[string]any)
		if !isObject {
			out[key] = document[key]
			continue
		}
		inner, _ := document[key].(map[string]any)
		if inner == nil {
			inner = map[string]any{}
		}
		out[key] = projectDocument(inner, nested)
	}
	return out
}

// documentDifferences lists the configured fields an instance did not store
// as sent, by dotted path, in a stable order.
//
// It exists because DSS answers 200 to a settings write whatever it did with
// it: a field it does not recognise is dropped, and a value an enumeration
// does not have is replaced by the default. Reading the document back and
// comparing is the only way to know.
func documentDifferences(configured, stored map[string]any, prefix string) []string {
	var out []string
	for _, key := range sortedKeys(configured) {
		at := key
		if prefix != "" {
			at = prefix + "." + key
		}
		want := configured[key]
		got, present := stored[key]

		if nested, isObject := want.(map[string]any); isObject {
			inner, _ := got.(map[string]any)
			if inner == nil {
				inner = map[string]any{}
			}
			out = append(out, documentDifferences(nested, inner, at)...)
			continue
		}
		switch {
		case want == nil:
			if present && got != nil {
				out = append(out, fmt.Sprintf("%s (asked to remove it, stored %s)", at, compactJSON(got)))
			}
		case !present:
			out = append(out, fmt.Sprintf("%s (dropped)", at))
		case !jsonEqualValues(want, got):
			out = append(out, fmt.Sprintf("%s (sent %s, stored %s)", at, compactJSON(want), compactJSON(got)))
		}
	}
	return out
}

// leafPaths returns the path of every field in a document that is not itself
// an object, outermost key first, in a stable order.
func leafPaths(document map[string]any) [][]string {
	var out [][]string
	var walk func(map[string]any, []string)
	walk = func(object map[string]any, at []string) {
		for _, key := range sortedKeys(object) {
			here := append(append([]string{}, at...), key)
			if nested, isObject := object[key].(map[string]any); isObject {
				walk(nested, here)
				continue
			}
			out = append(out, here)
		}
	}
	walk(document, nil)
	return out
}

// secretFieldName matches the names DSS gives fields it encrypts:
// clientSecret, bindPassword, keystorePassword, credentialsClientSecret and
// the like.
var secretFieldName = regexp.MustCompile(`(?i)secret|password`)

// secretFields lists the fields of a document whose name marks them as a
// secret, by dotted path.
func secretFields(document map[string]any) []string {
	var out []string
	for _, at := range leafPaths(document) {
		if secretFieldName.MatchString(at[len(at)-1]) {
			out = append(out, strings.Join(at, "."))
		}
	}
	return out
}

// withoutSecrets copies a document, leaving out the fields whose name marks
// them as a secret.
func withoutSecrets(document map[string]any) map[string]any {
	out := make(map[string]any, len(document))
	for key, value := range document {
		if nested, isObject := value.(map[string]any); isObject {
			out[key] = withoutSecrets(nested)
			continue
		}
		if secretFieldName.MatchString(key) {
			continue
		}
		out[key] = value
	}
	return out
}

// nullFields lists the fields of a document that are null inside an object,
// by dotted path. Nulls inside a list are not reported.
func nullFields(document map[string]any) []string {
	var out []string
	for _, at := range leafPaths(document) {
		if value, _ := getPath(document, at); value == nil {
			out = append(out, strings.Join(at, "."))
		}
	}
	return out
}

// copyDocument copies a decoded JSON document, so that one copy can be edited
// while the other is kept.
func copyDocument(document map[string]any) map[string]any {
	out := make(map[string]any, len(document))
	for key, value := range document {
		out[key] = copyValue(value)
	}
	return out
}

func copyValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return copyDocument(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = copyValue(item)
		}
		return out
	default:
		return value
	}
}

// deletePathAndEmptyParents removes a field, and then every object on the way
// to it that the removal left empty. It is how the fields one argument holds
// are taken out of a document another argument reports: an object that was
// there only to hold them should not be reported either.
func deletePathAndEmptyParents(document map[string]any, keys []string) {
	if len(keys) == 0 {
		return
	}
	if len(keys) == 1 {
		delete(document, keys[0])
		return
	}
	inner, ok := document[keys[0]].(map[string]any)
	if !ok {
		return
	}
	deletePathAndEmptyParents(inner, keys[1:])
	if len(inner) == 0 {
		delete(document, keys[0])
	}
}

func sortedKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// compactJSON renders a value for an error message.
func compactJSON(v any) string {
	encoded, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	const limit = 120
	if len(encoded) > limit {
		return string(encoded[:limit]) + "..."
	}
	return string(encoded)
}

// The two functions below do for a document with lists of objects in it what
// projectDocument and documentDifferences do for one without.
//
// General settings hold such lists: Spark configurations, tag categories,
// cgroup targets. DSS fills each entry with defaults of its own on a write,
// so a list read back is never the list that was sent, and comparing the two
// whole would fail every apply and report drift on every refresh. Entries are
// therefore compared position by position, on the fields the configuration
// names, the way the fields of an object are.

// projectValueDeep reads from a stored value the fields a configured value
// names. An entry of a list is projected onto the configured entry at the same
// position. An entry past the end of the configured list is returned whole:
// it is one somebody added, and a plan should show all of it.
func projectValueDeep(stored, shape any) any {
	switch wanted := shape.(type) {
	case map[string]any:
		inner, ok := stored.(map[string]any)
		if !ok {
			if stored != nil {
				return stored
			}
			inner = map[string]any{}
		}
		out := make(map[string]any, len(wanted))
		for key, value := range wanted {
			out[key] = projectValueDeep(inner[key], value)
		}
		return out
	case []any:
		entries, ok := stored.([]any)
		if !ok {
			return stored
		}
		out := make([]any, len(entries))
		for i, entry := range entries {
			if i < len(wanted) {
				out[i] = projectValueDeep(entry, wanted[i])
				continue
			}
			out[i] = entry
		}
		return out
	default:
		return stored
	}
}

// projectDocumentDeep is projectValueDeep for a whole document.
func projectDocumentDeep(document, shape map[string]any) map[string]any {
	out, _ := projectValueDeep(document, shape).(map[string]any)
	return out
}

// documentDifferencesDeep lists the configured fields an instance did not
// store as sent, looking inside lists. A list of a different length is
// reported as one difference; otherwise each entry is compared with the
// entry stored at the same position.
func documentDifferencesDeep(configured, stored map[string]any, prefix string) []string {
	var out []string
	for _, key := range sortedKeys(configured) {
		at := key
		if prefix != "" {
			at = prefix + "." + key
		}
		got, present := stored[key]
		out = append(out, valueDifferencesDeep(configured[key], got, present, at)...)
	}
	return out
}

func valueDifferencesDeep(want, got any, present bool, at string) []string {
	switch wanted := want.(type) {
	case map[string]any:
		inner, _ := got.(map[string]any)
		if inner == nil {
			inner = map[string]any{}
		}
		return documentDifferencesDeep(wanted, inner, at)
	case []any:
		entries, isList := got.([]any)
		if !present {
			return []string{fmt.Sprintf("%s (dropped)", at)}
		}
		if !isList || len(entries) != len(wanted) {
			return []string{fmt.Sprintf("%s (sent %s, stored %s)", at, compactJSON(want), compactJSON(got))}
		}
		var out []string
		for i := range wanted {
			out = append(out, valueDifferencesDeep(wanted[i], entries[i], true, fmt.Sprintf("%s[%d]", at, i))...)
		}
		return out
	}
	switch {
	case !present:
		return []string{fmt.Sprintf("%s (dropped)", at)}
	case !jsonEqualValues(want, got):
		return []string{fmt.Sprintf("%s (sent %s, stored %s)", at, compactJSON(want), compactJSON(got))}
	}
	return nil
}
