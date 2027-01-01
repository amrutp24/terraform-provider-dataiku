package provider

import (
	"net/http"
	"strings"
	"time"
)

// Personal API keys as a real instance serves them. Measured on DSS 15.2.0:
//
//   - every user's keys are listed, and a key is created for a named user,
//     under /admin/personal-api-keys/;
//   - one key is read and deleted under /personal-api-keys/<id>, which
//     answers 404 under /admin/;
//   - the secret is in the create response only, and a mask everywhere else;
//   - a create without a user is refused, and so is one for a user that does
//     not exist;
//   - an expiry sent with a create is ignored;
//   - a key made while the general settings hold a positive
//     security.apiKeysLifetimeDays expires that many days after it was made,
//     and a key made before keeps no expiry;
//   - deleting a user leaves the user's keys where they are.

func (f *fakeDSS) handleAdminPersonalAPIKeys(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/public/api/admin/personal-api-keys/")

	f.mu.Lock()
	defer f.mu.Unlock()

	if rest != "" {
		writeErr(w, http.StatusNotFound, "Not Found: /dip/publicapi/admin/personal-api-keys/"+rest)
		return
	}
	switch r.Method {
	case http.MethodGet:
		out := []any{}
		for _, key := range f.personalAPIKeys {
			out = append(out, maskedPersonalKey(key))
		}
		writeJSON(w, out)
	case http.MethodPost:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		user, _ := body["user"].(string)
		if user == "" {
			writeErr(w, http.StatusBadRequest, "Key user is mandatory")
			return
		}
		if _, exists := f.users[user]; !exists {
			writeErr(w, http.StatusBadRequest, "User '"+user+"' doesn't exist.")
			return
		}
		id := randomHex(16)
		createdOn := float64(time.Now().UnixMilli())
		expiresOn := float64(0)
		security, _ := f.generalSettings["security"].(map[string]any)
		if days, _ := security["apiKeysLifetimeDays"].(float64); days > 0 {
			expiresOn = createdOn + days*86400000
		}
		key := map[string]any{
			"id": id, "user": user,
			"label": orEmpty(body["label"]), "description": orEmpty(body["description"]),
			"createdOn": createdOn, "expiresOn": expiresOn,
			"key": "dkuaps-" + randomHex(32),
		}
		f.personalAPIKeys[id] = key
		writeJSON(w, key)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "bad method")
	}
}

func (f *fakeDSS) handlePersonalAPIKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/public/api/personal-api-keys/")

	f.mu.Lock()
	defer f.mu.Unlock()

	key, exists := f.personalAPIKeys[id]
	if id == "" || !exists {
		writeErr(w, http.StatusNotFound, "Not Found: /dip/publicapi/personal-api-keys/"+id)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, maskedPersonalKey(key))
	case http.MethodDelete:
		delete(f.personalAPIKeys, id)
		writeJSON(w, maskedPersonalKey(key))
	default:
		// There is no update: a real instance answers 500 to a PUT.
		writeErr(w, http.StatusInternalServerError, "Internal error")
	}
}

func maskedPersonalKey(key map[string]any) map[string]any {
	out := map[string]any{}
	for field, value := range key {
		out[field] = value
	}
	out["key"] = "******"
	return out
}

// personalKeyUser reports whether secret is a personal key the instance
// holds, and whose. The caller holds the lock.
func (f *fakeDSS) personalKeyUser(secret string) (string, bool) {
	for _, key := range f.personalAPIKeys {
		if held, _ := key["key"].(string); held == secret {
			user, _ := key["user"].(string)
			return user, true
		}
	}
	return "", false
}
