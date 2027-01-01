# Local DSS instance for development

A disposable Dataiku DSS instance to exercise the provider against something
real, before pointing it at anything you care about.

Self-hosted DSS is Linux-only, so on Windows or macOS this runs through Docker.
The image is Dataiku's own evaluation image (~4 GB) and is not a production
setup.

## Start it

The short way is one script, which starts the instance, waits for it, makes an
API key and applies a small example:

```bash
dev/quickstart.sh
```

`dev\quickstart.ps1` is the same thing for Windows PowerShell. Pass
`--no-apply` (`-NoApply`) to stop once there is an instance and a key. The
rest of this page is those steps done by hand.

```bash
docker compose -f dev/docker-compose.yml up -d
```

The first start takes several minutes while DSS initialises its data directory.
Watch it come up with:

```bash
docker compose -f dev/docker-compose.yml logs -f
```

Then open <http://localhost:10000> and sign in as **admin / admin**.

## You need an instance that serves the public API

This provider talks to nothing but the DSS public REST API, and **whether an
instance serves it varies**. Check rather than assume, because both of these
are real observations from this project:

- A stock **DSS 15 Community Edition** on GCE, no licence installed and no
  Enterprise trial (`community: true`, `wasCEEntrepriseTrial: false`), served
  the API fine. Projects, groups, users, connections and scenarios were all
  created through it.
- The **`dataiku/dss`** image this compose file pulls carries no licence and
  serves the API. Checked on 2026-11-21 against 15.2.0, which is what `latest`
  is today, and against 15.0.0: the acceptance suite passed on both with
  nothing failing. The scenario cases a licence gates are skipped there:
  temporal triggers, rejected with `Triggers of type temporal are not
  available in your license`, and custom Python scenarios.
- An **older `dataiku/dss` container** refused outright, and the API key screen
  reported:

  > DSS API is not available with your Free Edition license

  That was an earlier image. It is recorded here because it is the failure to
  expect if you pin an old tag, not because the current one behaves that way.

The version, the edition and whether the instance has been registered all seem
to matter, and this project has not isolated which. The check that settles it
for your instance takes one command:

```bash
curl -su "$DATAIKU_API_KEY:" http://localhost:10000/public/api/admin/general-settings/ \
  -o /dev/null -w '%{http_code}'; echo
```

`200` and the provider will work. `401` is a bad key. A licence error names
itself in the response body.

Where a licence does gate things, a Free Edition licence may come with a
time-limited **Enterprise trial**, and the API works while it runs. This reads
both the older nested shape and the flatter one DSS 15 returns:

```bash
curl -su "$DATAIKU_API_KEY:" http://localhost:10000/public/api/admin/licensing/status \
  | python -c "
import json, sys
d = json.load(sys.stdin)
base = d.get('base', {})
content = base.get('licenseContent', base)
props = content.get('properties', base)
print(content.get('licenseKind') or ('COMMUNITY' if base.get('community') else '?'),
      props.get('community.eeTrialUntil') or base.get('ceEntrepriseTrialUntil') or 'no EE trial')
"
```

A `community.eeTrialUntil` date in the future means the API is available until
then. Once it passes, expect API access to stop, and you will need a Dataiku
[trial](https://www.dataiku.com/product/get-started), academic, or commercial
licence. Install one with:

```bash
docker exec dataiku-dss-dev /home/dataiku/dss/bin/dsscli set-license --file /path/inside/container/license.json
```

If you have no licence with API access, skip the container entirely: the test
suite runs against an in-process fake DSS and needs no instance at all.

## Licence profiles differ per instance

`dataiku_user.user_profile` only accepts profiles your licence grants. A trial
licences `DESIGNER` and `NONE` and nothing else, so `FULL_DESIGNER` or `READER`
will fail there. List what yours grants:

```bash
curl -su "$DATAIKU_API_KEY:" http://localhost:10000/public/api/admin/licensing/status \
  | python -c "import json,sys; print(list(json.load(sys.stdin)['limits']['licensedProfiles']))"
```

The acceptance tests read `DATAIKU_TEST_USER_PROFILE` and
`DATAIKU_TEST_USER_PROFILE_ALT` so you can point them at profiles your instance
actually has; they default to `DESIGNER` and `NONE`.

The sign-on tests write the instance's SSO, LDAP and Azure AD settings and put
them back, and skip any of the three that is switched on. One step tries to
switch LDAP on and expects DSS to refuse for want of a licence. Against a
real instance it runs only when `DATAIKU_TEST_UNLICENSED` is set, because on
a licensed instance it would really switch LDAP on for a moment.

## Get an API key

Without opening the UI, which is what the quickstart script does:

```bash
docker exec dataiku-dss-dev bash -lc 'dss/bin/dsscli api-key-create --admin true --label terraform --output json'
```

The path is relative on purpose. Git Bash on Windows rewrites an argument that
starts with a slash into a Windows path, so the absolute form fails there with
`C:/Program Files/...: No such file or directory`.

Or in the UI, as the `admin` user:

**Administration > Security > Global API keys > New API key**

Give it admin rights, then copy the secret. DSS shows it once.

Once the provider has one key, the rest can be Terraform: see
`dataiku_global_api_key`.

A **personal** API key works too and is created by any user under **Profile &
settings > API keys**. A personal key carries exactly that user's rights, so it
must belong to an admin for the `dataiku_user`, `dataiku_group` and
`dataiku_connection` resources to work. The project resources only need rights
on the projects involved.

## Point the provider at it

```bash
export DATAIKU_HOST=http://localhost:10000
export DATAIKU_API_KEY=<the key you just copied>
```

Then either drive it with Terraform through a dev override (see the root
README) or run the acceptance tests against it:

```bash
make testacc
```

> The acceptance tests create and delete real projects, users, groups and
> connections. Only ever run them against this throwaway instance.

## Testing that connections actually connect

Most of the suite checks that DSS accepted a document. One test goes further and
asks DSS to dial the database a `dataiku_connection` describes, which is the
difference between a connection that parses and one that works.

It needs a database DSS itself can reach, so there is a Postgres service behind
a compose profile:

```bash
docker compose -f dev/docker-compose.yml --profile test up -d
```

Then point the test at it by service name. DSS resolves it on the compose
network, so nothing is published to the host:

```bash
export DATAIKU_TEST_PG_HOST=dss-test-postgres
make testacc
```

The other `DATAIKU_TEST_PG_*` variables (`_PORT`, `_DB`, `_USER`, `_PASSWORD`)
default to what the compose service uses. Without `DATAIKU_TEST_PG_HOST` the
test skips, so the suite stays runnable with no database.

## Testing that single sign-on actually signs someone in

The sign-on tests check that DSS stored the settings. One test goes further:
it configures single sign-on with `dataiku_sso_settings` and then signs in
through an identity provider, which is the difference between settings that
are stored and settings that work.

It needs an OpenID Connect identity provider, so there is a Keycloak behind a
compose profile, with a realm that holds one client and one user:

```bash
docker compose -f dev/docker-compose.yml --profile sso up -d
```

Then tell the test where the realm is, as a browser reaches it and as DSS
reaches it. They differ because DSS calls the token endpoint itself, from
inside its container, where `localhost` is not Keycloak:

```bash
export DATAIKU_TEST_OIDC_ISSUER=http://localhost:8081/realms/dss
export DATAIKU_TEST_OIDC_BACKCHANNEL=http://keycloak:8080/realms/dss
make testacc
```

The test creates the DSS user, switches single sign-on on, signs in, checks
that a wrong client secret is turned away, and puts the settings back. The
other `DATAIKU_TEST_OIDC_*` variables (`_CLIENT_ID`, `_CLIENT_SECRET`,
`_USERNAME`, `_PASSWORD`) default to what is in
[`keycloak/dss-realm.json`](keycloak/dss-realm.json). Without
`DATAIKU_TEST_OIDC_ISSUER` the test skips.

The realm allows the redirect address for the port in `DSS_PORT`, read when
Keycloak first starts. The test plays the browser's part itself, making the
calls the DSS login page makes, so nothing has to be clicked.

## Testing a cluster against Google Kubernetes Engine

The cluster tests start and stop a cluster type made for them, which goes
through every call DSS makes and touches nothing. Two more tests run
Dataiku's own GKE plugin, and skip unless they are asked for.

They cannot run against the container in this directory. The plugin asks the
Compute Engine metadata server which project and zone it is in before it does
anything else, so DSS has to be on a Compute Engine instance. The host also
needs `gcloud`, `kubectl` and `gke-gcloud-auth-plugin` on the path of the DSS
user, and its service account needs `roles/container.admin` on the project.
The plugin binds `cluster-admin` to that account the first time a cluster
starts, and `roles/container.developer` is not allowed to.

The plugin's code environment builds on Python 3.12, although its descriptor
stops at 3.11. Both tests install the plugin and remove it afterwards. On an
instance that has it already they use it as it is and leave it there.

Attaching to a cluster that exists creates nothing in Google Cloud:

```bash
export DATAIKU_TEST_GKE_CLUSTER=my-cluster
export DATAIKU_TEST_GKE_ZONE=us-central1-c    # the host's zone when unset
go test ./internal/provider/ -run TestAccClusterAttachesToGKE -v
```

The other test has DSS create a GKE cluster with one node, change it while
it runs, and delete it. It takes about ten minutes, costs what the
cluster costs for that long, and needs the host's account to be allowed to
act as the node service account (`roles/iam.serviceAccountUser` on it):

```bash
export DATAIKU_TEST_GKE_CREATE=1
export DATAIKU_TEST_GKE_NODE_SERVICE_ACCOUNT=nodes@my-project.iam.gserviceaccount.com
export DATAIKU_TEST_GKE_MACHINE_TYPE=n2-standard-2    # e2-standard-4 when unset
go test ./internal/provider/ -run TestAccClusterCreatesAGKECluster -v -timeout 60m
```

The node gets a 50 GB standard disk and goes on the project's default
network.

When it fails it leaves the cluster where it is, because deleting the DSS
cluster would not stop it. Stop it in DSS, or find it with
`gcloud container clusters list`. `DATAIKU_TEST_GKE_PROJECT` names a project
other than the host's for either test.

## Testing a cluster against Amazon EKS

One more test runs Dataiku's EKS plugin, and skips unless it is asked for.
DSS creates an EKS cluster with one node, changes it while it runs, and
deletes it.

The plugin runs `eksctl` on the DSS host. It downloads `eksctl` itself, and
needs `kubectl`, `aws-iam-authenticator` and the AWS CLI on the path of the
DSS user. It also needs AWS credentials that may create a cluster. DSS on an
EC2 instance gets those from the instance's role, with no key stored
anywhere; the set of permissions `eksctl` documents as its minimum was
enough. That set includes all of EC2 and CloudFormation, so give it to a
host made for the test and remove it afterwards.

```bash
export DATAIKU_TEST_EKS_CREATE=1
export DATAIKU_TEST_EKS_REGION=us-east-1          # the host's region when unset
export DATAIKU_TEST_EKS_MACHINE_TYPE=t3.medium    # the default
go test ./internal/provider/ -run TestAccClusterCreatesAnEKSCluster -v -timeout 90m
```

It took 25 minutes on 2027-01-01 and costs what the cluster, one node and a
NAT gateway cost for that long. `eksctl` makes a network for the cluster,
which needs room for one more VPC and one more Elastic IP in the region.

Two things to know about the plugin. Its `networkingSettings` parameter has
to be sent even when it is empty, because the plugin reads it without
checking it is there. And its own defaults for a node pool are three
`m7i.4xlarge` with 200 GB each, so name a machine type and a count.

The destroy returns before AWS has finished. DSS forgets the cluster as soon
as `eksctl` has asked for the delete, and CloudFormation went on deleting
the cluster's stack for about two minutes after that. The delete runs with
the host's credentials, so wait for it before removing the host or its role:

```bash
aws cloudformation list-stacks --query \
  'StackSummaries[?starts_with(StackName,`eksctl-`) && StackStatus!=`DELETE_COMPLETE`].[StackName,StackStatus]'
```

When the test fails it leaves the cluster where it is. Stop it in DSS, or
find it with `eksctl get cluster`.

## Reset or remove it

```bash
docker compose -f dev/docker-compose.yml down          # stop, keep data
docker compose -f dev/docker-compose.yml down -v       # stop and wipe data
```

## Pinning a version

`latest` tracks the newest DSS release. To test against a specific one:

```bash
DSS_VERSION=14.7.0 docker compose -f dev/docker-compose.yml up -d
```

To keep it next to an instance that is already running, give it a name, a
port and a data volume of its own:

```bash
COMPOSE_PROJECT_NAME=dss14 DSS_CONTAINER_NAME=dss-14 DSS_PORT=10002 \
  DSS_VERSION=14.7.0 docker compose -f dev/docker-compose.yml up -d
```

The 14.7.0 image has Python 3.9 and no 3.12, and the 15.2.0 image has both.
The tests that build a code environment ask for 3.12 unless told otherwise,
so on 14.7.0 run them with `DATAIKU_TEST_PYTHON_INTERPRETER=PYTHON39`.
