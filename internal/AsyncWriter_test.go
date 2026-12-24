// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-netcore/core"
	"github.com/go-netcore/core/threading"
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
		if options._blockTimeout != defaultAsyncWriterBlockTimeout {
			t.Fatalf("block timeout = %v, want %v", options._blockTimeout, defaultAsyncWriterBlockTimeout)
		}
		if options._flushTimeout != defaultAsyncWriterFlushTimeout {
			t.Fatalf("flush timeout = %v, want %v", options._flushTimeout, defaultAsyncWriterFlushTimeout)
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
	if err := writer.LastError(); !errors.Is(err, ErrAsyncWriterQueueFull) {
		t.Fatalf("last error after rejected write = %v, want ErrAsyncWriterQueueFull", err)
	}

	close(destination.release)
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if got := destination.String(); got != "firstsecond" {
		t.Fatalf("output = %q, want %q", got, "firstsecond")
	}

	if _, err := writer.Write([]byte("fourth")); err != nil {
		t.Fatalf("write fourth after overflow cleared: %v", err)
	}
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush fourth: %v", err)
	}
	if got := destination.String(); got != "firstsecondfourth" {
		t.Fatalf("output after recovery = %q, want %q", got, "firstsecondfourth")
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
	if err := writer.LastError(); err != nil {
		t.Fatalf("last error after drop-oldest eviction = %v, want nil", err)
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
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if _, err := writer.Write([]byte("fourth")); err != nil {
		t.Fatalf("write fourth after overflow cleared: %v", err)
	}
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush fourth: %v", err)
	}
	if got := destination.String(); got != "firstsecondfourth" {
		t.Fatalf("output after recovery = %q, want %q", got, "firstsecondfourth")
	}
	if err := writer.LastError(); !errors.Is(err, ErrAsyncWriterQueueFull) {
		t.Fatalf("last error after recovered write = %v, want retained ErrAsyncWriterQueueFull", err)
	}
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
	if err := writer.LastError(); !errors.Is(err, ErrAsyncWriterClosed) {
		t.Fatalf("last error after close write = %v, want ErrAsyncWriterClosed", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close after rejected write = %v, want nil", err)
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

type failThenBlockAsyncWriter struct {
	err     error
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (t *failThenBlockAsyncWriter) Write(p []byte) (int, error) {
	switch t.calls.Add(1) {
	case 1:
		return 0, t.err
	case 2:
		close(t.started)
		<-t.release
		return len(p), nil
	default:
		return len(p), nil
	}
}

func TestAsyncWriterClassifiesDestinationAndEnqueueErrors(t *testing.T) {
	writeError := errors.New("destination failed")
	destination := &failThenBlockAsyncWriter{
		err:     writeError,
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	options := core.New[*AsyncWriterOptions]()
	options.SetCapacity(1)
	options.SetOverflow(AsyncOverflowDropNewest)
	writer := core.New[*AsyncWriter](destination, *options)
	var releaseOnce sync.Once
	releaseDestination := func() {
		releaseOnce.Do(func() { close(destination.release) })
	}
	t.Cleanup(func() {
		releaseDestination()
		_ = writer.CloseWithTimeout(time.Second)
	})

	if _, err := writer.Write([]byte("first")); err != nil {
		t.Fatalf("write first: %v", err)
	}
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush first: %v", err)
	}
	if _, err := writer.Write([]byte("second")); err != nil {
		t.Fatalf("write second: %v", err)
	}
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("second destination write did not start")
	}
	if _, err := writer.Write([]byte("queued")); err != nil {
		t.Fatalf("write queued: %v", err)
	}
	if _, err := writer.Write([]byte("overflow")); !errors.Is(err, ErrAsyncWriterQueueFull) {
		t.Fatalf("write overflow error = %v, want ErrAsyncWriterQueueFull", err)
	}

	lastErr := writer.LastError()
	if !errors.Is(lastErr, writeError) {
		t.Fatalf("LastError = %v, want destination error %v", lastErr, writeError)
	}
	if !errors.Is(lastErr, ErrAsyncWriterQueueFull) {
		t.Fatalf("LastError = %v, want enqueue error %v", lastErr, ErrAsyncWriterQueueFull)
	}

	releaseDestination()
	if err := writer.Close(); !errors.Is(err, writeError) {
		t.Fatalf("Close error = %v, want destination error %v", err, writeError)
	}
	if err := writer.LastError(); !errors.Is(err, ErrAsyncWriterQueueFull) {
		t.Fatalf("LastError after close = %v, want retained enqueue error", err)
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

type chunkedAsyncTestWriter struct {
	buffer bytes.Buffer
	chunk  int
}

func (t *chunkedAsyncTestWriter) Write(p []byte) (int, error) {
	if t.chunk > 0 && len(p) > t.chunk {
		p = p[:t.chunk]
	}
	return t.buffer.Write(p)
}

func TestAsyncWriterCompletesPartialWrites(t *testing.T) {
	destination := &chunkedAsyncTestWriter{chunk: 2}
	writer := core.New[*AsyncWriter](destination)

	if _, err := writer.Write([]byte("partial-write")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if err := writer.LastError(); err != nil {
		t.Fatalf("last error = %v, want nil", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if got := destination.buffer.String(); got != "partial-write" {
		t.Fatalf("output = %q, want %q", got, "partial-write")
	}
}

type zeroProgressAsyncTestWriter struct{}

func (zeroProgressAsyncTestWriter) Write([]byte) (int, error) {
	return 0, nil
}

func TestAsyncWriterReportsShortWrite(t *testing.T) {
	writer := core.New[*AsyncWriter](zeroProgressAsyncTestWriter{})

	if _, err := writer.Write([]byte("short")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if err := writer.LastError(); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("last error = %v, want %v", err, io.ErrShortWrite)
	}
	if err := writer.Close(); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("close error = %v, want %v", err, io.ErrShortWrite)
	}
}

type partialErrorAsyncTestWriter struct {
	err   error
	calls int
}

func (t *partialErrorAsyncTestWriter) Write(p []byte) (int, error) {
	t.calls++
	if t.calls == 1 {
		return 1, t.err
	}
	return len(p), nil
}

func TestAsyncWriterReportsPartialWriteError(t *testing.T) {
	writeError := errors.New("partial write failed")
	writer := core.New[*AsyncWriter](&partialErrorAsyncTestWriter{err: writeError})

	if _, err := writer.Write([]byte("partial")); err != nil {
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

type panicOnceAsyncTestWriter struct {
	calls  atomic.Int32
	buffer asyncTestBuffer
}

func (t *panicOnceAsyncTestWriter) Write(p []byte) (int, error) {
	if t.calls.Add(1) == 1 {
		panic("destination panic")
	}
	return t.buffer.Write(p)
}

func TestAsyncWriterRecoversDestinationPanicAndContinues(t *testing.T) {
	destination := &panicOnceAsyncTestWriter{}
	writer := core.New[*AsyncWriter](destination)

	if _, err := writer.Write([]byte("panic")); err != nil {
		t.Fatalf("write panic record: %v", err)
	}
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush panic record: %v", err)
	}
	if err := writer.LastError(); err == nil || !strings.Contains(err.Error(), "destination panic") {
		t.Fatalf("last error = %v, want recovered destination panic", err)
	}

	if _, err := writer.Write([]byte("after")); err != nil {
		t.Fatalf("write after panic: %v", err)
	}
	if err := writer.Flush(time.Second); err != nil {
		t.Fatalf("flush after panic: %v", err)
	}
	if got := destination.buffer.String(); got != "after" {
		t.Fatalf("output = %q, want %q", got, "after")
	}
	if err := writer.Close(); err == nil || !strings.Contains(err.Error(), "destination panic") {
		t.Fatalf("close error = %v, want retained destination panic", err)
	}
}

func waitForAsyncWriterClosed(t *testing.T, writer *AsyncWriter) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		writer._mu.Lock()
		closed := writer._closed
		writer._mu.Unlock()
		if closed {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("async writer did not enter closed state")
}

func TestAsyncWriterConcurrentWriteFlushAndClose(t *testing.T) {
	destination := newAsyncBlockingWriter()
	options := core.New[*AsyncWriterOptions]()
	options.SetCapacity(1024)
	options.SetFlushTimeout(5 * time.Second)
	writer := core.New[*AsyncWriter](destination, *options)
	var releaseOnce sync.Once
	releaseDestination := func() {
		releaseOnce.Do(func() { close(destination.release) })
	}
	t.Cleanup(func() {
		releaseDestination()
		_ = writer.CloseWithTimeout(time.Second)
	})

	if _, err := writer.Write([]byte("seed\n")); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("destination write did not start")
	}

	const (
		workers           = 8
		messagesPerWorker = 40
	)
	start := make(chan struct{})
	firstAccepted := make(chan struct{})
	var firstAcceptedOnce sync.Once
	var accepted atomic.Int64
	errCh := make(chan error, 32)
	var writerWG sync.WaitGroup
	writerWG.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func(worker int) {
			defer writerWG.Done()
			<-start
			for message := 0; message < messagesPerWorker; message++ {
				_, err := writer.Write([]byte(fmt.Sprintf("worker-%d-%d\n", worker, message)))
				if err == nil {
					accepted.Add(1)
					firstAcceptedOnce.Do(func() { close(firstAccepted) })
				} else if !errors.Is(err, ErrAsyncWriterClosed) {
					select {
					case errCh <- err:
					default:
					}
					return
				}
				time.Sleep(50 * time.Microsecond)
			}
		}(worker)
	}

	flushStarted := make(chan struct{})
	var flushStartedOnce sync.Once
	stopFlush := make(chan struct{})
	var flushWG sync.WaitGroup
	flushWG.Add(4)
	for flusher := 0; flusher < 4; flusher++ {
		go func() {
			defer flushWG.Done()
			flushStartedOnce.Do(func() { close(flushStarted) })
			for {
				select {
				case <-stopFlush:
					return
				default:
				}
				err := writer.Flush(5 * time.Millisecond)
				if err != nil && !errors.Is(err, ErrAsyncWriterClosed) && !errors.Is(err, ErrAsyncWriterFlushTimeout) {
					select {
					case errCh <- err:
					default:
					}
					return
				}
			}
		}()
	}

	close(start)
	select {
	case <-firstAccepted:
	case <-time.After(time.Second):
		t.Fatal("concurrent writes did not start")
	}
	select {
	case <-flushStarted:
	case <-time.After(time.Second):
		t.Fatal("concurrent flushes did not start")
	}

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- writer.CloseWithTimeout(2 * time.Second)
	}()
	waitForAsyncWriterClosed(t, writer)
	releaseDestination()

	writerWG.Wait()
	closeErr := <-closeDone
	close(stopFlush)
	flushWG.Wait()

	select {
	case err := <-errCh:
		t.Fatalf("unexpected concurrent write or flush error: %v", err)
	default:
	}
	if closeErr != nil {
		t.Fatalf("close error = %v, want nil", closeErr)
	}
	if _, err := writer.Write([]byte("after-close\n")); !errors.Is(err, ErrAsyncWriterClosed) {
		t.Fatalf("write after close error = %v, want ErrAsyncWriterClosed", err)
	}

	output := destination.String()
	wantRecords := int(accepted.Load()) + 1
	if count := strings.Count(output, "\n"); count != wantRecords {
		t.Fatalf("record count = %d, want %d", count, wantRecords)
	}
	if !strings.HasPrefix(output, "seed\n") {
		t.Fatalf("output = %q, want seed first", output)
	}
}

func waitForAsyncWriterPoolIdle(t *testing.T) threading.ThreadPoolStats {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		stats := threading.GlobalWorkPoolStats()
		if stats.Active == 0 {
			return stats
		}
		if time.Now().After(deadline) {
			t.Fatalf("global worker pool remained active: %+v", stats)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAsyncWriterCloseDrainsAndReleasesWorkerState(t *testing.T) {
	options := core.New[*AsyncWriterOptions]()
	options.SetCapacity(16)

	warmup := core.New[*AsyncWriter](io.Discard, *options)
	if _, err := warmup.Write([]byte("warmup")); err != nil {
		t.Fatalf("write warmup: %v", err)
	}
	if err := warmup.Close(); err != nil {
		t.Fatalf("close warmup: %v", err)
	}
	waitForAsyncWriterPoolIdle(t)
	before := threading.GlobalWorkPoolStats()
	runtime.GC()
	baselineGoroutines := runtime.NumGoroutine()

	const writers = 64
	for index := 0; index < writers; index++ {
		writer := core.New[*AsyncWriter](io.Discard, *options)
		if _, err := writer.Write([]byte("record")); err != nil {
			t.Fatalf("write %d: %v", index, err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close %d: %v", index, err)
		}

		writer._mu.Lock()
		closed := writer._closed
		workerDone := writer._workerDone
		pending := writer._count
		pendingBytes := writer._bytes
		retainedItems := 0
		for _, item := range writer._items {
			if item.buffer != nil {
				retainedItems++
			}
		}
		writer._mu.Unlock()
		if !closed || !workerDone {
			t.Fatalf("writer %d state after close: closed=%v workerDone=%v", index, closed, workerDone)
		}
		if pending != 0 || pendingBytes != 0 || retainedItems != 0 {
			t.Fatalf("writer %d retained queued state after close: pending=%d bytes=%d items=%d", index, pending, pendingBytes, retainedItems)
		}
		if refs := writerSinkRefs(_writerSinks, io.Discard); refs != 0 {
			t.Fatalf("writer %d retained sink references: %d", index, refs)
		}
		waitForAsyncWriterPoolIdle(t)
	}

	after := threading.GlobalWorkPoolStats()
	if created := after.Created - before.Created; created > 1 {
		t.Fatalf("closed writers created %d new workers, want at most 1", created)
	}
	if after.Idle > before.Idle+1 {
		t.Fatalf("idle worker count grew from %d to %d", before.Idle, after.Idle)
	}

	runtime.GC()
	deadline := time.Now().Add(time.Second)
	for {
		if goroutines := runtime.NumGoroutine(); goroutines <= baselineGoroutines+2 {
			return
		} else if time.Now().After(deadline) {
			t.Fatalf("goroutine count grew from %d to %d after closing %d async writers", baselineGoroutines, goroutines, writers)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
