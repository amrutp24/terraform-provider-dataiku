package dataiku

import (
	"net/http"
	"testing"
)

// Every row is an answer DSS 15.2.0 gave, word for word, except the ones
// marked as made up. The point of the negative rows is that a refusal is not
// mistaken for an absence: reading "you may not see this project" as "this
// project is gone" would have Terraform try to create one that exists.
func TestMarkMissing(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		path    string
		message string
		missing bool
	}{
		{"connection read", http.StatusBadRequest, "/admin/connections/warehouse", "Connection 'warehouse' does not exist", true},
		{"connection delete", http.StatusBadRequest, "/admin/connections/warehouse", "Connection warehouse does not exist", true},
		{"code environment read", http.StatusInternalServerError, "/admin/code-envs/PYTHON/ml", "Not a file: /python/ml/desc.json", true},
		{"code environment delete", http.StatusInternalServerError, "/admin/code-envs/PYTHON/ml", "PYTHON env ml doesn't exist", true},
		{"project metadata", http.StatusForbidden, "/projects/GONE/metadata", "Failed to read project permissions", true},
		{"project delete", http.StatusForbidden, "/projects/GONE", "Failed to read project permissions", true},
		{"project variables", http.StatusForbidden, "/projects/GONE/variables/", "Failed to read project permissions", true},

		{"a project the key may not read", http.StatusForbidden, "/projects/THERE/metadata", "Action forbidden", false},
		{"a connection DSS rejected, made up", http.StatusBadRequest, "/admin/connections/warehouse", "Invalid connection type", false},
		{"a code environment that failed, made up", http.StatusInternalServerError, "/admin/code-envs/PYTHON/ml", "Internal error", false},
		{"the same words on another path, made up", http.StatusForbidden, "/admin/users/someone", "Failed to read project permissions", false},
		{"the same words with another status, made up", http.StatusInternalServerError, "/projects/GONE/metadata", "Failed to read project permissions", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := &APIError{Method: http.MethodGet, Path: c.path, StatusCode: c.status, Message: c.message}
			markMissing(err)
			if got := IsNotFound(err); got != c.missing {
				t.Errorf("IsNotFound = %v, want %v, for HTTP %d %q on %s", got, c.missing, c.status, c.message, c.path)
			}
		})
	}
}
