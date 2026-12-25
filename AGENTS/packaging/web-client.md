# Embedded web client

Before a build that ships the client, copy `web/dist/` to `server/internal/hub/webdist/`.
A tracked `.gitkeep` lets an empty checkout compile the embed directive.
From `server/`, run `go run ./internal/webasset/precompress internal/hub/webdist` after the copy.
The precompressor gzips hashed assets and `third-party-licenses.txt` and keeps the first screen's Brotli copies.
