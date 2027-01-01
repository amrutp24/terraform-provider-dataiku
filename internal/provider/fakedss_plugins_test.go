package provider

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Plugins and the futures they run on, as DSS 15.2 was measured to behave.
// Each oddity below is one a provider written against a tidier fake gets
// wrong, and each was found by running the real thing first:
//
//   - An install DSS refuses answers 200 with a future that is already
//     finished and has no jobId. The refusal is in its result. A plugin the
//     store does not have and one that is already installed both end here.
//   - A task that throws, such as a git checkout that does not exist, answers
//     the poll with a 500 carrying the reason, once. DSS then forgets the
//     future, and a second poll gets 400 "No future by that id". A client
//     that retries its GETs on a 500 reads the reason and then loses it.
//   - A delete that worked says "success": false.
//   - Settings of a plugin that is not installed answer 403. Deleting one
//     answers 500. Nothing answers 404.
//   - Building a code environment names the environment in its result whether
//     or not it was built. Building twice makes a second one with a suffix.
//     Neither is selected: the plugin's settings have to be told.
//   - Deleting a plugin takes the environment its settings name with it, and
//     no other.

// fakeStorePlugins is the plugin store: what can be installed by id, and the
// version an install gets.
var fakeStorePlugins = map[string]string{
	"googlesheets": "1.5.0",
}

// fakeGitPlugins is what is reachable by git: repository, then checkout, to
// the version that checkout holds. Every repository here installs as the id
// in fakeGitPluginIDs, because the id comes from the repository's plugin.json
// and not from the request.
var fakeGitPlugins = map[string]map[string]string{
	"https://github.com/dataiku/dss-plugin-googlesheets": {
		"master": "1.5.0",
		"v1.2.0": "1.2.0",
	},
}

var fakeGitPluginIDs = map[string]string{
	"https://github.com/dataiku/dss-plugin-googlesheets": "googlesheets",
}

// fakeFuture is a task DSS is running. It finishes the first time it is
// polled, either with a result or by throwing.
type fakeFuture struct {
	result  map[string]any
	failure map[string]any
	// readyAt is when the work is over. Until then the task answers as
	// running, with nothing in it.
	readyAt time.Time
}

func builtinPlugin(id, label string) map[string]any {
	return map[string]any{
		"id": id, "isDev": false, "version": "0.0.1",
		"meta": map[string]any{"label": label, "author": "Dataiku"},
	}
}

func pluginMessages(success, failed bool, severity, message string) map[string]any {
	items := []any{}
	if message != "" {
		items = append(items, map[string]any{"message": message, "severity": severity, "isFatal": failed})
	}
	out := map[string]any{
		"anyMessage": message != "", "success": success, "error": failed, "fatal": failed,
		"warning": false, "messages": items,
	}
	if severity != "" {
		out["maxSeverity"] = severity
	}
	return out
}

// finishedFuture is a task that was over before the response was written.
// It has no jobId, because there is nothing left to poll.
func finishedFuture(result map[string]any) map[string]any {
	return map[string]any{
		"hasResult": true, "aborted": false, "alive": false, "unknown": false, "abortable": true,
		"result": result,
	}
}

func refusedInstall(summary, detail string) map[string]any {
	return finishedFuture(map[string]any{
		"errorMessage": summary,
		"installationError": map[string]any{
			"code": "ERR_PLUGIN_NOT_INSTALLED", "message": detail, "detailedMessage": detail,
		},
	})
}

// startFuture registers a running task and returns what DSS answers with.
// The caller holds the lock.
func (f *fakeDSS) startFuture(task fakeFuture) map[string]any {
	f.futureSeq++
	id := "job" + strconv.Itoa(f.futureSeq)
	f.futures[id] = task
	return map[string]any{
		"jobId": id, "hasResult": false, "aborted": false, "alive": true, "unknown": false, "abortable": true,
	}
}

func (f *fakeDSS) handleFutures(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/public/api/futures/")

	f.mu.Lock()
	defer f.mu.Unlock()

	task, ok := f.futures[id]
	if !ok {
		writeErr(w, http.StatusBadRequest, "No future by that id")
		return
	}
	if task.failure != nil {
		// Said once, then forgotten.
		delete(f.futures, id)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		writeJSONBody(w, task.failure)
		return
	}
	if time.Now().Before(task.readyAt) {
		writeJSON(w, map[string]any{
			"jobId": id, "hasResult": false, "aborted": false, "alive": true, "unknown": false, "abortable": true,
		})
		return
	}
	f.futuresCollected++
	writeJSON(w, finishedFuture(task.result))
}

func installOK(id string) map[string]any {
	return map[string]any{
		"messages": pluginMessages(true, false, "SUCCESS",
			"Plugin installation succeeded: Store plugin installation complete "+id),
		"needsReload": true, "needsRestart": false,
	}
}

func gitCloneFailure(repo, checkout string) map[string]any {
	message := "Git clone was unsuccessful on '" + repo + "': \nfatal: Remote branch " + checkout +
		" not found in upstream origin\n"
	return map[string]any{
		"code": "ERR_GIT_CLONE_FAILED", "message": message, "detailedMessage": message,
		"errorType": "com.dataiku.dip.transactions.git.jgit.JGitWrapper$GitCodedException",
	}
}

// installPlugin puts a plugin on the instance with fresh settings. The caller
// holds the lock.
func (f *fakeDSS) installPlugin(id, version string) {
	f.plugins[id] = map[string]any{
		"id": id, "isDev": false, "version": version,
		"meta": map[string]any{"label": id, "author": "Dataiku"},
	}
	if _, kept := f.pluginSettings[id]; !kept {
		f.pluginSettings[id] = fakePluginSettings(id)
	}
}

func (f *fakeDSS) handlePlugins(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/public/api/plugins/"), "/")

	f.mu.Lock()
	defer f.mu.Unlock()

	if rest == "" && r.Method == http.MethodGet {
		out := []any{}
		for _, plugin := range f.plugins {
			out = append(out, plugin)
		}
		writeJSON(w, out)
		return
	}

	body := map[string]any{}
	if r.Method == http.MethodPost && r.ContentLength != 0 {
		if !decodeBody(w, r, &body) {
			return
		}
	}

	switch rest {
	case "actions/installFromStore":
		id, _ := body["pluginId"].(string)
		version, inStore := fakeStorePlugins[id]
		switch {
		case f.plugins[id] != nil:
			writeJSON(w, refusedInstall("Could not fetch the plugin", "Plugin '"+id+"' is already installed."))
		case !inStore:
			writeJSON(w, refusedInstall("Could not fetch the plugin", "Plugin has since been removed from the store."))
		default:
			f.installPlugin(id, version)
			writeJSON(w, f.startFuture(fakeFuture{result: installOK(id)}))
		}
		return
	case "actions/installFromGit":
		repo, _ := body["gitRepositoryUrl"].(string)
		checkout, _ := body["gitCheckout"].(string)
		version, reachable := fakeGitPlugins[repo][checkout]
		id := fakeGitPluginIDs[repo]
		switch {
		case !reachable:
			writeJSON(w, f.startFuture(fakeFuture{failure: gitCloneFailure(repo, checkout)}))
		case f.plugins[id] != nil:
			writeJSON(w, refusedInstall("Could not install the plugin",
				"Target /home/dataiku/dss/plugins/installed/"+id+" already exists, you should update it"))
		default:
			f.installPlugin(id, version)
			writeJSON(w, f.startFuture(fakeFuture{result: installOK(id)}))
		}
		return
	}

	id, action := splitFirst(rest)
	plugin, installed := f.plugins[id]

	if action == "settings" {
		if !installed {
			// Not a 404, and not about permissions either. The reason is
			// in the detail only.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			writeJSONBody(w, map[string]any{
				"message": "Failed to read plugin permissions",
				"detailedMessage": "Failed to read plugin permissions, caused by: " +
					"IllegalArgumentException: Plugin " + id + " is not installed",
			})
			return
		}
		if r.Method == http.MethodGet {
			writeJSON(w, f.pluginSettings[id])
			return
		}
		// A write keeps whatever it does not mention.
		if !f.storePluginSettings(w, id, body) {
			return
		}
		writeJSON(w, pluginMessages(false, false, "", ""))
		return
	}

	if !installed {
		// Measured for delete. The update actions were not tried against a
		// plugin that is not there, and are assumed to answer the same way.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		writeJSONBody(w, map[string]any{
			"code": "ERR_PLUGIN_NOT_INSTALLED", "message": "Plugin " + id + " was not found",
		})
		return
	}

	switch action {
	case "actions/updateFromStore":
		f.pluginStoreUpdates++
		plugin["version"] = fakeStorePlugins[id]
		writeJSON(w, f.startFuture(fakeFuture{result: installOK(id)}))
	case "actions/updateFromGit":
		repo, _ := body["gitRepositoryUrl"].(string)
		checkout, _ := body["gitCheckout"].(string)
		version, reachable := fakeGitPlugins[repo][checkout]
		if !reachable {
			writeJSON(w, f.startFuture(fakeFuture{failure: gitCloneFailure(repo, checkout)}))
			return
		}
		plugin["version"] = version
		writeJSON(w, f.startFuture(fakeFuture{result: installOK(id)}))
	case "actions/delete":
		// The environment the settings name goes too. Any other the plugin
		// built stays behind.
		if selected, _ := f.pluginSettings[id]["codeEnvName"].(string); selected != "" {
			delete(f.codeEnvs, "PYTHON/"+selected)
		}
		delete(f.plugins, id)
		delete(f.pluginSettings, id)
		writeJSON(w, f.startFuture(fakeFuture{result: map[string]any{
			// It worked, and this is what it says.
			"messages":    pluginMessages(false, false, "", ""),
			"needsReload": true, "needsRestart": false,
		}}))
	case "code-env/actions/create":
		interpreter, _ := body["pythonInterpreter"].(string)
		name := "plugin_" + id + "_managed"
		for n := 1; f.codeEnvs["PYTHON/"+name] != nil; n++ {
			name = "plugin_" + id + "_managed_" + strconv.Itoa(n)
		}
		// With no interpreter asked for, DSS takes the plugin's first choice,
		// which no current host has. Either way the name comes back.
		if !f.installedInterpreters[interpreter] {
			writeJSON(w, f.startFuture(fakeFuture{result: map[string]any{
				"envName": name,
				"messages": pluginMessages(false, true, "ERROR",
					"Environment creation failed: Command failed: "+
						"'/home/dataiku/dataiku-dss-15.2.0/scripts/_create-virtualenv.sh' (exit code: 127)"),
			}}))
			return
		}
		f.codeEnvs["PYTHON/"+name] = map[string]any{
			"envName": name, "envLang": "PYTHON", "deploymentMode": "PLUGIN_MANAGED",
			"desc": map[string]any{"pythonInterpreter": interpreter},
		}
		writeJSON(w, f.startFuture(fakeFuture{result: map[string]any{
			"envName": name,
			// Built, and "success" is false all the same.
			"messages": pluginMessages(false, false, "INFO", "Import succeeded: Imported as code env "+name),
		}}))
	case "code-env/actions/update":
		f.pluginCodeEnvUpdates++
		selected, _ := f.pluginSettings[id]["codeEnvName"].(string)
		writeJSON(w, f.startFuture(fakeFuture{result: map[string]any{
			"envName":  selected,
			"messages": pluginMessages(false, false, "INFO", "Import succeeded: Updated python as code env "+selected),
		}}))
	default:
		writeErr(w, http.StatusNotFound, "unhandled plugin call "+r.Method+" "+rest)
	}
}
