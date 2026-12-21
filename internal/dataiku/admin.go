package dataiku

import (
	"context"
	"net/url"
	"sort"
	"strings"
)

// ---------------------------------------------------------------------------
// Users
// ---------------------------------------------------------------------------

// UserListItem is one entry of GET /admin/users/.
type UserListItem struct {
	Login       string   `json:"login"`
	DisplayName string   `json:"displayName"`
	Email       string   `json:"email"`
	SourceType  string   `json:"sourceType"`
	UserProfile string   `json:"userProfile,omitempty"`
	Enabled     bool     `json:"enabled"`
	Groups      []string `json:"groups"`
}

// CreateUserRequest is the body of POST /admin/users/.
type CreateUserRequest struct {
	Login       string   `json:"login"`
	Password    string   `json:"password,omitempty"`
	DisplayName string   `json:"displayName"`
	SourceType  string   `json:"sourceType"`
	Groups      []string `json:"groups"`
	UserProfile string   `json:"userProfile,omitempty"`
	Email       string   `json:"email,omitempty"`
}

// ListUsers returns every user on the instance.
func (c *Client) ListUsers(ctx context.Context) ([]UserListItem, error) {
	var out []UserListItem
	if err := c.get(ctx, "/admin/users/", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateUser creates a user.
func (c *Client) CreateUser(ctx context.Context, req CreateUserRequest) error {
	if req.Groups == nil {
		req.Groups = []string{}
	}
	return c.post(ctx, "/admin/users/", nil, req, nil)
}

// GetUser returns a user's raw settings document.
func (c *Client) GetUser(ctx context.Context, login string) (map[string]any, error) {
	out := map[string]any{}
	if err := c.get(ctx, "/admin/users/"+url.PathEscape(login), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateUser read-modify-writes a user so that fields this provider does not
// model (credentials, secrets, user properties) are preserved.
func (c *Client) UpdateUser(ctx context.Context, login string, mutate func(map[string]any)) error {
	current, err := c.GetUser(ctx, login)
	if err != nil {
		return err
	}
	mutate(current)
	return c.put(ctx, "/admin/users/"+url.PathEscape(login), nil, current, nil)
}

// DeleteUser removes a user.
func (c *Client) DeleteUser(ctx context.Context, login string) error {
	return c.delete(ctx, "/admin/users/"+url.PathEscape(login), nil)
}

// ---------------------------------------------------------------------------
// Groups
// ---------------------------------------------------------------------------

// GroupListItem is one entry of GET /admin/groups/.
type GroupListItem struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	SourceType  string `json:"sourceType"`
	Admin       bool   `json:"admin"`
}

// CreateGroupRequest is the body of POST /admin/groups/.
type CreateGroupRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	SourceType  string `json:"sourceType"`
}

// ListGroups returns every group on the instance.
func (c *Client) ListGroups(ctx context.Context) ([]GroupListItem, error) {
	var out []GroupListItem
	if err := c.get(ctx, "/admin/groups/", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateGroup creates a group.
func (c *Client) CreateGroup(ctx context.Context, req CreateGroupRequest) error {
	return c.post(ctx, "/admin/groups/", nil, req, nil)
}

// GetGroup returns a group's raw definition.
func (c *Client) GetGroup(ctx context.Context, name string) (map[string]any, error) {
	out := map[string]any{}
	if err := c.get(ctx, "/admin/groups/"+url.PathEscape(name), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateGroup read-modify-writes a group definition. DSS grows new
// "may<Something>" ability flags between releases; keeping the untouched keys
// means upgrading DSS never silently revokes an ability this provider version
// does not know about.
func (c *Client) UpdateGroup(ctx context.Context, name string, mutate func(map[string]any)) error {
	current, err := c.GetGroup(ctx, name)
	if err != nil {
		return err
	}
	mutate(current)
	return c.put(ctx, "/admin/groups/"+url.PathEscape(name), nil, current, nil)
}

// DeleteGroup removes a group.
func (c *Client) DeleteGroup(ctx context.Context, name string) error {
	return c.delete(ctx, "/admin/groups/"+url.PathEscape(name), nil)
}

// ---------------------------------------------------------------------------
// Connections
// ---------------------------------------------------------------------------

// CreateConnectionRequest is the body of POST /admin/connections/.
type CreateConnectionRequest struct {
	Name          string         `json:"name"`
	Type          string         `json:"type"`
	Description   string         `json:"description,omitempty"`
	Params        map[string]any `json:"params"`
	UsableBy      string         `json:"usableBy"`
	AllowedGroups []string       `json:"allowedGroups"`
}

// ListConnections returns every connection, keyed by connection name.
func (c *Client) ListConnections(ctx context.Context) (map[string]map[string]any, error) {
	out := map[string]map[string]any{}
	if err := c.get(ctx, "/admin/connections/", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateConnection creates a connection.
func (c *Client) CreateConnection(ctx context.Context, req CreateConnectionRequest) error {
	if req.Params == nil {
		req.Params = map[string]any{}
	}
	if req.AllowedGroups == nil {
		req.AllowedGroups = []string{}
	}
	return c.post(ctx, "/admin/connections/", nil, req, nil)
}

// GetConnection returns a connection's raw settings.
func (c *Client) GetConnection(ctx context.Context, name string) (map[string]any, error) {
	out := map[string]any{}
	if err := c.get(ctx, "/admin/connections/"+url.PathEscape(name), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateConnection read-modify-writes a connection's settings.
func (c *Client) UpdateConnection(ctx context.Context, name string, mutate func(map[string]any)) error {
	current, err := c.GetConnection(ctx, name)
	if err != nil {
		return err
	}
	mutate(current)
	return c.put(ctx, "/admin/connections/"+url.PathEscape(name), nil, current, nil)
}

// DeleteConnection removes a connection.
func (c *Client) DeleteConnection(ctx context.Context, name string) error {
	return c.delete(ctx, "/admin/connections/"+url.PathEscape(name), nil)
}

// ---------------------------------------------------------------------------
// Code environments
// ---------------------------------------------------------------------------

// CodeEnvListItem is one entry of GET /admin/code-envs/.
type CodeEnvListItem struct {
	EnvName        string `json:"envName"`
	EnvLang        string `json:"envLang"`
	DeploymentMode string `json:"deploymentMode"`
	IsUpToDate     bool   `json:"isUptodate"`
}

// CreateCodeEnvRequest is the body of POST /admin/code-envs/{lang}/{name}.
type CreateCodeEnvRequest struct {
	DeploymentMode    string `json:"deploymentMode"`
	PythonInterpreter string `json:"pythonInterpreter,omitempty"`
	Conda             bool   `json:"conda,omitempty"`
}

func codeEnvPath(lang, name string) string {
	return "/admin/code-envs/" + url.PathEscape(lang) + "/" + url.PathEscape(name)
}

// ListCodeEnvs returns every code environment on the instance.
func (c *Client) ListCodeEnvs(ctx context.Context) ([]CodeEnvListItem, error) {
	var out []CodeEnvListItem
	if err := c.get(ctx, "/admin/code-envs/", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateCodeEnv creates a code environment. Creation only registers the
// environment; packages are installed by UpdateCodeEnvPackages.
func (c *Client) CreateCodeEnv(ctx context.Context, lang, name string, req CreateCodeEnvRequest) error {
	return c.post(ctx, codeEnvPath(lang, name), nil, req, nil)
}

// GetCodeEnv returns a code environment's raw settings document.
func (c *Client) GetCodeEnv(ctx context.Context, lang, name string) (map[string]any, error) {
	out := map[string]any{}
	if err := c.get(ctx, codeEnvPath(lang, name), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateCodeEnv read-modify-writes a code environment's settings.
func (c *Client) UpdateCodeEnv(ctx context.Context, lang, name string, mutate func(map[string]any)) error {
	current, err := c.GetCodeEnv(ctx, lang, name)
	if err != nil {
		return err
	}
	mutate(current)
	return c.put(ctx, codeEnvPath(lang, name), nil, current, nil)
}

// UpdateCodeEnvPackages resolves and installs the environment's packages, and
// builds and pushes its container images when it is built for any container
// configuration. DSS runs pip or conda and then docker, so it needs network
// access on the instance and takes minutes.
//
// Asked plainly, DSS holds the request open until all of that is done, which
// the per-request timeout cuts short. So it is asked not to wait: DSS answers
// at once with a task, and the task is polled. The result is the same
// document either way, with a failed build reported inside it.
func (c *Client) UpdateCodeEnvPackages(ctx context.Context, lang, name string) (map[string]any, error) {
	started := map[string]any{}
	query := url.Values{"wait": {"false"}}
	if err := c.post(ctx, codeEnvPath(lang, name)+"/packages", query, nil, &started); err != nil {
		return nil, err
	}
	// An answer that is not a task is the result itself.
	if _, isTask := started["hasResult"]; !isTask {
		return started, nil
	}
	return c.waitForFuture(ctx, started, "installing the packages of code environment "+name)
}

// DeleteCodeEnv removes a code environment.
func (c *Client) DeleteCodeEnv(ctx context.Context, lang, name string) error {
	return c.delete(ctx, codeEnvPath(lang, name), nil)
}

// CodeEnvLogs lists the log files DSS kept for a code environment. Each entry
// carries at least a "name".
func (c *Client) CodeEnvLogs(ctx context.Context, lang, name string) ([]map[string]any, error) {
	var out []map[string]any
	if err := c.get(ctx, codeEnvPath(lang, name)+"/logs", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CodeEnvLog fetches one code environment log. DSS serves these as plain text.
func (c *Client) CodeEnvLog(ctx context.Context, lang, name, logName string) (string, error) {
	var out string
	if err := c.get(ctx, codeEnvPath(lang, name)+"/logs/"+url.PathEscape(logName), nil, &out); err != nil {
		return "", err
	}
	return out, nil
}

// CodeEnvFailureLog returns the tail of a code environment's most recent log,
// which is where DSS records why a build failed.
//
// Creating an environment is two steps behind one API call: DSS registers it
// and then builds a virtualenv, and the call returns as soon as the first has
// happened. When the build then fails the environment does not exist, and
// every later request for it answers 500 with a message about a missing
// desc.json that says nothing about the cause. The log does: a missing
// interpreter, for instance, appears there as
//
//	_create-virtualenv.sh: line 17: python3.9: command not found
//
// This is only ever used to make an error message useful, so it reports
// nothing rather than an error of its own when the logs cannot be read.
func (c *Client) CodeEnvFailureLog(ctx context.Context, lang, name string, maxLines int) string {
	logs, err := c.CodeEnvLogs(ctx, lang, name)
	if err != nil || len(logs) == 0 {
		return ""
	}

	logName, _ := logs[len(logs)-1]["name"].(string)
	if logName == "" {
		return ""
	}

	body, err := c.CodeEnvLog(ctx, lang, name, logName)
	if err != nil || strings.TrimSpace(body) == "" {
		return ""
	}

	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

// TestConnection asks DSS to actually dial the connection, rather than merely
// confirming the document parsed. Note the path is /connections/, not
// /admin/connections/.
//
// DSS answers with connectionOK=false for a reachable-but-misconfigured
// connection, and returns an error for connection types where testing is not
// supported at all.
func (c *Client) TestConnection(ctx context.Context, name string) (bool, error) {
	out := map[string]any{}
	if err := c.get(ctx, "/connections/"+url.PathEscape(name)+"/test", nil, &out); err != nil {
		return false, err
	}
	ok, _ := out["connectionOK"].(bool)
	return ok, nil
}

// LicensedUserProfiles returns the user profiles this instance's licence
// defines, sorted.
//
// This exists because of a failure that cannot be undone. DSS accepts a user
// whose userProfile it does not recognise, stores it, and from then on every
// project create, user edit and user delete fails with
//
//	NullPointerException: Cannot read field "profile" because the return value
//	of "LicenseEnforcementService.getUserProfileByNameOrFallback(String)" is null
//
// Neither the public API nor dsscli can repair it, because both go through
// that same lookup. Confirmed on a fresh DSS 15.0.0 whose licence defines only
// NONE: a user created with NONE was harmless, and the next user created with
// DESIGNER broke the instance.
//
// Which profiles exist depends entirely on the licence, so the only way to
// check a value before sending it is to ask the instance.
func (c *Client) LicensedUserProfiles(ctx context.Context) ([]string, error) {
	profiles, _, err := c.LicensingProfiles(ctx)
	return profiles, err
}

// LicensingProfiles returns the profiles the instance licences and the
// profile it falls back to, which is the field that decides whether sending
// an unlicensed profile is dangerous.
//
// On an instance with a licence, fallbackProfile is set and DSS protects
// itself: a profile it does not licence is accepted and mapped onto the
// fallback, and a profile that does not exist at all is refused with a 500
// and nothing is stored. Measured against DSS 15 licensed as Free Edition,
// where licensedProfiles was DESIGNER and NONE, fallbackProfile was DESIGNER,
// and a user created with DATA_SCIENTIST worked.
//
// On an instance with no licence there is no fallback, and the same writes
// are accepted and stored with a null profile, after which every project
// create, user edit and user delete fails for good.
//
// So the fallback is what separates the two, and an empty one is the signal
// that a profile has to be checked before it is written.
func (c *Client) LicensingProfiles(ctx context.Context) ([]string, string, error) {
	var status struct {
		Limits struct {
			LicensedProfiles map[string]any `json:"licensedProfiles"`
			FallbackProfile  string         `json:"fallbackProfile"`
		} `json:"limits"`
	}
	if err := c.get(ctx, "/admin/licensing/status", nil, &status); err != nil {
		return nil, "", err
	}

	profiles := make([]string, 0, len(status.Limits.LicensedProfiles))
	for name := range status.Limits.LicensedProfiles {
		profiles = append(profiles, name)
	}
	sort.Strings(profiles)
	return profiles, status.Limits.FallbackProfile, nil
}
