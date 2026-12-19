# space

Run a project's dev environment on a [Tream space](#what-you-need) with one command from your laptop.

```sh
cd ~/code/my-project
space up
```

`space up` reads `space.yaml` from the project and then:

1. starts the space if it is switched off, and connects to it;
2. keeps your project folder and the copy on the space in sync, in both directions;
3. makes the project's ports available on `localhost`;
4. starts Docker and your compose stacks on the space;
5. runs each service in its own tmux window on the space, and restarts a service when its source changes.

You edit files on your laptop, in whatever editor you like. The services run on the space and you
reach them at `localhost:<port>` as though they were running locally.

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/tream-labs/spaces-cli/main/install.sh | sh
```

This puts `space` in `~/.local/bin` (set `SPACE_INSTALL_DIR` to choose somewhere else). It works on
macOS and Linux, on Apple silicon and Intel. To move to the newest release later:

```sh
space update
```

## What you need

- A space, and its SSH config block in `~/.ssh/config`. Tream Spaces shows the block to copy on the
  space's page. Check it with `ssh space-<name>`.
- The [AWS CLI](https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html) and
  its [Session Manager plugin](https://docs.aws.amazon.com/systems-manager/latest/userguide/session-manager-working-with-install-plugin.html),
  signed in to the profile named in that SSH config block.
- [Mutagen](https://mutagen.io/documentation/introduction/installation), which does the syncing
  (`brew install mutagen-io/mutagen/mutagen`).

The install script tells you which of these are missing.

## Set up a project

In the project's top folder:

```sh
space init      # writes a starter space.yaml
```

Edit it to describe the project, then commit it so that everyone on the project gets the same setup.

```yaml
# The name of your space. Its SSH host alias is space-<name>.
space: main

# This folder is kept identical to the copy on the space, in both directions.
# Leave out anything each machine should build for itself.
sync:
  ignore:
    - node_modules
    - .next
    - build
    - .gradle

# Extra ports to make available on localhost. Each service's own port is added automatically.
ports:
  - 5432 # Postgres

# `docker compose up -d --wait` is run in each of these folders. Docker is started if needed.
docker:
  - dir: backend

# Each service runs in its own tmux window on the space.
services:
  - name: api
    dir: backend
    run: ./gradlew bootRun
    port: 8080
    reload:
      - src

  - name: web
    dir: frontend
    before: bun install
    run: bun run dev
    port: 3000
```

Everyone has their own space, so a `space.yaml` shared by a team should leave `space:` out. Each
person then names theirs once, in their shell profile:

```sh
export SPACE_NAME=ada
```

`SPACE_NAME` also wins over a `space:` written in the file.

### `space.yaml` reference

| Key | Meaning |
| --- | --- |
| `space` | Name of the space. The SSH host alias is `space-<name>`. The `SPACE_NAME` environment variable overrides it. |
| `host` | SSH host alias, if it is not `space-<name>`. |
| `name` | Name of this project on the space. Default: the folder's name. |
| `remote_dir` | Where the project lives on the space. Default: `~/code/<folder name>`. |
| `sync.enabled` | Set to `false` if you sync the folder some other way. Default: `true`. |
| `sync.ignore` | Paths and patterns that are not synced (Mutagen ignore syntax). |
| `ports` | Extra ports to forward to `localhost`. |
| `docker[].dir` | A folder with a compose file. |
| `docker[].profiles` | Compose profiles to enable. |
| `docker[].build` | `true` to rebuild images on `space up`. |
| `services[].name` | Name of the service and of its tmux window. |
| `services[].dir` | Folder to run in, relative to the project. Default: the project folder. |
| `services[].run` | The command that runs the service. |
| `services[].before` | A command to run first, each time the service is started by `space up` or `space restart`. Not run on reload restarts. |
| `services[].port` | The port the service listens on. It is forwarded to `localhost`, and `space up` waits for it. |
| `services[].reload` | Files and folders, relative to `dir`. A change under any of them restarts the service. |
| `services[].env` | Environment variables for the service. |

## Commands

| Command | What it does |
| --- | --- |
| `space up` | Start the space if needed, sync, forward ports and start services. Safe to run again: only services whose definition changed are restarted. |
| `space status` | Show the machine, the sync, the forwarded ports and each service. |
| `space logs [service]` | Open the services' tmux windows on the space. Detach with `Ctrl-b d`. |
| `space restart <service>` | Restart one service. |
| `space ssh` | Open a shell on the space, in the project folder. |
| `space down` | Stop the services, close the port forwards and pause the sync. `--stop` also switches the space off. |
| `space init` | Write a starter `space.yaml`. |
| `space update` | Replace `space` with the latest release. |
| `space version` | Print the version. |

Every command reads `space.yaml` from the current folder or the nearest parent. `-f <file>` names
another one.

In a service's window, `Enter` restarts the service and `Ctrl-C` stops it.

## Things to know

- **Restart on change, not hot swap.** When a file under `reload` changes, the service is stopped
  and started again. Tools that reload by themselves, such as a frontend dev server, do not need
  `reload` at all: the sync delivers the change and the tool picks it up.
- **`space up` keeps the space awake.** It leaves a connection open in the background to carry the
  port forwards, and a space with an open connection does not shut itself down as idle. Run
  `space down` when you finish for the day, or `space down --stop` to switch the space off as well.
- **Sync settings are fixed when the sync is created.** If you change `sync.ignore`, the next
  `space up` recreates the sync, which rescans the folder.
- **Existing Mutagen syncs are reused.** If you already sync the same folder to the same place on
  the space, `space up` uses that sync and leaves its settings alone.
- **Docker containers keep running after `space down`**, so that databases keep their state and
  start instantly next time. They stop when the space is switched off.
- **A port already used on your laptop is skipped** with a warning; the rest still work.

## How it works

`space` is one program with two jobs. On your laptop it drives SSH, the AWS CLI and Mutagen. It
also carries a Linux build of itself, which it copies to `~/.space/space` on the space and runs
there to manage Docker, tmux and the services. Nothing else is installed on the space, and there is
no server to run.

State on the laptop lives in `~/.space`, and on the space in `~/.space` there.

## Development

```sh
make build   # ./space, with the Linux build embedded
make test    # go vet and go test
make dist    # every platform's binary plus checksums, in dist/
```

Every push to `main` is tested, built and published as a release by GitHub Actions, so merging a
change is all it takes to ship it.
