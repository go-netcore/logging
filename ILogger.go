// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package logging

import (
	"time"

	"github.com/go-netcore/core/logging"
)

const (
	INFORMATION logging.LogLevel = logging.INFORMATION
	DEBUG       logging.LogLevel = logging.DEBUG
	WARNING     logging.LogLevel = logging.WARNING
	ERROR       logging.LogLevel = logging.ERROR
)

type ILogger[T any] interface {
	logging.ILogger
}

// IAsyncLogger extends ILogger with lifecycle operations for the asynchronous
// writer used by GenericLogger.
type IAsyncLogger[T any] interface {
	ILogger[T]
	// Flush waits until records enqueued before the call reach the destination.
	Flush(timeout time.Duration) error
	// Close stops accepting records and drains the queue.
	Close() error
	// CloseWithTimeout stops accepting records and waits up to timeout.
	CloseWithTimeout(timeout time.Duration) error
	// LastError returns destination and enqueue errors, joined when both exist.
	LastError() error
}
