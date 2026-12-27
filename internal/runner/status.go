// Package runner drives one run through the state machine of design §6:
//
//	PreCheck → Injecting → Observing → RollingBack → Verifying → final
//
// Invariant: once Injecting is entered, the only way out is through RollingBack.
package runner

// Status of a run. Non-final statuses are the states of §6.
type Status string

const (
	StatusPreCheck    Status = "PreCheck"
	StatusInjecting   Status = "Injecting"
	StatusObserving   Status = "Observing"
	StatusAborting    Status = "Aborting"
	StatusRollingBack Status = "RollingBack"
	StatusVerifying   Status = "Verifying"

	StatusPassed Status = "Passed"
	StatusFailed Status = "Failed"
	// StatusMeasured: a search for the traffic limit gave a number, and nobody
	// said how high it has to be.
	StatusMeasured                Status = "Measured"
	StatusInconclusive            Status = "Inconclusive"
	StatusSkipped                 Status = "Skipped"
	StatusRejected                Status = "Rejected"
	StatusCancelled               Status = "Cancelled"
	StatusError                   Status = "Error"
	StatusNeedsManualIntervention Status = "NeedsManualIntervention"
	// StatusDryRun: targets resolved and metrics checked, nothing injected.
	StatusDryRun Status = "DryRun"
)

// Final reports whether the run has ended.
func (s Status) Final() bool {
	switch s {
	case StatusPassed, StatusFailed, StatusMeasured, StatusInconclusive, StatusSkipped, StatusRejected,
		StatusCancelled, StatusError, StatusNeedsManualIntervention, StatusDryRun:
		return true
	}
	return false
}

// ExitCode maps a final status to the chaosctl / Jenkins exit code (design §6, request-flows §5.8).
func (s Status) ExitCode() int {
	switch s {
	case StatusPassed, StatusMeasured, StatusDryRun:
		return 0
	case StatusFailed:
		return 1
	case StatusInconclusive, StatusSkipped, StatusRejected, StatusCancelled:
		return 2
	case StatusError:
		return 3
	case StatusNeedsManualIntervention:
		return 4
	}
	return 3
}
