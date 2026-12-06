// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package logging

import "github.com/go-netcore/core/logging"

const (
	INFORMATION logging.LogLevel = logging.INFORMATION
	DEBUG       logging.LogLevel = logging.DEBUG
	WARNING     logging.LogLevel = logging.WARNING
	ERROR       logging.LogLevel = logging.ERROR
)

type ILogger[T any] interface {
	logging.ILogger
}

