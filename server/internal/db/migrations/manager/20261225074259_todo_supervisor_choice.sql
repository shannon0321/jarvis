-- Who the owner or Main chose to supervise a to-do: 'agent' for a supervisor Agent, which its parts share, 'main' for
-- the conversation; NULL follows the to-do it is a part of, else the conversation. A build that does not know the
-- column goes on with the supervisors todo_supervision names.
ALTER TABLE todos ADD COLUMN supervisor_choice TEXT;
-- A supervisor Agent at work keeps its to-do, and one that was asked for is still wanted.
UPDATE todos SET supervisor_choice = 'agent' WHERE done_at IS NULL AND id IN (
	SELECT todo_id FROM todo_agents WHERE source = 'leader' AND released_at IS NULL AND dismissed_at IS NULL
	UNION SELECT CASE WHEN t.part_of = '' THEN t.id ELSE t.part_of END FROM todos t
		JOIN todo_supervision s ON s.todo_id = t.id
		WHERE t.done_at IS NULL AND s.auto_supervisor = 1 AND s.supervisor_source <> 'explicit');
