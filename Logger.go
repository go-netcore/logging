// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package logging

import (
	"errors"
	"os"
	"sync"
	"time"

	"github.com/go-netcore/core"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/logging/internal"
)

type GenericLogger[T any] struct {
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

var _ ILogger[any] = (*GenericLogger[any])(nil)
var _ IAsyncLogger[any] = (*GenericLogger[any])(nil)

func (t *GenericLogger[T]) Ctor() {
	t._defaultOnce.Do(func() {
		t._configMu.Lock()
		defer t._configMu.Unlock()
		if t._asyncWriter != nil {
			return
		}
		t.configure(core.New[logging.Options]())
	})
}

func (t *GenericLogger[T]) CtorOptions(options logging.Options) {
	t._optionsOnce.Do(func() {
		t._configMu.Lock()
		defer t._configMu.Unlock()
		// Ctor may have already frozen the embedded logger with defaults, notably
		// when ginject invokes the parameterless constructor before this one. Replace
		// that default async writer with one bound to the explicit options.
		previous := t._asyncWriter
		asyncWriter := t.configure(options)
		if previous != nil && previous != asyncWriter {
			_ = previous.Close()
		}
	})
}

func (t *GenericLogger[T]) configure(options logging.Options) *internal.AsyncWriter {
	writer := options.Writer()
	if writer == nil {
		writer = os.Stdout
	}
	asyncWriter, ok := writer.(*internal.AsyncWriter)
	if !ok {
		asyncWriter = core.New[*internal.AsyncWriter](writer)
		options.SetWriter(asyncWriter)
	}
	t._asyncWriter = asyncWriter
	t.Logger = core.New[logging.Logger](options)
	return asyncWriter
}

// Flush waits for all records enqueued before the call to reach the destination
// writer. A non-positive timeout uses the async writer's default timeout.
func (t *GenericLogger[T]) Flush(timeout time.Duration) error {
	if t == nil || t._asyncWriter == nil {
		return nil
	}
	return t._asyncWriter.Flush(timeout)
}

// Close stops accepting records and drains the asynchronous queue.
func (t *GenericLogger[T]) Close() error {
	if t == nil || t._asyncWriter == nil {
		return nil
	}
	return t._asyncWriter.Close()
}

// CloseWithTimeout stops accepting records and waits up to timeout for the
// asynchronous queue to drain.
func (t *GenericLogger[T]) CloseWithTimeout(timeout time.Duration) error {
	if t == nil || t._asyncWriter == nil {
		return nil
	}
	return t._asyncWriter.CloseWithTimeout(timeout)
}

// LastError returns the asynchronous destination or enqueue error. When both
// are present they are joined so a queue drop cannot be hidden by an earlier
// destination error; use errors.Is to inspect either cause.
func (t *GenericLogger[T]) LastError() error {
	if t == nil {
		return nil
	}
	var errs []error
	if t._asyncWriter != nil {
		if err := t._asyncWriter.LastError(); err != nil {
			errs = append(errs, err)
		}
	}
	if err := t.Logger.LastError(); err != nil {
		errs = append(errs, err)
	}
	switch len(errs) {
	case 0:
		return nil
	case 1:
		return errs[0]
	default:
		return errors.Join(errs...)
	}
}

func (t *GenericLogger[T]) Log(level logging.LogLevel, format string, args ...any) {
	if !t.Logger.IsEnabled(level) {
		return
	}
	t.Logger.LogPrefixedf(level, t.typePrefix(), format, args...)
}

func (t *GenericLogger[T]) Information(format string, args ...any) {
	t.Log(INFORMATION, format, args...)
}

func (t *GenericLogger[T]) Warning(format string, args ...any) {
	t.Log(WARNING, format, args...)
}
func (t *GenericLogger[T]) Debug(format string, args ...any) {
	t.Log(DEBUG, format, args...)
}
func (t *GenericLogger[T]) Error(format string, args ...any) {
	t.Log(ERROR, format, args...)
}

func (t *GenericLogger[T]) typeInfo() core.Type {
	t._typeOnce.Do(func() {
		t._type = core.TypeOf[T]()
	})
	return t._type
}

func (t *GenericLogger[T]) typePrefix() string {
	t._prefixOnce.Do(func() {
		if typ := t.typeInfo(); typ != nil {
			t._prefix = typ.FullName()
		}
	})
	return t._prefix
}
