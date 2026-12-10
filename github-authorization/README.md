# GitHub App Authorization

Issue short-lived installation access tokens for repositories selected in Sokel. The worker runs with the GitHub App secrets and exposes internal operations for the platform to verify the user, repository, and installation. See the [configuration guide](docs/github-authorization.md).

Run `go generate ./...`, `go test -race ./...`, `go vet ./...`, and `go build ./...` from this directory.
