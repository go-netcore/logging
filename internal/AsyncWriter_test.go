// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-netcore/core"
)

type asyncTestBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (t *asyncTestBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.Write(p)
}

func (t *asyncTestBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.String()
}

type asyncBlockingWriter struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	buffer  asyncTestBuffer
}

func newAsyncBlockingWriter() *asyncBlockingWriter {
	return &asyncBlockingWriter{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (t *asyncBlockingWriter) Write(p []byte) (int, error) {
	t.once.Do(func() { close(t.started) })
	<-t.release
	return t.buffer.Write(p)
}

func (t *asyncBlockingWriter) String() string {
	return t.buffer.String()
}

type asyncErrorWriter struct {
	err error
}

func (t asyncErrorWriter) Write([]byte) (int, error) {
	return 0, t.err
}

func newAsyncWriterForTest(t *testing.T, writer any, configure func(*AsyncWriterOptions)) *AsyncWriter {
	t.Helper()
	options := core.New[*AsyncWriterOptions]()
	if configure != nil {
		configure(options)
	}
	asyncWriter := core.New[*AsyncWriter](writer, *options)
	t.Cleanup(func() {
		if err := asyncWriter.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close async writer: %v", err)
		}
	})
	return asyncWriter
}

func TestAsyncWriterConstructors(t *testing.T) {
	t.Run("writer constructor", func(t *testing.T) {
		var output asyncTestBuffer
		writer := core.New[*AsyncWriter](&output)
		if _, err := writer.Write([]byte("hello")); err != nil {
			t.Fatalf("write: %v", err)
		}
		if err := writer.Flush(time.Second); err != nil {
			t.Fatalf("flush: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		if got := output.String(); got != "hello" {
			t.Fatalf("output = %q, want %q", got, "hello")
		}
	})

	t.Run("options constructor", func(t *testing.T) {
		options := core.New[*AsyncWriterOptions]()
		if options._capacity != defaultAsyncWriterCapacity {
			t.Fatalf("capacity = %d, want %d", options._capacity, defaultAsyncWriterCapacity)
		}
		if options._maxBytes != defaultAsyncWriterMaxBytes {
			t.Fatalf("max bytes = %d, want %d", options._maxBytes, defaultAsyncWriterMaxBytes)
		}
		if options._overflow != AsyncOverflowDropNewest {
			t.Fatalf("overflow = %d, want DropNewest", options._overflow)
		}
	})

	t.Run("uninitialized writer", func(t *testing.T) {
		var writer AsyncWriter
		if _, err := writer.Write([]byte("lost")); !errors.Is(err, ErrAsyncWriterNotInitialized) {
			t.Fatalf("write error = %v, want ErrAsyncWriterNotInitialized", err)
		}
	})
}

func TestAsyncWriterPreservesOrderAndCopiesInput(t *testing.T) {
	var output asyncTestBuffer
	writer := core.New[*AsyncWriter](&output)
	t.Cleanup(func() {
		if err := writer.Close(); err != nil {
			t.Errorf("close async writer: %v", err)
		}
	})

	for _, message := range []string{"first", "second"} {
		if _, err := writer.Write([]byte(message)); err != nil {
			t.Fatalf("write %q: %v", message, err)
		}
	}

	message := []byte("third")
	if _, err := writer.Write(message); err != nil {
		t.Fatalf("write third: %v", err)
	}
	message[0] = 'X'

	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if got := output.String(); got != "firstsecondthird" {
		t.Fatalf("output = %q, want %q", got, "firstsecondthird")
	}
}

func TestAsyncWriterWriteDoesNotWaitForDestination(t *testing.T) {
	destination := newAsyncBlockingWriter()
	writer := newAsyncWriterForTest(t, destination, func(options *AsyncWriterOptions) {
		options.SetCapacity(4)
	})

	if _, err := writer.Write([]byte("first")); err != nil {
		t.Fatalf("write first: %v", err)
	}
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("destination write did not start")
	}

	start := time.Now()
	if _, err := writer.Write([]byte("second")); err != nil {
		t.Fatalf("write second: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("write waited for the blocked destination: %v", elapsed)
	}
	close(destination.release)
}

func TestAsyncWriterDropNewest(t *testing.T) {
	destination := newAsyncBlockingWriter()
	writer := newAsyncWriterForTest(t, destination, func(options *AsyncWriterOptions) {
		options.SetCapacity(1)
		options.SetOverflow(AsyncOverflowDropNewest)
	})

	if _, err := writer.Write([]byte("first")); err != nil {
		t.Fatalf("write first: %v", err)
	}
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("destination write did not start")
	}
	if _, err := writer.Write([]byte("second")); err != nil {
		t.Fatalf("write second: %v", err)
	}
	if _, err := writer.Write([]byte("third")); !errors.Is(err, ErrAsyncWriterQueueFull) {
		t.Fatalf("write third error = %v, want ErrAsyncWriterQueueFull", err)
	}
	if dropped := writer.Dropped(); dropped != 1 {
		t.Fatalf("dropped = %d, want 1", dropped)
	}

	close(destination.release)
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if got := destination.String(); got != "firstsecond" {
		t.Fatalf("output = %q, want %q", got, "firstsecond")
	}
}

func TestAsyncWriterDropOldest(t *testing.T) {
	destination := newAsyncBlockingWriter()
	writer := newAsyncWriterForTest(t, destination, func(options *AsyncWriterOptions) {
		options.SetCapacity(1)
		options.SetOverflow(AsyncOverflowDropOldest)
	})

	if _, err := writer.Write([]byte("first")); err != nil {
		t.Fatalf("write first: %v", err)
	}
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("destination write did not start")
	}
	if _, err := writer.Write([]byte("second")); err != nil {
		t.Fatalf("write second: %v", err)
	}
	if _, err := writer.Write([]byte("third")); err != nil {
		t.Fatalf("write third: %v", err)
	}
	if dropped := writer.Dropped(); dropped != 1 {
		t.Fatalf("dropped = %d, want 1", dropped)
	}

	close(destination.release)
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if got := destination.String(); got != "firstthird" {
		t.Fatalf("output = %q, want %q", got, "firstthird")
	}
}

func TestAsyncWriterBlockTimesOutWhenQueueRemainsFull(t *testing.T) {
	destination := newAsyncBlockingWriter()
	writer := newAsyncWriterForTest(t, destination, func(options *AsyncWriterOptions) {
		options.SetCapacity(1)
		options.SetOverflow(AsyncOverflowBlock)
		options.SetBlockTimeout(30 * time.Millisecond)
	})

	if _, err := writer.Write([]byte("first")); err != nil {
		t.Fatalf("write first: %v", err)
	}
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("destination write did not start")
	}
	if _, err := writer.Write([]byte("second")); err != nil {
		t.Fatalf("write second: %v", err)
	}
	if _, err := writer.Write([]byte("third")); !errors.Is(err, ErrAsyncWriterQueueFull) {
		t.Fatalf("write third error = %v, want ErrAsyncWriterQueueFull", err)
	}
	close(destination.release)
}

func TestAsyncWriterFlushAndCloseTimeouts(t *testing.T) {
	destination := newAsyncBlockingWriter()
	writer := newAsyncWriterForTest(t, destination, func(options *AsyncWriterOptions) {
		options.SetFlushTimeout(20 * time.Millisecond)
	})

	if _, err := writer.Write([]byte("pending")); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("destination write did not start")
	}
	if err := writer.Flush(0); !errors.Is(err, ErrAsyncWriterFlushTimeout) {
		t.Fatalf("flush error = %v, want ErrAsyncWriterFlushTimeout", err)
	}
	if err := writer.CloseWithTimeout(20 * time.Millisecond); !errors.Is(err, ErrAsyncWriterCloseTimeout) {
		t.Fatalf("close error = %v, want ErrAsyncWriterCloseTimeout", err)
	}

	close(destination.release)
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush after release: %v", err)
	}
	if err := writer.CloseWithTimeout(time.Second); err != nil {
		t.Fatalf("close after release: %v", err)
	}
}

func TestAsyncWriterCloseIsIdempotentAndRejectsWrites(t *testing.T) {
	var output asyncTestBuffer
	writer := core.New[*AsyncWriter](&output)

	if _, err := writer.Write([]byte("before-close")); err != nil {
		t.Fatalf("write before close: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if _, err := writer.Write([]byte("after-close")); !errors.Is(err, ErrAsyncWriterClosed) {
		t.Fatalf("write after close error = %v, want ErrAsyncWriterClosed", err)
	}
	if got := output.String(); got != "before-close" {
		t.Fatalf("output = %q, want %q", got, "before-close")
	}
}

func TestAsyncWriterReportsDestinationErrors(t *testing.T) {
	writeError := errors.New("write failed")
	writer := core.New[*AsyncWriter](asyncErrorWriter{err: writeError})

	if _, err := writer.Write([]byte("message")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if err := writer.LastError(); !errors.Is(err, writeError) {
		t.Fatalf("last error = %v, want %v", err, writeError)
	}
	if err := writer.Close(); !errors.Is(err, writeError) {
		t.Fatalf("close error = %v, want %v", err, writeError)
	}
}

func TestAsyncWriterConcurrentWrites(t *testing.T) {
	const workers = 8
	const messagesPerWorker = 100

	var output asyncTestBuffer
	writer := newAsyncWriterForTest(t, &output, func(options *AsyncWriterOptions) {
		options.SetCapacity(workers * messagesPerWorker)
	})

	var wait sync.WaitGroup
	wait.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func(worker int) {
			defer wait.Done()
			for message := 0; message < messagesPerWorker; message++ {
				if _, err := writer.Write([]byte(fmt.Sprintf("%d:%d\n", worker, message))); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}(worker)
	}
	wait.Wait()

	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if count := strings.Count(output.String(), "\n"); count != workers*messagesPerWorker {
		t.Fatalf("message count = %d, want %d", count, workers*messagesPerWorker)
	}
}
