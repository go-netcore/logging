// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-netcore/core"
)

type unsafeSharedWriter struct {
	active     atomic.Int32
	overlapped atomic.Bool
	delay      time.Duration
	buffer     bytes.Buffer
}

func (t *unsafeSharedWriter) Write(p []byte) (int, error) {
	if t.active.Add(1) != 1 {
		t.overlapped.Store(true)
	}
	defer t.active.Add(-1)
	if t.delay > 0 {
		time.Sleep(t.delay)
	}
	return t.buffer.Write(p)
}

func (t *unsafeSharedWriter) String() string {
	return t.buffer.String()
}

type uncomparableWriter struct {
	destination *unsafeSharedWriter
	tag         []byte
}

func (t uncomparableWriter) Write(p []byte) (int, error) {
	return t.destination.Write(p)
}

type panicOnceWriter struct {
	calls  atomic.Int32
	buffer bytes.Buffer
}

func (t *panicOnceWriter) Write(p []byte) (int, error) {
	if t.calls.Add(1) == 1 {
		panic("callback failure")
	}
	return t.buffer.Write(p)
}

func (t *panicOnceWriter) String() string {
	return t.buffer.String()
}

func writerSinkRefs(registry *writerSinkRegistry, writer io.Writer) int {
	registry._mu.Lock()
	defer registry._mu.Unlock()
	if sink := registry._sinks[writer]; sink != nil {
		return sink._refs
	}
	return 0
}

func TestAsyncWritersSerializeSharedWriter(t *testing.T) {
	destination := &unsafeSharedWriter{delay: 200 * time.Microsecond}
	first := core.New[*AsyncWriter](destination)
	second := core.New[*AsyncWriter](destination)
	t.Cleanup(func() {
		if err := first.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close first async writer: %v", err)
		}
		if err := second.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close second async writer: %v", err)
		}
	})

	for index := 0; index < 20; index++ {
		if _, err := first.Write([]byte(fmt.Sprintf("first-%02d\n", index))); err != nil {
			t.Fatalf("write first: %v", err)
		}
		if _, err := second.Write([]byte(fmt.Sprintf("second-%02d\n", index))); err != nil {
			t.Fatalf("write second: %v", err)
		}
	}
	if err := first.Flush(2 * time.Second); err != nil {
		t.Fatalf("flush first: %v", err)
	}
	if err := second.Flush(2 * time.Second); err != nil {
		t.Fatalf("flush second: %v", err)
	}

	if destination.overlapped.Load() {
		t.Fatal("writes to the shared destination overlapped")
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

func TestWriterSinkSharesAndRebuildsByWriterIdentity(t *testing.T) {
	destination := &bytes.Buffer{}
	first := _writerSinks.acquire(destination)
	second := _writerSinks.acquire(destination)
	if first != second {
		t.Fatal("same writer acquired different sinks")
	}
	if refs := writerSinkRefs(_writerSinks, destination); refs != 2 {
		t.Fatalf("refs = %d, want 2", refs)
	}

	_writerSinks.release(destination, first)
	if refs := writerSinkRefs(_writerSinks, destination); refs != 1 {
		t.Fatalf("refs after first release = %d, want 1", refs)
	}
	third := _writerSinks.acquire(destination)
	if third != first {
		t.Fatal("sink was replaced before its last reference was released")
	}
	_writerSinks.release(destination, second)
	_writerSinks.release(destination, third)
	if refs := writerSinkRefs(_writerSinks, destination); refs != 0 {
		t.Fatalf("refs after all releases = %d, want 0", refs)
	}

	rebuilt := _writerSinks.acquire(destination)
	if rebuilt == first {
		t.Fatal("released sink was not rebuilt")
	}
	otherWriter := &bytes.Buffer{}
	other := _writerSinks.acquire(otherWriter)
	if other == rebuilt {
		t.Fatal("different writers shared a sink")
	}
	_writerSinks.release(destination, rebuilt)
	_writerSinks.release(otherWriter, other)
}

func TestAsyncWriterRetainsSinkUntilWorkerExit(t *testing.T) {
	destination := newAsyncBlockingWriter()
	writer := core.New[*AsyncWriter](destination)
	t.Cleanup(func() {
		select {
		case <-destination.release:
		default:
			close(destination.release)
		}
		if err := writer.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close async writer: %v", err)
		}
	})

	if _, err := writer.Write([]byte("pending")); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("destination write did not start")
	}

	if err := writer.CloseWithTimeout(20 * time.Millisecond); !errors.Is(err, ErrAsyncWriterCloseTimeout) {
		t.Fatalf("close error = %v, want ErrAsyncWriterCloseTimeout", err)
	}
	if refs := writerSinkRefs(_writerSinks, destination); refs != 1 {
		t.Fatalf("refs after close timeout = %d, want 1", refs)
	}
	shared := _writerSinks.acquire(destination)
	if shared != writer._sink {
		t.Fatal("sink changed while the worker was still exiting")
	}
	_writerSinks.release(destination, shared)

	close(destination.release)
	if err := writer.CloseWithTimeout(time.Second); err != nil {
		t.Fatalf("close after release: %v", err)
	}
	if refs := writerSinkRefs(_writerSinks, destination); refs != 0 {
		t.Fatalf("refs after worker exit = %d, want 0", refs)
	}
}

func TestWriterSinkUnlocksAfterWriterPanic(t *testing.T) {
	destination := &panicOnceWriter{}
	first := core.New[*AsyncWriter](destination)
	second := core.New[*AsyncWriter](destination)
	t.Cleanup(func() {
		if err := first.CloseWithTimeout(time.Second); err != nil && !strings.Contains(err.Error(), "async writer panic") {
			t.Errorf("close first async writer: %v", err)
		}
		if err := second.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close second async writer: %v", err)
		}
	})

	if _, err := first.Write([]byte("panic")); err != nil {
		t.Fatalf("write panic record: %v", err)
	}
	if err := first.Flush(time.Second); err != nil {
		t.Fatalf("flush panic record: %v", err)
	}
	if err := first.LastError(); err == nil || !strings.Contains(err.Error(), "async writer panic") {
		t.Fatalf("last error = %v, want recovered writer panic", err)
	}

	if _, err := second.Write([]byte("after")); err != nil {
		t.Fatalf("write after panic: %v", err)
	}
	if err := second.Flush(time.Second); err != nil {
		t.Fatalf("flush after panic: %v", err)
	}
	if output := destination.String(); output != "after" {
		t.Fatalf("output = %q, want %q", output, "after")
	}
}

func TestWriterSinkFallsBackForUncomparableWriters(t *testing.T) {
	destination := &unsafeSharedWriter{delay: 200 * time.Microsecond}
	first := core.New[*AsyncWriter](uncomparableWriter{destination: destination, tag: []byte("first")})
	second := core.New[*AsyncWriter](uncomparableWriter{destination: destination, tag: []byte("second")})
	t.Cleanup(func() {
		if err := first.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close first async writer: %v", err)
		}
		if err := second.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close second async writer: %v", err)
		}
	})
	if first._sink != &_writerSinks._fallback || second._sink != &_writerSinks._fallback {
		t.Fatal("uncomparable writers did not use the fallback sink")
	}

	for index := 0; index < 10; index++ {
		if _, err := first.Write([]byte(fmt.Sprintf("first-%02d\n", index))); err != nil {
			t.Fatalf("write first: %v", err)
		}
		if _, err := second.Write([]byte(fmt.Sprintf("second-%02d\n", index))); err != nil {
			t.Fatalf("write second: %v", err)
		}
	}
	if err := first.Flush(2 * time.Second); err != nil {
		t.Fatalf("flush first: %v", err)
	}
	if err := second.Flush(2 * time.Second); err != nil {
		t.Fatalf("flush second: %v", err)
	}
	if destination.overlapped.Load() {
		t.Fatal("writes through uncomparable writers overlapped")
	}
	if count := strings.Count(destination.String(), "\n"); count != 20 {
		t.Fatalf("record count = %d, want 20", count)
	}
}
