// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package logging

import (
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/logging"
)

type GenericLogger[T any] struct {
	logging.Logger
}

func (t *GenericLogger[T]) Ctor() {
	t.Logger.Ctor()
}

func (t *GenericLogger[T]) CtorOptions(options logging.Options) {
	t.Logger.CtorOptions(options)
}

func (t *GenericLogger[T]) Log(level logging.LogLevel, format string, args ...any) {
	t.Logger.LogCore(core.TypeOf[T](), level, format, args...)
}

func (t *GenericLogger[T]) Information(format string, args ...any) {
	t.LogCore(core.TypeOf[T](), INFORMATION, format, args...)
}

func (t *GenericLogger[T]) Warning(format string, args ...any) {
	t.LogCore(core.TypeOf[T](), WARNING, format, args...)
}
func (t *GenericLogger[T]) Debug(format string, args ...any) {
	t.LogCore(core.TypeOf[T](), DEBUG, format, args...)
}
func (t *GenericLogger[T]) Error(format string, args ...any) {
	t.LogCore(core.TypeOf[T](), ERROR, format, args...)
}

