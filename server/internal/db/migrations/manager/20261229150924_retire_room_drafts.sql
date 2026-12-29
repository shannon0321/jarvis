-- A draft written before the upgrade stays private. Retain its text and decision history.
UPDATE rooms SET rev = rev + 1 WHERE id IN (SELECT room_id FROM room_lines WHERE held = 'owner');
UPDATE room_lines SET held = 'taken' WHERE held = 'owner';

UPDATE external_decisions
SET state = 'withdrawn', withdraw_resolution = 'obsolete', closed_at = persona_now(), updated_at = persona_now()
WHERE source = 'persona.internal' AND dedupe_key GLOB 'room/*' AND state IN ('pending', 'snoozed');

UPDATE external_decisions SET dispatch_status = 'skipped'
WHERE source = 'persona.internal' AND dedupe_key GLOB 'room/*' AND dispatch_status = 'pending';
