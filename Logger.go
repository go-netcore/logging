// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package logging

import (
	"os"
	"sync"
	"time"

	"github.com/go-netcore/core"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/logging/internal"
)

// Logger prefixes every record with the full name of T and writes
// through an asynchronous queue backed by the configured destination writer.
// Use a pointer, configure the logger before concurrent use, and do not copy an
// instance after first use.
type Logger[T any] struct {
	logging.Logger
	_typeOnce    sync.Once
	_type        core.Type
	_prefixOnce  sync.Once
	_prefix      string
	_defaultOnce sync.Once
	_optionsOnce sync.Once
	_configMu    sync.Mutex
	_asyncWriter *internal.AsyncWriter
}

var _ ILogger[any] = (*Logger[any])(nil)
var _ IAsyncLogger[any] = (*Logger[any])(nil)
var _ core.IDisposable = (*Logger[any])(nil)

// Ctor installs the default configuration and an asynchronous handle for stdout.
func (t *Logger[T]) Ctor() {
	t._defaultOnce.Do(func() {
		t._configMu.Lock()
		defer t._configMu.Unlock()
		if t._asyncWriter != nil {
			return
		}
		t.configure(core.New[logging.Options]())
	})
}

// CtorOptions applies the first explicit configuration to the logger. If Ctor
// installed a default handle, it is replaced; later calls are ignored. Configure
// the logger before concurrent use.
func (t *Logger[T]) CtorOptions(options logging.Options) {
	t._optionsOnce.Do(func() {
		t._configMu.Lock()
		defer t._configMu.Unlock()
		// Ctor 可能已安装默认异步写入器；首次显式配置需要替换它并重建嵌入式 Logger。
		previous := t._asyncWriter
		asyncWriter := t.configure(options)
		if previous != nil && previous != asyncWriter {
			_ = previous.Close()
		}
	})
}

// configure 将配置中的 writer 包装为内部异步句柄或共享 sink，并用新配置重建嵌入式 Logger。
func (t *Logger[T]) configure(options logging.Options) *internal.AsyncWriter {
	writer := options.Writer()
	if writer == nil {
		writer = os.Stdout
	}
	asyncWriter, ok := writer.(*internal.AsyncWriter)
	if !ok {
		asyncWriter = internal.AcquireSharedAsyncWriter(writer)
		options.SetWriter(asyncWriter)
	}
	t._asyncWriter = asyncWriter
	t.Logger = core.New[logging.Logger](options)
	return asyncWriter
}

// Flush waits for all records enqueued by this logger before the call to be
// handed to the destination writer. With a shared writer, completion is reported
// at batch boundaries, so concurrently enqueued records in the same batch may
// also finish first. A non-positive timeout uses the five-second default. It
// does not call Flush on the destination, does not close the writer, and returns
// a timeout error if the deadline expires.
func (t *Logger[T]) Flush(timeout time.Duration) error {
	if t == nil || t._asyncWriter == nil {
		return nil
	}
	return t._asyncWriter.Flush(timeout)
}

// Close stops accepting records from this logger and waits for the batch
// containing its queued records to be handed to the destination writer using the
// default five-second timeout. Other loggers sharing the destination continue to
// run. It returns any retained destination write error or close-timeout error and
// does not close the destination writer, even when the writer implements
// io.Closer.
func (t *Logger[T]) Close() error {
	if t == nil || t._asyncWriter == nil {
		return nil
	}
	return t._asyncWriter.Close()
}

// Dispose stops accepting records from this logger and waits for its queued
// records using the default timeout. It is idempotent, does not close the
// destination writer, and discards drain errors; use Close or CloseWithTimeout
// when errors must be observed.
func (t *Logger[T]) Dispose() {
	_ = t.Close()
}

// CloseWithTimeout stops accepting records from this logger and waits up to
// timeout for the batch containing its queued records to be handed to the
// destination writer. Other loggers sharing the destination continue to run. A
// non-positive timeout uses the five-second default. It returns the retained
// destination write error, if any, or a timeout error, and does not close the
// destination writer.
func (t *Logger[T]) CloseWithTimeout(timeout time.Duration) error {
	if t == nil || t._asyncWriter == nil {
		return nil
	}
	return t._asyncWriter.CloseWithTimeout(timeout)
}

// LastError returns the retained asynchronous destination or enqueue error.
// Successful writes do not clear a previously recorded error; when both
// categories are present they are joined so neither is hidden.
func (t *Logger[T]) LastError() error {
	if t == nil {
		return nil
	}
	if t._asyncWriter != nil {
		return t._asyncWriter.LastError()
	}
	return t.Logger.LastError()
}

// Log writes a formatted record at the specified level with the full name of T
// as its prefix. Level filtering happens before formatting, so disabled records
// do not evaluate arguments. Unknown levels panic.
func (t *Logger[T]) Log(level logging.LogLevel, format string, args ...any) {
	if !t.Logger.IsEnabled(level) {
		return
	}
	t.Logger.LogPrefixedf(level, t.typePrefix(), format, args...)
}

// Information logs a formatted record at INFORMATION level.
func (t *Logger[T]) Information(format string, args ...any) {
	t.Log(INFORMATION, format, args...)
}

// Warning logs a formatted record at WARNING level.
func (t *Logger[T]) Warning(format string, args ...any) {
	t.Log(WARNING, format, args...)
}

// Debug logs a formatted record at DEBUG level.
func (t *Logger[T]) Debug(format string, args ...any) {
	t.Log(DEBUG, format, args...)
}

// Error logs a formatted record at ERROR level.
func (t *Logger[T]) Error(format string, args ...any) {
	t.Log(ERROR, format, args...)
}

// typeInfo 惰性解析并缓存 T 的类型描述符。
func (t *Logger[T]) typeInfo() core.Type {
	t._typeOnce.Do(func() {
		t._type = core.TypeOf[T]()
	})
	return t._type
}

// typePrefix 惰性生成并缓存 T 的完整类型名前缀。
func (t *Logger[T]) typePrefix() string {
	t._prefixOnce.Do(func() {
		if typ := t.typeInfo(); typ != nil {
			t._prefix = typ.FullName()
		}
	})
	return t._prefix
}
