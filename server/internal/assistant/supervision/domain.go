package supervision

import "time"

// Dependencies binds supervision to Manager-owned task transactions and delivery.
type Dependencies struct {
	Now          func() time.Time
	Logf         func(string, ...any)
	Issues       DeliveryIssues
	Reports      LeaderReports
	Ledger       DigestLedger
	Cancellation CancellationWorkers
}

type Domain struct {
	now          func() time.Time
	logf         func(string, ...any)
	issues       DeliveryIssues
	reports      LeaderReports
	ledger       DigestLedger
	reservations digestReservations
	cancellation CancellationWorkers
}

func New(d Dependencies) *Domain {
	return &Domain{now: d.Now, logf: d.Logf, issues: d.Issues, reports: d.Reports, ledger: d.Ledger,
		cancellation: d.Cancellation}
}
