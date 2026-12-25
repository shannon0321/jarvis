package devicewire

const BackgroundTaskStopRoute = "POST /api/v1/sessions/{mid}/{sid}/background/{task}/stop"

func init() { Routes = append(Routes, BackgroundTaskStopRoute) }
