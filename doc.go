// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

// Package logging Create by 18lii
//
// # Common GenericLogger
//
// The GenericLogger[T] is a generic extension of core Logger, enable logs to have
// the ability to locate output locations, for example:
//
//		logger := &GenericLogger[SomeObject]{}
//		logger.Ctor()
//		logger.Log(Information, "%s", "success")
//		// output: "20xx-xx-xx [INFO] github.com/go-netcore/logging/SomeObject - success"
//
// # Core Object
//
// ILogger[T],
// GenericLogger,
package logging
// Create by 18lii