package assistantwire

// A2A projection (assistant/a2aproject): the supervision control plane read as A2A v1.0 (internal/a2awire). Each
// supervised to-do is a Task "todo:<id>" whose history is its agents' report_to_supervisor reports, whose status
// follows its review, and whose artifacts are its criteria's evidence and its task_review verdicts. Read-only, for
// a full-access device: GET A2AProjectionsRoute?limit=1..200 answers {"tasks":[{task, title, updated_at}]}, newest
// first.
const A2AProjectionsRoute = "GET /api/v1/a2a/projections"

func init() {
	Routes = append(Routes, A2AProjectionsRoute)
}
