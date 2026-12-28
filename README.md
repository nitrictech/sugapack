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
      "NODE_ENV": "production"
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

Every key in `railpack.envs` becomes a BuildKit secret that the build steps
read, so pass each one with `--secret` or the build fails with
`secret NAME: not found`. They are not set in the final image.

```bash
NODE_ENV=production buildctl build ... --secret id=NODE_ENV,env=NODE_ENV
```

- The value written in `railpack.envs` is used to generate the plan and is
  recorded in plain text in the build definition. The build steps use the value
  passed with `--secret`.
- Secret values are not part of BuildKit's cache key. Pass the build arg
  `secrets-hash`, set to a value that changes when they do, or a changed
  variable can reuse cached steps.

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
