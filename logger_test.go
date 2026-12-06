// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package logging

import (
	"bytes"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/go-netcore/core"
	corelogging "github.com/go-netcore/core/logging"
	"github.com/go-netcore/ginject"
)

type genericLoggerOwner struct{}

func newTestGenericLogger[T any](buffer *bytes.Buffer, minimum corelogging.LogLevel) *GenericLogger[T] {
	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetWriter(buffer)
	options.SetLevel(minimum)

	logger := core.New[*GenericLogger[T]]()
	logger.CtorOptions(options)
	return logger
}

func TestGenericLoggerWritesTypeNameAndLevels(t *testing.T) {
	var buffer bytes.Buffer
	logger := newTestGenericLogger[genericLoggerOwner](&buffer, corelogging.DEBUG)

	logger.Debug("debug %s", "message")
	logger.Information("information %s", "message")
	logger.Warning("warning %s", "message")
	logger.Error("error %s", "message")
	logger.Log(corelogging.INFORMATION, "log %s", "message")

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

func TestGenericLoggerFiltersDisabledLevels(t *testing.T) {
	var buffer bytes.Buffer
	logger := newTestGenericLogger[genericLoggerOwner](&buffer, corelogging.WARNING)

	logger.Debug("debug")
	logger.Information("information")
	logger.Warning("warning")
	logger.Error("error")

	output := buffer.String()
	if strings.Contains(output, "debug") || strings.Contains(output, "information") {
		t.Fatalf("disabled levels were written: %q", output)
	}
	if !strings.Contains(output, "warning") || !strings.Contains(output, "error") {
		t.Fatalf("enabled levels missing: %q", output)
	}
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
	logger := newTestGenericLogger[genericLoggerOwner](&buffer, corelogging.WARNING)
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
	first := newTestGenericLogger[genericLoggerOwner](&firstBuffer, corelogging.DEBUG)
	second := newTestGenericLogger[genericLoggerOwner](&secondBuffer, corelogging.DEBUG)

	first.Information("first")
	second.Information("second")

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

	logger.Warning("created")
	if output := buffer.String(); !strings.Contains(output, "[INFO]") && !strings.Contains(output, "[WARNING]") {
		t.Fatalf("reflection-created logger did not initialize: %q", output)
	}
	if output := buffer.String(); !strings.Contains(output, "genericLoggerOwner - created") {
		t.Fatalf("reflection-created logger lost type prefix: %q", output)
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

	logger.Debug("di-disabled")
	logger.Warning("di-enabled")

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
	logger.Information("configured")

	if output := firstBuffer.String(); !strings.Contains(output, "configured") {
		t.Fatalf("first explicit configuration was not applied: %q", output)
	}
	if output := secondBuffer.String(); output != "" {
		t.Fatalf("later configuration replaced the first explicit configuration: %q", output)
	}
}

func TestGenericLoggerConcurrentWrites(t *testing.T) {
	var buffer bytes.Buffer
	logger := newTestGenericLogger[genericLoggerOwner](&buffer, corelogging.DEBUG)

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

	if count := strings.Count(buffer.String(), "message"); count != workers*messagesPerWorker {
		t.Fatalf("expected %d messages, got %d", workers*messagesPerWorker, count)
	}
}
