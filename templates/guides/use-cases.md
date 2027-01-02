---
page_title: "Use cases"
subcategory: ""
description: |-
  Four jobs on a shared DSS instance that machine learning and generative AI work waits on, with an example for each and a note of what has been run.
---

# Use cases

On a shared DSS instance, a team cannot start on a model until somebody on
the platform side has done four things: given the team access to the models
it is cleared for, given it a project and a Python environment, given its
jobs somewhere to run, and, sooner or later, set up a second instance the
same way. Each of those is done by hand in Administration today, once for
every team and again for every instance.

This page is those four jobs as Terraform. Each has an example to copy and a
plain account of what has been run and what has not.

| Job | Start from | Run against a real DSS |
| --- | --- | --- |
| Which team may use which model | `examples/llm-access` | 15.2.0 and 14.7.0. No model was called |
| A team's project and Python environment | `examples/platform` | 15.2.0 and 14.7.0, packages installed |
| Somewhere for heavy jobs to run | `examples/workload-profiles` | 15.2.0 on GKE. No GPU |
| A second instance set up like the first | The guide on copying an instance | Every resource, on 15.2.0 and 14.7.0. Not a copy from one to the other |

## Which team may use which model

Generative AI on a shared instance raises the same three questions every
time: who can use which models, where the provider keys are, and what it
takes to change either.

[`examples/llm-access`](https://github.com/amrutp24/terraform-provider-dataiku/tree/main/examples/llm-access)
answers them in one file. You list the teams, and the connections with the
teams allowed on each:

```terraform
teams = {
  fraud-analytics  = {}
  customer-support = {}
}

llm_connections = {
  openai-general    = { type = "OpenAI", teams = ["fraud-analytics", "customer-support"] }
  anthropic-support = { type = "Anthropic", teams = ["customer-support"] }
  bedrock-fraud     = { type = "Bedrock", teams = ["fraud-analytics"], params_json = "{\"region\": \"us-east-1\"}" }
}
```

An apply makes a group for each team and a connection for each entry,
restricted to its teams. The keys come from an ephemeral variable and go to
DSS through a write-only argument, so they are in neither the plan nor the
state.

Afterwards, taking a team off a connection is a one-line change that needs
no keys on that run, so whoever looks after access does not have to hold the
secrets. Rotating a key means supplying that one key and changing that
connection's marker.

What was run, on DSS 15.2.0 and 14.7.0 in Docker with made-up keys: the
example applied from empty and planned clean; a team was taken off a shared
connection on a run given no keys, and the connection kept its key; one key
was rotated with only that key supplied; no key was in the state file at any
point; destroy removed everything. A test repeats this against the example
directory on every change.

What was not: no model was called, so nothing here shows a team member
getting an answer or being refused one. Cost quotas and rate limits are not
set either. DSS keeps them in its general settings, and Dataiku lists custom
quotas under a paid add-on.

## A team's project and Python environment

A new team needs a group, somewhere for its projects, a project its members
can write to and others can only read, and a Python environment with the
packages pinned, so that a model trained in March still trains in September.

[`examples/platform`](https://github.com/amrutp24/terraform-provider-dataiku/tree/main/examples/platform)
does that through the `dss-platform` module: a project folder, two groups, a
project with a grant for each group, and a Python environment with
`scikit-learn` and `pandas` pinned and installed during the apply.

```terraform
module "platform" {
  source = "github.com/amrutp24/terraform-provider-dataiku//modules/dss-platform"

  folder_name     = "Analytics"
  build_code_envs = true

  groups = {
    data_scientists   = { description = "Analysts who build and run models" }
    readers_analytics = { description = "Dashboard-only access" }
  }

  code_envs = {
    ml-python = {
      python_interpreter = "PYTHON312"
      packages           = "scikit-learn==1.5.0\npandas==2.2.2"
    }
  }

  projects = {
    ANALYTICS = {
      name  = "Analytics"
      owner = "admin"
      grants = [
        { group = "data_scientists", read = true, write = true, run_scenarios = true },
        { group = "readers_analytics", read_dashboards = true },
      ]
    }
  }
}
```

What was run, on DSS 15.2.0 and 14.7.0 in Docker: the example applied from
empty in a little over a minute, most of it pip; DSS listed both packages as
installed at the pinned versions; the plan afterwards was clean; destroy
removed all of it.

One thing to get right: `python_interpreter` has to name a Python the DSS
host has. Ubuntu 24.04 has 3.12 only, Dataiku's 14.7.0 Docker image has 3.9
only, and DSS fails the build for one that is missing. The example takes it
as a variable for that reason.

## Somewhere for heavy jobs to run

Training that does not fit on the DSS host runs in containers on a
Kubernetes cluster, and teams want different sizes of machine for different
work without each having to know the cluster.

[`examples/workload-profiles`](https://github.com/amrutp24/terraform-provider-dataiku/tree/main/examples/workload-profiles)
attaches a GKE cluster to DSS and defines `standard`, `high-cpu` and
`high-mem` execution configurations, with a code environment built into an
image for all three. A recipe or notebook picks a profile and its pod lands
on a node of the matching size. `dataiku_cluster` can also create the
cluster, on GKE or on EKS, and delete it again on destroy.

What was run: on DSS 15.2.0 against GKE, a Python recipe ran in a pod under
each profile, the dedicated node pools scaled up from zero for the larger
requests, and scaled back. Separately, an EKS cluster was created from DSS
on an EC2 instance, changed while it ran, and deleted from AWS on destroy.
The example's README has the sizes and three traps worth reading first.

What was not: no GPU profile has been run, attaching an existing EKS cluster
has not been tried, and neither has AKS.

## A second instance set up like the first

A model built on a Design node runs on an Automation node only if that node
has the same connections by name, the same code environments and the same
groups. The same is true of a test copy of production, or a replacement for
an old instance. DSS has no export for any of these.

The guide "Copying an instance's configuration" reads one instance into
Terraform configuration and applies it to another, and "Adopting an existing
instance" covers bringing what an instance already has under Terraform
without changing it. After that, one configuration applied to both instances
is what keeps them alike.

What was run: the acceptance suite, which creates, changes, imports and
deletes every resource, passes on both DSS 15.2.0 and 14.7.0, so one
configuration applies to either. What was not: a copy from one running
instance to another, start to finish, as the guide describes it.

## What none of this does

- It does not move what is inside a project. Datasets, recipes, flows and
  trained models travel as project bundles, which is what DSS built them
  for.
- It does not deploy a model or an API service. There is no resource for
  the Deployer yet.
- It does not create the instance. The modules listed in the README do
  that, for AWS, Google Cloud and Azure.
