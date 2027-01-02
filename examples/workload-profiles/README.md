# Workload profiles on GKE

Attaches a GKE cluster to DSS and defines one containerized execution
configuration per shape of workload, `standard`, `high-cpu` and `high-mem`,
with a code environment built for all three. A recipe, notebook or scenario
then picks a profile, and its pod lands on a node of the matching size.

This is the DSS side only. The cluster, its node pools and the registry are
there already.

## What has to exist first

- A GKE cluster with a general node pool and one pool per dedicated profile,
  each of those scaling from zero.
- An Artifact Registry repository the DSS host can push to and the nodes can
  pull from.
- DSS on a Compute Engine instance, with `gcloud`, `kubectl` and
  `gke-gcloud-auth-plugin` installed for the DSS user. The instance's service
  account needs `roles/container.admin`: attaching creates a cluster role
  binding, which `roles/container.developer` may not.
- The base image, built on the host with
  `dssadmin build-base-image --type container-exec`. See the first trap below
  before building it.
- An API key in `DATAIKU_API_KEY`.

## How a profile reaches a node pool

An execution configuration cannot name a node pool. DSS stores a node
selector or a toleration written on one and puts neither on the pod. What it
does send is the CPU and memory the profile requests, and Kubernetes puts the
pod on a node where they fit.

So a profile steers a workload only when its request is larger than an
ordinary node has free. Then the pod fits nowhere, the cluster autoscaler
looks for a node pool whose nodes would hold it, and it starts one. Size
`profiles` from that:

- `high-mem` asks for more memory than a general node has.
- `high-cpu` asks for more CPU than a general node has free. If the general
  nodes are as big as the CPU nodes, this is a narrow target: on a general
  node with 4 CPUs, 3.18 were free, and a request of 3 simply ran there.
- `standard` fits on a general node. It also fits on any dedicated node that
  happens to be up, and the scheduler is free to put it there.

Because the pods cannot carry a toleration, the dedicated pools cannot be
tainted to keep other work off them.

## Three traps

**The base image of DSS 15.2.0 is missing a module.** Built in December 2026,
it installs `python-dateutil` 4.0, which no longer depends on `six`, and DSS's
own code imports `six`. Every pod then fails at start with
`No module named 'six'`, whatever code environment the recipe uses. Build the
image with the version DSS itself requires in a code environment:

```bash
printf 'USER root\nRUN /opt/dataiku/pyenv/bin/pip install "python-dateutil>=2.8.2,<3"\nUSER 500\n' > pin.dockerfile
./bin/dssadmin build-base-image --type container-exec --dockerfile-append pin.dockerfile
```

Rebuild the code environment afterwards, since its image is built on that one.

**A pool that scales from zero may never scale back.** With a second node up,
GKE runs a second `kube-dns` pod, and it tends to land on the new node. The
autoscaler will not remove a node that holds a `kube-system` pod it may not
evict, so the node stays, billed, for good. A PodDisruptionBudget makes the
pod movable:

```bash
kubectl create poddisruptionbudget kube-dns-evictable -n kube-system \
  --selector=k8s-app=kube-dns --max-unavailable=1
```

Ten minutes after that was created, the autoscaler removed a node it had kept
for over an hour. The same thing happens at cluster creation if the dedicated
pools are created while the first node is still coming up: the waiting system
pods start a node in one of them.

**A job started with a global API key has no user.** A namespace such as
`dss-${dssUserLogin}` fails for it with `Unknown DSS variable: dssUserLogin`,
so `namespace` here is a plain name.

## What was run

Running workloads in containers needs a DSS licence that includes it, and
the Free Edition does not.

On DSS 15.2.0, against GKE 1.36, with a general
pool of one 4-CPU 16 GB node, a pool of 4-CPU 4 GB nodes and a pool of 4-CPU
32 GB nodes, in a project limited to 12 CPUs:

- The configuration applied from empty and planned clean afterwards.
- A Python recipe ran in a pod under each profile, with the CPU and memory
  limits the profile sets.
- `high-mem`, requesting 20 GB, fits only on a 32 GB node. With none up, its
  pod waited, the memory pool went from no nodes to one, and the pod ran
  there, just under four minutes from start to finish.
- `high-cpu` was sized at 3.4 CPUs for that cluster, more than the general
  node's 3.18 free and less than the 3.51 an empty node offers. Its pod
  waited, the CPU pool went from no nodes to one, and the pod ran there, five
  minutes from start to finish. At 3 CPUs it had run on the general node.
- The dedicated nodes were removed again about ten minutes after their pods
  finished, once `kube-dns` had its PodDisruptionBudget.

When the project had no quota left for a node in the CPU pool, the
autoscaler tried that pool twice, backed off from it, and started a node in
the memory pool for the same pod once quota was free. A request that fits
more than one pool can land in either.

No GPU profile was run.
