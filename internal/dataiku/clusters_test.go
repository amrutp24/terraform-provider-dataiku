package dataiku

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// clusterServer is the least of DSS that the cluster calls need: a list, and
// one handler for everything under a cluster's own path.
func clusterServer(t *testing.T, listed []string, cluster http.HandlerFunc) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/public/api/admin/clusters/" && r.Method == http.MethodGet {
			entries := []map[string]any{}
			for _, id := range listed {
				entries = append(entries, map[string]any{"id": id, "name": id})
			}
			_ = json.NewEncoder(w).Encode(entries)
			return
		}
		cluster(w, r)
	})
}

func refuse(w http.ResponseWriter) {
	w.WriteHeader(http.StatusForbidden)
	_, _ = io.WriteString(w, `{"message": "Failed to read cluster permissions"}`)
}

// DSS answers 403 for a cluster that does not exist. That has to read as
// "gone", or a cluster deleted by hand would fail every plan from then on.
// The same 403 for a cluster that is listed is a real refusal and has to stay
// an error, or a key that lost its rights would have Terraform forget the
// cluster and then try to create it again.
func TestGetClusterTellsAMissingClusterFromARefusal(t *testing.T) {
	t.Run("not listed", func(t *testing.T) {
		client := testClient(t, clusterServer(t, []string{"other"}, func(w http.ResponseWriter, _ *http.Request) { refuse(w) }))
		_, found, err := client.GetCluster(context.Background(), "analytics")
		if err != nil || found {
			t.Errorf("found %v, err %v; want not found and no error", found, err)
		}
	})
	t.Run("listed", func(t *testing.T) {
		client := testClient(t, clusterServer(t, []string{"analytics"}, func(w http.ResponseWriter, _ *http.Request) { refuse(w) }))
		_, _, err := client.GetCluster(context.Background(), "analytics")
		if StatusCode(err) != http.StatusForbidden {
			t.Errorf("err %v; want the 403", err)
		}
	})
	t.Run("the list is refused too", func(t *testing.T) {
		client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { refuse(w) }))
		_, _, err := client.GetCluster(context.Background(), "analytics")
		if StatusCode(err) != http.StatusForbidden {
			t.Errorf("err %v; want the 403", err)
		}
	})
}

func TestDeleteClusterTreatsAMissingClusterAsDone(t *testing.T) {
	client := testClient(t, clusterServer(t, nil, func(w http.ResponseWriter, _ *http.Request) { refuse(w) }))
	if err := client.DeleteCluster(context.Background(), "analytics"); err != nil {
		t.Errorf("deleting a cluster that is not there: %s", err)
	}

	client = testClient(t, clusterServer(t, []string{"analytics"}, func(w http.ResponseWriter, _ *http.Request) { refuse(w) }))
	if err := client.DeleteCluster(context.Background(), "analytics"); StatusCode(err) != http.StatusForbidden {
		t.Errorf("deleting a cluster the key may not delete: err %v, want the 403", err)
	}
}

// A PUT replaces a cluster document at every depth, so the whole document
// has to go back.
func TestUpdateClusterSendsTheWholeDocumentAndReturnsThePrevious(t *testing.T) {
	var sent map[string]any
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/public/api/admin/clusters/my%20cluster" {
			t.Errorf("unexpected path %s", r.URL.EscapedPath())
		}
		switch r.Method {
		case http.MethodGet:
			_, _ = io.WriteString(w, `{"id": "my cluster", "name": "a", "containerSettings": {"kept": 1, "changed": "no"}}`)
		case http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
				t.Errorf("decoding the PUT: %s", err)
			}
			_, _ = io.WriteString(w, `{}`)
		}
	}))

	before, err := client.UpdateCluster(context.Background(), "my cluster", func(document map[string]any) error {
		document["containerSettings"].(map[string]any)["changed"] = "yes"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"id": "my cluster", "name": "a", "containerSettings": map[string]any{"kept": float64(1), "changed": "yes"}}
	if !jsonEqual(sent, want) {
		t.Errorf("sent %s, want %s", compact(sent), compact(want))
	}
	previous := map[string]any{"id": "my cluster", "name": "a", "containerSettings": map[string]any{"kept": float64(1), "changed": "no"}}
	if !jsonEqual(before, previous) {
		t.Errorf("the previous document came back as %s, want %s", compact(before), compact(previous))
	}
}

func TestClusterUsageCountsWhatTheKeyCannotSee(t *testing.T) {
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/public/api/admin/clusters/analytics/status" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"state": "NONE", "usages": [{"projectKey": "SALES"}, {"projectKey": "OPS"}],
			"otherProjectUsagesCount": 3, "otherScenarioUsagesCount": 1}`)
	}))
	usage, err := client.ClusterUsage(context.Background(), "analytics")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(usage.Projects, ",") != "SALES,OPS" || usage.Others != 4 || usage.Total() != 6 {
		t.Errorf("usage is %+v", usage)
	}
}

// Left to its default, a stop deletes the cluster.
func TestStopClusterAlwaysAsksToKeepTheCluster(t *testing.T) {
	var query string
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/public/api/admin/clusters/analytics/actions/stop" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		query = r.URL.RawQuery
		_, _ = io.WriteString(w, `{}`)
	}))
	if err := client.StopCluster(context.Background(), "analytics"); err != nil {
		t.Fatal(err)
	}
	if query != "terminate=false" {
		t.Errorf("the stop was sent with %q, want terminate=false", query)
	}
}

// A start that fails is the plugin's answer. Sending it again would run the
// plugin again, and DSS runs a second start alongside the first.
func TestStartClusterIsSentOnce(t *testing.T) {
	withQuickClusterActions(t, 5*time.Second)
	var starts int32
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&starts, 1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"message": "no such EKS cluster"}`)
	}))
	err := client.StartCluster(context.Background(), "analytics")
	if err == nil || !strings.Contains(err.Error(), "no such EKS cluster") {
		t.Errorf("err %v; want the plugin's message", err)
	}
	if n := atomic.LoadInt32(&starts); n != 1 {
		t.Errorf("the start was sent %d times", n)
	}
}

// Creating a cluster takes many times the client's request timeout.
func TestStartClusterOutlivesTheRequestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(400 * time.Millisecond)
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(Config{Host: server.URL, APIKey: "k", Timeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.StartCluster(context.Background(), "analytics"); err != nil {
		t.Errorf("a start that took longer than the request timeout failed: %s", err)
	}
}

func withQuickClusterActions(t *testing.T, maxWait time.Duration) {
	t.Helper()
	wait, poll := clusterActionMaxWait, clusterActionPollInterval
	clusterActionMaxWait, clusterActionPollInterval = maxWait, 10*time.Millisecond
	t.Cleanup(func() { clusterActionMaxWait, clusterActionPollInterval = wait, poll })
}

// lostAnswerServer accepts a start or a stop and then loses the answer the
// way something in front of DSS does. The state it reports changes to after
// once settle has passed, or never when settle is negative.
func lostAnswerServer(t *testing.T, lose func(http.ResponseWriter), before, after string, settle time.Duration) (http.Handler, *int32) {
	t.Helper()
	var (
		mu      sync.Mutex
		asked   time.Time
		actions int32
	)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/actions/") {
			atomic.AddInt32(&actions, 1)
			mu.Lock()
			asked = time.Now()
			mu.Unlock()
			lose(w)
			return
		}
		mu.Lock()
		state := before
		if !asked.IsZero() && settle >= 0 && time.Since(asked) >= settle {
			state = after
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "analytics", "state": state})
	}), &actions
}

func gatewayTimeout(w http.ResponseWriter) {
	w.WriteHeader(http.StatusGatewayTimeout)
	_, _ = io.WriteString(w, "<html>504 Gateway Time-out</html>")
}

func dropConnection(w http.ResponseWriter) {
	if hijacker, ok := w.(http.Hijacker); ok {
		if conn, _, err := hijacker.Hijack(); err == nil {
			_ = conn.Close()
		}
	}
}

// A load balancer closes a connection that has said nothing for a minute.
// DSS carries on, so the cluster is watched until it is running, and the
// start is not sent a second time.
func TestStartClusterWaitsWhenTheAnswerIsLost(t *testing.T) {
	for name, lose := range map[string]func(http.ResponseWriter){
		"a gateway answers for DSS": gatewayTimeout,
		"the connection is closed":  dropConnection,
	} {
		t.Run(name, func(t *testing.T) {
			withQuickClusterActions(t, 5*time.Second)
			handler, starts := lostAnswerServer(t, lose, "NONE", "RUNNING", 60*time.Millisecond)
			client := testClient(t, handler)

			if err := client.StartCluster(context.Background(), "analytics"); err != nil {
				t.Errorf("the cluster came up after the answer was lost, and the start failed: %s", err)
			}
			if n := atomic.LoadInt32(starts); n != 1 {
				t.Errorf("the start was sent %d times", n)
			}
		})
	}
}

func TestStopClusterWaitsWhenTheAnswerIsLost(t *testing.T) {
	withQuickClusterActions(t, 5*time.Second)
	const settle = 60 * time.Millisecond
	handler, stops := lostAnswerServer(t, gatewayTimeout, "RUNNING", "NONE", settle)
	client := testClient(t, handler)

	began := time.Now()
	if err := client.StopCluster(context.Background(), "analytics"); err != nil {
		t.Errorf("the cluster stopped after the answer was lost, and the stop failed: %s", err)
	}
	if waited := time.Since(began); waited < settle {
		t.Errorf("the stop returned after %s, while the cluster was still running", waited)
	}
	if n := atomic.LoadInt32(stops); n != 1 {
		t.Errorf("the stop was sent %d times", n)
	}
}

// A start that failed after the connection went cannot be told from one
// still going, so the wait ends at its limit and says what it knows.
func TestStartClusterGivesUpWhenTheClusterNeverComesUp(t *testing.T) {
	withQuickClusterActions(t, 150*time.Millisecond)
	handler, starts := lostAnswerServer(t, gatewayTimeout, "NONE", "RUNNING", -1)
	client := testClient(t, handler)

	err := client.StartCluster(context.Background(), "analytics")
	var unconfirmed *ClusterActionUnconfirmedError
	if !errors.As(err, &unconfirmed) {
		t.Fatalf("err %v; want a ClusterActionUnconfirmedError", err)
	}
	if unconfirmed.Action != "start" || unconfirmed.State != "NONE" {
		t.Errorf("the error says %+v", unconfirmed)
	}
	if n := atomic.LoadInt32(starts); n != 1 {
		t.Errorf("the start was sent %d times", n)
	}
}

// An answer from DSS itself is an answer, whatever it says. Only what is
// lost on the way is waited out.
func TestStartClusterDoesNotWaitOnARefusal(t *testing.T) {
	withQuickClusterActions(t, 5*time.Second)
	var reads int32
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/actions/") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"message": "Cannot start a cluster in RUNNING state"}`)
			return
		}
		atomic.AddInt32(&reads, 1)
		_, _ = io.WriteString(w, `{"state": "RUNNING"}`)
	}))
	err := client.StartCluster(context.Background(), "analytics")
	if err == nil || !strings.Contains(err.Error(), "Cannot start a cluster in RUNNING state") {
		t.Errorf("err %v; want the refusal", err)
	}
	if n := atomic.LoadInt32(&reads); n != 0 {
		t.Errorf("the cluster was read %d times after a refusal", n)
	}
}
