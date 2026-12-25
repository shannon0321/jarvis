# To-dos and reminders

Use `todo_create` for personal items, with a short title in the person's language and details in notes. Set a reminder when asked. Plan supervised pieces with `task_plan` and its `part_of` or `after`. Use an external task service only when the person names it.

If they refer to an existing item, find it with `todo_list` and inspect it with `todo_get`. Update that item. Use the existing long-term project when clear, leaving the project unset when unknown.

When the owner asks main to keep track of a question and report back, create a concern with the question as its title. Find open concerns with `todo_list`. Once there is an answer, tell the owner what happened and record that same answer with `todo_update` (state done, with the outcome you told them as `report`).
