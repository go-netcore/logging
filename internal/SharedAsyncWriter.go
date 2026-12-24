// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"fmt"
	"io"
	"os"
	"reflect"
	"sync"
	"time"

	"github.com/go-netcore/core/threading"
)

const (
	sharedAsyncBatchItems = 64
	sharedAsyncBatchBytes = 64 * 1024
)

// sharedAsyncWriterSink 为同一 io.Writer 维护共享队列、worker 和批量缓冲区。
type sharedAsyncWriterSink struct {
	_writer     io.Writer
	_writerSink *writerSink
	_options    AsyncWriterOptions

	_mu        sync.Mutex
	_cond      *sync.Cond
	_wake      chan struct{}
	_items     []asyncWriterItem
	_head      int
	_count     int
	_bytes     int64
	_enqueued  uint64
	_processed uint64
	_active    int
	_exited    bool
	_pool      sync.Pool
}

type sharedAsyncWriterRegistry struct {
	_mu    sync.Mutex
	_sinks map[io.Writer]*sharedAsyncWriterSink
}

// _sharedAsyncWriterSinks 按 writer 身份共享队列；不可比较的 writer 使用独立队列。
var _sharedAsyncWriterSinks = &sharedAsyncWriterRegistry{
	_sinks: make(map[io.Writer]*sharedAsyncWriterSink),
}

// AcquireSharedAsyncWriter returns a handle backed by the shared queue for writer.
// Non-comparable writers fall back to an independent AsyncWriter.
func AcquireSharedAsyncWriter(writer io.Writer) *AsyncWriter {
	if writer == nil {
		writer = os.Stdout
	}
	handle := &AsyncWriter{}
	if !reflect.ValueOf(writer).Comparable() {
		handle.Ctor_(writer)
		return handle
	}
	handle.initializeShared(_sharedAsyncWriterSinks.acquire(writer))
	return handle
}

func (t *AsyncWriter) initializeShared(sink *sharedAsyncWriterSink) {
	t._initOnce.Do(func() {
		t._writer = sink._writer
		t._options = sink._options
		t._shared = sink
	})
}

func (t *sharedAsyncWriterRegistry) acquire(writer io.Writer) *sharedAsyncWriterSink {
	t._mu.Lock()
	defer t._mu.Unlock()

	if sink := t._sinks[writer]; sink != nil {
		sink._mu.Lock()
		if !sink._exited {
			sink._active++
			sink._mu.Unlock()
			return sink
		}
		sink._mu.Unlock()
	}

	sink := newSharedAsyncWriterSink(writer)
	t._sinks[writer] = sink
	threading.RunTask(func(...any) {
		sink.run()
	}, nil)
	return sink
}

func (t *sharedAsyncWriterRegistry) release(writer io.Writer, sink *sharedAsyncWriterSink) {
	t._mu.Lock()
	sink._mu.Lock()
	if t._sinks[writer] == sink {
		delete(t._sinks, writer)
	}
	sink._mu.Unlock()
	t._mu.Unlock()
	_writerSinks.release(writer, sink._writerSink)
}

func newSharedAsyncWriterSink(writer io.Writer) *sharedAsyncWriterSink {
	var options AsyncWriterOptions
	options = options.normalize()
	sink := &sharedAsyncWriterSink{
		_writer:     writer,
		_writerSink: _writerSinks.acquire(writer),
		_options:    options,
		_wake:       make(chan struct{}, 1),
		_items:      make([]asyncWriterItem, options._capacity),
		_active:     1,
	}
	sink._cond = sync.NewCond(&sink._mu)
	sink._pool.New = func() any {
		buffer := make([]byte, 0, 512)
		return &buffer
	}
	return sink
}

func (t *AsyncWriter) writeShared(p []byte) (int, error) {
	sink := t._shared
	sink._mu.Lock()
	if t._closed {
		sink._mu.Unlock()
		t.setEnqueueError(ErrAsyncWriterClosed)
		return 0, ErrAsyncWriterClosed
	}
	if !sink.canFitLocked(int64(len(p))) {
		sink._mu.Unlock()
		t._dropped.Add(1)
		t.setEnqueueError(ErrAsyncWriterQueueFull)
		return 0, ErrAsyncWriterQueueFull
	}

	buffer := sink.copyBufferLocked(p)
	sink.pushLocked(buffer, t)
	sink._mu.Unlock()
	sink.wake()
	return len(p), nil
}

func (t *sharedAsyncWriterSink) canFitLocked(size int64) bool {
	return t._count < t._options._capacity && t._bytes+size <= t._options._maxBytes
}

func (t *sharedAsyncWriterSink) copyBufferLocked(p []byte) *[]byte {
	buffer := t._pool.Get().(*[]byte)
	if cap(*buffer) < len(p) {
		*buffer = make([]byte, len(p))
	} else {
		*buffer = (*buffer)[:len(p)]
	}
	copy(*buffer, p)
	return buffer
}

func (t *sharedAsyncWriterSink) releaseBuffer(buffer *[]byte) {
	if buffer == nil {
		return
	}
	*buffer = (*buffer)[:0]
	t._pool.Put(buffer)
}

func (t *sharedAsyncWriterSink) pushLocked(buffer *[]byte, owner *AsyncWriter) {
	index := (t._head + t._count) % t._options._capacity
	t._enqueued++
	t._items[index] = asyncWriterItem{buffer: buffer, seq: t._enqueued, owner: owner}
	t._count++
	t._bytes += int64(len(*buffer))
	owner._enqueued = t._enqueued
}

func (t *sharedAsyncWriterSink) popLocked() (asyncWriterItem, bool) {
	if t._count == 0 {
		return asyncWriterItem{}, false
	}
	item := t._items[t._head]
	t._items[t._head] = asyncWriterItem{}
	t._head = (t._head + 1) % t._options._capacity
	t._count--
	t._bytes -= int64(len(*item.buffer))
	return item, true
}

func (t *sharedAsyncWriterSink) wake() {
	select {
	case t._wake <- struct{}{}:
	default:
	}
}

func (t *sharedAsyncWriterSink) pending() int {
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._count
}

func (t *sharedAsyncWriterSink) pendingBytes() int64 {
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._bytes
}

func (t *sharedAsyncWriterSink) run() {
	batch := make([]asyncWriterItem, 0, sharedAsyncBatchItems)
	payload := make([]byte, 0, sharedAsyncBatchBytes)
	defer func() {
		_sharedAsyncWriterSinks.release(t._writer, t)
	}()

	for {
		t._mu.Lock()
		for t._count == 0 && t._active > 0 {
			t._mu.Unlock()
			<-t._wake
			t._mu.Lock()
		}
		if t._count == 0 && t._active <= 0 {
			t._exited = true
			t._mu.Unlock()
			return
		}

		batch = batch[:0]
		batchBytes := 0
		for t._count > 0 && len(batch) < sharedAsyncBatchItems {
			item, _ := t.popLocked()
			batch = append(batch, item)
			if item.buffer != nil {
				batchBytes += len(*item.buffer)
			}
			if batchBytes >= sharedAsyncBatchBytes {
				break
			}
		}
		t._mu.Unlock()

		var err error
		if len(batch) == 1 {
			if batch[0].buffer != nil {
				err = t.writeBatch(*batch[0].buffer)
			}
		} else {
			payload = payload[:0]
			for _, item := range batch {
				if item.buffer != nil {
					payload = append(payload, (*item.buffer)...)
				}
			}
			err = t.writeBatch(payload)
		}

		if err != nil {
			for _, item := range batch {
				if item.owner != nil {
					item.owner.setWriteError(err)
				}
			}
		}
		for _, item := range batch {
			t.releaseBuffer(item.buffer)
		}

		t._mu.Lock()
		t._processed = batch[len(batch)-1].seq
		t._cond.Broadcast()
		t._mu.Unlock()
	}
}

func (t *sharedAsyncWriterSink) writeBatch(buffer []byte) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("logging: async writer panic: %v", recovered)
		}
	}()
	return t._writerSink.writeAll(t._writer, buffer)
}

func (t *AsyncWriter) flushShared(timeout time.Duration) error {
	sink := t._shared
	if timeout <= 0 {
		timeout = sink._options._flushTimeout
	}

	sink._mu.Lock()
	target := t._enqueued
	if sink._processed >= target {
		sink._mu.Unlock()
		return nil
	}
	timedOut := false
	timer := time.AfterFunc(timeout, func() {
		sink._mu.Lock()
		timedOut = true
		sink._cond.Broadcast()
		sink._mu.Unlock()
	})
	for sink._processed < target && !sink._exited && !timedOut {
		sink._cond.Wait()
	}
	done := sink._processed >= target
	exited := sink._exited
	sink._mu.Unlock()
	timer.Stop()

	if done {
		return nil
	}
	if timedOut {
		return ErrAsyncWriterFlushTimeout
	}
	if exited {
		return ErrAsyncWriterClosed
	}
	return nil
}

func (t *AsyncWriter) closeShared(timeout time.Duration) error {
	sink := t._shared
	if timeout <= 0 {
		timeout = sink._options._flushTimeout
	}

	sink._mu.Lock()
	if !t._closed {
		t._closed = true
		if sink._active > 0 {
			sink._active--
		}
	}
	target := t._enqueued
	if sink._processed >= target {
		sink._mu.Unlock()
		sink.wake()
		return t.lastWriteError()
	}
	timedOut := false
	timer := time.AfterFunc(timeout, func() {
		sink._mu.Lock()
		timedOut = true
		sink._cond.Broadcast()
		sink._mu.Unlock()
	})
	for sink._processed < target && !sink._exited && !timedOut {
		sink._cond.Wait()
	}
	done := sink._processed >= target
	exited := sink._exited
	sink._mu.Unlock()
	timer.Stop()
	sink.wake()

	if done {
		return t.lastWriteError()
	}
	if timedOut {
		return ErrAsyncWriterCloseTimeout
	}
	if exited {
		return ErrAsyncWriterClosed
	}
	return nil
}
