// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package logging

import (
	"time"

	"github.com/go-netcore/core/logging"
)

// LogLevel is the logging severity type shared with core/logging.
type LogLevel = logging.LogLevel

const (
	// INFORMATION identifies informational log records.
	INFORMATION logging.LogLevel = logging.INFORMATION
	// DEBUG identifies diagnostic log records.
	DEBUG logging.LogLevel = logging.DEBUG
	// WARNING identifies warning log records.
	WARNING logging.LogLevel = logging.WARNING
	// ERROR identifies error log records.
	ERROR logging.LogLevel = logging.ERROR
)

// ILogger is the type-aware logger contract implemented by Logger[T]. It extends
// core/logging.ILogger and uses T as the component type identity.
type ILogger[T any] interface {
	logging.ILogger
}

// IAsyncLogger extends ILogger with lifecycle operations for the asynchronous
// writer used by Logger.
type IAsyncLogger[T any] interface {
	ILogger[T]
	// Flush waits until records enqueued before the call have been handed to the
	// destination writer. With a shared writer, completion is observed at batch
	// boundaries, so concurrently enqueued records in the same batch may also
	// finish before Flush returns. It does not call Flush on a destination that
	// implements io.Flusher and does not close the destination. A non-positive
	// timeout uses the five-second default and returns an error if the deadline
	// expires before the target records complete.
	Flush(timeout time.Duration) error
	// Close stops accepting records from this logger and waits for the batch
	// containing its queued records using the default five-second timeout. Other
	// loggers sharing the destination continue to run. It returns the retained
	// destination write error, if any, or a close-timeout error, and does not close
	// the destination writer, even when the writer implements io.Closer.
	Close() error
	// CloseWithTimeout stops accepting records from this logger and waits up to
	// timeout for the batch containing its queued records. Other loggers sharing
	// the destination continue to run. A non-positive timeout uses the five-second
	// default. It returns the retained destination write error, if any, or a
	// timeout error when the deadline expires, and does not close the destination
	// writer.
	CloseWithTimeout(timeout time.Duration) error
	// LastError returns retained destination and enqueue errors; successful
	// writes do not clear them, and both categories are joined when present.
	LastError() error
}
