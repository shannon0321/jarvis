-- The rule book kept what each conversation had loaded and been told as whole texts, though only their digests are ever
-- compared: 95% of the record. The digests take their place, made as assistantwire.InstructionSHA makes them. The text
-- the directory's files are written from (kept) stays.
UPDATE settings SET value = (
    SELECT json_group_array(json_replace(dir.value, '$.sessions', json((
        SELECT json_group_object(member.key, json_patch(json_remove(member.value, '$.loaded', '$.told'), json_object(
            'loaded_digests', json(coalesce(member.value -> '$.loaded_digests', (
                SELECT json_object('notes_sha', persona_sha256(coalesce(value ->> '$.notes', '')),
                    'language', coalesce(value ->> '$.language', ''), 'fixed', json(coalesce(value -> '$.fixed', 'false')))
                FROM json_each(member.value) WHERE key = 'loaded' AND type = 'object'))),
            'told_digests', json(coalesce(member.value -> '$.told_digests', (
                SELECT json_object('notes_sha', persona_sha256(coalesce(value ->> '$.notes', '')),
                    'language', coalesce(value ->> '$.language', ''), 'fixed', json(coalesce(value -> '$.fixed', 'false')))
                FROM json_each(member.value) WHERE key = 'told' AND type = 'object'))))))
        FROM json_each(dir.value, '$.sessions') AS member))))
    FROM json_each(settings.value) AS dir)
WHERE key = 'assistant.rule_files' AND json_type(value) = 'array';
