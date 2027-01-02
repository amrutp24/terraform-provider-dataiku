# Provisioning and configuring DSS in one place

A worked example of the two layers, using Docker so it needs no cloud account.
The platform is incidental: replace `docker_container.dss` with a GCE instance,
an EC2 instance, or a host you already own, and everything under *layer 2* is
unchanged.

For a VM rather than a container, use one of the published cloud modules
([aws](https://github.com/amrutp24/terraform-aws-dss),
[google](https://github.com/amrutp24/terraform-google-dss),
[azurerm](https://github.com/amrutp24/terraform-azurerm-dss)), or
[`amrutp24/dss-bootstrap/null`](https://github.com/amrutp24/terraform-null-dss-bootstrap)
directly if your target is not among them.

## Why two applies

Terraform builds a provider's configuration during planning, so the `dataiku`
provider needs a reachable instance and a working API key *before* the plan that
uses it. That cannot be satisfied in the same apply that creates the instance.

```bash
terraform apply -target=docker_container.dss
```

Then mint an API key on the instance and export it:

```bash
export DATAIKU_API_KEY=$(docker exec dataiku-dss /home/dataiku/dss/bin/dsscli api-key-create --label terraform --admin true --output json | python -c 'import json,sys; print(json.load(sys.stdin)[0]["key"])')
```

Then apply the rest:

```bash
terraform apply
```

In a real setup, split the two layers into separate root modules with their own
state and have the second read the first's outputs. That is less awkward than
`-target`, and it lets you rebuild the instance without touching its
configuration.

## First run

DSS takes several minutes to initialise on first start. Watch it with
`docker logs -f dataiku-dss`, and wait for the API to answer before minting the
key. A `401` means the backend is up, while `502` means it is still starting.

```bash
curl -s -o /dev/null -w '%{http_code}\n' http://localhost:10000/public/api/auth/info
```

## Licence

Dataiku's documentation says DSS
[requires a licence](https://doc.dataiku.com/dss/latest/operations/license.html).
The Free Edition one costs nothing: open the container's DSS in a browser and
register before applying layer 2. Which licence you have changes which
features work once you are in: containerized execution and temporal scenario
triggers both need one that includes them.

If you pin an old image tag, check that it answers before going further:

```bash
curl -su "$DATAIKU_API_KEY:" http://localhost:10000/public/api/admin/general-settings/ -o /dev/null -w '%{http_code}'; echo
```

`200` means the provider will work. `401` is a bad key.

See [dev/README.md](../../../dev/README.md).

## Cleaning up

```bash
terraform destroy
```

The named volume holds the data directory, so destroying the container without
also removing the volume keeps every project.
