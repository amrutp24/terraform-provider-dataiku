# A team's project and Python environment

What a new team needs before it can start: a folder for its projects, a
group for the people who build and one for the people who only read, a
project with a grant for each, and a Python environment with its packages
pinned and installed.

It calls [`modules/dss-platform`](../../modules/dss-platform), which is the
part to reuse. This directory is one way of filling it in.

## What has to exist first

- DSS, and an admin API key for it in `DATAIKU_API_KEY`.
- A Python on the DSS host that matches `python_interpreter`. Ubuntu 24.04
  has 3.12 only and Dataiku's 14.7.0 Docker image has 3.9 only. DSS fails to
  build an environment for an interpreter the host does not have, and the
  provider's error says so.
- A package index the instance can reach, or `build_code_envs = false` to
  define the environment now and build it later.

## Running it

```bash
export DATAIKU_API_KEY=...
export TF_VAR_dss_url=https://dss.example.com
terraform init
terraform apply
```

## What was run

On DSS 15.2.0 and on 14.7.0, each in Docker with no licence installed, on
2027-01-01: the example applied from empty in a little over a minute, most
of it pip; DSS listed `scikit-learn` 1.5.0 and `pandas` 2.2.2 as installed;
the plan afterwards was clean; destroy removed the project, the groups, the
folder and the environment. On 14.7.0 that was with
`python_interpreter = "PYTHON39"`.

`TestAccExamplePlatform` repeats it against this directory. It needs a real
instance, and because the names here are fixed it only runs where
`DATAIKU_TEST_FIXED_NAMES` is set.
