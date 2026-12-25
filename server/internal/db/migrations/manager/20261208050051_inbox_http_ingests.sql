CREATE TABLE IF NOT EXISTS inbox_http_ingests (
    source TEXT NOT NULL,
    external_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    deliver_to_main INTEGER NOT NULL DEFAULT 0 CHECK (deliver_to_main IN (0, 1)),
    main_status TEXT NOT NULL DEFAULT '',
    main_machine_id TEXT NOT NULL DEFAULT '',
    main_session_id TEXT NOT NULL DEFAULT '',
    main_error_code TEXT NOT NULL DEFAULT '',
    main_error TEXT NOT NULL DEFAULT '',
    once_id TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (persona_now()),
    updated_at TEXT NOT NULL DEFAULT (persona_now()),
    PRIMARY KEY (source, external_id)
) STRICT;

CREATE INDEX IF NOT EXISTS inbox_http_ingests_item ON inbox_http_ingests (item_id);
