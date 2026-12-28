# sugapack

A BuildKit frontend that wraps [railpack](https://github.com/railwayapp/railpack) with remote git source support. Everything runs on the builder — zero local context transfer.

## How it works

Sugapack is a BuildKit gRPC frontend that accepts a small JSON config as input (not the full source):

1. **Fetch source** — clones the repo via `llb.Git()` with optional token auth for private repos
2. **Generate plan** — runs railpack's plan generation (embedded as a Go library) on the fetched source
3. **Execute plan** — converts the plan to LLB using railpack's `build_llb` package, substituting the git source for local context

## The vendored railpack version

Framework support lives in railpack, so the version in `go.mod` is what decides
whether an app builds. It is reported in the plan step's logs and baked into
every image as `RAILPACK_VERSION`.

Dependabot opens a weekly PR for railpack on its own (see
[`.github/dependabot.yml`](.github/dependabot.yml)) so detection fixes are not
buried in a grouped dependency bump. Framework detection itself is railpack's to
test; what we check here is our own handling of the plan it produces.

## Usage

### With Depot

```bash
echo '{"repo":"https://github.com/user/repo.git","ref":"abc123"}' | \
  depot build -f - \
    --build-arg BUILDKIT_SYNTAX=ghcr.io/nitrictech/sugapack:latest \
    --save --platform linux/amd64 \
    /dev/null
```

### With buildctl

```bash
buildctl build \
  --frontend gateway.v0 \
  --opt source=ghcr.io/nitrictech/sugapack:latest \
  --local dockerfile=. \
  --opt filename=config.json \
  --output type=image,name=my-app:latest
```

### Private repos

Pass a git auth token as a BuildKit secret:

```bash
echo '{"repo":"https://github.com/user/private-repo.git","ref":"main","authSecret":"GIT_AUTH_TOKEN"}' | \
  depot build -f - \
    --build-arg BUILDKIT_SYNTAX=ghcr.io/nitrictech/sugapack:latest \
    --secret id=GIT_AUTH_TOKEN \
    --save --platform linux/amd64 \
    /dev/null
```

## Config format

The "Dockerfile" input is a JSON config:

```json
{
  "repo": "https://github.com/user/repo.git",
  "ref": "abc123def",
  "context": "apps/web",
  "authSecret": "GIT_AUTH_TOKEN",
  "railpack": {
    "buildCmd": "npm run build",
    "startCmd": "npm start",
    "envs": {
      "API_TOKEN": ""
    }
  }
}
```

| Field | Required | Description |
|-------|----------|-------------|
| `repo` | yes | Git repository URL (HTTPS) |
| `ref` | no | Commit SHA, branch, or tag (default: `main`) |
| `context` | no | Subdirectory within the repo to use as build context |
| `authSecret` | no | BuildKit secret ID containing a git auth token |
| `railpack.buildCmd` | no | Override the build command |
| `railpack.startCmd` | no | Override the start command |
| `railpack.envs` | no | Build-time variables; each one needs a matching BuildKit secret |

### Build-time variables

Every key in `railpack.envs` names a BuildKit secret that plan generation and
the build steps read, so pass each one with `--secret` or the build fails with
`secret NAME: not found`. They are not
copied into the final image's environment, though railpack may set its own value
for a variable of the same name, such as `NODE_ENV=production` for Node apps.

```bash
API_TOKEN=... buildctl build ... --secret id=API_TOKEN,env=API_TOKEN
```

- Only the names in `railpack.envs` are used, for the plan and for the build
  steps. Values come from `--secret`, so leave them empty in the config
  (`"API_TOKEN": ""`). The config is not a place for secrets.
- Variables that configure railpack, such as `RAILPACK_BUILD_CMD` and
  `RAILPACK_START_CMD`, become part of the plan, so their values can appear in
  build steps and in the image. Do not put secrets in them.
- Values of four characters or more are replaced with the variable's name in
  railpack's planning messages.
- An empty value in the config still needs a secret: it means "use the secret",
  not "no value".
- A variable whose secret is itself empty is left unset in the plan and the build
  steps.
- Secret values are not part of BuildKit's cache key. Every build with
  `railpack.envs` generates its plan again, but its build steps can still come
  from cache after a value changes. To prevent that, pass the build arg
  `secrets-hash`, set to a value that changes when the variables do.

## Local development

Requires Docker and [buildctl](https://github.com/moby/buildkit).

```bash
# Run tests
make test

# Start local infra (buildkitd + registry) and run a full build
make dry-run

# Custom config
make dry-run TEST_CONFIG=myapp.json

# Private repo
GIT_AUTH_TOKEN=ghp_xxx make dry-run-private

# Tear down
make clean
```
