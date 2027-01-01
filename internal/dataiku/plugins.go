package dataiku

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// ---------------------------------------------------------------------------
// Plugins
// ---------------------------------------------------------------------------
//
// Measured against DSS 15.2, because the endpoints do not behave the way
// their shape suggests:
//
//   - An install that DSS refuses answers 200. The refusal is in the future's
//     result, as "errorMessage" and "installationError". A plugin that is not
//     in the store and one that is already installed both come back this way.
//   - A successful delete reports "success": false in its messages. Whether a
//     plugin is gone can only be told by listing.
//   - Reading the settings of a plugin that is not installed answers 403, and
//     deleting one answers 500. Neither is a 404, so existence is decided
//     from the list as well.
//   - Building a plugin's code environment answers 200 and returns the name
//     the environment would have had even when the build failed. The failure
//     is in the result's messages.
//   - Building it twice makes a second environment with "_1" on the end.
//   - A new environment is not selected. The plugin goes on having none until
//     its settings name one, and the settings accept a name that does not
//     exist.
//   - Deleting a plugin deletes the environment its settings name, and leaves
//     any other it built.

// PluginGitSource is where a plugin is fetched from when it does not come
// from the Dataiku store.
type PluginGitSource struct {
	RepositoryURL string
	Checkout      string
	Subpath       string
}

func (g PluginGitSource) body() map[string]any {
	body := map[string]any{
		"gitRepositoryUrl": g.RepositoryURL,
		"gitCheckout":      g.Checkout,
		"gitSubpath":       nil,
	}
	if g.Subpath != "" {
		body["gitSubpath"] = g.Subpath
	}
	return body
}

// ErrPluginAlreadyInstalled is what an install reports when the plugin is
// already on the instance.
var ErrPluginAlreadyInstalled = errors.New("the plugin is already installed")

// ListPlugins returns every plugin on the instance, the ones DSS ships with
// included.
func (c *Client) ListPlugins(ctx context.Context) ([]map[string]any, error) {
	var out []map[string]any
	if err := c.get(ctx, "/plugins/", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetPlugin returns a plugin's entry in the list, and whether it is there.
// There is no call that reads one plugin and reports its absence honestly.
func (c *Client) GetPlugin(ctx context.Context, id string) (map[string]any, bool, error) {
	plugins, err := c.ListPlugins(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, plugin := range plugins {
		if plugin["id"] == id {
			return plugin, true, nil
		}
	}
	return nil, false, nil
}

// InstallPluginFromStore installs the store's current version of a plugin.
func (c *Client) InstallPluginFromStore(ctx context.Context, id string) error {
	return c.runPluginTask(ctx, "/plugins/actions/installFromStore", map[string]any{"pluginId": id},
		"installing plugin "+id+" from the store")
}

// InstallPluginFromGit installs a plugin from a git repository. The plugin's
// id is whatever its plugin.json says, not something the caller chooses.
func (c *Client) InstallPluginFromGit(ctx context.Context, source PluginGitSource) error {
	return c.runPluginTask(ctx, "/plugins/actions/installFromGit", source.body(),
		"installing a plugin from "+source.RepositoryURL)
}

// UpdatePluginFromStore replaces an installed plugin with the store's current
// version.
func (c *Client) UpdatePluginFromStore(ctx context.Context, id string) error {
	return c.runPluginTask(ctx, "/plugins/"+url.PathEscape(id)+"/actions/updateFromStore", nil,
		"updating plugin "+id+" from the store")
}

// UpdatePluginFromGit replaces an installed plugin with another checkout. It
// goes backwards as readily as forwards.
func (c *Client) UpdatePluginFromGit(ctx context.Context, id string, source PluginGitSource) error {
	return c.runPluginTask(ctx, "/plugins/"+url.PathEscape(id)+"/actions/updateFromGit", source.body(),
		"updating plugin "+id+" from "+source.RepositoryURL)
}

// DeletePlugin removes a plugin. Without force DSS refuses while something
// still uses it. The result of the task says nothing useful about whether it
// worked, so this lists afterwards and reports a plugin that is still there.
func (c *Client) DeletePlugin(ctx context.Context, id string, force bool) error {
	what := "deleting plugin " + id
	if err := c.runPluginTask(ctx, "/plugins/"+url.PathEscape(id)+"/actions/delete", map[string]any{"force": force}, what); err != nil {
		return err
	}
	if _, still, err := c.GetPlugin(ctx, id); err != nil {
		return fmt.Errorf("%s: could not confirm it is gone: %w", what, err)
	} else if still {
		return fmt.Errorf("%s: DSS reported no error and the plugin is still installed", what)
	}
	return nil
}

// GetPluginSettings returns a plugin's settings document.
//
// DSS answers 403 "Failed to read plugin permissions" for a plugin that is
// not installed, with the real reason in the detail. That is reported as not
// found, so that callers can tell it from a key that may not read settings.
func (c *Client) GetPluginSettings(ctx context.Context, id string) (map[string]any, error) {
	out := map[string]any{}
	if err := c.get(ctx, "/plugins/"+url.PathEscape(id)+"/settings", nil, &out); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden &&
			strings.Contains(apiErr.Message+" "+apiErr.Detail, "is not installed") {
			apiErr.notFound = true
		}
		return nil, err
	}
	return out, nil
}

// pluginSettingsLocks holds one mutex per plugin id. A plugin's settings are
// one document holding its configuration and all of its presets, and every
// change to it is a read-modify-write that Terraform may run several of at
// once.
var pluginSettingsLocks sync.Map

// UpdatePluginSettings reads a plugin's settings, applies mutate and writes
// the document back. Nothing is written when mutate returns an error.
func (c *Client) UpdatePluginSettings(ctx context.Context, id string, mutate func(map[string]any) error) error {
	lock, _ := pluginSettingsLocks.LoadOrStore(id, &sync.Mutex{})
	mutex := lock.(*sync.Mutex)
	mutex.Lock()
	defer mutex.Unlock()

	settings, err := c.GetPluginSettings(ctx, id)
	if err != nil {
		return err
	}
	if err := mutate(settings); err != nil {
		return err
	}
	return c.post(ctx, "/plugins/"+url.PathEscape(id)+"/settings", nil, settings, nil)
}

// SetPluginCodeEnv makes a plugin use the named code environment. The whole
// settings document is read and written back with the one field changed.
func (c *Client) SetPluginCodeEnv(ctx context.Context, id, envName string) error {
	settings, err := c.GetPluginSettings(ctx, id)
	if err != nil {
		return err
	}
	settings["codeEnvName"] = envName
	return c.post(ctx, "/plugins/"+url.PathEscape(id)+"/settings", nil, settings, nil)
}

// CreatePluginCodeEnv builds the code environment a plugin declares and
// returns its name. It does not select it: follow with SetPluginCodeEnv.
//
// Calling this twice makes two environments, so callers check first.
func (c *Client) CreatePluginCodeEnv(ctx context.Context, id, pythonInterpreter string) (string, error) {
	body := map[string]any{
		"deploymentMode":    "PLUGIN_MANAGED",
		"conda":             false,
		"pythonInterpreter": nil,
	}
	if pythonInterpreter != "" {
		body["pythonInterpreter"] = pythonInterpreter
	}
	result, err := c.pluginTask(ctx, "/plugins/"+url.PathEscape(id)+"/code-env/actions/create", body,
		"building the code environment of plugin "+id)
	if err != nil {
		return "", err
	}
	name, _ := result["envName"].(string)
	if name == "" {
		return "", fmt.Errorf("building the code environment of plugin %s: DSS reported no error and no environment name", id)
	}
	return name, nil
}

// UpdatePluginCodeEnv rebuilds the code environment a plugin has selected,
// which is what picks up changed requirements after the plugin is updated.
func (c *Client) UpdatePluginCodeEnv(ctx context.Context, id string) error {
	return c.runPluginTask(ctx, "/plugins/"+url.PathEscape(id)+"/code-env/actions/update", nil,
		"updating the code environment of plugin "+id)
}

func (c *Client) runPluginTask(ctx context.Context, path string, body any, what string) error {
	_, err := c.pluginTask(ctx, path, body, what)
	return err
}

// pluginTask starts a plugin operation, waits for it and reads the verdict
// out of its result.
func (c *Client) pluginTask(ctx context.Context, path string, body any, what string) (map[string]any, error) {
	future := map[string]any{}
	if err := c.post(ctx, path, nil, body, &future); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	result, err := c.waitForFuture(ctx, future, what)
	if err != nil {
		return nil, err
	}
	if err := pluginResultError(result); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return result, nil
}

// pluginResultError turns the failure a finished plugin task carries in its
// result into an error. DSS reports these two ways: an errorMessage with an
// installationError beside it, or a messages object with its error flag set.
//
// "success" in that messages object is not consulted. A delete that worked
// and a code environment that built both report it false.
func pluginResultError(result map[string]any) error {
	summary, _ := result["errorMessage"].(string)
	detail := ""
	if installation, ok := result["installationError"].(map[string]any); ok {
		detail, _ = installation["message"].(string)
	}
	if summary != "" || detail != "" {
		message := strings.TrimSpace(strings.Join(nonEmpty(summary, detail), ": "))
		if strings.Contains(detail, "already installed") || strings.Contains(detail, "already exists") {
			return fmt.Errorf("%w (%s)", ErrPluginAlreadyInstalled, message)
		}
		return errors.New(message)
	}

	messages, _ := result["messages"].(map[string]any)
	failed, _ := messages["error"].(bool)
	fatal, _ := messages["fatal"].(bool)
	if !failed && !fatal {
		return nil
	}
	items, _ := messages["messages"].([]any)
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if text, _ := item["message"].(string); text != "" {
			return errors.New(text)
		}
	}
	return errors.New("DSS reported an error and gave no message")
}

func nonEmpty(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}
