package provider

import (
	"encoding/json"
	"reflect"
	"testing"
)

func document(t *testing.T, text string) map[string]any {
	t.Helper()
	out := map[string]any{}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("bad test document %s: %s", text, err)
	}
	return out
}

// Naming one field of a nested object must leave its neighbours alone. That
// is the whole reason the fields are merged instead of the object replaced:
// DSS resets everything a write leaves out.
func TestMergeDocument(t *testing.T) {
	cases := map[string]struct {
		held, configured, want string
	}{
		"a nested field leaves its neighbours": {
			held:       `{"openIDParams": {"scope": "openid", "usePKCE": true}, "protocol": "SAML"}`,
			configured: `{"openIDParams": {"scope": "openid email"}}`,
			want:       `{"openIDParams": {"scope": "openid email", "usePKCE": true}, "protocol": "SAML"}`,
		},
		"a list replaces the list": {
			held:       `{"authorizedGroups": ["a", "b"]}`,
			configured: `{"authorizedGroups": ["c"]}`,
			want:       `{"authorizedGroups": ["c"]}`,
		},
		"null removes the field": {
			held:       `{"openIDParams": {"prompt": "login", "scope": "openid"}}`,
			configured: `{"openIDParams": {"prompt": null}}`,
			want:       `{"openIDParams": {"scope": "openid"}}`,
		},
		"an object the instance lacks is created": {
			held:       `{"enabled": false}`,
			configured: `{"samlSPParams": {"entityId": "dss"}}`,
			want:       `{"enabled": false, "samlSPParams": {"entityId": "dss"}}`,
		},
		"nothing configured changes nothing": {
			held:       `{"enabled": true, "openIDParams": {"scope": "openid"}}`,
			configured: `{}`,
			want:       `{"enabled": true, "openIDParams": {"scope": "openid"}}`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := document(t, tc.held)
			mergeDocument(got, document(t, tc.configured))
			if want := document(t, tc.want); !reflect.DeepEqual(got, want) {
				t.Errorf("merged to %s, want %s", compactJSON(got), compactJSON(want))
			}
		})
	}
}

// A refresh reads only what the configuration names, in the same shape, so
// the fields nobody manages never show up as a difference.
func TestProjectDocument(t *testing.T) {
	held := document(t, `{
		"enabled": true, "protocol": "OPENID", "authorizedGroups": ["a"],
		"openIDParams": {"scope": "openid", "usePKCE": true, "clientSecret": "e:AEabc"}
	}`)
	cases := map[string]struct{ shape, want string }{
		"named fields only": {
			shape: `{"protocol": "x", "openIDParams": {"scope": "x"}}`,
			want:  `{"protocol": "OPENID", "openIDParams": {"scope": "openid"}}`,
		},
		"a field the instance lacks reads as null": {
			shape: `{"openIDParams": {"prompt": "login"}}`,
			want:  `{"openIDParams": {"prompt": null}}`,
		},
		"an object the instance lacks keeps its shape": {
			shape: `{"samlSPParams": {"entityId": "dss"}}`,
			want:  `{"samlSPParams": {"entityId": null}}`,
		},
		"a list comes back whole": {
			shape: `{"authorizedGroups": []}`,
			want:  `{"authorizedGroups": ["a"]}`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := projectDocument(held, document(t, tc.shape))
			if want := document(t, tc.want); !reflect.DeepEqual(got, want) {
				t.Errorf("read %s, want %s", compactJSON(got), compactJSON(want))
			}
		})
	}
}

func TestDocumentDifferences(t *testing.T) {
	stored := document(t, `{
		"protocol": "SAML", "groupsLimit": 200, "authorizedGroups": ["a"],
		"openIDParams": {"scope": "openid"}
	}`)
	cases := map[string]struct {
		configured string
		want       []string
	}{
		"stored as sent": {
			configured: `{"protocol": "SAML", "groupsLimit": 200, "openIDParams": {"scope": "openid"}}`,
		},
		"a dropped field": {
			configured: `{"openIDParams": {"clientID": "x"}}`,
			want:       []string{`openIDParams.clientID (dropped)`},
		},
		"a replaced value": {
			configured: `{"protocol": "OIDC"}`,
			want:       []string{`protocol (sent "OIDC", stored "SAML")`},
		},
		"a whole object dropped": {
			configured: `{"samlSPParams": {"entityId": "dss"}}`,
			want:       []string{`samlSPParams.entityId (dropped)`},
		},
		"a list that differs": {
			configured: `{"authorizedGroups": ["a", "b"]}`,
			want:       []string{`authorizedGroups (sent ["a","b"], stored ["a"])`},
		},
		"a removal that took": {
			configured: `{"openIDParams": {"prompt": null}}`,
		},
		"a removal that did not": {
			configured: `{"openIDParams": {"scope": null}}`,
			want:       []string{`openIDParams.scope (asked to remove it, stored "openid")`},
		},
		"several, in a stable order": {
			configured: `{"zeta": 1, "alpha": 2}`,
			want:       []string{`alpha (dropped)`, `zeta (dropped)`},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := documentDifferences(document(t, tc.configured), stored, "")
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("reported %q, want %q", got, tc.want)
			}
		})
	}
}

// A secret must be recognised by name wherever it sits, because one that
// slips through into settings_json plans as a change after every apply.
func TestSecretFields(t *testing.T) {
	got := secretFields(document(t, `{
		"bindPassword": "x", "bindDN": "cn=dss", "credentialsClientSecret": "x",
		"openIDParams": {"clientSecret": "x", "clientId": "dss"},
		"samlSPParams": {"keystorePassword": "x", "keystoreFile": "/k"},
		"spnegoPreauthPassword": "x"
	}`))
	want := []string{
		"bindPassword", "credentialsClientSecret", "openIDParams.clientSecret",
		"samlSPParams.keystorePassword", "spnegoPreauthPassword",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}

	stripped := withoutSecrets(document(t, `{
		"bindPassword": "x", "bindDN": "cn=dss",
		"openIDParams": {"clientSecret": "x", "clientId": "dss"}
	}`))
	if want := document(t, `{"bindDN": "cn=dss", "openIDParams": {"clientId": "dss"}}`); !reflect.DeepEqual(stripped, want) {
		t.Errorf("stripped to %s, want %s", compactJSON(stripped), compactJSON(want))
	}
}

func TestNullFields(t *testing.T) {
	got := nullFields(document(t, `{
		"a": null, "b": 1, "c": {"d": null, "e": "x"}, "f": [null, 1]
	}`))
	if want := []string{"a", "c.d"}; !reflect.DeepEqual(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}
}
