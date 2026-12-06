// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package logging

import (
	"sync"

	"github.com/go-netcore/core"
	"github.com/go-netcore/core/logging"
)

type GenericLogger[T any] struct {
	logging.Logger
	_typeOnce    sync.Once
	_type        core.Type
	_optionsOnce sync.Once
}

var _ ILogger[any] = (*GenericLogger[any])(nil)

func (t *GenericLogger[T]) Ctor() {
	t.Logger.Ctor()
}

func (t *GenericLogger[T]) CtorOptions(options logging.Options) {
	t._optionsOnce.Do(func() {
		// Ctor may have already frozen the embedded logger with defaults, notably
		// when ginject invokes the parameterless constructor before this one.
		t.Logger = core.New[logging.Logger](options)
	})
}

func (t *GenericLogger[T]) Log(level logging.LogLevel, format string, args ...any) {
	if !t.Logger.IsEnabled(level) {
		return
	}
	t.Logger.LogCore(t.typeInfo(), level, format, args...)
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
