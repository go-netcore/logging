// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

// Package logging provides type-aware loggers for GO-NETCORE.
//
// GenericLogger[T] embeds the default logger from
// github.com/go-netcore/core/logging and prefixes every record with the full
// name of T. By default, the configured writer is wrapped in an internal
// asynchronous writer. Formatting and timestamp generation remain on the caller
// goroutine; destination writer I/O and serialization run on one background
// worker. The logger does not provide file rotation, structured fields,
// sampling, or remote sinks.
//
// # Requirements
//
// Go 1.21 or later, github.com/go-netcore/core v1.0.4 or a compatible version,
// and github.com/go-netcore/ginject v1.0.3 or a compatible version are required.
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
//	logger := core.New[*logging.GenericLogger[Service]]()
//	logger.CtorOptions(options)
//	logger.Information("service started")
//	logger.Flush(time.Second)
//
// Information, Warning, Debug, and Error are convenience methods for Log.
// Log checks the configured level before formatting or evaluating arguments, so
// disabled records do not invoke fmt.Stringer or other expensive expressions.
// Unknown levels panic consistently across IsEnabled and all write methods.
//
// # Configuration
//
// Ctor installs safe defaults. Calling CtorOptions after Ctor replaces those
// defaults and applies the supplied writer, minimum level, color setting, and
// buffer size. The first explicit CtorOptions call wins; later calls are ignored.
// This also handles dependency-injection construction, where ginject invokes the
// parameterless constructor before CtorOptions. Configuration must not race with
// logging. Configure once, then share the logger.
//
// The default asynchronous queue holds 8192 records and 16 MiB of payload. When
// full, it drops the newest record instead of blocking the caller. Call Flush
// before reading the destination in tests or before a controlled shutdown. Call
// Close or CloseWithTimeout to stop the worker after the final record.
//
// # Errors and concurrency
//
// Write failures do not propagate through business calls. Use LastError to read
// destination and enqueue errors; when both exist they are joined so neither is
// hidden. Concurrent writes are synchronized, but the logger must not be copied
// after first use, and configuration is immutable once logging begins.
//
// # Core Objects
//
//	ILogger[T]
//	IAsyncLogger[T]
//	GenericLogger[T]
package logging
