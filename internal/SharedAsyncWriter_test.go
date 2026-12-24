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
	"sync"
	"testing"
	"time"

	"github.com/go-netcore/core"
)

type sharedBatchTestWriter struct {
	started     chan struct{}
	release     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
	mu          sync.Mutex
	buffer      bytes.Buffer
	writeSizes  []int
}

func newSharedBatchTestWriter() *sharedBatchTestWriter {
	return &sharedBatchTestWriter{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (t *sharedBatchTestWriter) Write(p []byte) (int, error) {
	t.startOnce.Do(func() {
		close(t.started)
		<-t.release
	})
	t.mu.Lock()
	defer t.mu.Unlock()
	t.writeSizes = append(t.writeSizes, len(p))
	return t.buffer.Write(p)
}

func (t *sharedBatchTestWriter) Release() {
	t.releaseOnce.Do(func() {
		close(t.release)
	})
}

func (t *sharedBatchTestWriter) Sizes() []int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]int(nil), t.writeSizes...)
}

func (t *sharedBatchTestWriter) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buffer.String()
}

func waitForSharedSinkGone(t *testing.T, writer io.Writer, sink *sharedAsyncWriterSink) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_sharedAsyncWriterSinks._mu.Lock()
		current := _sharedAsyncWriterSinks._sinks[writer]
		_sharedAsyncWriterSinks._mu.Unlock()
		if current != sink {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("shared async writer sink did not exit")
}

func TestSharedAsyncWriterBatchesRecords(t *testing.T) {
	destination := newSharedBatchTestWriter()
	first := AcquireSharedAsyncWriter(destination)
	second := AcquireSharedAsyncWriter(destination)
	t.Cleanup(func() {
		destination.Release()
		if err := first.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close first shared writer: %v", err)
		}
		if err := second.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close second shared writer: %v", err)
		}
	})

	if first._shared == nil || first._shared != second._shared {
		t.Fatal("loggers writing to the same writer did not share a queue")
	}
	if _, err := first.Write([]byte("first\n")); err != nil {
		t.Fatalf("write first: %v", err)
	}
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("shared worker did not start writing")
	}

	const records = 200
	for index := 0; index < records; index++ {
		payload := []byte(fmt.Sprintf("record-%03d\n", index))
		target := first
		if index&1 == 1 {
			target = second
		}
		if _, err := target.Write(payload); err != nil {
			t.Fatalf("write record %d: %v", index, err)
		}
	}
	destination.Release()
	if err := first.Flush(time.Second); err != nil {
		t.Fatalf("flush first: %v", err)
	}
	if err := second.Flush(time.Second); err != nil {
		t.Fatalf("flush second: %v", err)
	}

	sizes := destination.Sizes()
	if len(sizes) < 2 || len(sizes) > 6 {
		t.Fatalf("write calls = %d (%v), want batched writes", len(sizes), sizes)
	}
	if sizes[0] != len("first\n") {
		t.Fatalf("first write size = %d, want %d", sizes[0], len("first\n"))
	}
	output := destination.String()
	if count := strings.Count(output, "\n"); count != records+1 {
		t.Fatalf("record count = %d, want %d", count, records+1)
	}
	if !strings.Contains(output, "record-199\n") {
		t.Fatal("last record is missing from shared sink output")
	}
}

func TestSharedAsyncWriterCloseIsPerHandle(t *testing.T) {
	destination := &asyncTestBuffer{}
	first := AcquireSharedAsyncWriter(destination)
	second := AcquireSharedAsyncWriter(destination)
	t.Cleanup(func() {
		if err := first.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close first shared writer: %v", err)
		}
		if err := second.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close second shared writer: %v", err)
		}
	})

	if _, err := first.Write([]byte("first\n")); err != nil {
		t.Fatalf("write first: %v", err)
	}
	if err := first.CloseWithTimeout(time.Second); err != nil {
		t.Fatalf("close first: %v", err)
	}
	if _, err := first.Write([]byte("rejected\n")); !errors.Is(err, ErrAsyncWriterClosed) {
		t.Fatalf("write after close error = %v, want ErrAsyncWriterClosed", err)
	}
	if _, err := second.Write([]byte("second\n")); err != nil {
		t.Fatalf("write second after peer close: %v", err)
	}
	if err := second.Flush(time.Second); err != nil {
		t.Fatalf("flush second: %v", err)
	}

	output := destination.String()
	if !strings.Contains(output, "first\n") || !strings.Contains(output, "second\n") {
		t.Fatalf("shared output = %q", output)
	}
	if strings.Contains(output, "rejected\n") {
		t.Fatalf("closed handle emitted a record: %q", output)
	}
}

func TestSharedAsyncWriterFlushAndCloseTimeout(t *testing.T) {
	destination := newAsyncBlockingWriter()
	writer := AcquireSharedAsyncWriter(destination)
	released := false
	t.Cleanup(func() {
		if !released {
			close(destination.release)
		}
		if err := writer.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close shared writer: %v", err)
		}
	})

	if _, err := writer.Write([]byte("blocked")); err != nil {
		t.Fatalf("write blocked: %v", err)
	}
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("shared worker did not reach the destination writer")
	}
	if err := writer.Flush(20 * time.Millisecond); !errors.Is(err, ErrAsyncWriterFlushTimeout) {
		t.Fatalf("flush error = %v, want ErrAsyncWriterFlushTimeout", err)
	}
	if err := writer.CloseWithTimeout(20 * time.Millisecond); !errors.Is(err, ErrAsyncWriterCloseTimeout) {
		t.Fatalf("close error = %v, want ErrAsyncWriterCloseTimeout", err)
	}

	close(destination.release)
	released = true
	if err := writer.CloseWithTimeout(time.Second); err != nil {
		t.Fatalf("close after release: %v", err)
	}
}

func TestSharedAsyncWriterRecoversDestinationPanic(t *testing.T) {
	destination := &panicOnceWriter{}
	first := AcquireSharedAsyncWriter(destination)
	second := AcquireSharedAsyncWriter(destination)
	t.Cleanup(func() {
		if err := first.CloseWithTimeout(time.Second); err != nil && !strings.Contains(err.Error(), "panic") {
			t.Errorf("close first shared writer: %v", err)
		}
		if err := second.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close second shared writer: %v", err)
		}
	})

	if _, err := first.Write([]byte("panic")); err != nil {
		t.Fatalf("write panic record: %v", err)
	}
	if err := first.Flush(time.Second); err != nil {
		t.Fatalf("flush panic record: %v", err)
	}
	if err := first.LastError(); err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("first LastError = %v, want recovered panic error", err)
	}
	if _, err := second.Write([]byte("after-panic")); err != nil {
		t.Fatalf("write after panic: %v", err)
	}
	if err := second.Flush(time.Second); err != nil {
		t.Fatalf("flush after panic: %v", err)
	}
	if err := second.LastError(); err != nil {
		t.Fatalf("second LastError = %v, want nil", err)
	}
	if output := destination.String(); output != "after-panic" {
		t.Fatalf("output after panic = %q, want %q", output, "after-panic")
	}
}

func TestSharedAsyncWriterRegistryRebuildsAfterWorkerExit(t *testing.T) {
	destination := &asyncTestBuffer{}
	first := AcquireSharedAsyncWriter(destination)
	if first._shared == nil {
		t.Fatal("comparable writer did not use a shared sink")
	}
	if _, err := first.Write([]byte("before\n")); err != nil {
		t.Fatalf("write before: %v", err)
	}
	if err := first.CloseWithTimeout(time.Second); err != nil {
		t.Fatalf("close first: %v", err)
	}
	waitForSharedSinkGone(t, destination, first._shared)

	second := AcquireSharedAsyncWriter(destination)
	t.Cleanup(func() {
		sink := second._shared
		if err := second.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close second shared writer: %v", err)
		}
		if sink != nil {
			waitForSharedSinkGone(t, destination, sink)
		}
	})
	if second._shared == nil || second._shared == first._shared {
		t.Fatal("released writer did not create a new shared sink")
	}
	if _, err := second.Write([]byte("after\n")); err != nil {
		t.Fatalf("write after rebuild: %v", err)
	}
	if err := second.Flush(time.Second); err != nil {
		t.Fatalf("flush after rebuild: %v", err)
	}
	if output := destination.String(); output != "before\nafter\n" {
		t.Fatalf("rebuilt output = %q", output)
	}
}

func TestSharedAsyncWriterNonComparableFallsBack(t *testing.T) {
	destination := &unsafeSharedWriter{}
	value := uncomparableWriter{destination: destination, tag: []byte("tag")}
	writer := AcquireSharedAsyncWriter(value)
	t.Cleanup(func() {
		if err := writer.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close fallback writer: %v", err)
		}
	})

	if writer._shared != nil || writer._items == nil {
		t.Fatal("non-comparable writer did not use the standalone AsyncWriter path")
	}
	if _, err := writer.Write([]byte("fallback")); err != nil {
		t.Fatalf("write fallback: %v", err)
	}
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush fallback: %v", err)
	}
	if output := destination.String(); output != "fallback" {
		t.Fatalf("fallback output = %q", output)
	}
}

func TestSharedAndDirectAsyncWritersSerialize(t *testing.T) {
	destination := &unsafeSharedWriter{delay: 200 * time.Microsecond}
	shared := AcquireSharedAsyncWriter(destination)
	direct := core.New[*AsyncWriter](destination)
	t.Cleanup(func() {
		if err := shared.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close shared writer: %v", err)
		}
		if err := direct.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close direct writer: %v", err)
		}
	})

	for index := 0; index < 20; index++ {
		if _, err := shared.Write([]byte(fmt.Sprintf("shared-%02d\n", index))); err != nil {
			t.Fatalf("write shared: %v", err)
		}
		if _, err := direct.Write([]byte(fmt.Sprintf("direct-%02d\n", index))); err != nil {
			t.Fatalf("write direct: %v", err)
		}
	}
	if err := shared.Flush(time.Second); err != nil {
		t.Fatalf("flush shared: %v", err)
	}
	if err := direct.Flush(time.Second); err != nil {
		t.Fatalf("flush direct: %v", err)
	}
	if destination.overlapped.Load() {
		t.Fatal("shared and direct async writers wrote concurrently")
	}
	if count := strings.Count(destination.String(), "\n"); count != 40 {
		t.Fatalf("record count = %d, want 40", count)
	}
}

func TestSharedAsyncWriterConcurrentHandles(t *testing.T) {
	destination := &asyncTestBuffer{}
	const (
		handles  = 8
		messages = 50
	)

	var wait sync.WaitGroup
	wait.Add(handles)
	for handle := 0; handle < handles; handle++ {
		go func(index int) {
			defer wait.Done()
			writer := AcquireSharedAsyncWriter(destination)
			for message := 0; message < messages; message++ {
				if _, err := writer.Write([]byte(fmt.Sprintf("h%d-%d\n", index, message))); err != nil {
					t.Errorf("write h%d-%d: %v", index, message, err)
					return
				}
			}
			if err := writer.Flush(time.Second); err != nil {
				t.Errorf("flush h%d: %v", index, err)
			}
			if err := writer.CloseWithTimeout(time.Second); err != nil {
				t.Errorf("close h%d: %v", index, err)
			}
		}(handle)
	}
	wait.Wait()

	if count := strings.Count(destination.String(), "\n"); count != handles*messages {
		t.Fatalf("record count = %d, want %d", count, handles*messages)
	}
}
