// Command hooks demonstrates safe error logs and Prometheus-style samples
// from the public synchronous RPC observer. Header timing excludes body reads
// and decoding; the command checks the returned method error separately.
package main
