// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package logging

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-netcore/core"
	corelogging "github.com/go-netcore/core/logging"
	"github.com/go-netcore/ginject"
	"github.com/go-netcore/logging/internal"
)

type genericLoggerOwner struct{}

func newTestGenericLogger[T any](t *testing.T, buffer *bytes.Buffer, minimum corelogging.LogLevel) *GenericLogger[T] {
	t.Helper()
	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetWriter(buffer)
	options.SetLevel(minimum)

	logger := core.New[*GenericLogger[T]]()
	logger.CtorOptions(options)
	t.Cleanup(func() {
		if err := logger.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close generic logger: %v", err)
		}
	})
	return logger
}

func flushTestLogger[T any](t *testing.T, logger *GenericLogger[T]) {
	t.Helper()
	if err := logger.Flush(time.Second); err != nil {
		t.Fatalf("flush generic logger: %v", err)
	}
}

func flushAsyncLogger(t *testing.T, logger IAsyncLogger[any]) {
	t.Helper()
	if err := logger.Flush(time.Second); err != nil {
		t.Fatalf("flush generic logger: %v", err)
	}
}

func TestGenericLoggerWritesTypeNameAndLevels(t *testing.T) {
	var buffer bytes.Buffer
	logger := newTestGenericLogger[genericLoggerOwner](t, &buffer, corelogging.DEBUG)

	logger.Debug("debug %s", "message")
	logger.Information("information %s", "message")
	logger.Warning("warning %s", "message")
	logger.Error("error %s", "message")
	logger.Log(corelogging.INFORMATION, "log %s", "message")
	flushTestLogger(t, logger)

	output := buffer.String()
	for _, level := range []string{"[DEBUG]", "[INFO]", "[WARNING]", "[ERROR]"} {
		if !strings.Contains(output, level) {
			t.Fatalf("missing level %s in %q", level, output)
		}
	}
	for _, message := range []string{"debug message", "information message", "warning message", "error message", "log message"} {
		if !strings.Contains(output, message) {
			t.Fatalf("missing message %q in %q", message, output)
		}
	}
	if !strings.Contains(output, "github.com/go-netcore/logging/genericLoggerOwner - information message") {
		t.Fatalf("missing generic type prefix in %q", output)
	}
}

func TestGenericLoggerFormatsPrefixAndMessageInOnePass(t *testing.T) {
	var buffer bytes.Buffer
	logger := newTestGenericLogger[genericLoggerOwner](t, &buffer, corelogging.DEBUG)

	logger.Information("progress=100%% value=%d", 7)
	flushTestLogger(t, logger)

	if output := buffer.String(); !strings.Contains(output, "genericLoggerOwner - progress=100% value=7") {
		t.Fatalf("single-pass formatting produced %q", output)
	}
}

func TestGenericLoggerFiltersDisabledLevels(t *testing.T) {
	var buffer bytes.Buffer
	logger := newTestGenericLogger[genericLoggerOwner](t, &buffer, corelogging.WARNING)

	logger.Debug("debug")
	logger.Information("information")
	logger.Warning("warning")
	logger.Error("error")
	flushTestLogger(t, logger)

	output := buffer.String()
	if strings.Contains(output, "debug") || strings.Contains(output, "information") {
		t.Fatalf("disabled levels were written: %q", output)
	}
	if !strings.Contains(output, "warning") || !strings.Contains(output, "error") {
		t.Fatalf("enabled levels missing: %q", output)
	}
}

func TestGenericLoggerUnknownLevelPanics(t *testing.T) {
	logger := newTestGenericLogger[genericLoggerOwner](t, &bytes.Buffer{}, corelogging.DEBUG)
	defer func() {
		if recover() == nil {
			t.Fatal("GenericLogger did not panic for unknown level")
		}
	}()
	logger.Log(corelogging.LogLevel("TRACE"), "message")
}

type countingStringer struct {
	calls *atomic.Int32
}

func (s countingStringer) String() string {
	s.calls.Add(1)
	return "expensive"
}

func TestGenericLoggerDoesNotEvaluateDisabledMessages(t *testing.T) {
	var buffer bytes.Buffer
	logger := newTestGenericLogger[genericLoggerOwner](t, &buffer, corelogging.WARNING)
	var calls atomic.Int32

	logger.Debug("value=%s", countingStringer{calls: &calls})
	if calls.Load() != 0 {
		t.Fatalf("disabled Debug evaluated its argument %d times", calls.Load())
	}

	logger.Warning("value=%s", countingStringer{calls: &calls})
	if calls.Load() != 1 {
		t.Fatalf("enabled Warning evaluated its argument %d times", calls.Load())
	}
}

func TestGenericLoggersUseIndependentWriters(t *testing.T) {
	var firstBuffer bytes.Buffer
	var secondBuffer bytes.Buffer
	first := newTestGenericLogger[genericLoggerOwner](t, &firstBuffer, corelogging.DEBUG)
	second := newTestGenericLogger[genericLoggerOwner](t, &secondBuffer, corelogging.DEBUG)

	first.Information("first")
	second.Information("second")
	flushTestLogger(t, first)
	flushTestLogger(t, second)

	if output := firstBuffer.String(); !strings.Contains(output, "first") || strings.Contains(output, "second") {
		t.Fatalf("first logger output = %q", output)
	}
	if output := secondBuffer.String(); !strings.Contains(output, "second") || strings.Contains(output, "first") {
		t.Fatalf("second logger output = %q", output)
	}
}

func TestGenericLoggerCanBeCreatedThroughCoreReflection(t *testing.T) {
	logger := core.New[*GenericLogger[genericLoggerOwner]]()
	var buffer bytes.Buffer
	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetWriter(&buffer)
	logger.CtorOptions(options)
	t.Cleanup(func() {
		if err := logger.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close generic logger: %v", err)
		}
	})

	logger.Warning("created")
	flushTestLogger(t, logger)
	if output := buffer.String(); !strings.Contains(output, "[INFO]") && !strings.Contains(output, "[WARNING]") {
		t.Fatalf("reflection-created logger did not initialize: %q", output)
	}
	if output := buffer.String(); !strings.Contains(output, "genericLoggerOwner - created") {
		t.Fatalf("reflection-created logger lost type prefix: %q", output)
	}
}

func TestGenericLoggerCtorInstallsAsyncWriter(t *testing.T) {
	logger := core.New[*GenericLogger[genericLoggerOwner]]()
	if logger._asyncWriter == nil {
		t.Fatal("parameterless constructor did not install an async writer")
	}
	if err := logger.CloseWithTimeout(time.Second); err != nil {
		t.Fatalf("close generic logger: %v", err)
	}
}

func TestGenericLoggerAppliesOptionsWhenCreatedThroughDI(t *testing.T) {
	var buffer bytes.Buffer
	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetWriter(&buffer)
	options.SetLevel(corelogging.WARNING)

	services := core.New[*ginject.ServiceCollection]()
	services.AddsSingletonByInstance(core.TypeOf[corelogging.Options](), options)
	ginject.AddSingleton[ILogger[genericLoggerOwner], *GenericLogger[genericLoggerOwner]](services)
	provider := services.BuildServiceProvider(nil)
	logger := ginject.GetRequiredService[ILogger[genericLoggerOwner]](provider)
	lifecycle, ok := logger.(IAsyncLogger[genericLoggerOwner])
	if !ok {
		t.Fatal("DI logger does not expose asynchronous lifecycle")
	}
	t.Cleanup(func() {
		if err := lifecycle.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close DI logger: %v", err)
		}
	})

	logger.Debug("di-disabled")
	logger.Warning("di-enabled")
	flushAsyncLogger(t, lifecycle)

	output := buffer.String()
	if strings.Contains(output, "di-disabled") {
		t.Fatalf("DI logger ignored configured level: %q", output)
	}
	if !strings.Contains(output, "[WARNING]") || !strings.Contains(output, "genericLoggerOwner - di-enabled") {
		t.Fatalf("DI logger did not use the configured writer: %q", output)
	}
}

func TestGenericLoggerKeepsFirstExplicitConfiguration(t *testing.T) {
	var firstBuffer bytes.Buffer
	firstOptions := core.New[corelogging.Options]()
	firstOptions.SetColor(false)
	firstOptions.SetWriter(&firstBuffer)
	firstOptions.SetLevel(corelogging.DEBUG)

	var secondBuffer bytes.Buffer
	secondOptions := core.New[corelogging.Options]()
	secondOptions.SetColor(false)
	secondOptions.SetWriter(&secondBuffer)
	secondOptions.SetLevel(corelogging.DEBUG)

	logger := core.New[*GenericLogger[genericLoggerOwner]]()
	logger.CtorOptions(firstOptions)
	logger.CtorOptions(secondOptions)
	t.Cleanup(func() {
		if err := logger.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close generic logger: %v", err)
		}
	})
	logger.Information("configured")
	flushTestLogger(t, logger)

	if output := firstBuffer.String(); !strings.Contains(output, "configured") {
		t.Fatalf("first explicit configuration was not applied: %q", output)
	}
	if output := secondBuffer.String(); output != "" {
		t.Fatalf("later configuration replaced the first explicit configuration: %q", output)
	}
}

func TestGenericLoggerConcurrentWrites(t *testing.T) {
	var buffer bytes.Buffer
	logger := newTestGenericLogger[genericLoggerOwner](t, &buffer, corelogging.DEBUG)

	const workers = 8
	const messagesPerWorker = 50
	var wait sync.WaitGroup
	wait.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func() {
			defer wait.Done()
			for i := 0; i < messagesPerWorker; i++ {
				logger.Information("message")
			}
		}()
	}
	wait.Wait()
	flushTestLogger(t, logger)

	if count := strings.Count(buffer.String(), "message"); count != workers*messagesPerWorker {
		t.Fatalf("expected %d messages, got %d", workers*messagesPerWorker, count)
	}
}

type blockingLoggerWriter struct {
	started     chan struct{}
	release     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
	mu          sync.Mutex
	buffer      bytes.Buffer
}

func newBlockingLoggerWriter() *blockingLoggerWriter {
	return &blockingLoggerWriter{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (t *blockingLoggerWriter) Write(p []byte) (int, error) {
	t.startOnce.Do(func() { close(t.started) })
	<-t.release
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buffer.Write(p)
}

func (t *blockingLoggerWriter) Release() {
	t.releaseOnce.Do(func() { close(t.release) })
}

func (t *blockingLoggerWriter) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buffer.String()
}

func TestGenericLoggerUsesAsyncWriterByDefault(t *testing.T) {
	destination := newBlockingLoggerWriter()
	defer destination.Release()

	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetWriter(destination)
	logger := core.New[*GenericLogger[genericLoggerOwner]]()
	logger.CtorOptions(options)
	t.Cleanup(func() {
		destination.Release()
		if err := logger.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close generic logger: %v", err)
		}
	})

	done := make(chan struct{})
	go func() {
		logger.Information("asynchronous")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("logging call blocked on the destination writer")
	}
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("destination write did not start")
	}

	destination.Release()
	flushTestLogger(t, logger)
	if output := destination.String(); !strings.Contains(output, "asynchronous") {
		t.Fatalf("destination output = %q, want asynchronous record", output)
	}
}

type failingLoggerWriter struct {
	err error
}

func (t failingLoggerWriter) Write([]byte) (int, error) {
	return 0, t.err
}

type errorThenBlockLoggerWriter struct {
	firstErr error
	calls    atomic.Int32
	started  chan struct{}
	release  chan struct{}
	start    sync.Once
	unblock  sync.Once
}

func (t *errorThenBlockLoggerWriter) Write(p []byte) (int, error) {
	switch t.calls.Add(1) {
	case 1:
		return 0, t.firstErr
	case 2:
		t.start.Do(func() { close(t.started) })
		<-t.release
	}
	return len(p), nil
}

func (t *errorThenBlockLoggerWriter) Release() {
	t.unblock.Do(func() { close(t.release) })
}

func TestGenericLoggerReportsAsyncDestinationErrors(t *testing.T) {
	writeError := errors.New("destination failed")
	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetWriter(failingLoggerWriter{err: writeError})

	logger := core.New[*GenericLogger[genericLoggerOwner]]()
	logger.CtorOptions(options)
	t.Cleanup(func() {
		if err := logger.CloseWithTimeout(time.Second); err != nil && !errors.Is(err, writeError) {
			t.Errorf("close generic logger: %v", err)
		}
	})

	logger.Information("failure")
	if err := logger.Flush(time.Second); err != nil {
		t.Fatalf("flush generic logger: %v", err)
	}
	if err := logger.LastError(); !errors.Is(err, writeError) {
		t.Fatalf("last error = %v, want %v", err, writeError)
	}
}

func TestGenericLoggerLastErrorIncludesQueueFullAfterDestinationError(t *testing.T) {
	firstErr := errors.New("destination failed")
	destination := &errorThenBlockLoggerWriter{
		firstErr: firstErr,
		started:  make(chan struct{}),
		release:  make(chan struct{}),
	}
	asyncOptions := core.New[*internal.AsyncWriterOptions]()
	asyncOptions.SetCapacity(1)
	asyncWriter := core.New[*internal.AsyncWriter](destination, *asyncOptions)

	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetWriter(asyncWriter)
	logger := core.New[*GenericLogger[genericLoggerOwner]]()
	logger.CtorOptions(options)
	t.Cleanup(func() {
		destination.Release()
		if err := logger.CloseWithTimeout(time.Second); err != nil && !errors.Is(err, firstErr) && !errors.Is(err, internal.ErrAsyncWriterQueueFull) {
			t.Errorf("close generic logger: %v", err)
		}
	})

	logger.Information("first")
	if err := logger.Flush(time.Second); err != nil {
		t.Fatal(err)
	}
	if err := logger.LastError(); !errors.Is(err, firstErr) {
		t.Fatalf("first LastError = %v, want %v", err, firstErr)
	}

	logger.Information("second")
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("destination did not block")
	}
	logger.Information("third")
	logger.Information("fourth")

	lastErr := logger.LastError()
	if !errors.Is(lastErr, firstErr) {
		t.Fatalf("LastError = %v, want destination error", lastErr)
	}
	if !errors.Is(lastErr, internal.ErrAsyncWriterQueueFull) {
		t.Fatalf("LastError = %v, want queue-full error", lastErr)
	}
}

func TestGenericLoggerDropsWhenQueueIsSaturated(t *testing.T) {
	destination := newBlockingLoggerWriter()
	defer destination.Release()

	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetWriter(destination)
	logger := core.New[*GenericLogger[genericLoggerOwner]]()
	logger.CtorOptions(options)
	t.Cleanup(func() {
		destination.Release()
		if err := logger.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close generic logger: %v", err)
		}
	})

	logger.Information("blocking")
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("destination write did not start")
	}

	capacity := logger._asyncWriter.Capacity()
	for record := 0; record < capacity; record++ {
		logger.Information("queued %d", record)
	}
	if pending := logger._asyncWriter.Pending(); pending != capacity {
		t.Fatalf("pending = %d, want %d", pending, capacity)
	}

	start := time.Now()
	logger.Information("overflow")
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("overflow write blocked for %v", elapsed)
	}
	if err := logger.LastError(); !errors.Is(err, internal.ErrAsyncWriterQueueFull) {
		t.Fatalf("last error = %v, want ErrAsyncWriterQueueFull", err)
	}
	if dropped := logger._asyncWriter.Dropped(); dropped != 1 {
		t.Fatalf("dropped = %d, want 1", dropped)
	}
}

func TestGenericLoggerFlushTimeout(t *testing.T) {
	destination := newBlockingLoggerWriter()
	defer destination.Release()

	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetWriter(destination)
	logger := core.New[*GenericLogger[genericLoggerOwner]]()
	logger.CtorOptions(options)
	t.Cleanup(func() {
		destination.Release()
		if err := logger.CloseWithTimeout(time.Second); err != nil {
			t.Errorf("close generic logger: %v", err)
		}
	})

	logger.Information("pending")
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		t.Fatal("destination write did not start")
	}
	if err := logger.Flush(20 * time.Millisecond); !errors.Is(err, internal.ErrAsyncWriterFlushTimeout) {
		t.Fatalf("flush error = %v, want ErrAsyncWriterFlushTimeout", err)
	}
}
