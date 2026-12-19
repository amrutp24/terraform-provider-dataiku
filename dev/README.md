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
