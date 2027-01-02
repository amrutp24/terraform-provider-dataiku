package provider

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
)

// fakeDSS is an in-memory stand-in for a DSS instance. It implements just
// enough of the public API for the acceptance tests to drive a real terraform
// binary through create, read, update, import and destroy without needing an
// instance to point at.
type fakeDSS struct {
	mu sync.Mutex

	projects    map[string]map[string]any
	permissions map[string]map[string]any
	variables   map[string]map[string]any
	groups      map[string]map[string]any
	users       map[string]map[string]any
	connections map[string]map[string]any
	codeEnvs    map[string]map[string]any
	scenarios   map[string]map[string]any
	payloads    map[string]string

	// apiKeys holds global API key definitions by id, and apiKeySecrets the
	// secret of each. They are kept apart because DSS keeps them apart: the
	// secret is given out once and is in no document a read returns.
	apiKeys       map[string]map[string]any
	apiKeySecrets map[string]string

	// plugins is what GET /plugins/ lists, by id, and pluginSettings each
	// one's settings document. futures are the tasks DSS runs for installs,
	// deletes and code environment builds.
	plugins        map[string]map[string]any
	pluginSettings map[string]map[string]any
	futures        map[string]fakeFuture
	futureSeq      int

	// How often the provider asked for an update from the store and for a
	// rebuild of a plugin's code environment. Neither leaves a trace a read
	// can see, so the tests count the calls.
	pluginStoreUpdates   int
	pluginCodeEnvUpdates int

	// unmodelledFieldDropped records whether an update ever wrote back a
	// document that lost a field the provider does not model.
	unmodelledFieldDropped bool

	// installedInterpreters is what this pretend host has. Asking for anything
	// else registers the environment and then fails to build it, which is what
	// a real instance does.
	installedInterpreters map[string]bool

	// failedCodeEnvs maps an environment DSS accepted but could not build to
	// its build log.
	failedCodeEnvs map[string]string
	// codeEnvBuildTime is how long a package install takes. DSS spends it in
	// pip and, for an environment built for containers, in docker.
	codeEnvBuildTime time.Duration
	// packageInstalls counts the installs asked for, by environment, and
	// futuresCollected the tasks whose result somebody came back for.
	packageInstalls  map[string]int
	futuresCollected int

	// licensedProfiles is what /admin/licensing/status reports. A real
	// instance accepts only these as a user's profile, and corrupts itself
	// permanently if given anything else.
	licensedProfiles []string

	// fallbackProfile is what /admin/licensing/status reports under the same
	// limits object, and it is the field that decides whether an unlicensed
	// profile is dangerous. A licensed instance sets it and maps unknown
	// profiles onto it; an unlicensed one leaves it empty and stores a profile
	// it cannot resolve, which is the state that breaks the instance for good.
	// Empty here means "no licence".
	fallbackProfile string

	// generalSettings is the instance-wide document containerized execution
	// lives inside.
	generalSettings map[string]any

	// The sign-on documents live inside generalSettings, as they do on a real
	// instance. See fakedss_signon_test.go.
	ldapLicensed  bool
	signOnWrites  int
	signOnSecrets map[string]string

	// pluginSecrets is the plain text of each preset secret that reached the
	// instance, by plugin, parameter set type, preset and parameter.
	pluginSecrets      map[string]string
	pluginSecretWrites int

	// personalAPIKeys holds every user's personal keys by id, secret
	// included. See fakedss_personalkeys_test.go.
	personalAPIKeys map[string]map[string]any

	// generalSettingsWrites counts accepted writes of the whole document.
	generalSettingsWrites int

	globalVariables map[string]any

	clusters *fakeClusters
}

// containerConfigKnownFields is what this pretend DSS understands in a
// container configuration. Anything else is dropped on write, silently and
// with a 200, which is what a real instance does: send createNamespace at the
// top level of an execution config instead of inside kubernetesRuntimeConfig
// and DSS stores nothing and reports success.
//
// The two lists do not take the same fields, which is not obvious and cost a
// failing apply against a real instance to find. An execution config carries
// "type": "KUBERNETES". A build config has no type at all: it is described by
// baseImageType and imageBuilderType, and a type sent to one is dropped like
// any other unrecognised field. An earlier version of this fake accepted type
// for both, so the suite passed while a real instance refused.
var containerConfigKnownFields = map[string]map[string]bool{
	"buildConfigs": {
		"name": true, "baseImageType": true, "imageBuilderType": true,
		"dockerBuilderConfig": true, "dkuInClusterBuilderConfig": true,
		"openshiftBuilderConfig": true, "properties": true, "isFinal": true,
	},
	"executionConfigs": {
		"name": true, "type": true, "imageBuildConfig": true, "usableBy": true,
		"allowedGroups": true, "workloadType": true,
		"kubernetesRuntimeConfig": true, "dockerRuntimeConfig": true,
		"properties": true, "isFinal": true,
	},
}

// stockGroup is one of the groups a fresh DSS instance ships with, as
// GET /admin/groups/ reports it.
func stockGroup(name string, admin bool) map[string]any {
	return map[string]any{
		"name":              name,
		"sourceType":        "LOCAL",
		"admin":             admin,
		"mayCreateProjects": admin,
		"ldapGroupNames":    []any{},
		"azureADGroupNames": []any{},
		// An ability this provider version does not model.
		"mayUseSomeFutureFeature": true,
	}
}

func newFakeDSS(t *testing.T) (*fakeDSS, string) {
	t.Helper()

	f := &fakeDSS{
		projects:    map[string]map[string]any{},
		permissions: map[string]map[string]any{},
		variables:   map[string]map[string]any{},
		// The groups a stock DSS instance ships with. They are here because
		// the suite's orphan sweep selects groups by the shape of their name,
		// and a fake with no instance groups of its own cannot show that the
		// sweep leaves them alone.
		groups: map[string]map[string]any{
			"administrators": stockGroup("administrators", true),
			"data_team":      stockGroup("data_team", false),
			"readers":        stockGroup("readers", false),
		},
		users:       map[string]map[string]any{},
		connections: map[string]map[string]any{},
		codeEnvs:    map[string]map[string]any{},
		scenarios:   map[string]map[string]any{},
		payloads:    map[string]string{},

		apiKeys:       map[string]map[string]any{},
		apiKeySecrets: map[string]string{},

		// A fresh instance is not empty: it ships with plugins of its own.
		plugins: map[string]map[string]any{
			"builtin-macros":    builtinPlugin("builtin-macros", "Built-in macros"),
			"project-standards": builtinPlugin("project-standards", "Project Standards Built-In Checks"),
		},
		pluginSettings: map[string]map[string]any{},
		pluginSecrets:  map[string]string{},

		personalAPIKeys: map[string]map[string]any{},

		futures: map[string]fakeFuture{},

		installedInterpreters: map[string]bool{
			"PYTHON39": true, "PYTHON311": true, "PYTHON312": true,
		},
		failedCodeEnvs:  map[string]string{},
		packageInstalls: map[string]int{},
		// A licensed instance defines several. The tests take the first of
		// these as their profile, so the fake offers more than one.
		licensedProfiles: []string{"DESIGNER", "READER", "NONE"},
		fallbackProfile:  "DESIGNER",

		signOnSecrets:   map[string]string{},
		globalVariables: map[string]any{},
		clusters:        newFakeClusters(),

		generalSettings: map[string]any{
			// A field the provider does not model, to prove a read-modify-write
			// cycle does not drop the rest of the document.
			"ldapSettings":    signOnDefaults("ldapSettings"),
			"ssoSettings":     signOnDefaults("ssoSettings"),
			"azureADSettings": signOnDefaults("azureADSettings"),
			// Present because a real instance always carries it, whatever it is
			// set to. The value here is a starting point for tests, not a claim
			// about what DSS ships with.
			"useImplicitK8sCluster": false,
			"containerSettings": map[string]any{
				"buildConfigs":     []any{},
				"executionConfigs": []any{},
			},
		},
	}
	for key, value := range fakeGeneralSettingsDefaults() {
		f.generalSettings[key] = value
	}
	// The cluster plugin a real test instance carries, for its parameter sets.
	f.installPlugin("eks-clusters", "1.6.0")

	server := httptest.NewServer(f.handler())
	t.Cleanup(server.Close)
	return f, server.URL
}

func (f *fakeDSS) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/public/api/auth/info", f.handleAuthInfo)
	mux.HandleFunc("/public/api/projects/", f.handleProjects)
	mux.HandleFunc("/public/api/admin/groups/", f.handleGroups)
	mux.HandleFunc("/public/api/admin/users/", f.handleUsers)
	mux.HandleFunc("/public/api/admin/connections/", f.handleConnections)
	mux.HandleFunc("/public/api/admin/code-envs/", f.handleCodeEnvs)
	mux.HandleFunc("/public/api/admin/general-settings/", f.handleGeneralSettings)
	mux.HandleFunc("/public/api/admin/licensing/status", f.handleLicensingStatus)
	mux.HandleFunc("/public/api/admin/iam/", f.handleSignOnSettings)
	mux.HandleFunc("/public/api/admin/variables/", f.handleGlobalVariables)
	mux.HandleFunc("/public/api/admin/clusters/", f.handleClusters)
	mux.HandleFunc("/public/api/admin/global-api-keys/", f.handleGlobalAPIKeys)
	mux.HandleFunc("/public/api/admin/personal-api-keys/", f.handleAdminPersonalAPIKeys)
	mux.HandleFunc("/public/api/personal-api-keys/", f.handlePersonalAPIKey)
	mux.HandleFunc("/public/api/plugins/", f.handlePlugins)
	mux.HandleFunc("/public/api/futures/", f.handleFutures)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "unhandled "+r.Method+" "+r.URL.Path)
	})
	return mux
}

// handleLicensingStatus reports which user profiles the licence defines.
//
// The provider reads this before writing a user, because a profile the
// instance does not define is stored and then breaks every later project
// create, user edit and user delete, with no way back. The shape here matches
// an unlicensed DSS 15.0.0, which defines exactly one profile.
func (f *fakeDSS) handleLicensingStatus(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	profiles := map[string]any{}
	for _, name := range f.licensedProfiles {
		profiles[name] = map[string]any{"profile": name}
	}
	writeJSON(w, map[string]any{
		"limits": map[string]any{
			"licensedProfiles": profiles,
			"fallbackProfile":  f.fallbackProfile,
		},
	})
}

func (f *fakeDSS) handleAuthInfo(w http.ResponseWriter, r *http.Request) {
	// DSS expects the API key as the basic-auth username with an empty
	// password, so reject anything else to keep the provider honest.
	user, pass, ok := r.BasicAuth()
	if !ok || user == "" || pass != "" {
		writeErr(w, http.StatusUnauthorized, "bad credentials")
		return
	}
	// And the key has to be one that exists, so a test can tell a key that
	// works from one that was deleted.
	f.mu.Lock()
	known := f.authenticates(user)
	f.mu.Unlock()
	if !known {
		writeErr(w, http.StatusUnauthorized, "bad credentials")
		return
	}
	writeJSON(w, map[string]any{"authIdentifier": "admin", "admin": true})
}

func (f *fakeDSS) handleProjects(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/public/api/projects/")

	f.mu.Lock()
	defer f.mu.Unlock()

	if rest == "" {
		switch r.Method {
		case http.MethodPost:
			var body map[string]any
			if !decodeBody(w, r, &body) {
				return
			}
			key, _ := body["projectKey"].(string)
			tags := sortedTags(body["tags"])
			f.projects[key] = map[string]any{
				"label":       body["name"],
				"description": orEmpty(body["description"]),
				"shortDesc":   "",
				"tags":        tags,
				// A field the provider does not model, to prove updates
				// preserve it.
				"checklists": map[string]any{"checklists": []any{}},
			}
			f.permissions[key] = map[string]any{"owner": body["owner"], "permissions": []any{}}
			f.variables[key] = map[string]any{"standard": map[string]any{}, "local": map[string]any{}}
			_, _ = w.Write([]byte(`"` + key + `"`))
		case http.MethodGet:
			out := []any{}
			for key, p := range f.projects {
				out = append(out, map[string]any{
					"projectKey": key,
					"label":      p["label"],
					"ownerLogin": f.permissions[key]["owner"],
					"shortDesc":  p["shortDesc"],
					"tags":       p["tags"],
				})
			}
			writeJSON(w, out)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "bad method")
		}
		return
	}

	key, sub := splitFirst(strings.TrimSuffix(rest, "/"))
	if _, ok := f.projects[key]; !ok {
		// Not a 404. DSS 15.2.0 answers a missing project, and anything
		// asked of one, with a 403 and this message, whoever is asking.
		writeErr(w, http.StatusForbidden, "Failed to read project permissions")
		return
	}

	switch {
	case sub == "metadata" && r.Method == http.MethodGet:
		writeJSON(w, f.projects[key])
	case sub == "metadata" && r.Method == http.MethodPut:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		if _, ok := body["checklists"]; !ok {
			f.unmodelledFieldDropped = true
		}
		body["tags"] = sortedTags(body["tags"])
		f.projects[key] = body
		w.WriteHeader(http.StatusOK)
	case sub == "permissions" && r.Method == http.MethodGet:
		writeJSON(w, f.permissions[key])
	case sub == "permissions" && r.Method == http.MethodPut:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		if !storeProjectPermissions(w, body) {
			return
		}
		f.permissions[key] = body
		w.WriteHeader(http.StatusOK)
	case sub == "variables" && r.Method == http.MethodGet:
		writeJSON(w, f.variables[key])
	case sub == "variables" && r.Method == http.MethodPut:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		f.variables[key] = body
		w.WriteHeader(http.StatusOK)
	case strings.HasPrefix(sub, "scenarios"):
		f.handleScenarios(w, r, key, strings.TrimPrefix(strings.TrimPrefix(sub, "scenarios"), "/"))
	case sub == "" && r.Method == http.MethodDelete:
		delete(f.projects, key)
		delete(f.permissions, key)
		delete(f.variables, key)
		writeJSON(w, map[string]any{"hasResult": true})
	default:
		writeErr(w, http.StatusNotFound, "unhandled "+r.Method+" "+r.URL.Path)
	}
}

func (f *fakeDSS) handleGroups(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/public/api/admin/groups/")

	f.mu.Lock()
	defer f.mu.Unlock()

	if name == "" {
		switch r.Method {
		case http.MethodPost:
			var body map[string]any
			if !decodeBody(w, r, &body) {
				return
			}
			n, _ := body["name"].(string)
			body["admin"] = false
			body["mayCreateProjects"] = false
			// Real DSS returns these as arrays, not strings.
			body["ldapGroupNames"] = []any{}
			body["azureADGroupNames"] = []any{}
			// An ability this provider version does not model.
			body["mayUseSomeFutureFeature"] = true
			f.groups[n] = body
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			out := []any{}
			for _, g := range f.groups {
				out = append(out, g)
			}
			writeJSON(w, out)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "bad method")
		}
		return
	}

	g, ok := f.groups[name]
	if !ok {
		writeErr(w, http.StatusNotFound, "No such group: "+name)
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, g)
	case http.MethodPut:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		if body["mayUseSomeFutureFeature"] != true {
			f.unmodelledFieldDropped = true
		}
		f.groups[name] = body
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		delete(f.groups, name)
		w.WriteHeader(http.StatusOK)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "bad method")
	}
}

func (f *fakeDSS) handleUsers(w http.ResponseWriter, r *http.Request) {
	login := strings.TrimPrefix(r.URL.Path, "/public/api/admin/users/")

	f.mu.Lock()
	defer f.mu.Unlock()

	if login == "" {
		switch r.Method {
		case http.MethodPost:
			var body map[string]any
			if !decodeBody(w, r, &body) {
				return
			}
			l, _ := body["login"].(string)
			// DSS never returns the password.
			delete(body, "password")
			body["enabled"] = true
			body["userProperties"] = map[string]any{"team": "analytics"}
			// Creating a user through the public API makes DSS create a second
			// group nobody asked for, named <login>-<creator>-<random>, with
			// its admin flag set, and put the user in it. Deleting the user
			// does not delete the group, so every user the suite creates leaks
			// one. The fake leaks them too: a sweep only ever exercised
			// against a real instance is a sweep nobody runs.
			attached := l + "-admin-" + strings.ToLower(acctest.RandStringFromCharSet(8, acctest.CharSetAlpha))
			f.groups[attached] = stockGroup(attached, true)
			body["groups"] = append(asList(body["groups"]), attached)
			f.users[l] = body
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			out := []any{}
			for _, u := range f.users {
				out = append(out, u)
			}
			writeJSON(w, out)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "bad method")
		}
		return
	}

	u, ok := f.users[login]
	if !ok {
		writeErr(w, http.StatusNotFound, "No such user: "+login)
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, u)
	case http.MethodPut:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		// With no licence there is no fallback profile, and DSS cannot build
		// its answer for a user whose profile the licence does not define. On
		// a new DSS 15.2 that is the admin user itself, which arrives as
		// DATA_SCIENTIST: any edit of it is a 500, one that changes nothing
		// included. The instance carries on working otherwise.
		if held, _ := u["userProfile"].(string); f.fallbackProfile == "" && !slices.Contains(f.licensedProfiles, held) {
			writeErr(w, http.StatusInternalServerError, `Internal error, caused by: NullPointerException: `+
				`Cannot read field "profile" because the return value of `+
				`"com.dataiku.dip.server.services.licensing.LicenseEnforcementService.getUserProfileByNameOrFallback(String)" is null`)
			return
		}
		if _, ok := body["userProperties"]; !ok {
			f.unmodelledFieldDropped = true
		}
		delete(body, "password")
		f.users[login] = body
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		delete(f.users, login)
		w.WriteHeader(http.StatusOK)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "bad method")
	}
}

func (f *fakeDSS) handleConnections(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/public/api/admin/connections/")

	f.mu.Lock()
	defer f.mu.Unlock()

	if name == "" {
		switch r.Method {
		case http.MethodPost:
			var body map[string]any
			if !decodeBody(w, r, &body) {
				return
			}
			n, _ := body["name"].(string)
			f.connections[n] = body
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			writeJSON(w, f.connections)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "bad method")
		}
		return
	}

	c, ok := f.connections[name]
	if !ok {
		// Not a 404 either: DSS 15.2.0 answers 400, with the name quoted on
		// GET and PUT and bare on DELETE.
		if r.Method == http.MethodDelete {
			writeErr(w, http.StatusBadRequest, "Connection "+name+" does not exist")
		} else {
			writeErr(w, http.StatusBadRequest, "Connection '"+name+"' does not exist")
		}
		return
	}

	switch r.Method {
	case http.MethodGet:
		// DSS redacts secrets when reading a connection back.
		redacted := map[string]any{}
		for k, v := range c {
			redacted[k] = v
		}
		if params, ok := c["params"].(map[string]any); ok {
			copied := map[string]any{}
			for k, v := range params {
				if k == "password" {
					v = ""
				}
				// A model provider key is not blanked like a password. DSS
				// 15.2.0 returns it encrypted, 73 characters starting "e:AE",
				// and a connection made with write-only parameters stores
				// whatever comes back here, so a fake that answered in clear
				// would put the key in state where the real thing does not.
				if k == "apiKey" {
					if plain, ok := v.(string); ok && plain != "" {
						v = fakeEncrypted(plain)
					}
				}
				copied[k] = v
			}
			redacted["params"] = copied
		}
		writeJSON(w, redacted)
	case http.MethodPut:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		// A key that comes back in the encrypted form this instance gave
		// out is the key it already holds. Reading a connection, changing
		// one field and writing it all back is how Dataiku's own client
		// edits one, so DSS has to accept its own ciphertext.
		if held, ok := c["params"].(map[string]any); ok {
			if sent, ok := body["params"].(map[string]any); ok {
				plain, _ := held["apiKey"].(string)
				if got, _ := sent["apiKey"].(string); plain != "" && got == fakeEncrypted(plain) {
					sent["apiKey"] = plain
				}
			}
		}
		f.connections[name] = body
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		delete(f.connections, name)
		w.WriteHeader(http.StatusOK)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "bad method")
	}
}

// storedConnectionPassword reports the password the instance actually holds,
// which is how the tests check that an update did not wipe a secret.
func (f *fakeDSS) storedConnectionPassword(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	conn, ok := f.connections[name]
	if !ok {
		return ""
	}
	params, ok := conn["params"].(map[string]any)
	if !ok {
		return ""
	}
	pwd, _ := params["password"].(string)
	return pwd
}

// fakeEncrypted is what the fake returns in place of a model provider key.
func fakeEncrypted(plain string) string {
	return fmt.Sprintf("e:AES:%x", sha256.Sum256([]byte(plain)))
}

// storedConnectionParam reports one parameter of a connection as the
// instance holds it, before any redaction a read would apply.
func (f *fakeDSS) storedConnectionParam(name, param string) any {
	f.mu.Lock()
	defer f.mu.Unlock()

	conn, ok := f.connections[name]
	if !ok {
		return nil
	}
	params, ok := conn["params"].(map[string]any)
	if !ok {
		return nil
	}
	return params[param]
}

func (f *fakeDSS) projectCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.projects)
}

// groupNames returns every group the instance holds, sorted.
func (f *fakeDSS) groupNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]string, 0, len(f.groups))
	for name := range f.groups {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// attachedGroups returns the groups the fake created for a login the way DSS
// does, whether or not that login still exists.
func (f *fakeDSS) attachedGroups(login string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := []string{}
	for name := range f.groups {
		if strings.HasPrefix(name, login+"-admin-") {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func (f *fakeDSS) droppedUnmodelledField() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.unmodelledFieldDropped
}

func splitFirst(s string) (string, string) {
	parts := strings.SplitN(s, "/", 2)
	if len(parts) == 1 {
		return parts[0], ""
	}
	return parts[0], parts[1]
}

// handleGeneralSettings serves the document containerized execution lives in.
//
// The write path deliberately reproduces two behaviours that make a typed
// Terraform resource unsafe here: DSS drops fields it does not recognise
// without saying so, and it adds a pile of its own defaults.
func (f *fakeDSS) handleGeneralSettings(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, f.generalSettings)
	case http.MethodPut:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}

		container, _ := body["containerSettings"].(map[string]any)
		if container == nil {
			writeErr(w, http.StatusBadRequest, "containerSettings missing")
			return
		}

		// An execution config must name a build config that exists. This is
		// the one thing a real instance rejects outright rather than ignoring.
		buildNames := map[string]bool{}
		for _, entry := range asList(container["buildConfigs"]) {
			if item, ok := entry.(map[string]any); ok {
				if name, _ := item["name"].(string); name != "" {
					buildNames[name] = true
				}
			}
		}
		for _, entry := range asList(container["executionConfigs"]) {
			item, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			ref, _ := item["imageBuildConfig"].(string)
			if ref != "" && !buildNames[ref] {
				writeErr(w, http.StatusBadRequest,
					"One of the container execution configurations references an unknown image build configuration.")
				return
			}
		}

		for _, kind := range []string{"buildConfigs", "executionConfigs"} {
			stored := []any{}
			for _, entry := range asList(container[kind]) {
				item, ok := entry.(map[string]any)
				if !ok {
					continue
				}
				stored = append(stored, storeContainerConfig(item, kind))
			}
			container[kind] = stored
		}

		if field := generalSettingsTypeMismatch(body, f.generalSettings, ""); field != "" {
			writeErr(w, http.StatusBadRequest, generalSettingsParseError)
			return
		}

		dropUnknownSettings(body, f.generalSettings)
		storeGeneralSettings(body, f.generalSettings)

		f.generalSettings = body
		f.generalSettingsWrites++
		w.WriteHeader(http.StatusOK)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "bad method")
	}
}

// settingsRecognisedWhileAbsent lists fields a real instance understands but
// does not store until something sets them, keyed by the object they belong to.
// Without this the rule below would treat the first write of one of them as a
// field DSS has never heard of.
var settingsRecognisedWhileAbsent = map[string]map[string]bool{
	"": {
		"defaultK8sClusterId": true,
	},
	"containerSettings": {
		"defaultExecutionConfig":                          true,
		"defaultExecutionConfigForVisualRecipesWorkloads": true,
		"defaultExecutionConfigForExporters":              true,
	},
}

// dropUnknownSettings removes keys the instance does not recognise, silently,
// exactly as a real one does.
//
// PUT a general settings document carrying a key DSS has never heard of and it
// answers 200, stores everything else, and leaves that key out. Verified
// against DSS 15 by sending an invented top-level field and reading the
// document back. The rule here is that the document DSS already holds defines
// what it recognises, which is what makes a misspelled or relocated field name
// fail a test rather than pass one.
func dropUnknownSettings(sent, current map[string]any) {
	prune(sent, current, "")
	sentContainer, sentOK := sent["containerSettings"].(map[string]any)
	currentContainer, currentOK := current["containerSettings"].(map[string]any)
	if sentOK && currentOK {
		prune(sentContainer, currentContainer, "containerSettings")
	}
}

func prune(sent, current map[string]any, object string) {
	for key := range sent {
		if _, known := current[key]; known {
			continue
		}
		if settingsRecognisedWhileAbsent[object][key] {
			continue
		}
		delete(sent, key)
	}
}

func asList(v any) []any {
	out, _ := v.([]any)
	return out
}

// storeContainerConfig keeps only the fields DSS understands and fills in the
// defaults it adds, matching what a real instance returns after a write.
func storeContainerConfig(sent map[string]any, kind string) map[string]any {
	known := containerConfigKnownFields[kind]
	out := map[string]any{}
	for k, v := range sent {
		if known[k] {
			out[k] = v
		}
		// Everything else is discarded, exactly as DSS does, with no error.
	}

	if _, ok := out["properties"]; !ok {
		out["properties"] = []any{}
	}
	if _, ok := out["isFinal"]; !ok {
		out["isFinal"] = false
	}

	if kind == "executionConfigs" {
		if _, ok := out["workloadType"]; !ok {
			out["workloadType"] = "ANY"
		}
		if _, ok := out["kubernetesRuntimeConfig"]; !ok {
			out["kubernetesRuntimeConfig"] = map[string]any{"createNamespace": false}
		}
		out["DKU_TMPDIR"] = "/tmp"
	} else {
		if _, ok := out["baseImageType"]; !ok {
			out["baseImageType"] = "EXEC"
		}
		if _, ok := out["imageBuilderType"]; !ok {
			out["imageBuilderType"] = "DOCKER"
		}
		out["dockerBuilderConfig"] = map[string]any{"dockerTLSVerify": false}
	}

	return out
}

func orEmpty(v any) any {
	if v == nil {
		return ""
	}
	return v
}

// sortedTags mimics DSS, which stores tags as a set and hands them back in its
// own order rather than the order they were written in. Returning them verbatim
// let a real bug through: tags were modelled as an ordered list, so configuring
// ["terraform", "smoke-test"] against a real instance failed apply with
// ".tags[0]: was terraform, but now smoke-test". Sorting here means the fake
// disagrees about order the same way a real instance does.
func sortedTags(v any) []any {
	raw, _ := v.([]any)
	if raw == nil {
		return []any{}
	}

	strs := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			// Not a string, so not something DSS would sort; hand it all back
			// untouched rather than guessing.
			return raw
		}
		strs = append(strs, s)
	}
	sort.Strings(strs)

	out := make([]any, len(strs))
	for i, s := range strs {
		out[i] = s
	}
	return out
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// writeJSONBody writes a body after the caller has already set the status.
func writeJSONBody(w http.ResponseWriter, v any) {
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": message})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed body: "+err.Error())
		return false
	}
	return true
}

// handleCodeEnvs mirrors how DSS stores a code environment: most settings live
// under "desc", and a few are mirrored at the top level.
func (f *fakeDSS) handleCodeEnvs(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/public/api/admin/code-envs/")

	f.mu.Lock()
	defer f.mu.Unlock()

	if rest == "" {
		out := []any{}
		for _, e := range f.codeEnvs {
			out = append(out, e)
		}
		writeJSON(w, out)
		return
	}

	lang, remainder := splitFirst(strings.TrimSuffix(rest, "/"))
	name, sub := splitFirst(remainder)
	key := lang + "/" + name

	if sub == "packages" && r.Method == http.MethodPost {
		if _, ok := f.codeEnvs[key]; !ok {
			writeErr(w, http.StatusNotFound, "No such code env: "+key)
			return
		}
		f.packageInstalls[key]++

		// A package pip cannot find fails the build, and DSS says so inside a
		// result that arrives with a success status.
		spec, _ := f.codeEnvs[key]["specPackageList"].(string)
		result := map[string]any{"messages": map[string]any{
			"messages": []any{map[string]any{
				"severity": "SUCCESS", "isFatal": false, "code": "INFO_CODEENV_UPDATE_SUCCESS",
				"message": "Environment update success: Code env '" + key + "' built with success",
			}},
			"maxSeverity": "SUCCESS", "anyMessage": true, "success": true,
			"warning": false, "error": false, "fatal": false,
		}}
		if strings.Contains(spec, "doesnotexist") {
			result = map[string]any{"messages": map[string]any{
				"messages": []any{map[string]any{
					"severity": "ERROR", "isFatal": true, "code": "ERR_CODEENV_UPDATE_FAILED",
					"title":   "Environment update failed",
					"details": "Failed to install pip packages (exit code: 1)",
					"message": "Environment update failed: Failed to install pip packages (exit code: 1)",
				}},
				"maxSeverity": "ERROR", "anyMessage": true, "success": false,
				"warning": false, "error": true, "fatal": true,
			}}
		}

		// Asked not to wait, DSS answers at once with a task to poll.
		if r.URL.Query().Get("wait") == "false" {
			started := f.startFuture(fakeFuture{result: result, readyAt: time.Now().Add(f.codeEnvBuildTime)})
			writeJSON(w, started)
			return
		}

		// Otherwise it holds the request open until the build is over, however
		// long that is and whatever the caller's patience.
		wait := f.codeEnvBuildTime
		f.mu.Unlock()
		time.Sleep(wait)
		f.mu.Lock()
		writeJSON(w, result)
		return
	}

	// Logs outlive a failed build: they are the only place DSS records why it
	// failed, so they answer for an environment that no longer exists.
	if logText, failed := f.failedCodeEnvs[key]; failed || f.codeEnvs[key] != nil {
		logName := "createPythonEnv.log"
		switch {
		case sub == "logs" && r.Method == http.MethodGet:
			if !failed {
				writeJSON(w, []any{})
				return
			}
			writeJSON(w, []any{map[string]any{"name": logName, "size": len(logText)}})
			return
		case sub == "logs/"+logName && r.Method == http.MethodGet:
			if !failed {
				writeErr(w, http.StatusNotFound, "No such log")
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(logText))
			return
		}
	}

	// An environment DSS accepted but could not build is absent from disk, and
	// reads for it fail on the descriptor that was never written.
	if _, failed := f.failedCodeEnvs[key]; failed {
		writeErr(w, http.StatusInternalServerError,
			"Not a file: /"+strings.ToLower(lang)+"/"+name+"/desc.json")
		return
	}

	switch r.Method {
	case http.MethodPost:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		// A name that is taken is refused, with a 500.
		if _, exists := f.codeEnvs[key]; exists {
			writeErr(w, http.StatusInternalServerError, lang+" env "+name+" already exists")
			return
		}
		interpreter, _ := body["pythonInterpreter"].(string)
		if interpreter == "" {
			interpreter = "PYTHON39"
		}
		// DSS registers the environment and then builds a virtualenv, and the
		// call returns after the first. An interpreter the host does not have
		// fails the build, so the request still succeeds and every later read
		// of the environment does not.
		if lang == "PYTHON" && !f.installedInterpreters[interpreter] {
			binary := "python3." + strings.TrimPrefix(interpreter, "PYTHON3")
			f.failedCodeEnvs[key] = strings.Join([]string{
				"*********************************************************",
				"*",
				"* create empty env",
				"*",
				"* command : /opt/dataiku/scripts/_create-virtualenv.sh -p " + binary + " " + name,
				"*",
				"*********************************************************",
				"/opt/dataiku/scripts/_create-virtualenv.sh: line 17: " + binary + ": command not found",
			}, "\n")
			writeJSON(w, map[string]any{"envName": name})
			return
		}
		f.codeEnvs[key] = map[string]any{
			"envName":         name,
			"envLang":         lang,
			"deploymentMode":  body["deploymentMode"],
			"specPackageList": "",
			"usableByAll":     true,
			// A new environment builds for every container configuration, and
			// carries an empty selection list alongside that flag. Both start
			// present, as they do on a real instance, so that a read finds them
			// rather than falling back to a zero value the provider invented.
			"allContainerConfs": true,
			"containerConfs":    []any{},
			// The Spark pair defaults the other way round: a new environment
			// builds for every container configuration but for no Spark one.
			"allSparkKubernetesConfs": false,
			"sparkKubernetesConfs":    []any{},
			"desc": map[string]any{
				"pythonInterpreter":       interpreter,
				"conda":                   body["conda"] == true,
				"deploymentMode":          body["deploymentMode"],
				"installCorePackages":     false,
				"corePackagesSet":         "PANDAS23",
				"installJupyterSupport":   false,
				"usableByAll":             true,
				"allContainerConfs":       true,
				"containerConfs":          []any{},
				"allSparkKubernetesConfs": false,
				"sparkKubernetesConfs":    []any{},
			},
		}
		writeJSON(w, map[string]any{"envName": name})
	case http.MethodGet:
		env, ok := f.codeEnvs[key]
		if !ok {
			// DSS 15.2.0 goes looking for the environment's file and
			// reports not finding it as a 500.
			writeErr(w, http.StatusInternalServerError, "Not a file: /"+strings.ToLower(lang)+"/"+name+"/desc.json")
			return
		}
		writeJSON(w, env)
	case http.MethodPut:
		if _, ok := f.codeEnvs[key]; !ok {
			writeErr(w, http.StatusNotFound, "No such code env: "+key)
			return
		}
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		mirrorIntoDesc(body)
		f.codeEnvs[key] = body
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		if _, ok := f.codeEnvs[key]; !ok {
			// Deleting one that is not there is a 500 on DSS 15.2.0 as well,
			// worded differently from the read.
			writeErr(w, http.StatusInternalServerError, lang+" env "+name+" doesn't exist")
			return
		}
		delete(f.codeEnvs, key)
		writeJSON(w, map[string]any{"messages": map[string]any{"error": false}})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "bad method")
	}
}

// mirrorIntoDesc copies the settings DSS keeps in two places from the top level
// down into "desc", overwriting what was sent there.
//
// A code environment document carries usableByAll and the container and
// Spark selection fields both at the top level and inside "desc". PUT a document whose
// two copies disagree and a real instance does not merge them or reject the
// request: the top-level value wins and "desc" is rewritten from it. Without
// this the fake would happily hold two different values for one setting, and a
// provider that wrote only one of them would pass here and be wrong against
// DSS.
func mirrorIntoDesc(env map[string]any) {
	desc, ok := env["desc"].(map[string]any)
	if !ok {
		return
	}
	for _, key := range []string{
		"usableByAll",
		"allContainerConfs", "containerConfs",
		"allSparkKubernetesConfs", "sparkKubernetesConfs",
	} {
		if value, present := env[key]; present {
			desc[key] = value
		}
	}
}

// scenarioIDFromName mirrors how DSS derives a scenario id: the name with
// anything outside [A-Za-z0-9_] replaced.
func scenarioIDFromName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

// handleScenarios is called with the caller already holding f.mu.
func (f *fakeDSS) handleScenarios(w http.ResponseWriter, r *http.Request, projectKey, rest string) {
	id, sub := splitFirst(strings.TrimSuffix(rest, "/"))
	scenarioKey := projectKey + "/" + id

	if id == "" {
		switch r.Method {
		case http.MethodPost:
			var body map[string]any
			if !decodeBody(w, r, &body) {
				return
			}
			name, _ := body["name"].(string)
			newID := scenarioIDFromName(name)
			scenario := map[string]any{
				"projectKey": projectKey,
				"id":         newID,
				"name":       name,
				"type":       body["type"],
				"active":     false,
				"tags":       []any{},
				"triggers":   []any{},
				"reporters":  []any{},
				"params":     map[string]any{"steps": []any{}},
				// A field the provider does not model, to prove updates
				// preserve it.
				"checklists": map[string]any{"checklists": []any{}},
			}
			f.scenarios[projectKey+"/"+newID] = scenario
			writeJSON(w, map[string]any{"id": newID})
		case http.MethodGet:
			out := []any{}
			for k, s := range f.scenarios {
				if strings.HasPrefix(k, projectKey+"/") {
					out = append(out, s)
				}
			}
			writeJSON(w, out)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "bad method")
		}
		return
	}

	scenario, ok := f.scenarios[scenarioKey]
	if !ok {
		writeErr(w, http.StatusNotFound, "No such scenario: "+id)
		return
	}

	if sub == "payload" {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, map[string]any{"script": f.payloads[scenarioKey]})
		case http.MethodPut:
			var body map[string]any
			if !decodeBody(w, r, &body) {
				return
			}
			script, _ := body["script"].(string)
			f.payloads[scenarioKey] = script
			w.WriteHeader(http.StatusOK)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "bad method")
		}
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, scenario)
	case http.MethodPut:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		if _, ok := body["checklists"]; !ok {
			f.unmodelledFieldDropped = true
		}
		body["tags"] = sortedTags(body["tags"])
		f.scenarios[scenarioKey] = body
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		delete(f.scenarios, scenarioKey)
		delete(f.payloads, scenarioKey)
		w.WriteHeader(http.StatusOK)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "bad method")
	}
}

// generalSetting reads one top-level field of the instance-wide document, for
// tests that assert on what survived an apply or a destroy.
func (f *fakeDSS) generalSetting(key string) (any, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	value, present := f.generalSettings[key]
	return value, present
}

// forgetSetting removes a field from the document so that the instance no
// longer recognises it, which is how a DSS version that renamed or moved a
// field behaves: writes of it are dropped and answered with 200.
func (f *fakeDSS) forgetSetting(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.generalSettings, key)
}
