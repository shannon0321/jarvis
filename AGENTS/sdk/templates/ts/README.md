# {{name}}

This Persona extension (`{{id}}`) uses the TypeScript template. Bun compiles it into one executable.
The hub runs the executable without installing Bun or Node. See `AGENTS/sdk/README.md` in the Persona repository.

| Command | Purpose |
| --- | --- |
| `bun test` | Run the unit tests |
| `personad extension dev` | Rebuild and restart the extension on the development hub after changes |
| `personad extension test` | Build the program and run the hub's checks |
| `personad extension pack` | Build packages for four platforms and print SHA-256 digests and registry entries |

To update the bundled SDK in `sdk/ts/`, run `scripts/gen/sync-sdk.sh` from the Persona repository.
