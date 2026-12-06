// Package outline provides an idiomatic client for the Outline knowledge base.
// It works with Markdown documents, collections, search and attachments. For
// other RPCs or detailed wire responses, use Client.Raw or the raw package.
//
// Each call accepts a context. Iterators fetch pages on demand. The client does
// not retry writes; the caller owns reconciliation after an ambiguous outcome.
package outline
