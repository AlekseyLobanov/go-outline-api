package resilience

import "time"

// State is the controller's circuit breaker state.
type State string

const (
	StateDisabled State = "disabled"
	StateClosed   State = "closed"
	StateOpen     State = "open"
	StateHalfOpen State = "half_open"
)

// EventKind is a logical call lifecycle notification.
type EventKind string

const (
	EventQueued       EventKind = "queued"
	EventAdmitted     EventKind = "admitted"
	EventRejected     EventKind = "rejected"
	EventReleased     EventKind = "released"
	EventStateChanged EventKind = "state_changed"
	EventCooldownSet  EventKind = "cooldown_set"
)

// Event is a snapshot, without URLs, credentials or response bodies.
// IDs can be read from its callback context. Reason is a safe local code.
type Event struct {
	Kind              EventKind
	Operation         string
	State             State
	Wait              time.Duration
	InFlight, Pending int
	NextAllowedAt     time.Time
	Reason            string
}
