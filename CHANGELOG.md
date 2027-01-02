# Changelog

All notable changes to this provider are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.13.0] - 2027-01-02

### Added

- `examples/llm-access`: which team may use which model. A group for each
  team, a connection for each model provider account restricted to the teams
  named on it, and provider keys that go through an ephemeral variable and a
  write-only argument, so they are in neither the plan nor the state. Taking
  a team off a connection needs no keys on that run, and rotating a key
  needs only that one. Run on DSS 15.2.0 and 14.7.0 with made-up keys. No
  model was called.
- A guide, "Use cases", that sets out four jobs a platform team does before
  machine learning or generative AI work can start on a shared instance,
  with the example for each and what has and has not been run.

### Changed

- `examples/platform` takes `python_interpreter` as a variable, `PYTHON312`
  unless told otherwise, and installs its packages during the apply. It
  used to ask for `PYTHON311`, which neither Ubuntu 24.04 nor Dataiku's
  Docker images have, so the example failed on the instances this project's
  own modules build. Applied as written for the first time, on DSS 15.2.0
  and 14.7.0, with both packages installed at their pinned versions.

- The README, the getting started guide and the quickstart scripts say to
  register DSS before using it, and link to Dataiku's statement that DSS
  requires a licence. They used to say the quickstart needed neither a
  registration nor a licence. The Free Edition licence costs nothing.
- The README and the registry page say that this is an independent project,
  not affiliated with or endorsed by Dataiku.

### Fixed

- A connection, project or code environment deleted outside Terraform no
  longer stops every later plan and destroy. DSS does not answer 404 for
  these. On 15.2.0 and 14.7.0 a missing connection is a 400, a missing code
  environment a 500 and a missing project a 403, and the provider took each
  for a failure, so the only way forward was `terraform state rm`. The next
  plan now offers to create the object again, and a destroy goes through.
  The same holds for the permissions, variables and scenarios of a deleted
  project. A project that exists and that the API key may not read is still
  an error: DSS words that refusal differently, and the provider only reads
  the first as "gone".

### Notes

- The two examples above are applied by the acceptance suite from the
  directories people copy them from, with the `terraform` binary and this
  checkout's provider, so an example that stops working fails a test.
  `terraform-plugin-testing` cannot do this: it fails on any resource that
  uses `for_each`. `TestAccExampleLLMAccess` runs against the fake in CI.
  `TestAccExamplePlatform` needs a real instance.
- Worth knowing when writing model provider connections: DSS 15.2.0 stores
  an unknown `auditingMode` as `METADATA_ONLY` without saying so, the same
  way it drops a setting whose name it does not know.

- The acceptance suite passes against DSS 14.7.0 in Docker, on a registered
  Free Edition: 124 passed, 19 skipped, none failed. Nothing older has been
  tried. Two things differ there. The 14.7.0 image
  has Python 3.9 and no 3.12, so a code environment or a plugin needs
  `python_interpreter = "PYTHON39"`. And a cluster's container settings do
  not have `maximumConcurrentImageBuilds` or
  `automaticRebuildOfOutdatedContainerImages`, which arrived in DSS 15.
  DSS 14.7.0 answers 200 and drops them, and `dataiku_cluster` fails the
  apply naming the field.
- `dataiku_cluster` was run through Dataiku's EKS plugin 1.6.0, from DSS
  15.2.0 on an EC2 instance: an EKS cluster was created with one node,
  changed while it ran, and deleted from AWS on destroy. The test is
  `TestAccClusterCreatesAnEKSCluster` and `dev/README.md` says what the host
  needs. Worth knowing when using the plugin: the destroy returns about two
  minutes before AWS has finished deleting the cluster, its
  `networkingSettings` parameter has to be sent even when empty, and its
  default node pool is three `m7i.4xlarge`.

## [0.12.0] - 2027-01-01

### Added

- `dataiku_general_settings`, which manages the fields it names in the
  instance's general settings and leaves every other field alone: limits,
  session and API key policy, cgroups, Spark configurations, global tag
  categories, code environment options. Until now these were set by hand or
  by editing `general-settings.json` on the server.

  It is not one to an instance. Several can share a configuration as long as
  no two name the same field. After each write it reads the settings back and
  fails the apply, naming the field, when DSS did not store what was asked
  for. On destroy it puts back the values it replaced. The fields that
  `dataiku_sso_settings`, `dataiku_ldap_settings`,
  `dataiku_azure_ad_settings` and the container resources manage are
  refused, with the name of the resource to use.

- `dataiku_project_grant`, one group's or one user's rights on a project.
  Unlike `dataiku_project_permissions` it does not own the whole list, so the
  configuration that creates a project and the one that gives a team access
  to it can be separate. A grant that was already there is put back when the
  resource is destroyed.

- `dataiku_plugin_preset`, a preset of one of a plugin's parameter sets, such
  as the connection details of the EKS plugin or a key for an LLM plugin.
  Password parameters go in `secret_config_json` or the write-only
  `secret_config_json_wo`, and `usable_by_all` and `usable_by_groups` say who
  may use the preset. The parameter set and every parameter name are checked
  against what the plugin declares before anything is written.

- `dataiku_plugin_settings`, the instance-wide parameters of a plugin.

- `dataiku_personal_api_key`, a key that acts as a given user, which is how a
  service account gets a key without anyone signing in as it. The secret is
  returned once and kept in state, as with `dataiku_global_api_key`.

- `dataiku_personal_api_keys`, which lists every user's personal API keys
  with their owner, creation date and expiry, and never the secret. DSS has
  no page for this. The list includes keys of users that have since been
  deleted.

- Two guides: "Copying an instance's configuration" and "Instance settings
  without editing general-settings.json".

### Fixed

- `dataiku_project_permissions` removed every right granted to an individual
  user. It wrote the list of group grants as the whole list, and the list in
  DSS also holds grants to users. It now replaces the group grants and leaves
  the others. Changing the owner of a `dataiku_project` rewrote the list the
  same way and no longer does.

- Two resources writing the permissions of one project in the same apply
  could each read the list, change it and write it back, with the second
  write undoing the first. Writes to one project's permissions now happen one
  at a time.

### Notes

- What DSS 15.2.0 does with these documents, measured on a real instance and
  built into the resources and the test fake:

  - General settings: a field DSS does not know is dropped with a success
    answer, at the top level, inside objects and inside list entries. An enum
    value it does not know is replaced by the default. A value of the wrong
    type is refused without saying which field.
  - Project permissions: a right DSS does not know is dropped, a grant to a
    group or user that does not exist is accepted, and two entries for one
    group are merged.
  - Plugin settings: a preset whose parameter set the plugin does not have
    makes DSS answer with success and ignore the whole write, including every
    other preset in it. A parameter the set does not declare is dropped.
    A parameter of the wrong type is stored as sent.
  - Personal API keys: a key cannot be changed once made, so every argument
    of `dataiku_personal_api_key` replaces it. An expiry asked for on one key
    is ignored. The lifetime of personal keys is the instance-wide
    `security.apiKeysLifetimeDays`, which `dataiku_general_settings` can set.
    It applies to keys made after it is set: the ones already there keep no
    expiry, and global API keys are not affected by it. Deleting a user
    leaves the user's keys in place.

- `dataiku_plugin_settings` does not manage password parameters and refuses
  one that comes back encrypted. That refusal has not been run against a real
  plugin, because none of the plugins tried has an instance-wide password
  parameter.

- The plugin preset tests ran against Dataiku's EKS plugin, 1.6.0. Presets of
  other plugins follow the same document and were not run.

## [0.11.0] - 2026-12-20

### Added

- `dataiku_cluster`, which defines a cluster under Administration > Clusters
  and, for a cluster type that a plugin provides, starts and stops it.

  A `manual` cluster is settings and nothing else: `settings_json` points DSS
  at a kubeconfig and a context. Any other type comes from a plugin, such as
  the attach and create types of the EKS, GKE and AKS plugins. It takes the
  plugin's parameters in `config_json`, with the ones to keep out of plan
  output in `secret_config_json`, and `started` says whether it should be
  running. Left out, Terraform defines the cluster and leaves starting and
  stopping it to scenarios and people.

  `settings_json` manages only the fields it names, like the sign-on
  resources. The parameters are managed as a whole.

  A `manual` cluster is renamed in place. A cluster of a plugin type is
  replaced when its name changes, because DSS stops it under the name it has
  at that moment and the GKE plugin looks for the cluster it created by that
  name.

- `dataiku_clusters`, which lists the clusters with the ids to import by.

- `examples/workload-profiles`, a configuration that attaches a GKE cluster
  and defines an execution configuration for each shape of workload,
  ordinary, CPU-heavy and memory-heavy, with a code environment built for all
  of them. It was applied to a real cluster and a recipe was run under each
  profile: the CPU-heavy and the memory-heavy one each brought up a node in
  their own pool and ran there. Its README has what that took,
  including a fault in the DSS 15.2.0 base image that stops every pod, and
  why a node pool that scales from zero can fail to scale back.

### Fixed

- `dataiku_code_env` no longer fails when installing the packages takes
  longer than `timeout_seconds`, 60 by default. The install was one request
  held open until DSS finished, and an environment built for container
  configurations also builds and pushes an image in that time, which took 65
  seconds for a single small image on a real instance. The provider now
  starts the install as a task and polls it.

- A `dataiku_code_env` whose package install fails during create is recorded
  in the state, so the next apply replaces it. It used to be left on the
  instance and out of the state, and the next apply failed because the name
  was taken.

- The error for a failed package install lists what DSS reported, one message
  a line.

### Notes

- What DSS 15.2.0 does with a cluster through the API is not always what one
  would expect, and `dataiku_cluster` is written around it:

  - A cluster that does not exist answers 403, not 404. The provider checks
    the list to tell a missing cluster from a refusal.
  - Creating a cluster whose name is taken succeeds and makes a second one
    under an id with a suffix. The provider refuses instead.
  - Stopping a cluster also deletes it unless the request says otherwise.
    The provider always keeps the definition.
  - Deleting a running cluster does not stop it, so whatever its plugin
    created is left running with nothing that knows about it. A destroy
    stops the cluster first, and leaves it in place when the stop fails.
  - The parameters of a running cluster cannot be changed. The provider
    stops it, writes them and starts it again.
  - A field DSS does not recognise is dropped with a success answer. The
    provider reads the cluster back after every write and fails the apply
    naming the field. On an update it puts the previous document back.

- A plugin parameter declared as a preset, such as `connectionInfo` and
  `nodePools` in the EKS and GKE plugins, is stored as
  `{ mode = "INLINE", inlinedConfig = { ... }, inlinedPluginConfig = {} }`.
  Written flat, DSS keeps it as written and hands the plugin an empty object:
  a connection falls back to the project and zone of the DSS host, and a node
  pool is created with the plugin's defaults. Nothing reports it, and the
  provider cannot tell, because only the plugin knows which of its parameters
  are presets. The `config_json` documentation and the examples show the
  shape.

- Starting a cluster blocks until its plugin is done, which for a type that
  creates a cluster is as long as the cloud provider takes, and nothing DSS
  reports says a start is under way. The provider waits up to an hour. If a
  load balancer in front of DSS closes the connection in the meantime, it
  keeps checking until the cluster is running, and never sends the start a
  second time: DSS would run both.

- Starting and stopping were run on DSS 15.2.0 with a cluster type made for
  the tests, which goes through the same calls and touches nothing. A GKE
  cluster was also attached through Dataiku's GKE plugin, stopped and started
  again, and a recipe was run on it in a pod. Another was created through
  the plugin's other type: DSS built a one-node cluster in about six minutes,
  a change to who may use it left it running, and destroying the resource
  deleted it from Google Cloud. No EKS or AKS cluster has been attached or
  created.

- The GKE plugin needs more than the plugin: DSS has to run on a Compute
  Engine instance, with `gcloud`, `kubectl` and `gke-gcloud-auth-plugin`
  installed, and the instance's service account needs
  `roles/container.admin`. `roles/container.developer` is not enough, because
  attaching creates a cluster role binding.

- A node selector, toleration or affinity written into
  `dataiku_container_execution_config` is stored by DSS 15.2.0 and does not
  reach the pod of a recipe. What reaches it is the CPU and memory the
  configuration requests, so that is what decides where the pod runs.
  `examples/workload-profiles` is built on that.

- DSS 15.2.0 with no licence installed ran recipes in pods on GKE. The README
  used to call containerized execution licence-gated, which that instance
  did not bear out.

## [0.10.0] - 2026-12-19

### Added

- `dataiku_plugin`, which installs a plugin from the Dataiku store or from a
  git repository, updates it, and removes it.

  The store has no versions to pin, so a store install takes what is current.
  `update_trigger` moves it to the store's current version later. A git
  install is pinned by `git_checkout`, and changing that updates the plugin in
  place.

  Set `python_interpreter` and the provider builds the code environment the
  plugin declares and selects it, which DSS does not do on its own and
  without which most plugins do nothing.

  A plugin's settings, parameter sets and presets are not managed.

- `dataiku_sso_settings`, `dataiku_ldap_settings` and
  `dataiku_azure_ad_settings`, which configure how people sign in: single
  sign-on over OpenID Connect, SAML or SPNEGO, an LDAP directory, and user
  and group lookup in Microsoft Entra ID.

  `settings_json` takes DSS's own field names and manages only the fields it
  names, so settings made by hand in the same screen are left alone.
  Secrets go in `secrets_json`, or in the write-only `secrets_json_wo` on
  Terraform 1.11 and later, and are never read back. Destroying the resource
  puts back what the fields held before it first wrote them.

- `dataiku_global_variables`, which manages the instance's global variables.
  It is authoritative over the whole document, and puts the previous
  variables back when destroyed.

- Data sources that list what is on an instance: `dataiku_users`,
  `dataiku_groups`, `dataiku_connections`, `dataiku_code_envs`,
  `dataiku_global_api_keys` and `dataiku_plugins`. Each returns the ids
  `terraform import` takes, so an `import` block with `for_each` can adopt
  everything of a kind at once.

### Fixed

- `dataiku_user` refused to plan the import of a user whose profile the
  instance's licence does not define, although an import writes nothing. On
  DSS 15 with no licence that is the built-in `admin` user, so the first
  import anyone tried on a trial instance failed. A plan that changes
  nothing is no longer checked. A change to such a user is still refused.

### Notes

- Plugin operations run as tasks on the instance, and DSS reports their
  outcome in ways that are easy to misread. An install it refuses answers
  200, with the refusal inside the task's result. A delete that worked
  reports `success: false`. Building a code environment returns the
  environment's name whether or not it was built. A task that throws is
  reported once and then forgotten, so its error is lost to any client that
  retries the read. The provider reads all of these, and the test fake
  reproduces them.

- DSS answers 200 to a sign-on settings document whatever is in it. A field
  it does not have is dropped, and a value an enumeration does not have is
  replaced by the default. `trustAllCerts` in the Azure AD settings is
  accepted, echoed back as `true` in the answer, and not kept. The sign-on
  resources read the document again after every write, fail the apply when
  it is not what was sent, and put the previous settings back.

- `dev/docker-compose.yml` has a Keycloak behind the `sso` profile, and an
  acceptance test that configures OpenID Connect with `dataiku_sso_settings`
  and signs in through it. It runs when `DATAIKU_TEST_OIDC_ISSUER` is set.

- Switching LDAP on needs a licence that includes it. Without one DSS stores
  the settings while `enabled` is `false` and refuses `enabled = true`.

- DSS drops a null global variable without saying so, at any depth. One at
  the top level or inside an object is refused at plan time. One inside a
  list of objects is caught when the variables are read back after the
  write, which fails the apply and restores the previous variables.

## [0.9.2] - 2026-12-19

### Security

- Releases are now built with the current stable Go. Earlier ones were built
  with Go 1.26.0, the oldest version the code supports, and so missed every
  standard-library security fix made after it. Upgrading is recommended.
- Updated `golang.org/x/net` to 0.64.0 for GO-2026-7051, excessive CPU use
  when processing internationalised host names.

## [0.9.1] - 2026-11-30

### Added

- Two guides on the registry: getting started, and adopting an existing
  instance with `import` blocks and generated configuration. The second
  lists what an import cannot recover, which until now was spread across
  the resource pages.

## [0.9.0] - 2026-11-22

### Added

- `dataiku_global_api_key`, for the keys under Administration, Security,
  Global API keys. Until now the only way to make one was by hand or with
  `dsscli`, which is how the provider's own first key still has to be made.
  Every key after that can be code.

  DSS returns a key's secret once, from the create call, and masks it on
  every read after. The resource keeps it in the sensitive `key` attribute,
  so the secret is in state. An imported key has none.

  A key carries its own rights through `admin` and `permissions`, or takes
  them from `groups`. Adding `groups` to a key is an edit that keeps the
  secret. Removing them forces a new key, because DSS refuses that
  conversion.

  Worth knowing before handing one out: a new key is not empty. DSS 15 turns
  on `mayCreateProjects` and five other abilities by default. Set them to
  `false` in `permissions` for a key that should not have them.

- `dev/quickstart.sh`, and `dev/quickstart.ps1` for Windows PowerShell. One
  command starts a disposable DSS in Docker, waits for it, makes an API key
  and applies the new `examples/quickstart`, so the first thing you see is a
  project Terraform made. Until now that was five steps and a key copied by
  hand. `--no-apply` stops once there is an instance and a key.

  `dev/docker-compose.yml` takes `DSS_PORT` and `DSS_CONTAINER_NAME`, for when
  port 10000 is taken.

### Notes

- The acceptance suite passes against DSS 15.2.0, which is what
  `dataiku/dss:latest` pulls today, and against 15.0.0, both in Docker with
  no licence installed. Nothing older than DSS 15 has been tried.
- How DSS treats API keys was measured on DSS 15 before the resource was
  written, and little of it is what the endpoint's shape suggests. A missing
  key answers 400 rather than 404. A PUT replaces the whole definition, so
  sending only what changed resets every ability and clears the rest. An
  ability name DSS does not know is dropped with a 200, which the resource
  turns into an error that names it. The create response reports no expiry
  date whatever lifetime was asked for, and a read has the real one. The
  test fake does all of these.

## [0.8.1] - 2026-11-16

### Fixed

- 0.8.0 refused any `user_profile` the instance does not licence, and that
  was too wide. An instance that has a licence maps a profile it does not
  licence onto its fallback profile and carries on. On DSS 15 with a Free
  Edition licence, a user created with `DATA_SCIENTIST` resolves to
  `DESIGNER` and the instance stays healthy, yet 0.8.0 refused that
  configuration while planning.

  The refusal now applies only to an instance with no licence, which reports
  no fallback profile. That is the case it was written for: the write is
  accepted, the profile is stored unresolved, and every later project create,
  user edit and user delete fails for good. If 0.8.0 rejected a profile on a
  licensed instance, upgrade and plan again.

### Added

- `scripts/import-smoke.py`, which creates objects on a live instance,
  imports each with the `terraform import` command and fails unless the plan
  afterwards is empty. The acceptance suite's import steps run in process and
  never plan afterwards, which is how the dirty project import fixed in 0.8.0
  got through a green suite.

### Notes

- Creating a user through the public API makes DSS create a group of its own,
  named `<login>-<creator>-<random>`, with admin rights, and DSS leaves it
  behind when the user is deleted. The provider does not delete it, because
  it never declared it and a provider that removes undeclared objects cannot
  be trusted on a shared instance. The acceptance suite now sweeps the ones
  it causes. If you create and destroy users often, expect to find these
  under Administration, Security, Groups.
- The example READMEs under `examples/provisioning` no longer suggest that a
  Free Edition container may refuse the public API. The current `dataiku/dss`
  image serves it with no licence installed, and that is the cheapest way to
  try this provider.

## [0.8.0] - 2026-11-06

### Changed

- `user_profile` on `dataiku_user` is now required in practice. It is still
  optional in the schema, but a user without one is refused while planning.
  If you have left it unset, set it before upgrading: DSS stores a missing
  profile as null and then cannot read the user back, which breaks the
  instance the same way an unlicensed profile does.

### Fixed

- A `user_profile` the instance does not licence is refused while planning,
  and when changing an existing user. Sending one is not recoverable: DSS
  accepts the write, answers 200, stores it, and from then on every project
  create, user edit and user delete fails, through the public API and through
  dsscli alike. The instance has to be rebuilt.

  The check used to run only when creating a user, so it stopped an apply
  part way through instead of at plan time, and changing a user's profile was
  not checked at all.

- `terraform import` of a `dataiku_project` left
  `clear_job_and_scenario_logs_on_delete`,
  `clear_managed_datasets_on_delete` and
  `clear_output_managed_folders_on_delete` out of state, so the first plan
  after importing showed three changes even against a configuration that
  matched the instance. Import seeds them now.

- The `user_profile` documentation said this provider neither restricts the
  value nor defaults it, and told you to leave it unset. Both stopped being
  true with the check above.

- The rule for turning a scenario name into its id holds for the API, and so
  for this provider, but not for the DSS UI, which also uppercases: a
  scenario named `test1` in the browser has the id `TEST1`. Importing one
  made in the UI and deriving its id from the name gave a name that does not
  exist. The pages now say to read the id from the instance instead.

### Added

- Import sections on the pages for `dataiku_container_settings`,
  `dataiku_container_execution_config` and
  `dataiku_container_image_build_config`. All three already supported import,
  but with nothing on their pages the id format could only be found by
  reading the source.

  Two of them now also warn that `settings_json` is seeded empty on import,
  because the instance holds your settings merged with every default DSS
  added and cannot say which were yours. Read `effective_json` and write
  `settings_json` from the parts you mean to manage.

### Notes

- The suite was run against a DSS instance on AWS, not only against the
  in-process fake: 29 passed, 7 skipped. The skips are the fake-only cases,
  one licence-gated feature, and the connection test that wants a real
  database.
- Every resource above was imported with the `terraform import` command
  against that instance, including objects created through the DSS UI rather
  than the API, and the plan afterwards was empty.

## [0.7.0] - 2026-10-27

### Added

- `all_spark_kubernetes_configs` and `spark_kubernetes_configs` on
  `dataiku_code_env`, the Spark half of the selection the container pair
  covers. Read off a running DSS 15 instance and its own controller, which
  computes the Spark mode exactly as it computes the container one.

  The two defaults differ, which is the thing to know: a new environment
  builds for every container configuration and for no Spark on Kubernetes
  one, because `allContainerConfs` defaults to true and
  `allSparkKubernetesConfs` to false.

## [0.6.1] - 2026-10-27

### Fixed

- The registry page told everyone to pin `~> 0.1` against a 0.6.0 release.
  `docs/index.md` is what the registry serves, so that was the first thing a
  new user copied. Fixed at its source in `examples/provider/provider.tf`.
- The usage example used `run_scenario`. The attribute is `run_scenarios`, so
  anyone who pasted that block got an error and had to go and find the real
  name.
- The README claimed the container resources work on an unlicensed instance.
  They pass there only because DSS stores and returns the settings; Dataiku
  gates containerized execution behind a licence, so the free image verifies
  the write and the read back and nothing further.
- `golang.org/x/net` and `google.golang.org/grpc` moved past six advisories
  between them.

### Added

- Every example under `examples/` is validated in CI, against the provider
  built from the commit under test. Nothing checked them before, which is how
  the `run_scenario` bug shipped.
- The README leads with the Docker quickstart. A disposable DSS and an admin
  API key are two commands, with no licence key and no interface login.
  Checked against `dataiku/dss:latest`, which is DSS 15.0.0: 26 of the 27
  acceptance tests that run against a live instance pass on it. Scenario
  temporal triggers do not.

## [0.6.0] - 2026-09-16

### Added

- `dataiku_container_image_build_config` and `dataiku_container_execution_config`,
  which manage DSS containerized execution ("Elastic AI"). Both are entries in
  lists inside the instance-wide general settings document, so they share one
  implementation.

  Settings are supplied as JSON rather than as typed arguments. DSS rewrites
  what it is given: it fills in defaults, moves values into nested runtime
  blocks, and **silently discards anything it does not recognise at the level it
  was supplied, while answering 200**. Typed arguments would report success for
  settings the instance is not running. Every key is read back after the write
  and compared, so a dropped one fails the apply and names itself.

  Dataiku documents no field of this object anywhere, and no supported API for
  configuring it. The field names were recovered by reading a running DSS 15
  instance, and the structure already differs between DSS majors.

- `dataiku_container_settings`, a singleton for the instance-wide defaults:
  `use_implicit_k8s_cluster`, `default_k8s_cluster_id` and the three default
  execution configurations. Without the first of those, every containerized
  activity fails before it starts with "No default Kubernetes cluster
  selected", however correct the execution configuration is.

  Nothing is created on the instance, so nothing is deleted either: these
  fields exist whether or not Terraform manages them. Create records what they
  held first, and Delete puts that back, removing again the fields that were
  absent.

- `all_container_configs` and `container_configs` on `dataiku_code_env`, which
  decide the execution configurations an environment's image is built for.
  These are the two fields behind the "Build for" choice on the environment's
  Containers tab, and Dataiku documents neither.

- `Client.GeneralSettings` and `Client.UpdateGeneralSettings`, with the
  read-modify-write cycle serialised: both resource types edit one document and
  Terraform applies in parallel, so without the lock two overlapping cycles
  would each read before either wrote and the second would discard the first.

### Notes

- Both resources are verified against a real DSS 15 instance as well as the
  fake. That run found the fake was wrong about the shape of an image build
  configuration: it has no `type` field, unlike an execution configuration, and
  DSS drops one sent to it without complaint. The read-back check caught it and
  failed the apply naming the field, which is what the whole design is for. The
  fake now models the two lists separately.

- The instance used was a Free Edition with the advanced features trial, not a
  plain Community Edition. Whether unlicensed CE also accepts containerized
  execution is still untested.

- The acceptance suite now runs in CI. It had been skipping every case,
  because `TF_ACC` was never set, while CI reported green.

- `TestAccCodeEnv` now sets `python_interpreter`, configurable with
  `DATAIKU_TEST_PYTHON_INTERPRETER` and defaulting to `PYTHON312`. Left unset it
  failed against a real Ubuntu 24.04 instance, because DSS 15 falls back to
  python3.9 and Noble ships 3.12 only.

## [0.5.0] - 2026-09-07

### Fixed

- A code environment DSS accepts but cannot build now reports why. Registering
  an environment and building its virtualenv are separate steps behind one API
  call, and the call returns after the first. When the build fails there is no
  environment, and every later read answers

  ```
  HTTP 500 Internal Server Error: Not a file: /python/<name>/desc.json
  ```

  The provider passed that through as "was created but applying its settings
  failed", which says the opposite of what happened: nothing was created. It
  now fetches the environment's build log from DSS and puts the actual cause in
  the diagnostic, so

  ```
  _create-virtualenv.sh: line 17: python3.9: command not found
  ```

  is what the practitioner reads instead of a path to a missing file.

### Added

- `Client.CodeEnvLogs`, `Client.CodeEnvLog` and `Client.CodeEnvFailureLog` for
  reading the build logs DSS keeps per environment.

### Changed

- `python_interpreter` documents that it should be set rather than left to the
  instance default. DSS 15 on Ubuntu 24.04 defaults to `python3.9` on a host
  that ships 3.12 only, which is exactly the failure above.

## [0.4.1] - 2026-09-07

Documentation only. The binary is identical to 0.4.0.

### Fixed

- The docs claimed the DSS Free Edition does not licence the public REST API,
  and that the bundled Enterprise trial is what enables it. A DSS 15 Community
  Edition instance disproves it: `community` true, no Enterprise trial and none
  ever, yet the API answered and projects, groups, users, connections and
  scenarios were all created through it.

  An older `dataiku/dss` container that refused with `DSS API is not available
  with your Free Edition license` is a real observation too, so the docs now say
  it varies, record both cases, and give the check that settles it for a given
  instance: whether `/public/api/admin/general-settings/` returns `200`. Which
  of version, edition and registration decides it is not something this project
  has isolated, and the docs no longer guess.

- The licensing-status snippet in `dev/README.md` read a nested
  `base.licenseContent` shape that DSS 15 does not return. It now handles both.

## [0.4.0] - 2026-09-06

### Fixed

- `tags` on `dataiku_project` and `dataiku_scenario` is a set rather than a
  list. DSS stores tags unordered and returns them sorted, so configuring
  `["terraform", "smoke-test"]` against a real instance failed the apply
  outright:

  ```
  Error: Provider produced inconsistent result after apply
  .tags[0]: was cty.StringVal("terraform"), but now cty.StringVal("smoke-test")
  ```

  Terraform requires a provider to return what it planned, element by element,
  and a list has positions to disagree about. A set does not. Any two tags in
  non-alphabetical order hit this, which made the attribute close to unusable.

  The tests missed it because they used `["a", "b"]`, already in the order DSS
  returns, and the fake instance stored tags verbatim instead of sorting them
  the way a real one does. The fake now sorts, and the test writes its tags
  deliberately out of order.

### Changed

- Schema version 1 for both resources, with state upgraders. State written by
  0.3.0 and earlier holds tags as a list; the upgraders convert it, so an
  existing configuration plans without manual intervention.

- `tags` on the data sources stays a list. Data sources are read fresh on every
  plan and never subject to the consistency check above, and changing the type
  would break configurations that index into the result.

## [0.3.0] - 2026-09-06

No change to the provider itself. The binary is identical to 0.2.0; this
release covers the modules and examples that ship alongside it.

### Added

- `modules/dss-platform`, which configures a running instance: groups with
  their DSS ability flags, code environments, projects, and the permissions on
  them. Project grants live in their own resource because that resource is
  authoritative for a project, so a project listed without grants is left alone
  rather than stripped. Building code environments is off by default, since it
  runs pip on the instance and an apply should not hang on a package index by
  surprise.
- `examples/provisioning` for AWS, GCP and Azure, alongside the existing Docker
  one, and `examples/platform` for the configuration layer.

### Changed

- The modules that stand up an instance are published separately, because the
  Terraform Registry derives a module address from its repository name and this
  repository is a provider:

  | Was | Now |
  | --- | --- |
  | `modules/dss-aws` | [`amrutp24/dss/aws`](https://registry.terraform.io/modules/amrutp24/dss/aws) |
  | `modules/dss-gcp` | [`amrutp24/dss/google`](https://registry.terraform.io/modules/amrutp24/dss/google) |
  | `modules/dss-azure` | [`amrutp24/dss/azurerm`](https://registry.terraform.io/modules/amrutp24/dss/azurerm) |
  | `modules/dss-bootstrap` | [`amrutp24/dss-bootstrap/null`](https://registry.terraform.io/modules/amrutp24/dss-bootstrap/null) |

  The install script had been copied into each cloud module. It now has one
  home that the three depend on with a version constraint.

- The provisioning examples call those modules from the registry, so they show
  what a consumer writes rather than a relative path only this repository has.

## [0.2.0] - 2026-09-05

### Added

- Write-only arguments `password_wo` on `dataiku_user` and `params_json_wo` on
  `dataiku_connection`, each with a `_wo_version` marker to trigger rotation.
  These are never written to plan or state. They need Terraform 1.11 or later,
  and conflict with the persisted attributes they replace.
- `TestAccConnectionReachesDatabase`, which asks DSS to dial the database a
  connection describes rather than only checking that DSS accepted the
  document. It needs a reachable database, so it skips unless
  `DATAIKU_TEST_PG_HOST` is set; `dev/docker-compose.yml` provides one behind
  a `test` profile.

## [0.1.0] - 2026-09-05

### Added

- Initial provider, built on terraform-plugin-framework and speaking protocol 6.
- Resources: `dataiku_project`, `dataiku_project_permissions`,
  `dataiku_project_variables`, `dataiku_project_folder`, `dataiku_user`,
  `dataiku_group`, `dataiku_connection`, `dataiku_code_env`,
  `dataiku_scenario`. All support `terraform import`.
- Data sources: `dataiku_project`, `dataiku_projects`, `dataiku_project_folder`,
  `dataiku_user`, `dataiku_group`, `dataiku_connection`.
- `modules/dss-bootstrap`, which renders the DSS install script for any Linux
  target without declaring a provider of its own.
- Transient failures are retried with exponential backoff and jitter, honouring
  `Retry-After`. Configurable with `max_retries`.

### Notes

- Every resource was verified against a licensed DSS 15 instance, not only
  against the in-process fake used by the test suite.
- The provider talks exclusively to the DSS public REST API, which the Free
  Edition does not license on its own.
