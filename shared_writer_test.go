// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package logging

import (
	"bytes"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-netcore/core"
	corelogging "github.com/go-netcore/core/logging"
)

type loggerSharedTestWriter struct {
	active     atomic.Int32
	overlapped atomic.Bool
	delay      time.Duration
	buffer     bytes.Buffer
}

func (t *loggerSharedTestWriter) Write(p []byte) (int, error) {
	if t.active.Add(1) != 1 {
		t.overlapped.Store(true)
	}
	defer t.active.Add(-1)
	if t.delay > 0 {
		time.Sleep(t.delay)
	}
	return t.buffer.Write(p)
}

func (t *loggerSharedTestWriter) String() string {
	return t.buffer.String()
}

func TestLoggersSerializeSharedWriter(t *testing.T) {
	destination := &loggerSharedTestWriter{delay: 200 * time.Microsecond}
	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetLevel(corelogging.DEBUG)
	options.SetWriter(destination)

	first := core.New[*Logger[genericLoggerOwner]]()
	first.CtorOptions(options)
	second := core.New[*Logger[genericLoggerOwner]]()
	second.CtorOptions(options)
	t.Cleanup(func() {
		if err := first.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close first generic logger: %v", err)
		}
		if err := second.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close second generic logger: %v", err)
		}
	})

	for index := 0; index < 20; index++ {
		first.Information("first-%02d", index)
		second.Information("second-%02d", index)
	}
	flushTestLogger(t, first)
	flushTestLogger(t, second)

	if destination.overlapped.Load() {
		t.Fatal("loggers sharing one writer wrote concurrently")
	}
	output := destination.String()
	if count := strings.Count(output, "\n"); count != 40 {
		t.Fatalf("record count = %d, want 40", count)
	}
	for index := 0; index < 20; index++ {
		for _, message := range []string{fmt.Sprintf("first-%02d", index), fmt.Sprintf("second-%02d", index)} {
			if !strings.Contains(output, message) {
				t.Fatalf("missing record %q in output", message)
			}
		}
	}
}

func TestLoggerCloseDoesNotCloseSharedSink(t *testing.T) {
	destination := &loggerSharedTestWriter{}
	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetLevel(corelogging.DEBUG)
	options.SetWriter(destination)

	first := core.New[*Logger[genericLoggerOwner]]()
	first.CtorOptions(options)
	second := core.New[*Logger[genericLoggerOwner]]()
	second.CtorOptions(options)
	t.Cleanup(func() {
		if err := first.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close first logger: %v", err)
		}
		if err := second.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close second logger: %v", err)
		}
	})

	first.Information("first")
	if err := first.CloseWithTimeout(time.Second); err != nil {
		t.Fatalf("close first logger: %v", err)
	}
	second.Information("second")
	if err := second.Flush(time.Second); err != nil {
		t.Fatalf("flush second logger: %v", err)
	}

	output := destination.String()
	if !strings.Contains(output, "first") || !strings.Contains(output, "second") {
		t.Fatalf("shared sink output after peer close = %q", output)
	}
	if count := strings.Count(output, "\n"); count != 2 {
		t.Fatalf("record count = %d, want 2", count)
	}
}
