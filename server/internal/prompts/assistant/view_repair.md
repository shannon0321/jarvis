The persona-view in your last reply did not pass validation:
{{range .Errors}}- {{.}}
{{end}}
In this turn, fix these cards before you end your reply. Keep the same View schema and components, and fill in the plain-text fallback; the conclusion and key numbers stay in the body text. If you cannot fix one into a valid card, explain in plain text instead and do not output a persona-view with problems again. Do not treat this validation feedback as a new request from the user, and do not redo operations that are already complete; use the runtime's native question tool for decisions and the approval flow for tool permissions.
