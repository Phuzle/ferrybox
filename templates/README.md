# App templates

Each folder is one template. Its name is the folder's name (`a-z`, `0-9`, `-`).

- `compose.yaml`: the app as a compose file, written as JSON (docker compose reads JSON as YAML, and ferrybox reads it
  without a YAML parser). Every service has a `healthcheck`. Every image is pinned to a version and a digest:
  `postgres:17.12-alpine@sha256:…` (the digest of the image index, so it holds both processors). Named volumes are
  listed under `volumes`; ferrybox makes them on the host. No `ports`, `container_name`, `networks`, `build` or host
  folders.
- `template.json`: what the dashboard shows and asks.

```json
{
  "title": "PostgreSQL",
  "what": "One line: what it is.",
  "icon": "database",
  "services": { "db": { "kind": "data" } },
  "questions": [
    { "name": "POSTGRES_PASSWORD", "label": "Password", "secret": true, "made_up": true }
  ],
  "backup": [{ "service": "db", "engine": "postgres" }],
  "memory_mb": 256,
  "platforms": { "db": { "linux/amd64": "sha256:…", "linux/arm64": "sha256:…" } },
  "about": { "docs": "https://…", "source": "https://…", "license": "…", "logo": "none: why" }
}
```

- `services`: every service of the compose file with its `kind` (`web`, `worker`, `job`, `data`). A web service has
  `port`, or `port_from` naming a `port` question. A service that writes to a named volume is never run twice at once.
- `questions`: each one is a variable of the app, named as compose reads it (`${POSTGRES_PASSWORD}`). Its answer goes
  into the app's variables (`.env` on the host), never into the compose file. `secret` ones are secret variables.
  `made_up` ones ferrybox makes (32 letters and digits, or `length`). Three types are written into the compose file
  instead, after a strict check: `image` (an image reference), `port` (1 to 65535) and `path` (a URL path); they can't
  be secret.
- `platforms`: the digest of each image for `linux/amd64` and `linux/arm64`, from the registry.
- `about`: the project's own docs, source and licence. Logos only where their licence allows it; else `logo` says
  why there is none and the dashboard shows `icon` (a Lucide name).

`go test ./internal/apps/templates` checks every template: a service without a health check or an image without a
version and digest fails.
