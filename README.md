# Ampbase telemetry agent images

Container images that bundle the Ampbase supervisor with a telemetry
agent, ready to run. Point the supervisor at your Ampbase channel and it
manages the agent's configuration from then on.

| Agent | Image |
|---|---|
| OpenTelemetry Collector (contrib) | `ghcr.io/ampbase-io/otelcol-contrib` |
| Fluent Bit | `ghcr.io/ampbase-io/fluent-bit` |
| Vector | `ghcr.io/ampbase-io/vector` |
| Telegraf | *planned* |
| Refinery | `ghcr.io/ampbase-io/refinery` |

## Running

Write a `supervisor.yaml` whose `agent` block uses the image's paths
(see [Agent paths](#agent-paths)). For the collector and Refinery, the
one the Ampbase install wizard gives you already does. Then:

```sh
docker run -d --name ampbase --restart unless-stopped \
  --network host \
  -v "$(pwd)/supervisor.yaml:/etc/ampbase/supervisor.yaml:ro" \
  -v ampbase-state:/var/lib/opamp-supervisor \
  ghcr.io/ampbase-io/otelcol-contrib:0.162.0-ampbase0.17.0
```

Keep the `ampbase-state` volume. It holds the agent's identity and its
last good config, so a container recreated from a newer tag stays the
same agent rather than enrolling as a new one. `--network host` lets
applications on the host reach the agent's receivers at `localhost`;
without it, publish the ports your config listens on with `-p`.

Every image runs as UID 10001. A volume or bind mount the agent reads
or writes, such as host log files, must be readable by that UID; run
with `--user 0` if it cannot be.

### Agent paths

| Image | `binary_path` | `config_path` | Health |
|---|---|---|---|
| otelcol-contrib | `/usr/bin/otelcol` | `/etc/otelcol/config.yaml` | `:13133` (`health_check` extension) |
| fluent-bit | `/usr/local/bin/fluent-bit` | `/etc/fluent-bit/fluent-bit.conf` | `:2020/api/v1/health` |
| vector | `/usr/local/bin/vector` | `/etc/vector/vector.yaml` | `:8686/health` (from `api.address`) |
| refinery | `/usr/local/bin/refinery` | — (the supervisor manages both files in its state dir) | `:8080/alive` |

Only the collector's and Refinery's paths match the wizard's snippet;
set the others' yourself. Fluent Bit's binary is also at upstream's
`/fluent-bit/bin/fluent-bit`. The supervisor owns each config directory,
so any file name in it works.

**Fluent Bit** picks its config format from the file extension: `.yaml`
and `.yml` are parsed as YAML, anything else as the classic format. Use
the classic format at a `.conf` path: Ampbase's intelligence export can
only be added to a classic config. The delivered config's `[SERVICE]`
section needs:

- `HTTP_Server On` and `Health_Check On`. With `health_check_url` set,
  the supervisor stops Fluent Bit and fails the config if
  `/api/v1/health` does not answer.
- `Hot_Reload On`. Without it, Fluent Bit ignores the reload the
  supervisor sends on a config change and keeps running the old config
  while reporting healthy.

Its data directory, for tail databases and `storage.path`, is
`/var/lib/fluent-bit`.

**Vector** reports health only when the delivered config sets
`api.enabled: true`; without it the supervisor can only tell that the
process is running. Its data directory is `/var/lib/vector`. Vector
does not expand `${VAR}` in config text unless
`VECTOR_DANGEROUSLY_ALLOW_ENV_VAR_INTERPOLATION=true` is set. The image
leaves it unset: with it, a delivered config can read every variable in
the container's environment. Pass it with `docker run -e` if your
configs need it.

**Refinery** takes two files, and every config delivered to it must
carry both: `refinery_config` and `refinery_rules`. The supervisor
refuses one that lacks either. `Network.ListenAddr` must stay on port
8080, where the supervisor polls `/alive`. Refinery has no reload
signal: it rereads its files every `ConfigReloadInterval` (15s by
default), so a change to a running Refinery takes effect within that
interval. `/alive` shows that Refinery is running, not which config it
has loaded, so a change is reported applied before that. If you raise
the interval, raise the supervisor's `agent.reload_delay_ms` (17000 by
default) above it.

## Tags

| Tag | Moves when |
|---|---|
| `0.162.0-ampbase0.17.0` | only when the image's other inputs change (a base-image patch) |
| `0.162.0` | the supervisor is released |

There is no `latest` tag: every tag names the agent version it carries.
Pin the first form, or a digest, in production.

## Keeping up to date

Images rebuild and republish without anyone touching them:

- **Agent and base-image releases**: Renovate opens a PR that moves the
  pin in the Dockerfile. It merges itself once the smoke test passes on
  amd64 and arm64. New agent versions wait three days first.
- **Supervisor releases**: the Ampbase release workflow notifies this
  repo. `supervisor-release.yml` waits for the supervisor image, opens a
  pull request that moves the pin, runs `build.yml` on it, merges it once
  that passes, and builds `main`. Nobody has to approve anything, and no
  one may push to `main` directly. If the tests fail it closes the pull
  request and the run is red; Renovate, which tracks the same image, then
  opens its own. It needs **Allow GitHub Actions to create and approve pull
  requests** on, under Settings > Actions > General.

## Verifying an image

Every image is signed with cosign (keyless) and carries SLSA build
provenance:

```sh
cosign verify ghcr.io/ampbase-io/otelcol-contrib:0.162.0-ampbase0.17.0 \
  --certificate-identity-regexp '^https://github.com/ampbase-io/telemetry-agent-images/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

gh attestation verify oci://ghcr.io/ampbase-io/otelcol-contrib:0.162.0-ampbase0.17.0 \
  --repo ampbase-io/telemetry-agent-images
```

For the collector, Vector and Refinery each platform's manifest is signed
as well as the index, so a verifier that starts from one platform's digest
finds a signature. The signer is always this, compared whole:

- identity `https://github.com/ampbase-io/telemetry-agent-images/.github/workflows/build.yml@refs/heads/main`
- issuer `https://token.actions.githubusercontent.com`

## Agent archives

An Ampbase supervisor that manages its agent's binary installs it from an
archive. This repo cuts one from each platform's image of the collector,
Vector and Refinery. Fluent Bit has none: its binary does not run without
the libraries in its image.

The archive is a tar.gz of these files, in this order, and nothing else:

- `manifest.json`: `{"agent_type":…,"version":…,"os":…,"arch":…,"files":[…]}`.
  `version` is the image's `io.ampbase.agent.version` label. The signing
  identity names no version, so this file is what ties one to
  the binary. `files` names every other entry, in order.
- the executable, byte for byte the one in the image.
- `LICENSE`, upstream's own.
- `NOTICE`, upstream's own, for an agent whose project publishes one.

| Agent | `agent_type` | `files` |
|---|---|---|
| `otelcol-contrib` | `otelcol` | `otelcol` (not `otelcol-contrib`), `LICENSE`, `NOTICE` |
| `vector` | `vector` | `vector`, `LICENSE`, `NOTICE` |
| `refinery` | `refinery` | `refinery`, `LICENSE`, `NOTICE` |

The same binary always gives the same archive, so a supervisor release,
which changes every image and no agent, changes no archive. That holds for
one Go release: `archives/go.mod` pins it, and a test fails if the
compressor's output moves.

### Licences

No upstream image ships its agent's `LICENSE` or `NOTICE`, so both are taken
from the project's repository at the version's tag:

| Agent | `LICENSE` | `NOTICE` |
|---|---|---|
| `otelcol-contrib` | `open-telemetry/opentelemetry-collector-releases` | `open-telemetry/opentelemetry-collector-contrib` |
| `vector` | `vectordotdev/vector` | the same |
| `refinery` | `honeycombio/refinery` | the same |

The collector is built and released by the first repository, from components
that nearly all live in the second. At v0.167.0 the two have the same
`LICENSE`, byte for byte, and only the second has a `NOTICE`.

`archives/agents.json` pins each file's SHA-256 and says which agents have a
`NOTICE`. If a new version changes a file, or a `NOTICE` appears or goes away,
the build fails until someone has read it and updated the table.

These are the project's own licence and notice and nothing more. Each binary
also contains many third-party modules, the contrib collector most of all,
under licences of their own. The archive does not list those modules or carry
their texts.

### Layout

Everything is under `https://ampbase.io/releases/agents/`, where `{file}`
is `{agent}_{version}_{os}_{arch}` and `{agent}` is the image's name:

| Path | What |
|---|---|
| `{agent}/{version}/index.json` | the release's index |
| `sha256/{archive sha256}/{file}.tar.gz` | the archive |
| `sha256/{archive sha256}/{file}.tar.gz.sigstore.json` | its signature, a Sigstore bundle (v0.3) |
| `sha256/{list sha256}/{file}.components.yaml` (collector), `.components.json` (Vector) | its component list |

Nothing under `sha256/` is ever overwritten. An index is replaced only when
the same version is published with other binaries, a corrected component
list, or archives packed by another Go release; the objects it named before stay where they were. The index is uploaded last, once everything it
names has been read back and verified.

### The index

```json
{
  "schema_version": 1,
  "build_id": "7c3c0e68a2323a6f13bbe3fb5d3572806cb83d8bd1d23850c73e238f99d7047e",
  "agent": "otelcol-contrib",
  "agent_type": "otelcol",
  "version": "0.162.0",
  "platforms": [
    {
      "os": "linux",
      "arch": "amd64",
      "binary_sha256": "2425bdf5…",
      "archive_sha256": "…",
      "archive_size": 112642000,
      "archive_url": "https://ampbase.io/releases/agents/sha256/…/otelcol-contrib_0.162.0_linux_amd64.tar.gz",
      "bundle_url": "….tar.gz.sigstore.json",
      "components": {
        "status": "listed",
        "url": "https://ampbase.io/releases/agents/sha256/…/otelcol-contrib_0.162.0_linux_amd64.components.yaml",
        "sha256": "…"
      }
    }
  ]
}
```

`platforms` always holds `linux/amd64` and `linux/arm64`. The index is not
signed: trust an archive for its bundle.

`components.status` is one of:

- `listed`: `url` and `sha256` are set.
- `not_applicable`: the agent type has no build-time components, so there is
  nothing a config could need that a build lacks (Refinery). No other field.

A list that could not be taken is never published: it fails the release. So
read a missing or unfamiliar status as "not established", never as
`not_applicable`.

Nothing here lists the versions that exist, and the index names no image
digest for a host that pulls over `oci://`. Both are open.

`build_id` is the SHA-256 of one line per platform,
`{os}/{arch} {binary sha256}\n`, in lowercase hex, with the lines sorted by
byte. A test vector:

```sh
printf 'linux/amd64 %064d\nlinux/arm64 %064d\n' 1 2 | sha256sum
# 86ffbc7b2ca88ca7f1f24fa70bd43535bd54bc45a1d0d0f5941b08db3c0ed731
```

### Component lists

A list is the unedited output of the command the supervisor runs to ask a
binary what it contains: `otelcol components`, or `vector list --format
json`. Refinery's builds do not differ in components, so it has none. **It is an unsigned
convenience**, used only to decide whether to offer a build to a host whose
config needs some component. It says nothing about whether to trust one.

### Verifying an archive

The signature says who built an archive and not which one it is: every
agent, version and platform has the same signer. After the signature, a
verifier must compare `agent_type`, `version`, `os` and `arch` in
`manifest.json` with what it was offered, and refuse on any difference. Without that, an older version or another agent's archive
offered under this one's name passes. It must also check that the archive
holds exactly the entries `files` lists, in that order, and that the first is
the executable it expects. `files` is under the signature, so a verifier needs
no list of which agents have a `NOTICE`.

```sh
cosign verify-blob otelcol-contrib_0.162.0_linux_amd64.tar.gz \
  --bundle otelcol-contrib_0.162.0_linux_amd64.tar.gz.sigstore.json \
  --certificate-identity https://github.com/ampbase-io/telemetry-agent-images/.github/workflows/build.yml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Add `--trusted-root <file>` to do it with no network; `cosign trusted-root
create --with-default-services --out <file>` writes that file.

### When a run fails

Archives are signed for all three agents or for none: if one agent's fail
their checks, none is signed or uploaded until a re-run of the failed jobs
passes. After that each is uploaded on its own, and a re-run finishes what
is missing. Fluent Bit has no archive, so its failure to publish holds back
none. One gap is known: if publishing an image fails after the push and before its index is
signed, a re-run takes the image as published and never signs that index.
Its platform manifests and its archives are still signed.

### The mirror's credentials

`build.yml` uploads when these two secrets are set in the GitHub
environment `agent-archives`, which must admit only the branch `main`. Do
not set them for the repository: any branch's workflow could then read
them. Until they are set it attaches the signed files to the workflow run (`archives-{agent}`) and
warns.

| Secret | What |
|---|---|
| `TIGRIS_AGENT_ARCHIVES_ACCESS_KEY` | a Tigris access key id |
| `TIGRIS_AGENT_ARCHIVES_SECRET_KEY` | its secret |

Set it up in this order, because GitHub creates an environment with no
protection the first time a workflow names one:

1. Create `agent-archives`, or open it if a run already has.
2. Restrict its deployment branches to `main`.
3. Only then add the two secrets.

The key needs `s3:PutObject` on
`arn:aws:s3:::ampbase-supervisor-releases/agents/*` and nothing else. That
bucket already serves `ampbase.io/releases/`, and also holds the
supervisor's own releases, so do not use the key that publishes those.

## Adding an agent

Each image is a directory under `images/` holding:

- `Dockerfile`, with the supervisor and the agent as tagged, digest-pinned
  stages named `AS supervisor` and `AS agent`.
  `scripts/image-versions` reads the image tags off those two lines,
  dropping a variant suffix from the agent's (Vector's
  `-distroless-static`).
- `smoke/supervisor.yaml`, a template over `{{.Endpoint}}`.
- `smoke/remote-config.yaml`, the config the smoke test's OpAMP server
  delivers. An agent that takes several files has a
  `smoke/remote-config/` directory instead, each `<key>.yaml` in it
  delivered under that config-map key (Refinery's).

To publish archives for it too, add it to `archives/agents.json`, with
where its `LICENSE` and `NOTICE` come from and their SHA-256s (`none` for a
project with no `NOTICE`), and
`components` set to `listed` and the command the supervisor's adapter runs
to list them, or to `not_applicable` if it has no build-time ones. Its
binary must run on its own, with no library from the image.

To run the smoke test locally (Linux only: the container reaches the
test's OpAMP server over host networking, which Docker Desktop lacks):

```sh
docker build -t smoke:otelcol-contrib images/otelcol-contrib
cd smoke && SMOKE_IMAGE=smoke:otelcol-contrib \
  SMOKE_CASE=$PWD/../images/otelcol-contrib/smoke go test -v ./...
```

The test passes only when the supervisor reports that the delivered
config was applied and that the agent is healthy.
