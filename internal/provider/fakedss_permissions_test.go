package provider

import "net/http"

// What a real instance does with a write to a project's permissions.
// Measured on DSS 15.2.0:
//
//   - an entry must name exactly one of group, user and pendingUserEmail, or
//     the write is refused with a 400;
//   - a group or user that does not exist is accepted and stored;
//   - a right DSS does not have is dropped with a 200;
//   - every right an entry does not name comes back as false;
//   - two entries for one group or user are merged into one, a right being
//     held if either entry held it.

// fakeProjectRights are the rights an entry can hold.
var fakeProjectRights = []string{
	"admin", "editPermissions", "readProjectContent", "writeProjectContent",
	"exportDatasetsData", "readDashboards", "writeDashboards", "moderateDashboards",
	"publishToDataCollections", "shareToWorkspaces", "runScenarios",
	"manageDashboardAuthorizations", "manageExposedElements",
	"manageAdditionalDashboardUsers", "executeApp",
}

// storeProjectPermissions turns the entries of a sent permissions document
// into what the instance keeps. It answers the request itself, and returns
// false, when the document is refused.
func storeProjectPermissions(w http.ResponseWriter, body map[string]any) bool {
	stored := []any{}
	index := map[string]map[string]any{}

	for _, item := range asList(body["permissions"]) {
		sent, ok := item.(map[string]any)
		if !ok {
			writeErr(w, http.StatusBadRequest, "Could not parse a ProjectPermissions from request body")
			return false
		}

		kind, name := "", ""
		named := 0
		for _, candidate := range []string{"group", "user", "pendingUserEmail"} {
			if value, _ := sent[candidate].(string); value != "" {
				kind, name = candidate, value
				named++
			}
		}
		if named != 1 {
			writeErr(w, http.StatusBadRequest,
				"Need exactly one of these fields: 'group', 'user', 'pendingUserEmail'.")
			return false
		}

		entry, seen := index[kind+"\x00"+name]
		if !seen {
			entry = map[string]any{kind: name}
			for _, right := range fakeProjectRights {
				entry[right] = false
			}
			index[kind+"\x00"+name] = entry
			stored = append(stored, entry)
		}
		for _, right := range fakeProjectRights {
			if held, _ := sent[right].(bool); held {
				entry[right] = true
			}
		}
	}

	body["permissions"] = stored
	return true
}
