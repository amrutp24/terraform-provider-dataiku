package provider

import "encoding/json"

// The parts of the general settings document that dataiku_general_settings is
// tested against, and what a real instance does with a write to them.
//
// Everything here was measured on DSS 15.2.0 by sending a document and
// reading it back:
//
//   - a field DSS does not have is dropped with a 200, at the top level,
//     inside an object and inside an entry of a list;
//   - a value of the wrong JSON type has the whole document refused with a
//     400 that does not name the field;
//   - a value an enumeration does not have is replaced by the default;
//   - a negative number is stored as it is;
//   - an entry of a list comes back with defaults DSS added to it;
//   - a top-level field left out of the document is reset to its default.

// fakeGeneralSettingsDefaults is what a fresh instance holds in the fields
// modelled here. The values are the ones a DSS 15.2.0 container starts with.
func fakeGeneralSettingsDefaults() map[string]any {
	return map[string]any{
		"maxRunningActivities":       float64(5),
		"maxRunningActivitiesPerJob": float64(5),
		"limits": map[string]any{
			"memSampleBytes":  map[string]any{"soft": float64(104857600), "hard": float64(524288000)},
			"attachmentBytes": map[string]any{"soft": float64(-1), "hard": float64(-1)},
		},
		"cgroupSettings": map[string]any{
			"enabled":               false,
			"cgroupsVersion":        "CGROUPS_V2",
			"hierarchiesMountPoint": "/sys/fs/cgroup",
			"pythonRRecipes":        map[string]any{"targets": []any{}},
			"jupyterKernels":        map[string]any{"targets": []any{}},
		},
		"sparkSettings": map[string]any{
			"sparkEnabled":     false,
			"executionConfigs": []any{},
		},
		"globalTagsCategories": []any{},
		"codeEnvs": map[string]any{
			"pipInstallExtraOptions":   []any{},
			"condaInstallExtraOptions": []any{},
			"cranMirrorURL":            "https://cloud.r-project.org",
			"useConda":                 false,
		},
		"security": map[string]any{
			"sessionsMaxIdleTimeMinutes":  float64(43200),
			"sessionsMaxTotalTimeMinutes": float64(0),
			"forceSingleSessionPerUser":   false,
			"apiKeysLifetimeDays":         float64(0),
			"hideErrorStacks":             false,
		},
	}
}

// fakeGeneralSettingsEnums are the enumerations modelled, with the values
// each allows. The first is the default, which is what an unknown value turns
// into.
var fakeGeneralSettingsEnums = map[string][]string{
	"cgroupSettings.cgroupsVersion": {"CGROUPS_V2", "CGROUPS_V1"},
}

// fakeGeneralSettingsEntryFields are the fields DSS keeps in an entry of each
// list modelled, by the path of the list. Anything else in an entry is
// dropped. A "*" stands for any key, for the per-process cgroup objects.
var fakeGeneralSettingsEntryFields = map[string]map[string]bool{
	"sparkSettings.executionConfigs":      {"name": true, "description": true, "conf": true, "kubernetesSettings": true, "cloudCredentialsSettings": true},
	"sparkSettings.executionConfigs.conf": {"key": true, "value": true, "isFinal": true, "secret": true},
	"globalTagsCategories":                {"name": true, "appliesTo": true, "globalTags": true},
	"globalTagsCategories.globalTags":     {"name": true, "color": true},
	"cgroupSettings.*.targets":            {"cgroupPathTemplate": true},
}

// jsonKind names the JSON type of a decoded value.
func jsonKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64, json.Number, int:
		return "number"
	case string:
		return "string"
	case []any:
		return "list"
	case map[string]any:
		return "object"
	}
	return "other"
}

// generalSettingsTypeMismatch reports the first field of sent whose JSON type
// differs from the one the instance holds, looking inside objects. It is what
// a real instance answers 400 to.
func generalSettingsTypeMismatch(sent, current map[string]any, prefix string) string {
	for _, key := range sortedKeys(sent) {
		held, known := current[key]
		if !known || held == nil || sent[key] == nil {
			continue
		}
		at := prefix + key
		if jsonKind(sent[key]) != jsonKind(held) {
			return at
		}
		if nested, ok := sent[key].(map[string]any); ok {
			if found := generalSettingsTypeMismatch(nested, held.(map[string]any), at+"."); found != "" {
				return found
			}
		}
	}
	return ""
}

// storeGeneralSettings applies to the modelled fields of a sent document what
// a real instance does when it stores them. It edits sent in place.
func storeGeneralSettings(sent, current map[string]any) {
	defaults := fakeGeneralSettingsDefaults()

	// A field left out is not kept: it goes back to the default.
	for key, value := range defaults {
		if _, has := sent[key]; !has {
			sent[key] = value
		}
	}

	for key := range defaults {
		sentObject, ok := sent[key].(map[string]any)
		if !ok {
			continue
		}
		currentObject, _ := current[key].(map[string]any)
		defaultObject, _ := defaults[key].(map[string]any)
		pruneDeep(sentObject, currentObject, defaultObject)
	}

	for at, allowed := range fakeGeneralSettingsEnums {
		keys := splitDotted(at)
		value, has := getPath(sent, keys)
		if !has {
			continue
		}
		name, _ := value.(string)
		valid := false
		for _, candidate := range allowed {
			valid = valid || candidate == name
		}
		if !valid {
			setPath(sent, keys, allowed[0])
		}
	}

	if spark, ok := sent["sparkSettings"].(map[string]any); ok {
		spark["executionConfigs"] = storeEntries(spark["executionConfigs"], "sparkSettings.executionConfigs", func(entry map[string]any) {
			entry["conf"] = storeEntries(entry["conf"], "sparkSettings.executionConfigs.conf", func(conf map[string]any) {
				setDefault(conf, "isFinal", false)
				setDefault(conf, "secret", false)
			})
			setDefault(entry, "kubernetesSettings", map[string]any{"managedKubernetes": false, "managedNamespace": "default"})
			setDefault(entry, "cloudCredentialsSettings", map[string]any{"enabled": false})
		})
	}
	if _, has := sent["globalTagsCategories"]; has {
		sent["globalTagsCategories"] = storeEntries(sent["globalTagsCategories"], "globalTagsCategories", func(entry map[string]any) {
			entry["globalTags"] = storeEntries(entry["globalTags"], "globalTagsCategories.globalTags", nil)
		})
	}
	if cgroups, ok := sent["cgroupSettings"].(map[string]any); ok {
		for _, value := range cgroups {
			process, isObject := value.(map[string]any)
			if !isObject {
				continue
			}
			if _, has := process["targets"]; has {
				process["targets"] = storeEntries(process["targets"], "cgroupSettings.*.targets", nil)
			}
		}
	}
}

// pruneDeep drops from a sent object the keys the instance does not have,
// looking inside nested objects. What the instance has is what it holds now
// or what it starts with.
func pruneDeep(sent, current, defaults map[string]any) {
	for key, value := range sent {
		held, known := current[key]
		if !known {
			held, known = defaults[key]
		}
		if !known {
			delete(sent, key)
			continue
		}
		nested, isObject := value.(map[string]any)
		heldObject, heldIsObject := held.(map[string]any)
		if isObject && heldIsObject {
			defaultObject, _ := defaults[key].(map[string]any)
			pruneDeep(nested, heldObject, defaultObject)
		}
	}
}

// storeEntries keeps, in each entry of a list, the fields DSS has for entries
// of that list, and then lets fill add what DSS adds.
func storeEntries(list any, at string, fill func(map[string]any)) []any {
	allowed := fakeGeneralSettingsEntryFields[at]
	out := []any{}
	for _, item := range asList(list) {
		entry, ok := item.(map[string]any)
		if !ok {
			out = append(out, item)
			continue
		}
		stored := map[string]any{}
		for key, value := range entry {
			if allowed[key] {
				stored[key] = value
			}
		}
		if fill != nil {
			fill(stored)
		}
		out = append(out, stored)
	}
	return out
}

func setDefault(object map[string]any, key string, value any) {
	if _, has := object[key]; !has {
		object[key] = value
	}
}

func splitDotted(at string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(at); i++ {
		if i == len(at) || at[i] == '.' {
			out = append(out, at[start:i])
			start = i + 1
		}
	}
	return out
}

// generalSettingsWriteCount is how many writes of the general settings the
// instance has accepted. A test uses it to tell a value that was refused
// before it was sent from one that was sent and then put back.
func (f *fakeDSS) generalSettingsWriteCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.generalSettingsWrites
}

// generalSettingsParseError is the answer a real instance gives to a document
// it cannot read into its own types. The real message does not name the field
// either, so a test cannot come to depend on being told.
const generalSettingsParseError = "Could not parse a GeneralSettings from request body"
