# ADR 0009: Embedded React graph explorer

- Status: Accepted
- Date: 2026-12-23

## Context

Users need a basic interface to issue queries and inspect results and explain plans. Requiring a separately deployed frontend would add setup and version-coordination work.

## Decision

Build the React and Material UI frontend with Vite. Embed its production assets into the Go executable and serve them from the root route. Build-time Node tooling is required for frontend changes; Node is not required to serve a built executable.

The explorer uses CQ's HTTP API, keeps the configured bearer token in page memory, and sends it in the Authorization header for protected requests.

## Consequences

- CQ can ship as one executable with a matching frontend.
- Frontend changes must refresh the generated `web/dist` assets before building the executable.
- The static frontend is coupled to the API version embedded in that executable.
- The browser UI is not an independent deployment or authentication boundary; the API remains responsible for authentication and authorization.

## References

- [Frontend embed](../../web_embed.go)
- [Build tasks](../../Taskfile.yaml)
- [README](../../README.md)
