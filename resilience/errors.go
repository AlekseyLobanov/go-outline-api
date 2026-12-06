package resilience

import (
	"errors"
	"fmt"
	"time"
)

// Local admission failures, inspectable with errors.Is.
var (
	ErrCircuitOpen      = errors.New("outline resilience: circuit open")
	ErrQueueFull        = errors.New("outline resilience: queue full")
	ErrAdmissionTimeout = errors.New("outline resilience: admission timeout")
	ErrCooldown         = errors.New("outline resilience: cooldown exceeds wait budget")
)

// AdmissionError describes a local refusal without storing the request URL.
type AdmissionError struct {
	Operation     string
	Reason        error
	NextAllowedAt time.Time
}

func (e *AdmissionError) Error() string { return fmt.Sprintf("outline %s: %v", e.Operation, e.Reason) }
func (e *AdmissionError) Unwrap() error { return e.Reason }
