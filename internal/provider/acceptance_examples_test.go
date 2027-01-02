package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/go-version"
	"github.com/hashicorp/terraform-exec/tfexec"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// exampleRun drives one directory under examples/ with the terraform binary
// and this checkout's provider, against whatever testAccSetup chose: the
// in-process fake, or the instance DATAIKU_HOST names.
//
// The rest of the suite goes through terraform-plugin-testing. That library
// cannot be used here. It converts state to a legacy form before every check
// and again before destroying, and the conversion fails on any resource that
// uses for_each, which the examples do because that is how a caller writes
// "one of these per team". So this applies the example the way its reader
// will, and checks what the instance holds afterwards.
//
// The files are the ones in the repository, copied unchanged. A second copy
// written into a test would go on passing after the example stopped working.
type exampleRun struct {
	t   *testing.T
	tf  *tfexec.Terraform
	dir string
}

// exampleMirrorVersion is the version this checkout's build is filed under.
// No release will carry it, and it satisfies any ">= 0.x" an example writes.
const exampleMirrorVersion = "0.99.0"

// newExampleRun builds the provider, copies the example into a directory of
// its own and initialises it there. It skips unless TF_ACC is set, like every
// other test that applies something, and unless Terraform is at least
// minVersion.
func newExampleRun(t *testing.T, name, minVersion string) *exampleRun {
	t.Helper()

	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance tests are skipped unless TF_ACC is set")
	}

	terraformPath := os.Getenv("TF_ACC_TERRAFORM_PATH")
	if terraformPath == "" {
		found, err := exec.LookPath("terraform")
		if err != nil {
			t.Fatalf("terraform is not on PATH and TF_ACC_TERRAFORM_PATH is not set: %s", err)
		}
		terraformPath = found
	}

	work := t.TempDir()

	// A filesystem mirror holding this build, and a CLI configuration that
	// sends Terraform there for this provider and nowhere else. dev_overrides
	// would be less to write, but init still downloads an overridden provider
	// from the registry, and the registry counts it.
	exe := "terraform-provider-dataiku_v" + exampleMirrorVersion
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	mirror := filepath.Join(work, "mirror")
	binary := filepath.Join(mirror, "registry.terraform.io", "amrutp24", "dataiku",
		exampleMirrorVersion, runtime.GOOS+"_"+runtime.GOARCH, exe)
	if err := os.MkdirAll(filepath.Dir(binary), 0o755); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the provider failed: %s\n%s", err, out)
	}

	cliConfig := filepath.Join(work, "terraform.rc")
	// Forward slashes: this is HCL, and a Windows path's backslashes would be
	// read as escapes.
	rc := fmt.Sprintf(`provider_installation {
  filesystem_mirror {
    path    = %q
    include = ["registry.terraform.io/amrutp24/dataiku"]
  }
  direct {
    exclude = ["registry.terraform.io/amrutp24/dataiku"]
  }
}
`, filepath.ToSlash(mirror))
	if err := os.WriteFile(cliConfig, []byte(rc), 0o600); err != nil {
		t.Fatal(err)
	}

	// The copy keeps the repository's layout, because an example may call a
	// module by the path it has here: ../../modules/dss-platform.
	tree := filepath.Join(work, "tree")
	dir := filepath.Join(tree, "examples", name)
	if copied := copyTerraformFiles(t, filepath.Join("..", "..", "examples", name), dir); copied == 0 {
		t.Fatalf("no Terraform files in examples/%s", name)
	}
	copyTerraformFiles(t, filepath.Join("..", "..", "modules"), filepath.Join(tree, "modules"))

	tf, err := tfexec.NewTerraform(dir, terraformPath)
	if err != nil {
		t.Fatal(err)
	}

	// tfexec takes the whole environment or none of it, and refuses a few
	// variables it wants to manage itself.
	env := map[string]string{}
	for _, pair := range os.Environ() {
		if key, value, ok := strings.Cut(pair, "="); ok && key != "" {
			env[key] = value
		}
	}
	for _, key := range tfexec.ProhibitedEnv(env) {
		delete(env, key)
	}
	env["TF_CLI_CONFIG_FILE"] = cliConfig
	if err := tf.SetEnv(env); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	have, _, err := tf.Version(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if have.LessThan(version.Must(version.NewVersion(minVersion))) {
		t.Skipf("examples/%s needs Terraform %s, this is %s", name, minVersion, have)
	}

	if err := tf.Init(ctx); err != nil {
		t.Fatalf("terraform init failed: %s", err)
	}

	run := &exampleRun{t: t, tf: tf, dir: dir}

	// Whatever the test did or did not get to, take it all down again. The
	// variables file is whichever one the last step wrote.
	t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join(dir, "terraform.tfstate")); err != nil {
			return
		}
		if err := tf.Destroy(ctx); err != nil {
			t.Errorf("terraform destroy failed, something may be left on the instance: %s", err)
		}
	})

	return run
}

// copyTerraformFiles copies every .tf file under from to the same place under
// to, and reports how many there were. Nothing else comes along: no state, no
// lock file, no .terraform directory left behind by somebody trying the
// example by hand.
func copyTerraformFiles(t *testing.T, from, to string) int {
	t.Helper()

	copied := 0
	err := filepath.WalkDir(from, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".terraform" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".tf" {
			return nil
		}
		relative, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, relative)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		copied++
		return os.WriteFile(target, content, 0o600)
	})
	if err != nil {
		t.Fatalf("copying %s: %s", from, err)
	}
	return copied
}

// setVariables replaces the example's inputs. They go in a file Terraform
// loads by itself, so plan, apply and destroy all see the same ones.
func (r *exampleRun) setVariables(variables map[string]any) {
	r.t.Helper()
	encoded, err := json.MarshalIndent(variables, "", "  ")
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, "terraform.tfvars.json"), encoded, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// apply applies the example with the current variables, then plans again and
// fails if Terraform still wants to change something. A second plan that is
// not empty is how drift against a real instance shows up.
func (r *exampleRun) apply() {
	r.t.Helper()
	ctx := context.Background()
	if err := r.tf.Apply(ctx); err != nil {
		r.t.Fatalf("terraform apply failed: %s", err)
	}
	changes, err := r.tf.Plan(ctx)
	if err != nil {
		r.t.Fatalf("terraform plan after apply failed: %s", err)
	}
	if changes {
		r.t.Fatal("the plan after apply is not empty: the example does not settle on this instance")
	}
}

// destroy removes everything the example made and fails the test if it
// cannot.
func (r *exampleRun) destroy() {
	r.t.Helper()
	if err := r.tf.Destroy(context.Background()); err != nil {
		r.t.Fatalf("terraform destroy failed: %s", err)
	}
}

// planError plans with the current variables and returns what Terraform
// refused with, or fails if it refused nothing.
func (r *exampleRun) planError() string {
	r.t.Helper()
	var stderr bytes.Buffer
	r.tf.SetStderr(&stderr)
	defer r.tf.SetStderr(nil)

	_, err := r.tf.Plan(context.Background())
	if err == nil {
		r.t.Fatal("terraform plan succeeded, and it should have been refused")
	}
	// Terraform wraps its messages, so a phrase can be split across lines.
	return strings.Join(strings.Fields(err.Error()+" "+stderr.String()), " ")
}

// stateFile returns the state as it sits on disk, which is the thing a secret
// must not be in.
func (r *exampleRun) stateFile() string {
	r.t.Helper()
	content, err := os.ReadFile(filepath.Join(r.dir, "terraform.tfstate"))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(content)
}

// output returns one output of the example, decoded from JSON.
func (r *exampleRun) output(name string, into any) {
	r.t.Helper()
	outputs, err := r.tf.Output(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	value, ok := outputs[name]
	if !ok {
		r.t.Fatalf("the example has no output named %q", name)
	}
	if err := json.Unmarshal(value.Value, into); err != nil {
		r.t.Fatal(err)
	}
}

// TestAccExampleLLMAccess runs examples/llm-access through what a platform
// team does with it: give two teams their models, take one team off a shared
// connection, rotate a key.
//
// Against a real instance this makes no model call. The keys are made up, so
// what it shows is that DSS stores the connections as asked and Terraform
// keeps the keys out of state, not that a model provider would answer.
func TestAccExampleLLMAccess(t *testing.T) {
	fake := testAccSetup(t)
	run := newExampleRun(t, "llm-access", "1.11.0")

	fraud, support := randName(t, "fraud"), randName(t, "support")
	openai, anthropic, bedrock := randName(t, "openai"), randName(t, "anthropic"), randName(t, "bedrock")

	const (
		firstOpenAIKey  = "sk-first-made-up-key-0001"
		secondOpenAIKey = "sk-second-made-up-key-0002"
		anthropicKey    = "sk-ant-made-up-key-0001"
	)

	// keys is what the run is given: nothing at all on a run that rotates
	// and creates nothing.
	variables := func(sharedWith []string, keys map[string]any, openaiKeyVersion string) map[string]any {
		return map[string]any{
			"dss_url": os.Getenv("DATAIKU_HOST"),
			"teams": map[string]any{
				fraud:   map[string]any{"description": "Fraud models"},
				support: map[string]any{"description": "Support assistants"},
			},
			"llm_connections": map[string]any{
				openai: map[string]any{
					"type":        "OpenAI",
					"teams":       sharedWith,
					"params_json": `{"cachingEnabled": true}`,
					"key_version": openaiKeyVersion,
				},
				anthropic: map[string]any{
					"type":  "Anthropic",
					"teams": []string{support},
				},
				// Takes no key, which is the branch of the example that
				// sends none.
				bedrock: map[string]any{
					"type":        "Bedrock",
					"teams":       []string{fraud},
					"params_json": `{"region": "us-east-1"}`,
				},
			},
			"llm_api_keys": keys,
		}
	}
	bothKeys := map[string]any{openai: firstOpenAIKey, anthropic: anthropicKey}
	noKeys := map[string]any{}

	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}

	// stored reads a connection back from the instance itself, so the checks
	// below hold against real DSS as well as the fake.
	stored := func(name string) (map[string]any, map[string]any) {
		t.Helper()
		conn, err := client.GetConnection(context.Background(), name)
		if err != nil {
			t.Fatalf("reading connection %s: %s", name, err)
		}
		params, _ := conn["params"].(map[string]any)
		return conn, params
	}

	usableOnlyBy := func(name string, want ...string) {
		t.Helper()
		conn, _ := stored(name)
		if got := stringFromMap(conn, "usableBy"); got != "ALLOWED" {
			t.Errorf("%s: usableBy = %q, want ALLOWED", name, got)
		}
		got := stringSliceFromMap(conn, "allowedGroups")
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: allowedGroups = %v, want %v", name, got, want)
		}
	}

	// holdsKey checks the instance has a key for the connection and does not
	// hand it back in clear. Only the fake can say which key it is.
	holdsKey := func(name, sent string) {
		t.Helper()
		_, params := stored(name)
		got, _ := params["apiKey"].(string)
		if got == "" {
			t.Errorf("%s: the instance holds no key", name)
		}
		if got == sent {
			t.Errorf("%s: the instance returned the key in clear", name)
		}
		if fake != nil {
			if kept, _ := fake.storedConnectionParam(name, "apiKey").(string); kept != sent {
				t.Errorf("%s: the instance does not hold the key that was sent", name)
			}
		}
	}

	encryptedKey := func(name string) string {
		t.Helper()
		_, params := stored(name)
		got, _ := params["apiKey"].(string)
		return got
	}

	noKeyInState := func() {
		t.Helper()
		state := run.stateFile()
		for _, key := range []string{firstOpenAIKey, secondOpenAIKey, anthropicKey} {
			if strings.Contains(state, key) {
				t.Errorf("the key starting %s is in the state file", key[:9])
			}
		}
	}

	// A connection that names a team nobody defined is refused before
	// anything is created.
	run.setVariables(variables([]string{fraud, "a-team-that-is-not-defined"}, bothKeys, "1"))
	if refusal := run.planError(); !strings.Contains(refusal, "names a team that is not in var.teams") {
		t.Fatalf("an unknown team was refused with the wrong message: %s", refusal)
	}

	// Two teams, three connections.
	run.setVariables(variables([]string{fraud, support}, bothKeys, "1"))
	run.apply()

	usableOnlyBy(openai, fraud, support)
	usableOnlyBy(anthropic, support)
	usableOnlyBy(bedrock, fraud)
	holdsKey(openai, firstOpenAIKey)
	holdsKey(anthropic, anthropicKey)
	if _, params := stored(bedrock); params["apiKey"] != nil && params["apiKey"] != "" {
		t.Errorf("%s: a key was stored on a connection that was given none", bedrock)
	}
	if _, params := stored(openai); params["cachingEnabled"] != true {
		t.Errorf("%s: cachingEnabled = %v, want true", openai, params["cachingEnabled"])
	}
	if _, params := stored(bedrock); params["region"] != "us-east-1" {
		t.Errorf("%s: region = %v, want us-east-1", bedrock, params["region"])
	}
	noKeyInState()
	// The example's README says what state holds in place of the key: the
	// encrypted form the instance returns. Keep that sentence true.
	if encrypted := encryptedKey(openai); !strings.Contains(run.stateFile(), encrypted) {
		t.Errorf("%s: state does not hold the encrypted key the instance returns; the example's README says it does", openai)
	}

	var access map[string][]string
	run.output("access", &access)
	if want := []string{anthropic, openai}; !slices.Equal(access[support], want) {
		t.Errorf("output access[%s] = %v, want %v", support, access[support], want)
	}

	// One team comes off the shared connection, on a run that is given no
	// keys at all, which is the ordinary case: whoever changes a team's access
	// should not need the secrets. The connection keeps its key and settings.
	encryptedBefore := encryptedKey(openai)
	run.setVariables(variables([]string{fraud}, noKeys, "1"))
	run.apply()

	usableOnlyBy(openai, fraud)
	usableOnlyBy(anthropic, support)
	holdsKey(openai, firstOpenAIKey)
	holdsKey(anthropic, anthropicKey)
	// A real instance will not say which key it holds. What it returns is
	// the key encrypted, and if the update had stored that as though it were
	// a new key, it would have been encrypted a second time and grown.
	if after := encryptedKey(openai); len(after) != len(encryptedBefore) {
		t.Errorf("%s: the encrypted key went from %d to %d characters when only the groups changed",
			openai, len(encryptedBefore), len(after))
	}
	if _, params := stored(openai); params["cachingEnabled"] != true {
		t.Errorf("%s: cachingEnabled was lost when the groups changed", openai)
	}
	noKeyInState()

	// A new key for one connection, and a new marker on that connection to
	// make Terraform send it. Only that key is supplied, and the other
	// connection keeps its own.
	run.setVariables(variables([]string{fraud}, map[string]any{openai: secondOpenAIKey}, "2"))
	run.apply()

	holdsKey(openai, secondOpenAIKey)
	holdsKey(anthropic, anthropicKey)
	usableOnlyBy(openai, fraud)
	if _, params := stored(openai); params["cachingEnabled"] != true {
		t.Errorf("%s: cachingEnabled was lost when the key was rotated", openai)
	}
	noKeyInState()

	// And all of it goes again.
	run.destroy()
	for _, name := range []string{openai, anthropic, bedrock} {
		if _, err := client.GetConnection(context.Background(), name); !dataiku.IsNotFound(err) {
			t.Errorf("connection %s is still on the instance after destroy (%v)", name, err)
		}
	}
	for _, name := range []string{fraud, support} {
		if _, err := client.GetGroup(context.Background(), name); !dataiku.IsNotFound(err) {
			t.Errorf("group %s is still on the instance after destroy (%v)", name, err)
		}
	}
}

// TestAccExamplePlatform applies examples/platform as it is written: a folder,
// two groups, a Python environment, and a project the groups are granted on.
//
// It needs a real instance, because the example makes a project folder and the
// fake has none. And the example's names are fixed, ANALYTICS and
// data_scientists among them, so it only runs when DATAIKU_TEST_FIXED_NAMES
// says the instance is one where those names are free to take and to delete.
func TestAccExamplePlatform(t *testing.T) {
	if testAccSetup(t) != nil {
		t.Skip("project folders are only exercised against a real instance")
	}
	if os.Getenv("DATAIKU_TEST_FIXED_NAMES") == "" {
		t.Skip("examples/platform creates objects with fixed names; set DATAIKU_TEST_FIXED_NAMES=1 to run it against a throwaway instance")
	}
	run := newExampleRun(t, "platform", "1.5.0")

	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	run.setVariables(map[string]any{
		"dss_url":            os.Getenv("DATAIKU_HOST"),
		"owner":              "admin",
		"python_interpreter": testAccPythonInterpreter(t),
	})
	run.apply()

	var projectKeys []string
	run.output("project_keys", &projectKeys)
	if !slices.Equal(projectKeys, []string{"ANALYTICS"}) {
		t.Errorf("output project_keys = %v, want [ANALYTICS]", projectKeys)
	}

	if _, err := client.GetProjectMetadata(ctx, "ANALYTICS"); err != nil {
		t.Errorf("the project is not on the instance: %s", err)
	}
	for _, group := range []string{"data_scientists", "readers_analytics"} {
		if _, err := client.GetGroup(ctx, group); err != nil {
			t.Errorf("group %s is not on the instance: %s", group, err)
		}
	}
	env, err := client.GetCodeEnv(ctx, "PYTHON", "ml-python")
	if err != nil {
		t.Fatalf("the code environment is not on the instance: %s", err)
	}
	// What pip installed is the point of the example: an environment that is
	// ready, not one that is defined.
	installed := strings.ToLower(codeEnvString(env, "actualPackageList"))
	for _, want := range []string{"scikit-learn==1.5.0", "pandas==2.2.2"} {
		if !strings.Contains(installed, want) {
			t.Errorf("the environment does not list %s as installed", want)
		}
	}

	permissions, err := client.GetProjectPermissions(ctx, "ANALYTICS")
	if err != nil {
		t.Fatalf("reading the project's permissions: %s", err)
	}
	granted := map[string]bool{}
	for _, permission := range permissions.Permissions {
		granted[permission.Group] = true
	}
	for _, group := range []string{"data_scientists", "readers_analytics"} {
		if !granted[group] {
			t.Errorf("group %s has no grant on the project", group)
		}
	}

	run.destroy()
	if _, err := client.GetProjectMetadata(ctx, "ANALYTICS"); !dataiku.IsNotFound(err) {
		t.Errorf("the project is still on the instance after destroy (%v)", err)
	}
	if _, err := client.GetCodeEnv(ctx, "PYTHON", "ml-python"); !dataiku.IsNotFound(err) {
		t.Errorf("the code environment is still on the instance after destroy (%v)", err)
	}
}
