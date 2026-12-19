package dataiku

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// A PUT of a sign-on document replaces it, so a write that carried only the
// changed field would reset the rest. The whole document has to go back, and
// the caller has to be handed what was there before, untouched by its own
// edit, to be able to undo it.
func TestUpdateSignOnSettingsSendsTheWholeDocumentAndReturnsThePrevious(t *testing.T) {
	var sent map[string]any
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/public/api/admin/iam/azure-ad-settings" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		switch r.Method {
		case http.MethodGet:
			_, _ = io.WriteString(w, `{"enabled": false, "groupsLimit": 5000, "nested": {"kept": "yes", "changed": "no"}}`)
		case http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
				t.Errorf("decoding the PUT: %s", err)
			}
			_, _ = io.WriteString(w, `{}`)
		}
	}))

	before, err := client.UpdateSignOnSettings(context.Background(), SignOnAzureAD, func(document map[string]any) error {
		document["enabled"] = true
		document["nested"].(map[string]any)["changed"] = "yes"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]any{
		"enabled": true, "groupsLimit": float64(5000),
		"nested": map[string]any{"kept": "yes", "changed": "yes"},
	}
	if !jsonEqual(sent, want) {
		t.Errorf("sent %s, want %s", compact(sent), compact(want))
	}
	previous := map[string]any{
		"enabled": false, "groupsLimit": float64(5000),
		"nested": map[string]any{"kept": "yes", "changed": "no"},
	}
	if !jsonEqual(before, previous) {
		t.Errorf("the previous document came back as %s, want %s", compact(before), compact(previous))
	}
}

// The sign-on documents are part of the general settings, and a PUT of the
// general settings writes them back. Terraform applies resources at the same
// time, so without one lock around both cycles a container setting could read
// the general settings, a sign-on change could land, and the container write
// would then put the old sign-on document back over it.
func TestSignOnAndGeneralSettingsWritesDoNotInterleave(t *testing.T) {
	var mu sync.Mutex
	var open string
	overlapped := false

	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		which := "general"
		if strings.Contains(r.URL.Path, "/admin/iam/") {
			which = "sign-on"
		}
		mu.Lock()
		switch r.Method {
		case http.MethodGet:
			if open != "" {
				overlapped = true
			}
			open = which
		case http.MethodPut:
			if open != which {
				overlapped = true
			}
			open = ""
		}
		mu.Unlock()
		// Long enough for the other cycle to start in between, if it can.
		time.Sleep(5 * time.Millisecond)
		_, _ = io.WriteString(w, `{}`)
	}))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := client.UpdateSignOnSettings(context.Background(), SignOnSSO, func(map[string]any) error { return nil }); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := client.UpdateGeneralSettings(context.Background(), func(map[string]any) error { return nil }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if overlapped {
		t.Error("a read-modify-write of one document started while one of the other was still open")
	}
}

func TestSignOnSettingsPaths(t *testing.T) {
	for kind, want := range map[SignOnSettingsKind]string{
		SignOnSSO:     "/public/api/admin/iam/sso-settings",
		SignOnLDAP:    "/public/api/admin/iam/ldap-settings",
		SignOnAzureAD: "/public/api/admin/iam/azure-ad-settings",
	} {
		var got string
		client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.URL.Path
			_, _ = io.WriteString(w, `{}`)
		}))
		if _, err := client.SignOnSettings(context.Background(), kind); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s was read from %s, want %s", kind, got, want)
		}
	}
}

// DSS refuses a body that is not an object, so "no variables" has to go out
// as an empty object and never as null.
func TestSetGlobalVariablesSendsAnObjectForNil(t *testing.T) {
	var body string
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = strings.TrimSpace(string(raw))
	}))
	if err := client.SetGlobalVariables(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if body != "{}" {
		t.Errorf("sent %q, want {}", body)
	}
}
