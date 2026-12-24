# GO-NETCORE Generic Logging

[![Go Reference](https://pkg.go.dev/badge/github.com/go-netcore/logging.svg)](https://pkg.go.dev/github.com/go-netcore/logging)
[![Go 1.21+](https://img.shields.io/badge/Go-1.21%2B-00ADD8?logo=go&style=flat-square)](https://go.dev/dl/)
[![Apache-2.0 License](https://img.shields.io/badge/license-Apache--2.0-blue.svg?style=flat-square)](LICENSE)
[![Latest Tag](https://img.shields.io/github/v/tag/go-netcore/logging.svg?style=flat-square)](https://github.com/go-netcore/logging/tags)

<div align="left">

[中文](README.md) | English

</div>

`logging` provides loggers with a generic type identity. `Logger[T]` prefixes every record with the full type name of `T` and reuses the level filtering and formatting behavior of `github.com/go-netcore/core/logging`. The configured writer is backed by an internal asynchronous handle by default: the caller formats the record and enqueues it immediately, while loggers using the same writer share one queue and background worker. The worker drains currently enqueued records in batches and serializes destination writer I/O.

## Requirements

- Go 1.21 or later.
- `github.com/go-netcore/core v1.0.8` or a compatible version.
- `github.com/go-netcore/ginject v1.0.7` or a compatible version for dependency-injection construction.

## Installation

```bash
go get github.com/go-netcore/logging@latest
```

## Quick Start

```go
package main

import (
	"bytes"
	"fmt"
	"time"

	"github.com/go-netcore/core"
	corelogging "github.com/go-netcore/core/logging"
	"github.com/go-netcore/logging"
)

type Service struct{}

func main() {
	var output bytes.Buffer

	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetLevel(corelogging.INFORMATION)
	options.SetWriter(&output)

	logger := core.New[*logging.Logger[Service]]()
	logger.CtorOptions(options)
	logger.Information("service started")
	if err := logger.Flush(time.Second); err != nil {
		panic(err)
	}

	fmt.Print(output.String())
}
```

The output includes the timestamp, level, and full type name, for example:

```text
2026-12-06 14:00:00 [INFO] main/Service - service started
```

## Features

- `Logger[T]` implements `ILogger[T]` and can be registered as a dependency-injection service.
- `IAsyncLogger[T]` extends `ILogger[T]` with `Flush`, `Close`, `CloseWithTimeout`, and `LastError` for asynchronous lifecycle management; `Logger[T]` also implements `core.IDisposable`, so container-managed loggers are disposed with their provider or scope. `Dispose` is idempotent, equivalent to `Close` with the five-second default timeout, and discards drain errors.
- `Information`, `Warning`, `Debug`, and `Error` are convenience entry points for `Log`.
- `Log` checks the level before formatting arguments, so disabled records do not evaluate `fmt.Stringer` or other expensive expressions.
- Unknown levels panic consistently in `IsEnabled` and all write methods.
- The generic type descriptor is cached per logger instance instead of being reflected for every record.
- `CtorOptions` configures the minimum level, output writer, color, and buffer size.
- The writer is asynchronous by default, so destination I/O does not block business goroutines.
- `Flush` waits for records previously enqueued by this logger to be handed to the destination writer; a non-positive timeout uses the five-second default and returns an error on timeout. It does not call `Flush` on the destination and does not guarantee that internal buffers such as `bufio.Writer` reach their underlying resource. When loggers share a writer, writes are batched, so `Flush` completes at the boundary of the batch containing the target records and concurrently enqueued records in that batch may also complete first.
- `Close` uses a default five-second timeout, while `CloseWithTimeout` accepts an explicit timeout; non-positive values use the same five-second default. Both stop this logger from accepting records and wait for its queued records, and the worker exits only after the last handle closes and the queue drains while other loggers sharing the destination continue to run. Both return the retained destination write error, if any, or a close-timeout error, and neither closes the destination writer, even when it implements `io.Closer`.
- `LastError` returns the retained destination-writer and enqueue errors; successful writes do not clear recorded errors, and both categories are joined when present.

## Configuration and Lifetime

`Ctor` installs safe defaults. Whether `CtorOptions` is called directly or after `Ctor`, the first explicit `CtorOptions` call replaces those defaults and applies the supplied configuration; later calls are ignored. ginject selects a constructor from its available parameters, so injecting `Options` invokes `CtorOptions` directly without first calling `Ctor`.

A logger must be constructed and configured before its first concurrent use. Configuration is not concurrency-safe and must not race with logging. Use a pointer for shared loggers and do not copy an instance after first use.

Each logger obtains an asynchronous handle by default; loggers using the same writer share one queue and worker. Call `Flush` before reading a destination in tests, and call `Close`/`CloseWithTimeout` during shutdown; otherwise queued records may be lost. A logger created by the DI container is disposed through `core.IDisposable` when its provider or scope is disposed; `Dispose` is idempotent, equivalent to `Close` with the five-second default timeout, and discards drain errors. A non-positive `Flush` timeout also uses the five-second default. `Flush` only waits until records previously enqueued by this logger have been handed to the destination writer; it does not call `Flush` on the destination, so buffered implementations such as `bufio.Writer` still need to be flushed explicitly. `Close` uses a default five-second timeout and closes only the current logger handle; it does not close another logger's shared queue or the destination writer. The default shared queue holds 8192 records and 16 MiB, and drops newest records instead of blocking callers when full; the worker writes currently queued records in batches without waiting for a timed batch window, so `Flush`/`Close` on a shared writer complete at the boundary of the batch containing the target records, and later records in that batch may also complete first.

## Concurrency

Concurrent writes to one logger are serialized by its internal queue and preserve per-logger FIFO ordering. Multiple loggers that use the same `io.Writer` instance share an internal queue, worker, and sink keyed by writer identity; records in one shared queue are written in enqueue order in batches, so destination writes are serialized and non-concurrency-safe writers are protected; distinct writer instances remain independent. No global ordering is guaranteed across different writers or queue rebuild generations.

The shared queue covers only `Logger[T]` asynchronous writes. Do not bypass the logger to write to the same writer, and do not concurrently write to the same non-concurrency-safe writer through both a synchronous `core/logging.Logger` and a `Logger[T]`. Two different wrapper objects over the same underlying resource (for example, two `bufio.Writer` values around one file) cannot be recognized automatically; share one writer instance instead. Writers with non-comparable dynamic values fall back to independent queues serialized by a process-wide mutex. A slow writer blocks every logger sharing that writer. Avoid repeatedly constructing and reflecting a logger on hot paths; create request-scoped loggers only when their lifecycle justifies it.

## Current Limitations

- Write failures do not propagate to business calls; inspect `LastError` instead.
- Async queue metrics (`Dropped`, `Pending`, `PendingBytes`, and `Capacity`) are not currently exposed through the public API; `LastError` only retains the most recent destination or enqueue failure and does not report overflow eviction counts.
- There is no file rotation, structured fields, sampling, redaction, or remote sink.
- Queue capacity and overflow policy currently use built-in defaults and are not yet exposed by `Logger` for tuning.
- Calling the inherited `LogCore` directly still applies level filtering, but it uses the caller-supplied `core.Type` instead of `Logger[T]`'s cached prefix; ordinary code should use `Log` or the convenience level methods.
- The output format is fixed and does not support custom formatters or field encoders.

## Documentation

- [API Reference](https://pkg.go.dev/github.com/go-netcore/logging)
- [Guides](https://doc.go-netcore.net/en/logging)
- [Source Repository](https://github.com/go-netcore/logging)

## License

This project is licensed under the [Apache License 2.0](LICENSE).
