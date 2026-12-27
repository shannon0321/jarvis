package nodeproto

// CatalogEfforts: assistant.send and model.run take each thinking level that the launcher's catalog lists, whichever CLI
// or runtime runs the conversation. A node without it judges by the CLI's own levels, a companion's conversation as Claude
// Code's, and refuses any other with every message, so a manager keeps none for it.
const CatalogEfforts = "catalog_efforts_v1"

// CatalogRevisions lets a caller read current local fingerprints through launchers.list.
const CatalogRevisions = "catalog_revisions_v1"

func init() { Announced = append(Announced, CatalogEfforts, CatalogRevisions) }
