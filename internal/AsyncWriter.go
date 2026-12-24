// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-netcore/core/threading"
)

const (
	defaultAsyncWriterCapacity     = 8192
	defaultAsyncWriterMaxBytes     = 16 * 1024 * 1024
	defaultAsyncWriterBlockTimeout = 100 * time.Millisecond
	defaultAsyncWriterFlushTimeout = 5 * time.Second
)

var (
	// ErrAsyncWriterClosed is returned when the writer no longer accepts logs.
	ErrAsyncWriterClosed = errors.New("logging: async writer is closed")
	// ErrAsyncWriterNotInitialized is returned before a constructor is called.
	ErrAsyncWriterNotInitialized = errors.New("logging: async writer is not initialized")
	// ErrAsyncWriterQueueFull is returned when the configured overflow policy
	// cannot accept a new record.
	ErrAsyncWriterQueueFull = errors.New("logging: async writer queue is full")
	// ErrAsyncWriterFlushTimeout is returned when queued records are not drained
	// before the flush deadline.
	ErrAsyncWriterFlushTimeout = errors.New("logging: async writer flush timeout")
	// ErrAsyncWriterCloseTimeout is returned when the worker does not stop before
	// the close deadline.
	ErrAsyncWriterCloseTimeout = errors.New("logging: async writer close timeout")
)

// AsyncOverflowPolicy controls how AsyncWriter behaves when its queue is full.
type AsyncOverflowPolicy uint8

const (
	// AsyncOverflowDropNewest rejects the incoming record. This is the default
	// because it keeps the logging call bounded and preserves earlier records.
	AsyncOverflowDropNewest AsyncOverflowPolicy = iota
	// AsyncOverflowDropOldest removes the oldest queued record to make room.
	AsyncOverflowDropOldest
	// AsyncOverflowBlock waits up to BlockTimeout for queue space.
	AsyncOverflowBlock
)

// AsyncWriterOptions configures an AsyncWriter. Zero values are normalized to
// production defaults by the constructor.
type AsyncWriterOptions struct {
	_capacity     int
	_maxBytes     int64
	_overflow     AsyncOverflowPolicy
	_blockTimeout time.Duration
	_flushTimeout time.Duration
}

// Ctor installs the default options.
func (t *AsyncWriterOptions) Ctor() {
	t._capacity = defaultAsyncWriterCapacity
	t._maxBytes = defaultAsyncWriterMaxBytes
	t._overflow = AsyncOverflowDropNewest
	t._blockTimeout = defaultAsyncWriterBlockTimeout
	t._flushTimeout = defaultAsyncWriterFlushTimeout
}

// SetCapacity sets the maximum number of queued records.
func (t *AsyncWriterOptions) SetCapacity(capacity int) {
	if capacity > 0 {
		t._capacity = capacity
	}
}

// SetMaxBytes sets the maximum queued payload size in bytes.
func (t *AsyncWriterOptions) SetMaxBytes(size int64) {
	if size > 0 {
		t._maxBytes = size
	}
}

// SetOverflow sets the queue overflow policy.
func (t *AsyncWriterOptions) SetOverflow(policy AsyncOverflowPolicy) {
	switch policy {
	case AsyncOverflowDropNewest, AsyncOverflowDropOldest, AsyncOverflowBlock:
		t._overflow = policy
	default:
		panic("logging: invalid async writer overflow policy")
	}
}

// SetBlockTimeout sets how long AsyncOverflowBlock waits for queue space.
func (t *AsyncWriterOptions) SetBlockTimeout(timeout time.Duration) {
	if timeout > 0 {
		t._blockTimeout = timeout
	}
}

// SetFlushTimeout sets the default timeout used by Flush and Close.
func (t *AsyncWriterOptions) SetFlushTimeout(timeout time.Duration) {
	if timeout > 0 {
		t._flushTimeout = timeout
	}
}

func (t AsyncWriterOptions) normalize() AsyncWriterOptions {
	if t._capacity <= 0 {
		t._capacity = defaultAsyncWriterCapacity
	}
	if t._maxBytes <= 0 {
		t._maxBytes = defaultAsyncWriterMaxBytes
	}
	if t._blockTimeout <= 0 {
		t._blockTimeout = defaultAsyncWriterBlockTimeout
	}
	if t._flushTimeout <= 0 {
		t._flushTimeout = defaultAsyncWriterFlushTimeout
	}
	switch t._overflow {
	case AsyncOverflowDropNewest, AsyncOverflowDropOldest, AsyncOverflowBlock:
	default:
		t._overflow = AsyncOverflowDropNewest
	}
	return t
}

type asyncWriterItem struct {
	buffer *[]byte
	seq    uint64
	owner  *AsyncWriter
}

// AsyncWriter queues formatted log bytes for an io.Writer. Directly constructed
// instances own an independent queue and worker; handles returned by
// AcquireSharedAsyncWriter share one queue and worker per writer.
type AsyncWriter struct {
	_writer  io.Writer
	_sink    *writerSink
	_shared  *sharedAsyncWriterSink
	_options AsyncWriterOptions

	_initOnce sync.Once
	_mu       sync.Mutex
	_cond     *sync.Cond
	_items    []asyncWriterItem
	_head     int
	_count    int
	_bytes    int64

	_enqueued   uint64
	_processed  uint64
	_closed     bool
	_workerDone bool

	_dropped atomic.Uint64

	_errorMu      sync.Mutex
	_lastError    error // 后台写入目标 writer 的错误
	_enqueueError error // 入队失败的错误

	_pool sync.Pool
}

var _ io.Writer = (*AsyncWriter)(nil)

// Ctor initializes an AsyncWriter that writes to standard output.
func (t *AsyncWriter) Ctor() {
	t.initialize(os.Stdout, AsyncWriterOptions{})
}

// Ctor_ initializes an AsyncWriter with default options.
func (t *AsyncWriter) Ctor_(writer io.Writer) {
	t.initialize(writer, AsyncWriterOptions{})
}

// Ctor__ initializes an AsyncWriter with explicit options. The first constructor
// call wins; later constructor calls are ignored.
func (t *AsyncWriter) Ctor__(writer io.Writer, options AsyncWriterOptions) {
	t.initialize(writer, options)
}

func (t *AsyncWriter) initialize(writer io.Writer, options AsyncWriterOptions) {
	t._initOnce.Do(func() {
		if writer == nil {
			writer = os.Stdout
		}
		t._writer = writer
		t._options = options.normalize()
		t._items = make([]asyncWriterItem, t._options._capacity)
		t._cond = sync.NewCond(&t._mu)
		t._pool.New = func() any {
			buffer := make([]byte, 0, 512)
			return &buffer
		}
		t._sink = _writerSinks.acquire(writer)
		threading.RunTask(func(...any) {
			t.run()
		}, nil)
	})
}

// Write copies p into the queue and returns without waiting for the destination
// writer. A full queue follows the configured overflow policy.
func (t *AsyncWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if t == nil || (t._items == nil && t._shared == nil) {
		if t != nil {
			t.setEnqueueError(ErrAsyncWriterNotInitialized)
		}
		return 0, ErrAsyncWriterNotInitialized
	}
	if t._shared != nil {
		return t.writeShared(p)
	}

	t._mu.Lock()
	if t._closed {
		t._mu.Unlock()
		t.setEnqueueError(ErrAsyncWriterClosed)
		return 0, ErrAsyncWriterClosed
	}

	size := int64(len(p))
	for !t.canFitLocked(size) {
		switch t._options._overflow {
		case AsyncOverflowDropNewest:
			t._mu.Unlock()
			t._dropped.Add(1)
			t.setEnqueueError(ErrAsyncWriterQueueFull)
			return 0, ErrAsyncWriterQueueFull
		case AsyncOverflowDropOldest:
			if t._count == 0 || !t.evictForLocked(size) {
				t._mu.Unlock()
				t._dropped.Add(1)
				t.setEnqueueError(ErrAsyncWriterQueueFull)
				return 0, ErrAsyncWriterQueueFull
			}
		case AsyncOverflowBlock:
			timedOut := false
			timer := time.AfterFunc(t._options._blockTimeout, func() {
				t._mu.Lock()
				timedOut = true
				t._cond.Broadcast()
				t._mu.Unlock()
			})
			for !t.canFitLocked(size) && !t._closed && !timedOut {
				t._cond.Wait()
			}
			timer.Stop()
			if t._closed {
				t._mu.Unlock()
				t.setEnqueueError(ErrAsyncWriterClosed)
				return 0, ErrAsyncWriterClosed
			}
			if !t.canFitLocked(size) {
				t._mu.Unlock()
				t._dropped.Add(1)
				t.setEnqueueError(ErrAsyncWriterQueueFull)
				return 0, ErrAsyncWriterQueueFull
			}
		default:
			t._mu.Unlock()
			panic("logging: invalid async writer overflow policy")
		}
	}

	buffer := t.copyBufferLocked(p)
	t.pushLocked(buffer)
	t._cond.Broadcast()
	t._mu.Unlock()
	return len(p), nil
}

func (t *AsyncWriter) canFitLocked(size int64) bool {
	return t._count < t._options._capacity && t._bytes+size <= t._options._maxBytes
}

func (t *AsyncWriter) copyBufferLocked(p []byte) *[]byte {
	buffer := t._pool.Get().(*[]byte)
	if cap(*buffer) < len(p) {
		*buffer = make([]byte, len(p))
	} else {
		*buffer = (*buffer)[:len(p)]
	}
	copy(*buffer, p)
	return buffer
}

func (t *AsyncWriter) pushLocked(buffer *[]byte) {
	index := (t._head + t._count) % t._options._capacity
	t._enqueued++
	t._items[index] = asyncWriterItem{buffer: buffer, seq: t._enqueued}
	t._count++
	t._bytes += int64(len(*buffer))
}

func (t *AsyncWriter) popLocked() (asyncWriterItem, bool) {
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

func (t *AsyncWriter) evictForLocked(size int64) bool {
	if size > t._options._maxBytes {
		return false
	}
	for !t.canFitLocked(size) && t._count > 0 {
		item, _ := t.popLocked()
		t.releaseBuffer(item.buffer)
		t._dropped.Add(1)
	}
	return t.canFitLocked(size)
}

func (t *AsyncWriter) releaseBuffer(buffer *[]byte) {
	if buffer == nil {
		return
	}
	*buffer = (*buffer)[:0]
	t._pool.Put(buffer)
}

func (t *AsyncWriter) run() {
	defer func() {
		_writerSinks.release(t._writer, t._sink)
		t._mu.Lock()
		t._workerDone = true
		t._cond.Broadcast()
		t._mu.Unlock()
	}()

	for {
		t._mu.Lock()
		for t._count == 0 && !t._closed {
			t._cond.Wait()
		}
		if t._count == 0 && t._closed {
			t._mu.Unlock()
			return
		}
		item, _ := t.popLocked()
		t._cond.Broadcast()
		t._mu.Unlock()

		err := t.writeItem(item)
		if err != nil {
			t.setWriteError(err)
		}

		t._mu.Lock()
		t._processed = item.seq
		t._cond.Broadcast()
		t._mu.Unlock()
	}
}

func (t *AsyncWriter) writeItem(item asyncWriterItem) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("logging: async writer panic: %v", recovered)
		}
		t.releaseBuffer(item.buffer)
	}()
	if item.buffer == nil {
		return nil
	}
	return t._sink.writeAll(t._writer, *item.buffer)
}

func writeAsyncAll(writer io.Writer, buffer []byte) error {
	for len(buffer) > 0 {
		written, err := writer.Write(buffer)
		if written > 0 {
			buffer = buffer[written:]
		}
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

// setWriteError 保存后台 worker 写入目标 writer 的错误。
func (t *AsyncWriter) setWriteError(err error) {
	if err == nil {
		return
	}
	t._errorMu.Lock()
	t._lastError = err
	t._errorMu.Unlock()
}

// setEnqueueError 保存入队失败的错误，后续成功入队不会清除该值。
func (t *AsyncWriter) setEnqueueError(err error) {
	if err == nil {
		return
	}
	t._errorMu.Lock()
	t._enqueueError = err
	t._errorMu.Unlock()
}

// lastWriteError 返回后台写入错误，供 Close 保持既有返回语义。
func (t *AsyncWriter) lastWriteError() error {
	if t == nil {
		return nil
	}
	t._errorMu.Lock()
	defer t._errorMu.Unlock()
	return t._lastError
}

// joinAsyncErrors 仅在存在多个非空错误时使用 errors.Join。
func joinAsyncErrors(errs ...error) error {
	var joined []error
	for _, err := range errs {
		if err != nil {
			joined = append(joined, err)
		}
	}
	switch len(joined) {
	case 0:
		return nil
	case 1:
		return joined[0]
	default:
		return errors.Join(joined...)
	}
}

// LastError returns the retained destination write or enqueue error. Successful
// writes do not clear a previously recorded error; when both categories exist
// they are joined so neither is hidden.
func (t *AsyncWriter) LastError() error {
	if t == nil {
		return nil
	}
	t._errorMu.Lock()
	defer t._errorMu.Unlock()
	return joinAsyncErrors(t._lastError, t._enqueueError)
}

// Dropped returns the number of records rejected or evicted by overflow policy.
func (t *AsyncWriter) Dropped() uint64 {
	if t == nil {
		return 0
	}
	return t._dropped.Load()
}

// Pending returns the current number of queued records.
func (t *AsyncWriter) Pending() int {
	if t == nil {
		return 0
	}
	if t._shared != nil {
		return t._shared.pending()
	}
	if t._items == nil {
		return 0
	}
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._count
}

// Capacity returns the maximum number of queued records.
func (t *AsyncWriter) Capacity() int {
	if t == nil {
		return 0
	}
	if t._shared != nil {
		return t._shared._options._capacity
	}
	return t._options._capacity
}

// PendingBytes returns the current queued payload size in bytes.
func (t *AsyncWriter) PendingBytes() int64 {
	if t == nil {
		return 0
	}
	if t._shared != nil {
		return t._shared.pendingBytes()
	}
	if t._items == nil {
		return 0
	}
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._bytes
}

// Flush waits until all records enqueued before the call have been handed to the
// destination writer. It does not call Flush on the destination and does not
// wait for records enqueued after the call. A non-positive timeout uses the
// configured flush timeout.
func (t *AsyncWriter) Flush(timeout time.Duration) error {
	if t == nil || (t._items == nil && t._shared == nil) {
		return ErrAsyncWriterNotInitialized
	}
	if t._shared != nil {
		return t.flushShared(timeout)
	}
	if timeout <= 0 {
		timeout = t._options._flushTimeout
	}

	t._mu.Lock()
	target := t._enqueued
	if t._processed >= target {
		t._mu.Unlock()
		return nil
	}
	var timedOut atomic.Bool
	timer := time.AfterFunc(timeout, func() {
		t._mu.Lock()
		timedOut.Store(true)
		t._cond.Broadcast()
		t._mu.Unlock()
	})
	for t._processed < target && !t._workerDone && !timedOut.Load() {
		t._cond.Wait()
	}
	done := t._processed >= target
	workerDone := t._workerDone
	t._mu.Unlock()
	timer.Stop()

	if done {
		return nil
	}
	if timedOut.Load() {
		return ErrAsyncWriterFlushTimeout
	}
	if workerDone {
		return ErrAsyncWriterClosed
	}
	return nil
}

// Close stops accepting records and waits for the queue to drain using the
// configured flush timeout. It does not close the destination writer.
func (t *AsyncWriter) Close() error {
	return t.CloseWithTimeout(0)
}

// CloseWithTimeout stops accepting records and waits up to timeout for the
// worker to drain the queue. A non-positive timeout uses the configured flush
// timeout. It does not close the destination writer.
func (t *AsyncWriter) CloseWithTimeout(timeout time.Duration) error {
	if t == nil || (t._items == nil && t._shared == nil) {
		return ErrAsyncWriterNotInitialized
	}
	if t._shared != nil {
		return t.closeShared(timeout)
	}
	if timeout <= 0 {
		timeout = t._options._flushTimeout
	}

	t._mu.Lock()
	if !t._closed {
		t._closed = true
		t._cond.Broadcast()
	}
	if t._workerDone {
		t._mu.Unlock()
		return t.lastWriteError()
	}
	timedOut := false
	timer := time.AfterFunc(timeout, func() {
		t._mu.Lock()
		timedOut = true
		t._cond.Broadcast()
		t._mu.Unlock()
	})
	for !t._workerDone && !timedOut {
		t._cond.Wait()
	}
	done := t._workerDone
	t._mu.Unlock()
	timer.Stop()

	if !done {
		return ErrAsyncWriterCloseTimeout
	}
	return t.lastWriteError()
}
