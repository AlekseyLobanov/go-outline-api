// Command resilience demonstrates independently enabled in-flight and breaker
// policies against its own httptest server. It needs no Outline credentials.
// Logs include escaped correlation IDs; metric labels contain no UUIDs or URLs.
// Each call is logical: user-owned retries inside a doer remain invisible.
package main
