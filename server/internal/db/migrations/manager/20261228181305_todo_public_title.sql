-- A to-do of a chat shared with a colleague (todos.room_id) keeps what the others in the chat read about it; its card
-- follows the to-do.
ALTER TABLE todos ADD COLUMN public_title TEXT NOT NULL DEFAULT '';
