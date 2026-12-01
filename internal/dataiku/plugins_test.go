package dataiku

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

// When the task behind a future throws, the poll answers 500 with the reason
// and DSS forgets the future. Every other GET this client makes is retried on
// a 500, and here that would read the reason and then replace it with "No
// future by that id".
func TestFuturePollReadsAFailureOnce(t *testing.T) {
	var polls atomic.Int32
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(map[string]any{"jobId": "j1", "hasResult": false})
			return
		}
		if polls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"message": "Git clone was unsuccessful: Remote branch nope not found",
			})
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "No future by that id"})
	}))

	err := client.UpdatePluginFromGit(context.Background(), "p", PluginGitSource{RepositoryURL: "https://example.com/p.git", Checkout: "nope"})
	if err == nil {
		t.Fatal("want the task's failure, got nil")
	}
	if !strings.Contains(err.Error(), "Remote branch nope not found") {
		t.Errorf("the reason was lost: %v", err)
	}
	if got := polls.Load(); got != 1 {
		t.Errorf("the future was polled %d times after it failed, want 1", got)
	}
}

// A refused install is a future that is already finished when the response
// is written: no jobId, and nothing to poll.
func TestFutureThatIsAlreadyFinishedIsNotPolled(t *testing.T) {
	var gets atomic.Int32
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			gets.Add(1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"hasResult": true,
			"result": map[string]any{
				"errorMessage":      "Could not fetch the plugin",
				"installationError": map[string]any{"message": "Plugin has since been removed from the store."},
			},
		})
	}))

	err := client.InstallPluginFromStore(context.Background(), "gone")
	if err == nil || !strings.Contains(err.Error(), "removed from the store") {
		t.Errorf("want the refusal DSS put in the result, got %v", err)
	}
	if gets.Load() != 0 {
		t.Errorf("a finished future was polled %d times", gets.Load())
	}
}

func TestPluginResultError(t *testing.T) {
	messages := func(failed bool, text string) map[string]any {
		return map[string]any{"messages": map[string]any{
			"success": false, "error": failed, "fatal": failed,
			"messages": []any{map[string]any{"message": text}},
		}}
	}

	tests := []struct {
		name        string
		result      map[string]any
		wantErr     string
		wantAlready bool
	}{
		{
			name:   "a delete that worked says success is false",
			result: map[string]any{"messages": map[string]any{"success": false, "error": false, "messages": []any{}}},
		},
		{
			name:   "a code environment that built says success is false too",
			result: messages(false, "Import succeeded"),
		},
		{
			name:    "a code environment that did not build",
			result:  messages(true, "Environment creation failed: exit code: 127"),
			wantErr: "exit code: 127",
		},
		{
			name: "a plugin the store does not have",
			result: map[string]any{
				"errorMessage":      "Could not fetch the plugin",
				"installationError": map[string]any{"message": "Plugin has since been removed from the store."},
			},
			wantErr: "removed from the store",
		},
		{
			name: "a store plugin that is already installed",
			result: map[string]any{
				"errorMessage":      "Could not fetch the plugin",
				"installationError": map[string]any{"message": "Plugin 'x' is already installed."},
			},
			wantErr:     "already installed",
			wantAlready: true,
		},
		{
			name: "a git plugin that is already installed",
			result: map[string]any{
				"errorMessage":      "Could not install the plugin",
				"installationError": map[string]any{"message": "Target /dss/plugins/installed/x already exists, you should update it"},
			},
			wantErr:     "already exists",
			wantAlready: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := pluginResultError(tt.result)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("want no error, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("want an error containing %q, got %v", tt.wantErr, err)
			}
			if got := errors.Is(err, ErrPluginAlreadyInstalled); got != tt.wantAlready {
				t.Errorf("errors.Is(err, ErrPluginAlreadyInstalled) = %v, want %v", got, tt.wantAlready)
			}
		})
	}
}
