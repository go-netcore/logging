# GO-NETCORE Generic Logging

[![Go Reference](https://pkg.go.dev/badge/github.com/go-netcore/logging.svg)](https://pkg.go.dev/github.com/go-netcore/logging)
[![Go 1.21+](https://img.shields.io/badge/Go-1.21%2B-00ADD8?logo=go&style=flat-square)](https://go.dev/dl/)
[![Apache-2.0 License](https://img.shields.io/badge/license-Apache--2.0-blue.svg?style=flat-square)](LICENSE)
[![Latest Tag](https://img.shields.io/github/v/tag/go-netcore/logging.svg?style=flat-square)](https://github.com/go-netcore/logging/tags)

<div align="left">

[中文](README.md) | English

</div>

`logging` provides loggers with a generic type identity. `GenericLogger[T]` prefixes every record with the full type name of `T` and reuses the level filtering and formatting behavior of `github.com/go-netcore/core/logging`. The configured writer is wrapped by an internal `AsyncWriter` by default: the caller formats the record and enqueues it immediately, while one background worker serializes destination writer I/O.

## Requirements

- Go 1.21 or later.
- `github.com/go-netcore/core v1.0.4` or a compatible version.
- `github.com/go-netcore/ginject v1.0.2` or a compatible version for dependency-injection construction.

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

	logger := core.New[*logging.GenericLogger[Service]]()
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

- `GenericLogger[T]` implements `ILogger[T]` and can be registered as a dependency-injection service.
- `IAsyncLogger[T]` extends `ILogger[T]` with `Flush`, `Close`, `CloseWithTimeout`, and `LastError` for asynchronous lifecycle management.
- `Information`, `Warning`, `Debug`, and `Error` are convenience entry points for `Log`.
- `Log` checks the level before formatting arguments, so disabled records do not evaluate `fmt.Stringer` or other expensive expressions.
- Unknown levels panic consistently in `IsEnabled` and all write methods.
- The generic type descriptor is cached per logger instance instead of being reflected for every record.
- `CtorOptions` configures the minimum level, output writer, color, and buffer size.
- The writer is asynchronous by default, so destination I/O does not block business goroutines.
- `Flush` waits for previously enqueued records; `Close`/`CloseWithTimeout` stop the worker.
- `LastError` returns destination-writer and enqueue errors, joined when both exist so callers can inspect either cause with `errors.Is`.

## Configuration and Lifetime

`Ctor` installs safe defaults. The first `CtorOptions` call after `Ctor` replaces those defaults; later calls are ignored. This also covers the ginject construction path, where the parameterless constructor runs before `CtorOptions`.

A logger must be constructed and configured before its first concurrent use. Configuration is not concurrency-safe and must not race with logging. Use a pointer for shared loggers and do not copy an instance after first use.

Each logger creates one asynchronous writer by default. Call `Flush` before reading a destination in tests, and call `Close`/`CloseWithTimeout` during shutdown; otherwise queued records may be lost. The default queue holds 8192 records and 16 MiB, and drops newest records instead of blocking callers when full.

## Concurrency

Concurrent writes to one logger are protected by internal locking and do not corrupt individual records. Different loggers keep independent writers, levels, and buffers. Avoid repeatedly constructing and reflecting a logger on hot paths; create request-scoped loggers only when their lifecycle justifies it.

## Current Limitations

- Write failures do not propagate to business calls; inspect `LastError` instead.
- There is no file rotation, structured fields, sampling, redaction, or remote sink.
- Queue capacity and overflow policy currently use built-in defaults and are not yet exposed by `GenericLogger` for tuning.
- Calling the inherited `LogCore` directly bypasses `GenericLogger.Log` level prefiltering; ordinary code should use `Log` or the convenience level methods.
- The output format is fixed and does not support custom formatters or field encoders.

## Documentation

- [API Reference](https://pkg.go.dev/github.com/go-netcore/logging)
- [Guides](https://doc.go-netcore.net/en/logging)
- [Source Repository](https://github.com/go-netcore/logging)

## License

This project is licensed under the [Apache License 2.0](LICENSE).
