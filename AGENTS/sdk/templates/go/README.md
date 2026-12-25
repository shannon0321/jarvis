# {{name}}

This Persona extension (`{{id}}`) uses the Go template. See `AGENTS/sdk/README.md` in the Persona repository.

| Command | Purpose |
| --- | --- |
| `go test ./...` | Run unit and conformance tests with `exttest` |
| `personad extension dev` | Rebuild and restart the extension on the development hub after changes |
| `personad extension test` | Check the compiled program using the hub's checks |
| `personad extension pack` | Build packages for four platforms and print SHA-256 digests and registry entries |

To update the bundled SDK in `sdk/go/`, run `scripts/gen/sync-sdk.sh` from the Persona repository.
