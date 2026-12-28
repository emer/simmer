# Simmer: simulation running and monitoring infrastructure

<p align="center">
    <a href="https://pkg.go.dev/github.com/emer/simmer"><img src="https://img.shields.io/badge/dev-reference-007d9c?logo=go&logoColor=white&style=flat" alt="pkg.go.dev docs"></a>
    <a href="https://github.com/emer/simmer/actions"><img alt="GitHub Actions Workflow Status" src="https://img.shields.io/github/actions/workflow/status/emer/simmer/go.yml"></a>
    <a href="https://raw.githack.com/wiki/emer/simmer/coverage.html"><img alt="Test Coverage" src="https://github.com/emer/simmer/wiki/coverage.svg"></a>
    <a href="https://github.com/emer/simmer/tags"><img alt="Version" src="https://img.shields.io/github/v/tag/emer/simmer?label=version&color=blue"></a>
</p>

"Watch your sims simmer on the GPU burners.."

Simmer provides a Cogent Lab based GUI for running simulation jobs, and managing and analyzing the resulting data, using the plotcore Editor. It supports both slurm and [baremetal](baremetal) job management systems.

The terminal at the bottom runs the interactive `goal` shell, in the app, with the data and the Simmer itself (as `lab.LabBrowser`), so you can work with them directly there.

# Projects

Simmer works on one simulation project at a time, which you open from `Open recent` in the `File` menu, or the list of recent projects that it shows when it starts without one, or with `Open` there. Each project opens in its own simmer app, so you can run the app once, and open the projects of different simulations. Running `simmer` in the directory of a project opens it.

The settings of a project are in the `simmer.json` file in the directory of the simulation, which `Edit project` in the `File` menu edits and saves. They include the `Server.SSH` user@host of the server, which is connected as `@1` in goal commands, and connected again after the network is lost.

`New project` in the `File` menu makes a new project for the simulation in a given directory: the local data goes into paths like this:

`~/simdata/simname/user` with a `jobs` subdirectory

with a `simdata` symbolic link to it in the directory of the simulation, and a `simmer.json` file.

The server data goes into similar paths but starting with `~/simserver` instead.

# File names in config files

The job scripts set `SIM_HOME` to the directory of the job, and `SIM_DATA` to the directory with all of the jobs, which can be used in the config files of sims that support it, so that the same names work on the server and locally, where the sim sets them (see `egui.SetPathEnv` in emergent). For example, to start with the weights of another job:

```toml
StartWeights = "$SIM_DATA/ore00012/MySim_Base_000_000_00100.wts.gz"
```

A `JobScript` replaces the default script for the slurm and bare metal servers, so these are not set there, unless it does so.

# Server types

## Slurm

The slurm backend uses array jobs to distribute computation over many CPU nodes. See `slurm.go` for the relevant code.

## Bare metal

If not using slurm, then the [baremetal](baremetal) system manages jobs itself, maintaining a record of the jobs launched relative to the resources available. Simmer auto-launches and reconnects with baremetal, which runs in its own terminal window.

baremetal can be run on localhost to manage jobs on your own local machine, using this config:

```toml
[[Servers.Values]]
	Name = "lh"
	SSH = "localhost"
	NGPUs = 4
```

## Kubernetes

There are two Kubernetes servers, which work the same way except for how the jobs are submitted and managed:

* `Kube` runs the jobs on any Kubernetes cluster with `kubectl` (see `kube.go`): each job is a standard Indexed Job, with one pod per run (`Job.NRuns`, with `Job.GPUs`, `Job.CPUsPerTask` and `Job.Memory` per CPU), like a slurm array job, which runs its run number (`-run.run $JOB_COMPLETION_INDEX -run.runs 1`). Simmer uploads the job files to the shared volume, and writes the Job manifest (`job.yaml`). `K8s.Kubeconfig` is the kubeconfig of the cluster (`$KUBECONFIG` or `~/.kube/config` by default), and `K8s.NodeSelector`, `Tolerations`, `SchedulerName` and `Labels` set where and how the pods (and the helper pod) are scheduled.

* `Astera` runs the jobs on the Astera cluster as [actl](https://actl.astera.sh) Queue Entries (see `astera.go`), which are Indexed Jobs scheduled by KAI: actl uploads the job directory as the source of the Entry (with the `actl-queue.yaml` Entry config that simmer writes there), and its pool (`K8s.Pool`, `K8s.Queue`) sets the scheduling. It needs `actl` set up (`actl start`), and these `Server.K8s` settings:

```json
"Server": {"Server": "Astera", "Name": "astera",
	"K8s": {"Namespace": "randy", "Image": "harbor.astera.sh/randy-snapshots/simmer-go:1.27.2",
		"ServiceAccount": "simmer"}}
```

For both:

* Run 0 copies the job files (with the `job.sbatch` worker script that simmer writes) to the results directory of the job on the shared volume (`K8s.SharedPVC`, `<namespace>-shared` by default): `/mnt/<pvc>/simserver/<sim>/<user>/jobs/<job>`, and builds the sim once for all (with the Go caches on the shared volume, output in `job.build`). Each run runs it there, so the results are there while it runs, and are kept after the Job is deleted.

* The worker script exports `SIMMER_SHARED`, the mount of the shared volume (`/mnt/<pvc>`), for the `SetupScript` to use data on it, such as a large image set copied there once: `ln -s ${SIMMER_SHARED:-$HOME}/images/myset images` links to it there, and to `$HOME/images/myset` on the other servers.

* The output of the `go` commands and of `actl` when a job is submitted is only shown if there is an error. For `Astera`, that of `actl` is saved in `job.actl` in the local job directory.
* Each run writes `job.<run>.start`, `job.<run>.out` (the output of the sim, or the error of a failed build) and `job.<run>.exit` (its exit status), and `Status` is from these files: `Pending`, `Running:n`, `Done`, or `Failed:n` when n runs failed. `Fetch` also gets `job.build` and the `job.<run>.out` files.

* `Status` and `Fetch` (and the upload of `Kube`) use the shared volume through a small helper pod, `simmer-<user>-<pvc>`, which mounts it (alpine, `sleep infinity`), with `kubectl exec`. Simmer creates it when it is not running. Delete it with `kubectl delete pod -n <namespace> simmer-<user>-<pvc>` when it is not needed.

* `kubesh` in the terminal (goal) opens a shell in the helper pod, in the jobs directory of the project on the shared volume, to look at the files of the jobs there: `cd ore00041; tail job.0.out`. With args, it runs them there as a command instead: `kubesh du -sh *`. It sets the kubeconfig and namespace of the project, and makes the helper pod if it is not running. See [Home directory and programs in kubesh](#home-directory-and-programs-in-kubesh) for its `HOME`, and how to install programs for it. Without simmer, the same is: `KUBECONFIG=~/.kube/astera-sh-oidc.yaml kubectl -n <namespace> exec -it simmer-<user>-<pvc> -- sh` (the files are in `/mnt/<pvc>/simserver/<sim>/<user>/jobs`). `actl mount <pvc> <dir>` mounts the shared volume on your computer instead (with sshfs), to browse it there.
* `kubecp` in the terminal copies files between your computer and the shared volume, as `scp` does: remote paths start with `:` and are relative to the jobs directory of the project (where `kubesh` starts), and the last arg is the destination. `kubecp lip_pretrained.wts.gz :` uploads a file to the jobs directory, where a job finds it as `../lip_pretrained.wts.gz` (the jobs run in their own directory there, as on slurm); `kubecp :ore00041/job.0.out .` downloads a file. A directory is copied with everything in it (as one compressed archive, so many small files are fast too), as `cp -r` does: `kubecp mydir :` makes or adds to `mydir` in the jobs directory, and `kubecp :ore00041 .` downloads a whole job. Files with the same names are replaced, and no others are deleted. Local paths can have wildcards (`kubecp *.gz :`), but not remote ones. It shows its progress, and when the connection is lost, which is common for large files, it goes on from where it stopped on a new one, and compares the checksums at the end. Until then, the data is in a `.part` file next to the destination: if a copy is stopped, the same `kubecp` goes on from there.

* `Cancel` deletes the Job (`kubectl delete job`) or Entry (`actl queue delete`); `Delete` and `Archive` also delete the results on the shared volume. `Queue` shows the Jobs and pods of the user (`kubectl get`), or, for Astera, `actl queue list` with the node of each running worker, `actl queue pools`, the KAI queue load, and the nodes of the Queue in the pool (those with its `kai.scheduler/node-pool` label: the nodes of the workspace pods are not in the Queue), with their free GPUs, CPUs and memory, and the GPUs that each namespace uses on them.

* The [docker](docker) directory has the Dockerfile of the image, with Go and Vulkan, and how to build it in the cluster and give the pods access to it (`K8s.ServiceAccount`).

### Home directory and programs in kubesh

The helper pod runs Alpine Linux as user 65534 (nobody), which has no user name or home directory, and anything written outside of the shared volume is lost when the pod restarts. So `kubesh` sets `HOME` to a directory on the shared volume, makes its `bin` directory if needed, and puts that first on the `PATH`. It still starts in the jobs directory of the project.

`K8s.Home` in the project settings is this directory. By default (empty) it is the shared volume itself, `/mnt/<pvc>`, so that programs are in `/mnt/<pvc>/bin`, next to `simserver`, which only has the files of simmer. If other people share the volume, set it to a directory of your own: a relative path, e.g., `home/me`, is relative to `/mnt/<pvc>`. The jobs do not use it.

The pod has no Go, so build programs on your computer, for its system: Linux on amd64 (`kubesh uname -m` shows `x86_64`), without cgo, because Alpine does not have the standard C library (glibc) that cgo programs link to. For example, for [ttail](https://github.com/cogentcore/lab/tree/main/cmd/ttail), which shows `.tsv` files and follows them as they grow, in the `lab` directory:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /tmp/ttail ./cmd/ttail
```

Then copy it from the terminal in simmer, and make it executable, which `kubecp` does not do:

```sh
kubecp /tmp/ttail :/mnt/<pvc>/bin/ttail
kubesh chmod 755 /mnt/<pvc>/bin/ttail
```

After that, `kubesh` finds it by name: `ttail ore00041/*_epoch.tsv`.

# Workflow

* `Jobs` shows current jobs in a Jobs tab.

* `Submit` runs a new sim job. Use `Message` for general, more stable info, and `Label` for a short unique identifier for this specific job.

* `Status` gets status of any running jobs.  Anything done running gets status of `Finalized` and is no longer updated by Status.  All job metadata is downloaded from host, _but not the Results_ output data, which is `Fetch`ed separately because it may be large and often needs to be consolidated in a particular way, because multiple runs of a job are executed in parallel.

* `Fetch` gets result `.tsv` files from server. On `Kube` and `Astera`, each job is downloaded on its own, going on from where it stopped if the connection drops, so an error for one job does not affect the others. It can be run on running or Finalized jobs.  When run on Finalized, then the status is set to `Fetched` and it is automatically skipped in any future Fetch actions.

* `Results` grabs specific result data files into a `Results` tab, from which further examination and plotting occurs. This step is necessary because there are typically multiple different types of results files, so you need to select which type you want view.

* `Plot` plots combined data across any selected files in `Results` tab, allowing you to compare them, using the `JobLabel` as a legend so each job has its own line color.

* `Diff` shows a diff browser for any two selected Jobs, or one selected job vs. the current sim working directory -- key for tracking changes made across jobs.


