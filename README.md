# Terraform Provider for Dataiku DSS

Manage Dataiku DSS projects, users, groups, connections and permissions as code,
through the [DSS public REST API](https://doc.dataiku.com/dss/latest/publicapi/rest.html).

> **Scope.** This provider manages objects *inside* a running DSS instance. It does
> not provision the instance itself. For that, use the cloud provider of your
> choice or Dataiku Fleet Manager.

> **Independent project.** This is a community provider. It is not affiliated
> with, endorsed by or supported by Dataiku. Dataiku and Dataiku DSS are
> trademarks of Dataiku. DSS is Dataiku's software under Dataiku's licence,
> and nothing in this repository contains or redistributes it.

## What it is for

Four jobs a platform team does before machine learning or generative AI
work can start on a shared instance, each with an example that has been run
against a real DSS:

| Job | Start from |
| --- | --- |
| Which team may use which model, with the provider keys kept out of state | [`examples/llm-access`](examples/llm-access) |
| A team's project, groups and a Python environment with pinned packages | [`examples/platform`](examples/platform) |
| Somewhere for heavy jobs to run: a Kubernetes cluster and a profile per size of workload | [`examples/workload-profiles`](examples/workload-profiles) |
| A second instance set up like the first | [Copying an instance's configuration](docs/guides/copying-an-instance.md) |

[Use cases](docs/guides/use-cases.md) goes through each, with what was run
and what was not.

## Requirements

- Terraform 1.8 or later, or 1.11 for the write-only `_wo` arguments that keep
  secrets out of state
- A Dataiku DSS instance, and an API key for it. The instance must serve the
  public REST API. Whether it does depends on version and licence, so check:
  `curl -su "$DATAIKU_API_KEY:" "$DSS_URL/public/api/admin/general-settings/"
  -o /dev/null -w '%{http_code}'` should print `200`. A stock DSS 15 Community
  Edition does; some older builds do not. See [dev/README.md](dev/README.md).

## Contents

| Resources | Data sources |
| --- | --- |
| `dataiku_project` | `dataiku_project` |
| `dataiku_project_permissions` | `dataiku_projects` |
| `dataiku_project_variables` | `dataiku_user` |
| `dataiku_user` | `dataiku_group` |
| `dataiku_group` | `dataiku_connection` |
| `dataiku_connection` | `dataiku_project_folder` |
| `dataiku_code_env` | `dataiku_users` |
| `dataiku_project_folder` | `dataiku_groups` |
| `dataiku_scenario` | `dataiku_connections` |
| `dataiku_container_image_build_config` | `dataiku_code_envs` |
| `dataiku_container_execution_config` | `dataiku_global_api_keys` |
| `dataiku_container_settings` | `dataiku_plugins` |
| `dataiku_global_api_key` | `dataiku_clusters` |
| `dataiku_plugin` | `dataiku_personal_api_keys` |
| `dataiku_global_variables` | |
| `dataiku_sso_settings` | |
| `dataiku_ldap_settings` | |
| `dataiku_azure_ad_settings` | |
| `dataiku_cluster` | |
| `dataiku_general_settings` | |
| `dataiku_project_grant` | |
| `dataiku_plugin_preset` | |
| `dataiku_plugin_settings` | |
| `dataiku_personal_api_key` | |

## Try it without a Dataiku instance

With Docker and Terraform installed, one command takes you from nothing to a
DSS with a Terraform-made project in it:

```bash
git clone https://github.com/amrutp24/terraform-provider-dataiku
```

```bash
cd terraform-provider-dataiku
```

```bash
dev/quickstart.sh
```

On Windows without bash, run `dev\quickstart.ps1` instead. It does the same
thing.

The script starts a disposable DSS in Docker, waits for it, makes an admin API
key and applies [`examples/quickstart`](examples/quickstart): a group, a
project the group can work in, and a project variable. The first run takes
a few minutes: the image is about 4 GB to download, and DSS then takes a
minute or two to initialise. When it finishes:

- DSS is at <http://localhost:10000>. Sign in as `admin` / `admin`. The first
  time, DSS asks you to register for the Free Edition or enter a licence. Do
  that before going further: Dataiku's documentation says DSS
  [requires a licence](https://doc.dataiku.com/dss/latest/operations/license.html),
  and the Free Edition one costs nothing.
- The project is at <http://localhost:10000/projects/QUICKSTART/>.
- The key is in `dev/.quickstart.env`, which git ignores.

From there, change `examples/quickstart/main.tf` and apply again, or point the
provider at the instance from your own configuration:

```bash
source dev/.quickstart.env
```

```bash
terraform -chdir=examples/quickstart plan
```

`dev/quickstart.sh --no-apply` stops after the key, if all you want is an
instance to write your own configuration against. The script is safe to run
again: it reuses the instance and the key. If port 10000 is taken, set
`DSS_PORT`.

Throw it all away, data included, with
`docker compose -f dev/docker-compose.yml down -v`.

[dev/README.md](dev/README.md) has the same steps done by hand, for when you
want to see each one.

Verified on 2026-11-21 against instances this script had just started: DSS
15.2.0, which is what `dataiku/dss:latest` pulls today, and DSS 15.0.0. On
both the acceptance suite passes with nothing failing. What the licence
covers decides what is skipped. On a registered Free Edition of DSS 14.7.0,
scenario temporal triggers are rejected with "Triggers of type temporal are
not available in your license", so a `dataiku_scenario` with one needs a
licence that includes them. Custom Python scenario steps ran there.

Writing a setting is not the same as the feature working, and some resources
sit on the wrong side of that line here. The container resources pass on this image
only because DSS stores and returns what they send. DSS's own interface says
`Containers are not available with your Free Edition license`, and in this
project containerized execution was only ever actually run on a licensed
instance. On an instance whose licence does not include them, treat
`dataiku_container_image_build_config`, `dataiku_container_execution_config`
and `dataiku_container_settings` as verified for the write and the read back,
and nothing further. The same goes for `dataiku_ldap_settings`,
`dataiku_azure_ad_settings`, and the SAML and SPNEGO halves of
`dataiku_sso_settings`: the settings are stored as written, and nothing has
signed in through them. OpenID Connect is the exception, and has been signed
in through for real. Keep a local administrator account when you switch any
of these on. The DSS login page stays at `/login/` for local accounts.

## Trying it on an instance you already have

Every resource supports `terraform import`, which is the safe way in. Import
what an instance already has, run `plan`, and read what comes back before you
let Terraform change anything. An import creates and destroys nothing, and
each resource's page gives its import id.

[Adopting an existing instance](docs/guides/adopting-an-existing-instance.md)
walks through it with `import` blocks and generated configuration, and lists
what an import cannot recover.

Two resources need a word of warning before you import them.
`dataiku_container_image_build_config` and `dataiku_container_execution_config`
seed `settings_json` empty, because the instance holds your settings merged
with every default DSS added and cannot tell you which were yours. Read
`effective_json` after importing and write `settings_json` from that.
`dataiku_container_settings` records no previous values on import, so a later
destroy will say it cannot put them back rather than guess.

It is 0.x, so pin a minor version: the schema can still change.

### What has been run against a real instance

The acceptance suite runs against an in-process fake by default, and against
your own instance when `DATAIKU_HOST` and `DATAIKU_API_KEY` are set, through
`make testacc`. This is what the second kind of run has actually covered:

| Resource | Against a real DSS |
| --- | --- |
| `dataiku_project`, `_permissions`, `_variables`, `dataiku_project_folder` | Full lifecycle, including import. |
| `dataiku_user`, `dataiku_group`, `dataiku_connection` | Full lifecycle, including the write-only password and connection parameters. |
| `dataiku_code_env` | Full lifecycle, including a real package install. |
| `dataiku_scenario` | Custom Python scenarios, yes. Temporal triggers need a licence that covers them and were not exercised. |
| `dataiku_container_image_build_config`, `_execution_config`, `dataiku_container_settings` | The writes and read-backs, yes. The execution they configure was run end to end on GCP twice: on a licensed instance, from cluster and registry through a base image build to a recipe pod reaching `DONE`, and on DSS 15.2.0, where a recipe ran in a pod under each profile of [`examples/workload-profiles`](examples/workload-profiles). |
| `dataiku_global_api_key` | Full lifecycle on DSS 15 in Docker, including import, and each created key was used to authenticate. |
| `dataiku_plugin` | Full lifecycle on DSS 15.2.0 in Docker: installed from the store and from git, updated, its code environment built, imported and deleted. |
| `dataiku_plugin_preset`, `dataiku_plugin_settings` | Full lifecycle on DSS 15.2.0 in Docker against Dataiku's EKS plugin 1.6.0, including a password parameter, who may use a preset, ten presets written to one plugin at once, and import. No other plugin's presets were run, and no plugin with an instance-wide password parameter. |
| `dataiku_general_settings` | Full lifecycle on DSS 15.2.0 in Docker, including import, Spark configurations, global tags, and putting previous values back. Each kind of write DSS drops without an error was sent to the real instance and refused by the resource. |
| `dataiku_project_grant` | Full lifecycle on DSS 15.2.0 in Docker for a group and for a user, including import, twelve grants written to one project at once, and putting back a grant it replaced. |
| `dataiku_personal_api_key` | Full lifecycle on DSS 15.2.0 in Docker, including import. The created key was used to authenticate and stopped working when replaced, and a key made while the instance set a lifetime of 30 days came out expiring 30 days later. |
| `dataiku_cluster` | Full lifecycle on DSS 15.2.0 in Docker with a cluster type made for the tests: created, started, stopped, changed while running, renamed, imported and deleted. Through Dataiku's GKE plugin, from DSS on a Compute Engine instance, a GKE cluster was attached, stopped and started again, and another was created with one node, changed while it ran, and deleted from Google Cloud on destroy. Through Dataiku's EKS plugin 1.6.0, from DSS on an EC2 instance, an EKS cluster was created with one node, changed while it ran, and deleted from AWS on destroy. No EKS cluster was attached, and AKS was not tried. |
| `dataiku_global_variables` | Full lifecycle on DSS 15.2.0 in Docker, including import and putting the previous variables back. |
| `dataiku_sso_settings` | The writes and read-backs on DSS 15.2.0 in Docker, including import, secrets and restoring on destroy. OpenID Connect was also run end to end: with the settings written by this resource and nothing else, a test playing the browser's part signed a user in through Keycloak 26.4, and a wrong client secret was turned away. SAML and SPNEGO were stored and not signed in through. |
| `dataiku_ldap_settings`, `dataiku_azure_ad_settings` | The writes and read-backs only. No directory or tenant was behind them. LDAP was stored and could not be switched on, which needs a licence. |
| All fourteen data sources | Yes. |

The full acceptance suite was last run against these versions, each in
Docker:

| DSS | Run on | Passed | Skipped | Failed |
|---|---|---|---|---|
| 15.2.0 | 2027-01-01 | 117 | 18 | 0 |
| 14.7.0 | 2027-01-02 | 124 | 19 | 0 |
| 15.0.0 | 2026-11-21 | 37 | | 0 |

The 14.7.0 run was against a registered Free Edition. The 15.2.0 and 15.0.0
runs were against instances that had not been registered yet, and the
15.2.0 one predates the tests added since.

The 15.0.0 run predates `dataiku_plugin` and everything after it. The
sign-in through Keycloak and the GKE and EKS tests are not in these counts,
because they need an identity provider and a host in that cloud. What was
skipped is the licence-gated scenario cases above, the connection test that
wants a database, and the cases that only make sense against the fake.
Nothing older than DSS 14.7.0 has been tried.

Two things differ on 14.7.0. Its Docker image has Python 3.9 and no 3.12, so
a `dataiku_code_env` or `dataiku_plugin` there needs
`python_interpreter = "PYTHON39"`. And a cluster's container settings have
two fields fewer: `maximumConcurrentImageBuilds` and
`automaticRebuildOfOutdatedContainerImages` arrived in DSS 15, and 14.7.0
answers 200 and drops them. `dataiku_cluster` then fails the apply, names
the field and leaves no cluster behind.

## Usage

```hcl
terraform {
  required_providers {
    dataiku = {
      source  = "amrutp24/dataiku"
      version = "~> 0.8"
    }
  }
}

provider "dataiku" {
  host = "https://dss.example.com"
  # api_key comes from the DATAIKU_API_KEY environment variable
}

resource "dataiku_group" "data_scientists" {
  name        = "data_scientists"
  description = "Analysts who build and run models"
}

resource "dataiku_project" "analytics" {
  project_key = "ANALYTICS"
  name        = "Analytics"
  owner       = "admin"
  tags        = ["managed-by-terraform"]
}

resource "dataiku_project_permissions" "analytics" {
  project_key = dataiku_project.analytics.project_key

  permission {
    group                 = dataiku_group.data_scientists.name
    read_project_content  = true
    write_project_content = true
    run_scenarios         = true
  }
}
```

## Provisioning the instance itself

This provider configures a DSS instance that already exists. Creating the
instance is a separate layer, and a separate tool: Terraform providers do not
provision generic compute.

Separate modules cover that half, published from their own repositories because
the registry derives a module's address from its repository name:

| | |
| --- | --- |
| AWS | [`amrutp24/dss/aws`](https://github.com/amrutp24/terraform-aws-dss) |
| GCP | [`amrutp24/dss/google`](https://github.com/amrutp24/terraform-google-dss) |
| Azure | [`amrutp24/dss/azurerm`](https://github.com/amrutp24/terraform-azurerm-dss) |
| Anything else | [`amrutp24/dss-bootstrap/null`](https://github.com/amrutp24/terraform-null-dss-bootstrap) |

The last one renders the DSS install script and creates nothing itself, so the
same output works as EC2 user-data, a GCE startup script, Azure custom-data, a
`remote-exec` payload against a host you already own, or a Packer provisioner.
The other three are that module wired to a platform.

[`examples/provisioning`](examples/provisioning) has four root configurations
you can apply directly: Docker, AWS, GCP and Azure. Each stands up a running
DSS; the Docker one also shows the configuration layer on top.

[`examples/workload-profiles`](examples/workload-profiles) goes on from
there on Google Cloud: it attaches a GKE cluster and defines an execution
configuration for ordinary, CPU-heavy and memory-heavy work, so that a recipe
picks a profile and runs on a node of that size.

Note that the two layers need **separate applies**: Terraform builds a
provider's configuration during planning, so the instance has to exist and have
an API key before the plan that configures it.

## Authentication

The provider authenticates with a DSS API key, sent as the HTTP Basic username
with an empty password, the same scheme the official Dataiku clients use.

| Setting | Argument | Environment variable |
| --- | --- | --- |
| Instance URL | `host` | `DATAIKU_HOST` |
| API key | `api_key` | `DATAIKU_API_KEY` |
| Skip TLS verification | `insecure` | `DATAIKU_INSECURE` |

Prefer the environment variable for the key so it never lands in configuration.
Create a key under **Administration > Security > Global API keys** in DSS. Most
resources here need a key with admin rights; `dataiku_project` and the project
sub-resources work with a key that only has rights on the projects involved.

## Design notes

Some behaviour is worth knowing before you adopt this:

**Updates preserve fields the provider does not model.** DSS replaces a whole
document on `PUT`, so every update reads the current document, overlays only the
managed fields, and writes it back. A DSS upgrade that adds new settings will not
have them silently reset by an apply.

**Group abilities are passed through by their raw API name.** The set of
`may*` ability flags differs between DSS versions and editions and is not part of
the published REST reference, so `dataiku_group` takes a `permissions` map keyed
by the raw field name rather than inventing a fixed list of attributes that might
silently do nothing. Discover the names your instance supports with the
`dataiku_group` data source:

```hcl
data "dataiku_group" "reference" {
  name = "administrators"
}

output "abilities" {
  value = data.dataiku_group.reference.definition_json
}
```

Abilities you leave out of the map keep whatever value the instance already has.

**Connection parameters are not refreshed.** DSS redacts secrets when reading a
connection back, so writing the redacted document again would destroy the stored
credentials. `params_json` is therefore written but never refreshed once set, and
changes made in the DSS interface do not show as drift. A `terraform import`
reads the redacted parameters in once so you have a starting point to edit.

**Two resources are authoritative.** `dataiku_project_permissions` replaces every
group grant on a project and `dataiku_project_variables` replaces the project's
whole variable document. Anything added through the DSS interface is removed on
the next apply. Use at most one of each per project.

**`project_folder_id` is create-only.** DSS does not report a project's folder
through the public API, so the value is applied at creation, never refreshed, and
changing it forces a new project. To see which projects a folder holds, read the
`dataiku_project_folder` data source.

**A folder's contents are on the data source, not the resource.** Projects and
child folders point at a folder rather than the other way round, so a resource
attribute would always be read before the things that populate it exist. The
`dataiku_project_folder` resource therefore exposes only what the folder itself
owns, and the matching data source exposes what is in it.

## Development

Requires Go 1.25.8 or later, which is what the Terraform plugin libraries pin.

```bash
make build   # compile the provider
make test    # unit tests
make lint    # gofmt + go vet
make docs    # regenerate docs/ from the schemas and examples/
```

To try local changes, add a dev override to `~/.terraformrc` (or
`%APPDATA%\terraform.rc` on Windows) and skip `terraform init`:

```hcl
provider_installation {
  dev_overrides {
    "registry.terraform.io/amrutp24/dataiku" = "/path/to/this/repo"
  }
  direct {}
}
```

### A local DSS instance

`dev/` brings up a disposable DSS in Docker to develop against:

```bash
docker compose -f dev/docker-compose.yml up -d
```

See [dev/README.md](dev/README.md) for first-run setup and how to mint an API key.

### Acceptance tests

The acceptance tests run against an in-process fake DSS by default, so
`go test ./...` needs no instance. Setting `DATAIKU_HOST` and `DATAIKU_API_KEY`
points them at a real one instead. Either way they create and delete real
objects, so use a scratch instance, never production:

```bash
export DATAIKU_HOST=https://dss-scratch.example.com
export DATAIKU_API_KEY=...
make testacc
```

They are skipped unless `TF_ACC=1` is set, which `make testacc` does for you.

Use `make testacc` rather than `go test` for a run against a real instance.
Go's default test timeout is ten minutes, and a live run takes longer than
that: `TestAccCodeEnv` alone runs pip on the instance and takes a couple of
minutes. Past the deadline the binary panics part way through, which looks
like a provider fault and is not one. The target passes `-timeout 30m`.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

Mozilla Public License 2.0. See [LICENSE](LICENSE).
