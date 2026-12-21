package dataiku

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Clusters are the objects under Administration > Clusters: a named set of
// Kubernetes or Hadoop settings that the instance or a project can be pointed
// at. A cluster's type decides what else it is. "manual" is settings and
// nothing more. Any other type comes from a plugin, has parameters of its
// own, and is started and stopped: starting is when an EKS, GKE or AKS
// plugin creates or attaches to the real cluster.
//
// What follows was measured on DSS 15.2.0 and is not what the API reference
// suggests:
//
//   - A cluster that does not exist answers 403 "Failed to read cluster
//     permissions", on GET and DELETE alike, never 404.
//   - Creating a second cluster with a name already taken answers 200 and
//     makes one whose id has a suffix. Renaming one onto another's name is
//     accepted too. Ids are unique; names are not.
//   - The id is derived from the name and is not always the name.
//   - A PUT replaces the document at every depth. An object sent with some of
//     its fields resets the others to their defaults.
//   - A PUT answers 200 to fields it does not know and drops them.
//   - Stopping without saying otherwise also deletes the cluster.
//   - Deleting a running cluster does not stop it first, so whatever the
//     plugin created stays where it is with nothing left that knows about it.
//   - Starting blocks until the plugin is done, and nothing an instance
//     reports says a start is under way: the state reads NONE until it reads
//     RUNNING. A second start sent meanwhile runs alongside the first.

// ClusterStateRunning is the state of a cluster that has been started.
const ClusterStateRunning = "RUNNING"

// ClusterListItem is one entry of the cluster list.
type ClusterListItem struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Type            string `json:"type"`
	Architecture    string `json:"architecture"`
	State           string `json:"state"`
	Owner           string `json:"owner"`
	UsedInProjects  int    `json:"usedInProjects"`
	UsedInScenarios int    `json:"usedInScenarios"`
}

// ClusterUsage says what on the instance runs on a cluster.
type ClusterUsage struct {
	// Projects are the keys of the projects that use it and that the caller
	// can see. A project that inherits the instance default counts when the
	// cluster is that default.
	Projects []string
	// Others counts the projects and scenarios that use it and that the
	// caller cannot see.
	Others int
}

// Total is how many things use the cluster.
func (u ClusterUsage) Total() int { return len(u.Projects) + u.Others }

func clusterPath(id string) string {
	return "/admin/clusters/" + url.PathEscape(id)
}

// ListClusters returns every cluster on the instance.
func (c *Client) ListClusters(ctx context.Context) ([]ClusterListItem, error) {
	var out []ClusterListItem
	if err := c.get(ctx, "/admin/clusters/", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetCluster returns a cluster's document, and false when there is no such
// cluster.
//
// DSS answers 403 for a cluster that does not exist, which is also what a key
// without the right to read one gets. The list tells the two apart: a cluster
// that is listed and cannot be read is a real refusal.
func (c *Client) GetCluster(ctx context.Context, id string) (map[string]any, bool, error) {
	out := map[string]any{}
	err := c.get(ctx, clusterPath(id), nil, &out)
	if err == nil {
		return out, true, nil
	}
	if missing, listErr := c.clusterIsMissing(ctx, id, err); listErr != nil {
		return nil, false, listErr
	} else if missing {
		return nil, false, nil
	}
	return nil, false, err
}

// clusterIsMissing reports whether a failed call failed because the cluster
// is not there.
func (c *Client) clusterIsMissing(ctx context.Context, id string, err error) (bool, error) {
	if IsNotFound(err) {
		return true, nil
	}
	if StatusCode(err) != http.StatusForbidden {
		return false, nil
	}
	clusters, listErr := c.ListClusters(ctx)
	if listErr != nil {
		// The list is refused as well, so the first refusal is the answer.
		if IsUnauthorized(listErr) {
			return false, nil
		}
		return false, listErr
	}
	for _, cluster := range clusters {
		if cluster.ID == id {
			return false, nil
		}
	}
	return true, nil
}

// CreateCluster creates a cluster and returns its document. The id to use
// from then on is the one in the answer.
func (c *Client) CreateCluster(ctx context.Context, definition map[string]any) (map[string]any, error) {
	out := map[string]any{}
	if err := c.post(ctx, "/admin/clusters/", nil, definition, &out); err != nil {
		return nil, err
	}
	if id, _ := out["id"].(string); id == "" {
		return nil, fmt.Errorf("creating the cluster returned no id")
	}
	return out, nil
}

// UpdateCluster read-modify-writes a cluster's document and returns it as it
// was before the change.
//
// The write has to be the whole document: a PUT replaces it at every depth.
func (c *Client) UpdateCluster(ctx context.Context, id string, mutate func(map[string]any) error) (map[string]any, error) {
	current, found, err := c.GetCluster(ctx, id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &APIError{Method: http.MethodGet, Path: clusterPath(id), StatusCode: http.StatusNotFound,
			Message: "there is no cluster with this id", notFound: true}
	}
	before, err := deepCopyDocument(current)
	if err != nil {
		return nil, err
	}
	if err := mutate(current); err != nil {
		return nil, err
	}
	if err := c.put(ctx, clusterPath(id), nil, current, nil); err != nil {
		return nil, err
	}
	return before, nil
}

// ReplaceCluster writes a whole cluster document, as read earlier from the
// same instance. It is how a failed change is undone.
func (c *Client) ReplaceCluster(ctx context.Context, id string, document map[string]any) error {
	return c.put(ctx, clusterPath(id), nil, document, nil)
}

// ClusterUsage reports what uses a cluster.
func (c *Client) ClusterUsage(ctx context.Context, id string) (ClusterUsage, error) {
	var status struct {
		Usages []struct {
			ProjectKey string `json:"projectKey"`
		} `json:"usages"`
		OtherProjects  int `json:"otherProjectUsagesCount"`
		OtherScenarios int `json:"otherScenarioUsagesCount"`
	}
	if err := c.get(ctx, clusterPath(id)+"/status", nil, &status); err != nil {
		return ClusterUsage{}, err
	}
	usage := ClusterUsage{Others: status.OtherProjects + status.OtherScenarios}
	for _, entry := range status.Usages {
		if entry.ProjectKey != "" {
			usage.Projects = append(usage.Projects, entry.ProjectKey)
		}
	}
	return usage, nil
}

// DeleteCluster removes a cluster. One that is already gone is not an error.
//
// It does not stop the cluster, and neither does DSS: stop it first.
func (c *Client) DeleteCluster(ctx context.Context, id string) error {
	err := c.delete(ctx, clusterPath(id), nil)
	if err == nil {
		return nil
	}
	if missing, listErr := c.clusterIsMissing(ctx, id, err); listErr != nil {
		return listErr
	} else if missing {
		return nil
	}
	return err
}

// These bound a start or a stop from the moment it is asked for. Creating a
// managed Kubernetes cluster takes a cloud provider fifteen to twenty-five
// minutes on a good day. They are variables so that tests need not wait.
var (
	clusterActionMaxWait      = 60 * time.Minute
	clusterActionPollInterval = 10 * time.Second
)

// ClusterActionUnconfirmedError is a start or a stop whose answer never
// arrived and whose effect did not show up in time.
type ClusterActionUnconfirmedError struct {
	Action string
	// Lost is why the answer did not arrive.
	Lost error
	// Waited is how long the cluster was watched afterwards.
	Waited time.Duration
	// State is the last state the instance reported.
	State string
}

func (e *ClusterActionUnconfirmedError) Error() string {
	return fmt.Sprintf("the connection was lost while DSS was working on the %s (%s), and %s later the cluster's state is still %s",
		e.Action, e.Lost, e.Waited.Round(time.Second), e.State)
}

func (e *ClusterActionUnconfirmedError) Unwrap() error { return e.Lost }

// StartCluster starts a cluster and waits until it is running.
//
// The call blocks for as long as the plugin behind the cluster type takes. A
// load balancer in front of DSS will usually close a connection that has
// been silent for a minute, long before a cluster is created, while DSS
// carries on. When the answer is lost that way the cluster is watched until
// it reads RUNNING. A start that failed after the connection went cannot be
// told from one still going, because the state reads NONE in both cases, so
// that wait runs to its limit.
//
// It is never sent twice. DSS runs a second start alongside the first, and
// for a type that creates a cluster that means two of them.
func (c *Client) StartCluster(ctx context.Context, id string) error {
	return c.clusterAction(ctx, id, "start", nil, func(state string) bool { return state == ClusterStateRunning })
}

// StopCluster stops a cluster and keeps its definition.
//
// terminate is always sent as false. Left out, DSS deletes the cluster once
// it has stopped.
func (c *Client) StopCluster(ctx context.Context, id string) error {
	query := url.Values{"terminate": {"false"}}
	return c.clusterAction(ctx, id, "stop", query, func(state string) bool { return state != ClusterStateRunning })
}

func (c *Client) clusterAction(ctx context.Context, id, action string, query url.Values, done func(state string) bool) error {
	ctx, cancel := context.WithTimeout(ctx, clusterActionMaxWait)
	defer cancel()

	began := time.Now()
	err := c.post(longRunning(ctx), clusterPath(id)+"/actions/"+action, query, nil, nil)
	if err == nil || !answerWasLost(ctx, err) {
		return err
	}

	lost := err
	state := "unknown"
	for {
		if sleepErr := sleepWithContext(ctx, clusterActionPollInterval); sleepErr != nil {
			return &ClusterActionUnconfirmedError{Action: action, Lost: lost, Waited: time.Since(began), State: state}
		}
		document, found, getErr := c.GetCluster(ctx, id)
		if getErr != nil {
			if isContextError(getErr) {
				return &ClusterActionUnconfirmedError{Action: action, Lost: lost, Waited: time.Since(began), State: state}
			}
			// The instance may be briefly unreachable for the same reason the
			// answer was lost. Keep watching.
			continue
		}
		if !found {
			return fmt.Errorf("the cluster disappeared while DSS was working on the %s", action)
		}
		state, _ = document["state"].(string)
		if done(state) {
			return nil
		}
	}
}

// answerWasLost reports whether a failed call failed on the way and not at
// DSS: the connection broke, or something in between answered for it.
func answerWasLost(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	// Anything that is not an answer from the API is a transport failure.
	return true
}

type longRunningKey struct{}

// longRunning marks a request that may legitimately take far longer than the
// client's request timeout. It is bounded by its context instead.
func longRunning(ctx context.Context) context.Context {
	return context.WithValue(ctx, longRunningKey{}, true)
}

func isLongRunning(ctx context.Context) bool {
	long, _ := ctx.Value(longRunningKey{}).(bool)
	return long
}
