// Package kv is the addon's own store in the panel (spec §9.2): values of up to 64 KiB by key,
// which survive the container and are in the panel's backups. It is no place for secrets: the
// values lie there open.
//
// A write tells of a condition it did not meet with ErrConflict: read the value again and decide
// anew. A handler that returns ErrConflict gets its event once more.
package kv
