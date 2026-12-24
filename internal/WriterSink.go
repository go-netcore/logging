// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"io"
	"reflect"
	"sync"
)

// writerSink 将共享同一 io.Writer 实例的异步写入串行化。
type writerSink struct {
	_mu   sync.Mutex
	_refs int // 由 writerSinkRegistry._mu 保护
}

// writeAll 在 sink 锁内完成一条记录的完整写入，panic 时也会自动释放锁。
func (t *writerSink) writeAll(writer io.Writer, buffer []byte) error {
	t._mu.Lock()
	defer t._mu.Unlock()
	return writeAsyncAll(writer, buffer)
}

// writerSinkRegistry 按 writer 实例维护共享 sink 和引用计数。
type writerSinkRegistry struct {
	_mu       sync.Mutex
	_sinks    map[io.Writer]*writerSink
	_fallback writerSink
}

// _writerSinks 保存当前存活的共享 sink；不可比较的 writer 共用进程级兜底锁。
var _writerSinks = &writerSinkRegistry{
	_sinks: make(map[io.Writer]*writerSink),
}

// acquire 返回 writer 对应的共享 sink，并为可比较的 writer 增加引用计数。
// 不可比较的 writer 无法安全作为 map key，统一使用进程级兜底 sink。
func (t *writerSinkRegistry) acquire(writer io.Writer) *writerSink {
	if writer == nil || !reflect.ValueOf(writer).Comparable() {
		return &t._fallback
	}

	t._mu.Lock()
	defer t._mu.Unlock()

	if sink := t._sinks[writer]; sink != nil {
		sink._refs++
		return sink
	}

	sink := &writerSink{_refs: 1}
	t._sinks[writer] = sink
	return sink
}

// release 在 worker 完全退出后归还 sink；引用归零时移除映射，允许后续重建。
func (t *writerSinkRegistry) release(writer io.Writer, sink *writerSink) {
	if sink == nil || sink == &t._fallback {
		return
	}

	t._mu.Lock()
	defer t._mu.Unlock()

	sink._refs--
	if sink._refs <= 0 && t._sinks[writer] == sink {
		delete(t._sinks, writer)
	}
}
