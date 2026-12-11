// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package logging

import (
	"io"
	"sync"
	"testing"
	"time"

	"github.com/go-netcore/core"
	corelogging "github.com/go-netcore/core/logging"
)

const benchmarkLogMessage = "request completed path=/health status=200"

func newBenchmarkGenericLogger(b *testing.B, writer io.Writer, level corelogging.LogLevel) *GenericLogger[genericLoggerOwner] {
	b.Helper()
	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetLevel(level)
	options.SetWriter(writer)

	logger := core.New[*GenericLogger[genericLoggerOwner]]()
	logger.CtorOptions(options)
	b.Cleanup(func() {
		if err := logger.CloseWithTimeout(5 * time.Second); err != nil {
			b.Errorf("close benchmark logger: %v", err)
		}
	})
	return logger
}

func reportGenericLoggerDrops(b *testing.B, logger *GenericLogger[genericLoggerOwner]) {
	b.Helper()
	if err := logger.Flush(5 * time.Second); err != nil {
		b.Fatalf("flush benchmark logger: %v", err)
	}
	if dropped := logger._asyncWriter.Dropped(); dropped > 0 {
		b.ReportMetric(float64(dropped), "dropped")
	}
}

func BenchmarkGenericLoggerAsyncDiscard(b *testing.B) {
	logger := newBenchmarkGenericLogger(b, io.Discard, corelogging.INFORMATION)
	b.ReportAllocs()
	b.SetBytes(int64(len(benchmarkLogMessage)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		logger.Information(benchmarkLogMessage)
	}
	b.StopTimer()
	reportGenericLoggerDrops(b, logger)
}

func BenchmarkGenericLoggerAsyncDiscardParallel(b *testing.B) {
	logger := newBenchmarkGenericLogger(b, io.Discard, corelogging.INFORMATION)
	b.ReportAllocs()
	b.SetBytes(int64(len(benchmarkLogMessage)))
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			logger.Information(benchmarkLogMessage)
		}
	})
	b.StopTimer()
	reportGenericLoggerDrops(b, logger)
}

func BenchmarkGenericLoggerDisabled(b *testing.B) {
	logger := newBenchmarkGenericLogger(b, io.Discard, corelogging.ERROR)
	b.ReportAllocs()
	b.SetBytes(int64(len(benchmarkLogMessage)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		logger.Information(benchmarkLogMessage)
	}
	b.StopTimer()
}

func BenchmarkCoreLoggerSyncDiscard(b *testing.B) {
	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetLevel(corelogging.INFORMATION)
	options.SetWriter(io.Discard)
	logger := core.New[corelogging.Logger](options)

	b.ReportAllocs()
	b.SetBytes(int64(len(benchmarkLogMessage)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		logger.Information(benchmarkLogMessage)
	}
}

func BenchmarkCoreLoggerLogPrefixedfDiscard(b *testing.B) {
	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetLevel(corelogging.INFORMATION)
	options.SetWriter(io.Discard)
	logger := core.New[corelogging.Logger](options)

	b.ReportAllocs()
	b.SetBytes(int64(len(benchmarkLogMessage)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		logger.LogPrefixedf(corelogging.INFORMATION, "core/logging", benchmarkLogMessage)
	}
}

func BenchmarkCoreLoggerLogRecordDiscard(b *testing.B) {
	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetLevel(corelogging.INFORMATION)
	options.SetWriter(io.Discard)
	logger := core.New[corelogging.Logger](options)
	message := []byte(benchmarkLogMessage)

	b.ReportAllocs()
	b.SetBytes(int64(len(message)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		logger.LogRecord(corelogging.INFORMATION, "core/logging", message)
	}
}

type benchmarkStallWriter struct {
	started     chan struct{}
	release     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
}

func newBenchmarkStallWriter() *benchmarkStallWriter {
	return &benchmarkStallWriter{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (t *benchmarkStallWriter) Write(p []byte) (int, error) {
	t.startOnce.Do(func() { close(t.started) })
	<-t.release
	return len(p), nil
}

func (t *benchmarkStallWriter) Release() {
	t.releaseOnce.Do(func() { close(t.release) })
}

func BenchmarkGenericLoggerSaturatedDrop(b *testing.B) {
	destination := newBenchmarkStallWriter()
	defer destination.Release()
	logger := newBenchmarkGenericLogger(b, destination, corelogging.INFORMATION)

	logger.Information("blocking")
	select {
	case <-destination.started:
	case <-time.After(time.Second):
		b.Fatal("destination write did not start")
	}
	capacity := logger._asyncWriter.Capacity()
	for i := 0; i < capacity; i++ {
		logger.Information("queued")
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(benchmarkLogMessage)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		logger.Information(benchmarkLogMessage)
	}
	b.StopTimer()
	if dropped := logger._asyncWriter.Dropped(); dropped < uint64(b.N) {
		b.Fatalf("dropped = %d, want at least %d", dropped, b.N)
	}
	b.ReportMetric(float64(logger._asyncWriter.Dropped()), "dropped")
}
