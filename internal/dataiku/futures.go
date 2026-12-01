package dataiku

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

// DSS answers slow operations with a "future": a handle on work that carries
// on after the request has returned. Installing a plugin and building its code
// environment both work this way.
//
// What a future looks like was measured against DSS 15.2, and it comes in
// more shapes than the name suggests:
//
//   - Still running: "hasResult" is false and "jobId" names it. Poll
//     GET /futures/<jobId> until hasResult turns true.
//   - Already over by the time the first response is written: hasResult is
//     true, the result is right there, and there is no jobId at all. This is
//     how a refused install comes back.
//   - Failed with an exception: the poll itself answers 500 with the usual
//     DSS error body. A git checkout that does not exist ends this way. DSS
//     then forgets the future, so the error can be read exactly once and the
//     poll must not be retried.
//
// A future that finished is not a future that worked. The HTTP status is 200
// either way, and whether the operation succeeded is in the result, in a
// place that depends on the operation. Callers have to look.

const (
	futurePollInterval = time.Second
	futureMaxWait      = 30 * time.Minute
)

// waitForFuture follows a future to its end and returns its result. what
// names the operation for error messages.
func (c *Client) waitForFuture(ctx context.Context, future map[string]any, what string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, futureMaxWait)
	defer cancel()

	for {
		if aborted, _ := future["aborted"].(bool); aborted {
			return nil, fmt.Errorf("%s was aborted on the instance", what)
		}
		if done, _ := future["hasResult"].(bool); done {
			result, _ := future["result"].(map[string]any)
			if result == nil {
				result = map[string]any{}
			}
			return result, nil
		}

		jobID, _ := future["jobId"].(string)
		if jobID == "" {
			return nil, fmt.Errorf("%s returned neither a result nor a job to wait for", what)
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("gave up waiting for %s (job %s): %w", what, jobID, ctx.Err())
		case <-time.After(futurePollInterval):
		}

		next := map[string]any{}
		if err := c.get(readOnce(ctx), "/futures/"+url.PathEscape(jobID), nil, &next); err != nil {
			return nil, fmt.Errorf("%s failed: %w", what, err)
		}
		future = next
	}
}
