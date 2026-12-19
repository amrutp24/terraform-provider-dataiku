package provider

import (
	"encoding/json"
	"net/http"
	"strings"
)

// The sign-on settings and the global variables of the pretend DSS.
//
// Everything here was measured on DSS 15.2.0 before it was written down:
//
//   - A PUT of a sign-on document replaces it. Fields the body leaves out go
//     back to their defaults, they are not kept.
//   - A field DSS does not recognise is dropped and the answer is still 200,
//     at the top level and inside openIDParams and samlSPParams alike.
//   - A value an enumeration does not have is replaced by the default, again
//     with a 200.
//   - A secret is stored encrypted and read back as "e:AE..." text, different
//     every time the same secret is written. A value that is already in that
//     form is kept as it is.
//   - An instance without a licence stores the LDAP document while enabled is
//     false, and refuses enabled = true with a 500.
//   - trustAllCerts in the Azure AD document is accepted and not kept: the
//     answer to the PUT says true and the document still says false.
//   - The three documents are also part of the general settings, so a PUT of
//     /admin/general-settings writes them back.
//   - Global variables are replaced whole. A null member of an object is
//     dropped, at any depth and inside lists too, while a null that is itself
//     an item of a list is kept. A body that is not an object is a 400.

// signOnDefaults is what a new instance holds, keyed by the name each
// document has inside the general settings.
func signOnDefaults(key string) map[string]any {
	var document string
	switch key {
	case "ssoSettings":
		document = `{
			"enabled": false, "protocol": "SAML",
			"autoProvisionUsersAtLoginTime": true, "autoSyncUsersAtLoginTime": false,
			"authorizedGroups": [], "groupProfiles": [], "remappingRules": [],
			"spnegoMode": "PREAUTH_KEYTAB", "spnegoStripRealm": true,
			"openIDParams": {
				"claimKeyDisplayName": "displayName", "claimKeyEmail": "email",
				"claimKeyGroups": "groups", "claimKeyIdentifier": "email",
				"enableGroups": false, "lowercaseIdentifier": false, "scope": "openid email",
				"tokenEndpointAuthMethod": "CLIENT_SECRET_BASIC", "useGlobalProxy": true, "usePKCE": true
			},
			"samlSPParams": {
				"displayNameAttribute": "firstName", "emailAttribute": "email",
				"enableGroups": false, "enableRelayState": false, "groupsAttribute": "member",
				"hashingAlgorithm": "SHA256", "signRequests": false
			}
		}`
	case "ldapSettings":
		document = `{
			"enabled": false, "authenticationEnabled": true, "useTls": false, "trustAllCertificates": true,
			"userFilter": "(&(objectClass=posixAccount)(uid={USERNAME}))",
			"allUsersFilter": "(objectClass=posixAccount)", "usernameAttribute": "uid",
			"displayNameAttribute": "cn", "emailAttribute": "mail", "enableGroups": true,
			"groupFilter": "(&(objectClass=posixGroup)(memberUid={USERNAME}))",
			"allGroupsFilter": "(objectClass=posixGroup)", "groupNameAttribute": "cn",
			"groupMembershipAttribute": "memberUid", "groupMembershipUserAttribute": "UID",
			"autoImportUsers": true, "autoSyncUsersAtLoginTime": false,
			"allowOnDemandUsersProvisioning": false, "allowOnDemandUsersSync": true,
			"authorizedGroups": [], "groupProfiles": [], "remappingRules": []
		}`
	case "azureADSettings":
		document = `{
			"enabled": false, "credentialMethod": "OAUTH2_SECRET",
			"loginAttributeRef": "USER_PRINCIPAL_NAME", "userQueryFilter": "mail eq '$login'",
			"groupQueryFilter": "", "groupsLimit": 5000, "azureADGroupsRetrievableBy": "NOBODY",
			"autoProvisionUsersAtLoginTime": true, "autoSyncUsersAtLoginTime": true,
			"allowOnDemandUsersProvisioning": false, "allowOnDemandUsersSync": true,
			"useGlobalProxy": true, "trustAllCerts": false,
			"authorizedGroups": [], "groupProfiles": [], "remappingRules": []
		}`
	}
	out := map[string]any{}
	if err := json.Unmarshal([]byte(document), &out); err != nil {
		panic(err)
	}
	return out
}

// signOnRecognisedWhileAbsent lists fields DSS understands but does not hold
// until something sets them, by document and then by the object they are in
// ("" for the top level).
var signOnRecognisedWhileAbsent = map[string]map[string][]string{
	"ssoSettings": {
		"": {"defaultUserProfile", "samlIDPMetadata", "samlLoginAttribute", "spnegoKrb5File",
			"spnegoLoginConfFile", "spnegoPreauthPrincipal", "spnegoPreauthKeytab",
			"spnegoPreauthLogin", "spnegoPreauthPassword"},
		"openIDParams": {"clientId", "clientSecret", "issuer", "authorizationEndpoint",
			"tokenEndpoint", "jwksUri", "prompt"},
		"samlSPParams": {"entityId", "acsURL", "keystoreFile", "keystorePassword", "keyAlias"},
	},
	"ldapSettings": {
		"": {"url", "bindDN", "bindPassword", "defaultUserProfile"},
	},
	"azureADSettings": {
		"": {"credentialsTenantId", "credentialsClientId", "credentialsClientSecret",
			"credentialsCertificatePath", "credentialsCertificatePassword", "defaultUserProfile"},
	},
}

// signOnEnumerations are the fields that only take certain values, by dotted
// path. The first value is not special: the default comes from signOnDefaults.
var signOnEnumerations = map[string]map[string][]string{
	"ssoSettings": {
		"protocol":                             {"SAML", "OPENID", "SPNEGO"},
		"spnegoMode":                           {"PREAUTH_KEYTAB", "CUSTOM_LOGIN_CONF"},
		"openIDParams.tokenEndpointAuthMethod": {"CLIENT_SECRET_BASIC", "CLIENT_SECRET_POST"},
	},
	"azureADSettings": {
		"credentialMethod":           {"OAUTH2_SECRET", "OAUTH2_CERT"},
		"azureADGroupsRetrievableBy": {"NOBODY", "EVERYBODY"},
		"loginAttributeRef":          {"USER_PRINCIPAL_NAME", "EMAIL", "DISPLAY_NAME"},
	},
}

const fakeEncryptedPrefix = "e:AE"

// signOnKeyForPath maps the last segment of /admin/iam/<x>-settings to the
// name the document has in the general settings.
var signOnKeyForPath = map[string]string{
	"sso-settings":      "ssoSettings",
	"ldap-settings":     "ldapSettings",
	"azure-ad-settings": "azureADSettings",
}

func (f *fakeDSS) handleSignOnSettings(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	key, known := signOnKeyForPath[strings.Trim(strings.TrimPrefix(r.URL.Path, "/public/api/admin/iam/"), "/")]
	if !known {
		writeErr(w, http.StatusNotFound, "Not Found: "+r.URL.Path)
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, f.generalSettings[key])
	case http.MethodPut:
		var body map[string]any
		if !decodeBody(w, r, &body) {
			return
		}
		if key == "ldapSettings" && !f.ldapLicensed {
			if enabled, _ := body["enabled"].(bool); enabled {
				writeErr(w, http.StatusInternalServerError,
					"Your license does not allow you to enable LDAP authentication")
				return
			}
		}
		f.signOnWrites++
		stored := f.storeSignOn(key, body)
		f.generalSettings[key] = stored

		// The answer looks like the stored document and is not. DSS 15.2
		// answers a PUT of the Azure AD settings carrying trustAllCerts = true
		// with trustAllCerts = true, and a GET straight after says false. A
		// provider that trusted the answer to a write would record a setting
		// the instance does not hold.
		answer := map[string]any{}
		for name, value := range stored {
			answer[name] = value
		}
		if sent, present := body["trustAllCerts"]; present && key == "azureADSettings" {
			answer["trustAllCerts"] = sent
		}
		writeJSON(w, answer)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "bad method")
	}
}

// storeSignOn turns the body of a PUT into what DSS would hold afterwards.
func (f *fakeDSS) storeSignOn(key string, body map[string]any) map[string]any {
	stored := signOnDefaults(key)
	f.storeSignOnObject(key, "", body, stored)

	// Measured on DSS 15.2: this one is accepted and never kept.
	if key == "azureADSettings" {
		stored["trustAllCerts"] = false
	}

	for at, allowed := range signOnEnumerations[key] {
		keys := strings.Split(at, ".")
		value, _ := getPath(stored, keys)
		text, _ := value.(string)
		valid := false
		for _, candidate := range allowed {
			valid = valid || candidate == text
		}
		if !valid {
			fallback, _ := getPath(signOnDefaults(key), keys)
			setPath(stored, keys, fallback)
		}
	}
	return stored
}

func (f *fakeDSS) storeSignOnObject(key, object string, sent, stored map[string]any) {
	recognised := map[string]bool{}
	for name := range stored {
		recognised[name] = true
	}
	for _, name := range signOnRecognisedWhileAbsent[key][object] {
		recognised[name] = true
	}

	for name, value := range sent {
		if !recognised[name] || value == nil {
			continue
		}
		if nested, isObject := value.(map[string]any); isObject {
			inner, _ := stored[name].(map[string]any)
			if inner == nil {
				continue
			}
			f.storeSignOnObject(key, name, nested, inner)
			continue
		}
		if secretFieldName.MatchString(name) {
			text, _ := value.(string)
			if text == "" {
				continue
			}
			at := name
			if object != "" {
				at = object + "." + name
			}
			if !strings.HasPrefix(text, fakeEncryptedPrefix) {
				f.signOnSecrets[key+"/"+at] = text
				text = fakeEncryptedPrefix + randomHex(64)
			}
			stored[name] = text
			continue
		}
		stored[name] = value
	}
}

// signOnDocument returns a copy of one of the documents, for a test to look at.
func (f *fakeDSS) signOnDocument(key string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	encoded, _ := json.Marshal(f.generalSettings[key])
	out := map[string]any{}
	_ = json.Unmarshal(encoded, &out)
	return out
}

// signOnSecret returns the plain text of the secret last written to a field,
// which a real instance never gives back. at is "ssoSettings/openIDParams.clientSecret".
func (f *fakeDSS) signOnSecret(at string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.signOnSecrets[at]
}

// setSignOnField changes one field behind Terraform's back, the way an
// administrator would in the DSS interface.
func (f *fakeDSS) setSignOnField(key string, at []string, value any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	document, _ := f.generalSettings[key].(map[string]any)
	setPath(document, at, value)
}

func (f *fakeDSS) signOnWriteCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.signOnWrites
}

func (f *fakeDSS) handleGlobalVariables(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, f.globalVariables)
	case http.MethodPut:
		var raw any
		if !decodeBody(w, r, &raw) {
			return
		}
		body, isObject := raw.(map[string]any)
		if !isObject {
			writeErr(w, http.StatusBadRequest, "Could not parse a JsonObject from request body")
			return
		}
		f.globalVariables = dropNullVariables(body)
		w.WriteHeader(http.StatusOK)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "bad method")
	}
}

// dropNullVariables removes null members of objects, at any depth, including
// objects that sit inside a list. A null that is itself an item of a list
// stays.
func dropNullVariables(object map[string]any) map[string]any {
	out := make(map[string]any, len(object))
	for name, value := range object {
		if value == nil {
			continue
		}
		out[name] = dropNullMembers(value)
	}
	return out
}

func dropNullMembers(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return dropNullVariables(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = dropNullMembers(item)
		}
		return out
	default:
		return value
	}
}

func (f *fakeDSS) globalVariablesDocument() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	encoded, _ := json.Marshal(f.globalVariables)
	out := map[string]any{}
	_ = json.Unmarshal(encoded, &out)
	return out
}

func (f *fakeDSS) setGlobalVariables(variables map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.globalVariables = variables
}
