package provider

import (
	"net/http"
	"strings"
)

// What a real instance does with a write to a plugin's settings. Measured on
// DSS 15.2.0 with the eks-clusters plugin:
//
//   - a preset whose type is not one of the plugin's parameter sets makes DSS
//     answer success and ignore the whole write, the valid parts included;
//   - two presets of one parameter set with the same name are refused with a
//     400, while the same name in two parameter sets is fine;
//   - a field of a preset DSS does not have is dropped, and so is a
//     parameter its parameter set does not declare;
//   - a parameter of the wrong type is stored as it was sent;
//   - a PASSWORD parameter is stored encrypted, kept when the encrypted value
//     is sent back, and removed when sent empty;
//   - a preset comes back with defaultPermission, permissions and
//     pluginConfig whether or not they were sent;
//   - the plugin's own config is stored as sent, whatever is in it;
//   - a top-level field DSS does not have is dropped.

// fakeParameterSet describes one parameter set of a plugin: its name, and
// the parameters it declares with their types.
type fakeParameterSet struct {
	name   string
	params [][2]string
}

// fakePluginParameterSets are the parameter sets of the plugins the fake
// ships with parameter sets at all, as the real plugins declare them.
var fakePluginParameterSets = map[string][]fakeParameterSet{
	"eks-clusters": {
		{"connection-info", [][2]string{{"accessKey", "STRING"}, {"secretKey", "PASSWORD"}, {"region", "STRING"}}},
		{"networking-settings", [][2]string{
			{"subnets", "STRINGS"}, {"privateNetworking", "BOOLEAN"}, {"privateSubnets", "STRINGS"},
			{"securityGroups", "STRINGS"}, {"controlPlaneSG", "STRING"}, {"sharedSG", "STRING"},
		}},
	},
}

func fakeParameterSetType(pluginID, name string) string {
	return "parameter-set-" + pluginID + "-" + name
}

// fakePluginSettings is what a freshly installed plugin holds.
func fakePluginSettings(pluginID string) map[string]any {
	sets := []any{}
	descs := []any{}
	for _, set := range fakePluginParameterSets[pluginID] {
		params := []any{}
		for _, param := range set.params {
			params = append(params, map[string]any{"name": param[0], "type": param[1], "mandatory": false})
		}
		sets = append(sets, map[string]any{
			"name": set.name, "type": fakeParameterSetType(pluginID, set.name),
			"defaultPermission": map[string]any{"definableAtProjectLevel": true, "definableInline": true},
			"permissions":       []any{},
		})
		descs = append(descs, map[string]any{
			"id": set.name, "ownerPluginId": pluginID,
			"elementType": fakeParameterSetType(pluginID, set.name),
			"desc":        map[string]any{"params": params, "pluginParams": []any{}},
		})
	}
	return map[string]any{
		"config": map[string]any{}, "presets": []any{}, "permissions": []any{},
		"parameterSets": sets, "accessibleParameterSetDescs": descs, "appTemplates": []any{},
		"detailsNotVisible": false, "excludedFromCDE": false,
		"defaultPermission": map[string]any{"admin": false, "canViewComponents": true},
	}
}

// fakePluginSettingsFields are the top-level fields a write may change.
// accessibleParameterSetDescs and parameterSets describe the plugin and are
// not the caller's to set.
var fakePluginSettingsFields = map[string]bool{
	"config": true, "presets": true, "permissions": true, "appTemplates": true,
	"detailsNotVisible": true, "excludedFromCDE": true, "defaultPermission": true,
	"codeEnvName": true,
}

var fakePresetFields = map[string]bool{
	"type": true, "name": true, "description": true, "owner": true,
	"defaultPermission": true, "permissions": true, "pluginConfig": true, "config": true,
}

// storePluginSettings applies a write to a plugin's settings the way a real
// instance does. The caller holds the lock. It returns false after answering
// the request itself.
func (f *fakeDSS) storePluginSettings(w http.ResponseWriter, pluginID string, body map[string]any) bool {
	declared := map[string]map[string]string{}
	for _, set := range fakePluginParameterSets[pluginID] {
		params := map[string]string{}
		for _, param := range set.params {
			params[param[0]] = param[1]
		}
		declared[fakeParameterSetType(pluginID, set.name)] = params
	}

	if sent, mentioned := body["presets"]; mentioned {
		seen := map[string]bool{}
		stored := []any{}
		for _, item := range asList(sent) {
			preset, _ := item.(map[string]any)
			kind, _ := preset["type"].(string)
			name, _ := preset["name"].(string)
			params, known := declared[kind]
			if !known {
				// Success, and nothing at all is stored.
				return true
			}
			if seen[kind+"\x00"+name] {
				writeErr(w, http.StatusBadRequest, "Preset names are not unique")
				return false
			}
			seen[kind+"\x00"+name] = true

			kept := map[string]any{}
			for key, value := range preset {
				if fakePresetFields[key] {
					kept[key] = value
				}
			}
			setDefault(kept, "defaultPermission", map[string]any{"use": false})
			setDefault(kept, "permissions", []any{})
			setDefault(kept, "pluginConfig", map[string]any{})

			config := map[string]any{}
			sentConfig, _ := preset["config"].(map[string]any)
			for param, value := range sentConfig {
				kindOf, isDeclared := params[param]
				if !isDeclared {
					continue
				}
				if kindOf == "PASSWORD" {
					plain, _ := value.(string)
					switch {
					case plain == "":
						delete(f.pluginSecrets, pluginID+"/"+kind+"/"+name+"/"+param)
						continue
					case !strings.HasPrefix(plain, "e:AES:"):
						f.pluginSecretWrites++
						f.pluginSecrets[pluginID+"/"+kind+"/"+name+"/"+param] = plain
						value = "e:AES:X3:" + fakeCiphertext(plain, f.pluginSecretWrites)
					}
				}
				config[param] = value
			}
			kept["config"] = config
			stored = append(stored, kept)
		}
		body["presets"] = stored
	}

	for key, value := range body {
		if fakePluginSettingsFields[key] {
			f.pluginSettings[pluginID][key] = value
		}
	}
	return true
}

// fakeCiphertext stands in for the encrypted form of a secret. It never
// contains the secret, and differs from one write to the next as the real
// thing does.
func fakeCiphertext(plain string, write int) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	out := make([]byte, 24)
	seed := write*7919 + len(plain)*104729
	for i := range out {
		seed = seed*1103515245 + 12345
		out[i] = alphabet[(seed>>16&0x7fff)%len(alphabet)]
	}
	return string(out)
}

// pluginSecret returns the plain text of a preset's secret parameter as it
// reached the instance, which a real one would never give back.
func (f *fakeDSS) pluginSecret(pluginID, parameterSet, preset, param string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pluginSecrets[pluginID+"/"+fakeParameterSetType(pluginID, parameterSet)+"/"+preset+"/"+param]
}
