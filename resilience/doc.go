// Package resilience controls logical HTTPDoer calls without retrying them.
// Controllers explicitly own shared admission and availability state. In-flight,
// rate, RPC cooldown and circuit breaker policies are independently optional.
// Wrap is for API RPCs; WrapStorage uses a separate storage group and should be
// installed on a separate controller. Configuration is copied at construction.
// Observers run synchronously outside locks and must be concurrency-safe.
// The delegate owns physical attempts; streaming bodies retain in-flight slots
// until EOF, Close or a terminal read error. No background workers are started.
package resilience
