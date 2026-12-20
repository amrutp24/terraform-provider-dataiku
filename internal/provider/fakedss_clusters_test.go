package provider

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Clusters, as DSS 15.2.0 was measured to treat them. Each oddity below cost
// a probe against a real instance to find, and each is here because a
// resource written against a tidier fake would have passed its tests and
// then done something expensive:
//
//   - A cluster that does not exist answers 403, not 404.
//   - A second cluster with a name already taken is created, under an id
//     with a suffix. A rename onto a name in use, or onto a name a new
//     cluster could not have, is accepted.
//   - A PUT replaces the document at every depth: whatever it leaves out
//     goes back to its default. Fields it does not know are dropped, both
//     with a 200.
//   - The parameters of a running cluster cannot be changed.
//   - A manual cluster has no parameters, and drops any it is sent.
//   - A stop that does not say terminate=false deletes the cluster.
//   - A delete does not stop a running cluster first.
//   - While a start is under way the state still reads NONE, and a second
//     start runs alongside the first.

//go:embed testdata/cluster-settings-defaults.json
var fakeClusterSettingsDefaults []byte

// fakeClusterTestType is the cluster type of the plugin in
// testdata/tf-test-clusters. The fake runs it the way that plugin's code
// does once the tests have said it is installed.
const fakeClusterTestType = "pycluster_tf-test-clusters_attach"

// fakeClusterOptionalFields are settings a cluster document does not carry
// until they are set, so they are not among the defaults. Anything else that
// is not among the defaults is a field this pretend DSS does not know, and it
// drops it. A real instance knows more optional fields than are listed here.
var fakeClusterOptionalFields = map[string]bool{
	"containerSettings.executionConfigsGenericOverrides.kubeConfigPath": true,
	"containerSettings.executionConfigsGenericOverrides.kubeCtlContext": true,
	"containerSettings.executionConfigsGenericOverrides.baseImage":      true,
	"containerSettings.executionConfigsGenericOverrides.repositoryURL":  true,
}

// fakeClusterIDUnsafe is what DSS turns into an underscore when it derives a
// cluster's id from its name.
var fakeClusterIDUnsafe = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

var fakeKubernetesClusterName = regexp.MustCompile(`^[a-zA-Z0-9-]+$`)

type fakeClusters struct {
	byID map[string]map[string]any
	// types are the plugin cluster types the instance knows, by id.
	types map[string]bool
	// usedBy forces what the status of a cluster reports as using it.
	usedBy map[string][]string

	starts, stops map[string]int
	// deletedWhileRunning lists the clusters that were deleted without being
	// stopped, which on a real instance leaves what a plugin created behind.
	deletedWhileRunning []string
	// refusedSetupChanges counts the parameter changes refused because the
	// cluster was running.
	refusedSetupChanges int
}

func newFakeClusters() *fakeClusters {
	return &fakeClusters{
		byID:   map[string]map[string]any{},
		types:  map[string]bool{},
		usedBy: map[string][]string{},
		starts: map[string]int{},
		stops:  map[string]int{},
	}
}

func fakeClusterDefaults() map[string]any {
	out := map[string]any{}
	if err := json.Unmarshal(fakeClusterSettingsDefaults, &out); err != nil {
		panic("testdata/cluster-settings-defaults.json: " + err.Error())
	}
	return out
}

// storeClusterSettings does what a PUT does to the settings groups: start
// from the defaults and take from what was sent the fields this DSS knows.
// It reports false when a value is of the wrong type, which a real instance
// answers with a 400.
func storeClusterSettings(sent map[string]any) (map[string]any, bool) {
	stored := fakeClusterDefaults()
	ok := true
	for group := range stored {
		if value, present := sent[group].(map[string]any); present {
			ok = takeKnownFields(stored[group].(map[string]any), value, group) && ok
		}
	}
	return stored, ok
}

func takeKnownFields(stored, sent map[string]any, at string) bool {
	ok := true
	for key, value := range sent {
		here := at + "." + key
		current, known := stored[key]
		if !known && !fakeClusterOptionalFields[here] {
			continue
		}
		// A null is a field left out.
		if value == nil {
			continue
		}
		if !known {
			stored[key] = value
			continue
		}
		switch typed := current.(type) {
		case map[string]any:
			nested, isObject := value.(map[string]any)
			if !isObject {
				ok = false
				continue
			}
			// An object with no fields of its own among the defaults is
			// free-form, and stored as sent.
			if len(typed) == 0 {
				stored[key] = nested
				continue
			}
			ok = takeKnownFields(typed, nested, here) && ok
		case float64:
			if _, isNumber := value.(float64); !isNumber {
				ok = false
				continue
			}
			stored[key] = value
		case bool:
			if _, isBool := value.(bool); !isBool {
				ok = false
				continue
			}
			stored[key] = value
		case []any:
			if _, isList := value.([]any); !isList {
				ok = false
				continue
			}
			stored[key] = value
		default:
			stored[key] = value
		}
	}
	return ok
}

// dropNulls removes null members from objects at any depth, including the
// objects inside lists. A null that is itself an item of a list stays.
func dropNulls(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, inner := range typed {
			if inner != nil {
				out[key] = dropNulls(inner)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, inner := range typed {
			out[i] = dropNulls(inner)
		}
		return out
	default:
		return value
	}
}

func storeClusterPermissions(sent any) []any {
	out := []any{}
	for _, entry := range asList(sent) {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		stored := map[string]any{
			"use":         item["use"] == true,
			"update":      item["update"] == true,
			"manageUsers": item["manageUsers"] == true,
		}
		// Not checked against the groups that exist, and not required.
		if group, has := item["group"].(string); has {
			stored["group"] = group
		}
		out = append(out, stored)
	}
	return out
}

// storeClusterParams is what DSS keeps of the params it is sent.
func (c *fakeClusters) storeClusterParams(clusterType string, sent any, present bool) any {
	if clusterType == clusterTypeManual {
		return map[string]any{}
	}
	if !present {
		return nil
	}
	params, _ := sent.(map[string]any)
	config, _ := params["config"].(map[string]any)
	if config == nil {
		config = map[string]any{}
	}
	return map[string]any{"config": dropNulls(config)}
}

func fakeClusterConfig(cluster map[string]any) map[string]any {
	params, _ := cluster["params"].(map[string]any)
	config, _ := params["config"].(map[string]any)
	return config
}

func (f *fakeDSS) clusterView(cluster map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range cluster {
		out[key] = value
	}
	out["canUpdateCluster"] = true
	out["canManageUsersCluster"] = true
	return out
}

// clusterUsers is what uses a cluster: every project, when the instance
// names it as the default, since a project inherits the default until told
// otherwise.
func (f *fakeDSS) clusterUsers(id string) []string {
	if forced, ok := f.clusters.usedBy[id]; ok {
		return forced
	}
	var out []string
	if def, _ := f.generalSettings["defaultK8sClusterId"].(string); def == id {
		for key := range f.projects {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

const fakeClusterMissing = "Failed to read cluster permissions"

func (f *fakeDSS) handleClusters(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/public/api/admin/clusters/"), "/")
	id, action := splitFirst(rest)

	f.mu.Lock()
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			f.mu.Unlock()
		}
	}
	defer unlock()
	c := f.clusters

	if id == "" {
		switch r.Method {
		case http.MethodGet:
			out := []any{}
			for _, cluster := range c.byID {
				out = append(out, map[string]any{
					"id": cluster["id"], "name": cluster["name"], "owner": cluster["owner"],
					"type": cluster["type"], "architecture": orDefault(cluster["architecture"], clusterArchHadoop),
					"state": cluster["state"], "usedInScenarios": 0,
					"usedInProjects":   len(f.clusterUsers(cluster["id"].(string))),
					"canUpdateCluster": true, "canManageUsersCluster": true,
				})
			}
			// In no order a caller could mistake for sorted.
			sort.Slice(out, func(i, j int) bool {
				return out[i].(map[string]any)["id"].(string) > out[j].(map[string]any)["id"].(string)
			})
			writeJSON(w, out)
		case http.MethodPost:
			var body map[string]any
			if !decodeBody(w, r, &body) {
				return
			}
			f.createCluster(w, body)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
		return
	}

	cluster, found := c.byID[id]
	if !found {
		writeErr(w, http.StatusForbidden, fakeClusterMissing)
		return
	}

	switch {
	case action == "" && r.Method == http.MethodGet:
		writeJSON(w, f.clusterView(cluster))

	case action == "" && r.Method == http.MethodPut:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		f.updateCluster(w, cluster, body)

	case action == "" && r.Method == http.MethodDelete:
		if cluster["state"] == "RUNNING" {
			c.deletedWhileRunning = append(c.deletedWhileRunning, id)
		}
		delete(c.byID, id)
		writeJSON(w, nil)

	case action == "status" && r.Method == http.MethodGet:
		usages := []any{}
		for _, key := range f.clusterUsers(id) {
			usages = append(usages, map[string]any{"projectKey": key})
		}
		writeJSON(w, map[string]any{
			"state": cluster["state"], "usages": usages, "clusterType": cluster["type"],
			"otherProjectUsagesCount": 0, "otherScenarioUsagesCount": 0,
		})

	case action == "actions/start" && r.Method == http.MethodPost:
		if cluster["state"] == "RUNNING" {
			writeErr(w, http.StatusInternalServerError, "Cannot start a cluster in RUNNING state")
			return
		}
		c.starts[id]++
		if cluster["type"] == clusterTypeManual {
			// Success, and nothing happens.
			writeJSON(w, f.clusterView(cluster))
			return
		}
		if cluster["params"] == nil {
			writeErr(w, http.StatusInternalServerError, "Internal error")
			return
		}
		config := fakeClusterConfig(cluster)
		// The plugin runs without the instance being held, and nothing the
		// instance reports meanwhile says so.
		if seconds, _ := config["startSeconds"].(float64); seconds > 0 {
			unlock()
			time.Sleep(time.Duration(seconds * float64(time.Second)))
			f.mu.Lock()
			unlocked = false
			if c.byID[id] == nil {
				writeErr(w, http.StatusForbidden, fakeClusterMissing)
				return
			}
			config = fakeClusterConfig(cluster)
		}
		if config["failStart"] == true {
			writeErr(w, http.StatusInternalServerError, "the test cluster was asked to fail on start")
			return
		}
		kubeContext, _ := config["context"].(string)
		if kubeContext == "" {
			kubeContext = "context-" + id
		}
		overrides := cluster["containerSettings"].(map[string]any)["executionConfigsGenericOverrides"].(map[string]any)
		overrides["kubeConfigPath"] = config["kubeConfigPath"]
		overrides["kubeCtlContext"] = kubeContext
		override := cluster["overrideContainerSettings"].(map[string]any)
		override["enabled"] = true
		override["properties"] = true
		token, _ := config["token"].(string)
		cluster["data"] = map[string]any{"startedFor": id, "startedAs": cluster["name"], "sawToken": token != ""}
		cluster["state"] = "RUNNING"
		writeJSON(w, f.clusterView(cluster))

	case action == "actions/stop" && r.Method == http.MethodPost:
		if cluster["state"] != "RUNNING" {
			writeErr(w, http.StatusInternalServerError, "Cannot stop a cluster in "+cluster["state"].(string)+" state")
			return
		}
		c.stops[id]++
		if fakeClusterConfig(cluster)["failStop"] == true {
			writeErr(w, http.StatusInternalServerError, "the test cluster was asked to fail on stop")
			return
		}
		// The plugin is handed the name the cluster has now, not the one it
		// was started under.
		if data, _ := cluster["data"].(map[string]any); fakeClusterConfig(cluster)["foundByName"] == true && data["startedAs"] != cluster["name"] {
			writeErr(w, http.StatusInternalServerError, "no cluster under the name it has now")
			return
		}
		cluster["state"] = "NONE"
		// Deleting is the default. Only an explicit terminate=false keeps
		// the cluster.
		if terminate, err := strconv.ParseBool(r.URL.Query().Get("terminate")); err != nil || terminate {
			delete(c.byID, id)
		}
		writeJSON(w, f.clusterView(cluster))

	default:
		writeErr(w, http.StatusNotFound, "unhandled "+r.Method+" "+r.URL.Path)
	}
}

func orDefault(v any, fallback string) any {
	if v == nil {
		return fallback
	}
	return v
}

func (f *fakeDSS) createCluster(w http.ResponseWriter, body map[string]any) {
	c := f.clusters
	name, _ := body["name"].(string)
	clusterType, _ := body["type"].(string)
	if clusterType != clusterTypeManual && !c.types[clusterType] {
		writeErr(w, http.StatusBadRequest, "Could not parse a Cluster from request body")
		return
	}
	if name == "" {
		writeErr(w, http.StatusInternalServerError, "The cluster must have a name")
		return
	}

	// A plugin type has one architecture and it wins. A manual cluster with
	// none is a Hadoop one, and with one DSS does not have is stored with
	// none at all.
	var architecture any
	switch sent, _ := body["architecture"].(string); {
	case clusterType != clusterTypeManual:
		architecture = clusterArchKubernetes
	case body["architecture"] == nil:
		architecture = clusterArchHadoop
	case sent == clusterArchKubernetes || sent == clusterArchHadoop:
		architecture = sent
	}
	if architecture == clusterArchKubernetes && !fakeKubernetesClusterName.MatchString(name) {
		writeErr(w, http.StatusInternalServerError, "The cluster name is not valid for Kubernetes (must conform to [a-zA-Z0-9-]+ )")
		return
	}

	// A name already taken is not refused. The new cluster gets another id.
	id := fakeClusterIDUnsafe.ReplaceAllString(name, "_")
	for n := 1; c.byID[id] != nil; n++ {
		id = fakeClusterIDUnsafe.ReplaceAllString(name, "_") + "_" + strconv.Itoa(n)
	}

	params, hasParams := body["params"]
	cluster := fakeClusterDefaults()
	cluster["id"] = id
	cluster["name"] = name
	cluster["type"] = clusterType
	cluster["architecture"] = architecture
	cluster["params"] = c.storeClusterParams(clusterType, params, hasParams)
	cluster["state"] = "NONE"
	// Whoever made it owns it. An owner in the body is ignored.
	cluster["owner"] = "api:fakekeyid"
	cluster["origin"] = map[string]any{"type": "MANUAL", "identifier": "api:fakekeyid", "ownedByScenario": false}
	cluster["usableByAll"] = body["usableByAll"] == true
	cluster["permissions"] = storeClusterPermissions(body["permissions"])
	c.byID[id] = cluster
	writeJSON(w, cluster)
}

func (f *fakeDSS) updateCluster(w http.ResponseWriter, cluster, body map[string]any) {
	c := f.clusters
	clusterType, _ := cluster["type"].(string)

	if sent, _ := body["type"].(string); sent != "" && sent != clusterTypeManual && !c.types[sent] {
		writeErr(w, http.StatusBadRequest, "Could not parse a Cluster from request body")
		return
	}
	// One left out reads as the default, which is not what a Kubernetes
	// cluster has, so a partial document is refused on this ground.
	sentArchitecture := orDefault(body["architecture"], clusterArchHadoop)
	if sentArchitecture != orDefault(cluster["architecture"], clusterArchHadoop) {
		writeErr(w, http.StatusInternalServerError, "The cluster architecture cannot be changed")
		return
	}

	settings, ok := storeClusterSettings(body)
	if !ok {
		writeErr(w, http.StatusBadRequest, "Could not parse a Cluster from request body")
		return
	}

	params, hasParams := body["params"]
	stored := c.storeClusterParams(clusterType, params, hasParams)
	if cluster["state"] == "RUNNING" && clusterType != clusterTypeManual {
		before, _ := json.Marshal(cluster["params"])
		after, _ := json.Marshal(stored)
		if string(before) != string(after) {
			c.refusedSetupChanges++
			writeErr(w, http.StatusInternalServerError, "The setup of a running cluster cannot be modified")
			return
		}
	}

	for group, value := range settings {
		cluster[group] = value
	}
	cluster["params"] = stored
	// Not checked: not for uniqueness, and not against what a new cluster
	// could be called.
	if name, has := body["name"].(string); has {
		cluster["name"] = name
	}
	// Not checked against the users that exist.
	if owner, has := body["owner"].(string); has {
		cluster["owner"] = owner
	}
	cluster["usableByAll"] = body["usableByAll"] == true
	cluster["permissions"] = storeClusterPermissions(body["permissions"])
	// A manual cluster's state is whatever the document says. A plugin
	// cluster's is DSS's own, and so is what its start returned.
	if state, has := body["state"].(string); has && clusterType == clusterTypeManual {
		cluster["state"] = state
	}
	writeJSON(w, f.clusterView(cluster))
}
