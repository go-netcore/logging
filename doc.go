// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

// Package logging provides type-aware loggers for GO-NETCORE.
//
// Logger[T] embeds the default logger from
// github.com/go-netcore/core/logging and prefixes every record with the full
// name of T. By default, the configured writer is backed by an internal
// asynchronous handle. Formatting and timestamp generation remain on the caller
// goroutine; loggers using the same io.Writer share one queue and background
// worker, which drains currently queued records in batches and serializes
// destination writer I/O.
//
// # Requirements
//
// Go 1.21 or later, github.com/go-netcore/core v1.0.8 or a compatible version,
// and github.com/go-netcore/ginject v1.0.7 or a compatible version are required.
//
// # Usage
//
// Use a pointer and configure the logger before sharing it between goroutines:
//
//	options := core.New[corelogging.Options]()
//	options.SetColor(false)
//	options.SetLevel(corelogging.INFORMATION)
//	options.SetWriter(os.Stdout)
//
//	logger := core.New[*logging.Logger[Service]]()
//	logger.CtorOptions(options)
//	logger.Information("service started")
//	logger.Flush(time.Second)
//
// Information, Warning, Debug, and Error are convenience methods for Log.
// Log checks the configured level before formatting or evaluating arguments, so
// disabled records do not invoke fmt.Stringer or other expensive expressions.
// Unknown levels panic consistently across IsEnabled and all write methods.
// Calling the inherited LogCore method still applies the configured level
// filter, but it uses the caller-supplied core.Type instead of Logger's
// cached T prefix. The generic type descriptor and prefix are cached per logger
// instance instead of being reflected for every record.
//
// # Configuration
//
// Ctor installs safe defaults. The first explicit CtorOptions call replaces
// those defaults and applies the supplied writer, minimum level, color setting,
// and buffer size; later calls are ignored. This behavior is the same whether
// CtorOptions is called directly or after Ctor. ginject selects a constructor
// from its available parameters, so injecting Options invokes CtorOptions
// directly without first calling Ctor. Configuration must not race with logging.
// Configure once, then share the logger.
//
// The default shared queue holds 8192 records and 16 MiB of payload. When full,
// it drops the newest record instead of blocking the caller. The worker writes
// currently queued records in batches without waiting for a timed batch window.
//
// Flush waits until records enqueued before the call have been handed to the
// destination writer. With a shared writer, completion is observed at batch
// boundaries, so concurrently enqueued records in the same batch may also finish
// before Flush returns. A non-positive timeout uses the five-second default and
// returns a timeout error when the deadline expires. Flush does not call Flush on
// a destination that implements io.Flusher and does not guarantee that
// destination-owned buffers such as bufio.Writer reach their underlying
// resource. Close uses the default five-second timeout to stop accepting records
// for this logger and wait for its queued records; CloseWithTimeout accepts an
// explicit timeout, with non-positive values using the same five-second default.
// Both return the retained destination write error, if any, or a close-timeout
// error. Other loggers sharing the destination continue to run, and the worker
// exits after the last handle closes and the queue drains. Neither close method
// closes the destination writer, even when it implements io.Closer. Logger
// implements core.IDisposable; Dispose is idempotent, calls Close with the
// default timeout so container-managed loggers are drained on disposal, and
// discards drain errors.
//
// # Errors and concurrency
//
// Write failures do not propagate through business calls. Use LastError to read
// the retained destination and enqueue errors; successful writes do not clear
// them, and when both categories exist they are joined so neither is hidden.
// Concurrent writes to one logger are serialized by its queue and
// preserve per-logger order. Multiple Logger[T] instances using the same
// io.Writer instance share an internal queue, worker, and sink keyed by writer
// identity, so records are batched and destination writes are serialized while
// distinct writers remain independent; no global ordering is guaranteed across
// different writers or queue rebuild generations. The shared queue covers only
// Logger[T] asynchronous writes and does not protect direct writes to
// the same writer, concurrent synchronous core/logging.Logger writes, or
// different wrapper objects over the same underlying resource. Writers with
// non-comparable dynamic values fall back to independent queues serialized by
// a process-wide mutex. A slow writer blocks every logger sharing it. The logger
// must not be copied after first use, and configuration must not race with
// logging.
//
// # Limitations
//
// Queue capacity and overflow policy use built-in defaults and are not exposed
// through Logger for tuning. Queue metrics (Dropped, Pending, PendingBytes, and
// Capacity) are not public. LastError retains only the most recent destination
// and enqueue errors and does not report overflow eviction counts. The output
// format is fixed, with no custom formatter, redaction, file rotation,
// structured fields, sampling, or remote sinks.
//
// # Core Objects
//
//	LogLevel
//	ILogger[T]
//	IAsyncLogger[T]
//	Logger[T]
package logging
