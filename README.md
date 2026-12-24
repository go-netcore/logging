# GO-NETCORE 泛型日志

[![Go Reference](https://pkg.go.dev/badge/github.com/go-netcore/logging.svg)](https://pkg.go.dev/github.com/go-netcore/logging)
[![Go 1.21+](https://img.shields.io/badge/Go-1.21%2B-00ADD8?logo=go&style=flat-square)](https://go.dev/dl/)
[![Apache-2.0 License](https://img.shields.io/badge/license-Apache--2.0-blue.svg?style=flat-square)](LICENSE)
[![Latest Tag](https://img.shields.io/github/v/tag/go-netcore/logging.svg?style=flat-square)](https://github.com/go-netcore/logging/tags)

<div align="left">

中文 | [English](README_EN.md)

</div>

`logging` 提供带泛型类型标识的日志器。`Logger[T]` 在每个日志记录前写入 `T` 的完整类型名，并复用 `github.com/go-netcore/core/logging` 的级别过滤和格式化能力。配置的 writer 默认由内部异步句柄接管：调用侧完成时间戳和格式化后立即入队；使用同一 writer 的 logger 共享一个队列和后台 worker，worker 将当前已入队记录批量写出，并串行执行目标 writer 的 I/O。

## 使用要求

- Go 1.21 或更高版本。
- `github.com/go-netcore/core v1.0.8` 或兼容版本。
- `github.com/go-netcore/ginject v1.0.7` 或兼容版本；仅在依赖注入路径中需要。

## 安装

```bash
go get github.com/go-netcore/logging@latest
```

## 快速开始

```go
package main

import (
	"bytes"
	"fmt"
	"time"

	"github.com/go-netcore/core"
	corelogging "github.com/go-netcore/core/logging"
	"github.com/go-netcore/logging"
)

type Service struct{}

func main() {
	var output bytes.Buffer

	options := core.New[corelogging.Options]()
	options.SetColor(false)
	options.SetLevel(corelogging.INFORMATION)
	options.SetWriter(&output)

	logger := core.New[*logging.Logger[Service]]()
	logger.CtorOptions(options)
	logger.Information("service started")
	if err := logger.Flush(time.Second); err != nil {
		panic(err)
	}

	fmt.Print(output.String())
}
```

输出包含时间、级别和完整类型名，例如：

```text
2026-12-06 14:00:00 [INFO] main/Service - service started
```

## 主要能力

- `Logger[T]` 实现 `ILogger[T]`，可直接作为依赖注入服务使用。
- `IAsyncLogger[T]` 在 `ILogger[T]` 之外暴露 `Flush`、`Close`、`CloseWithTimeout` 和 `LastError`，供需要管理异步生命周期的调用方使用；`Logger[T]` 同时实现 `core.IDisposable`，容器释放时会调用 `Dispose()`；`Dispose()` 幂等，等价于使用默认 5 秒超时的 `Close()`，并丢弃排空错误。
- `Information`、`Warning`、`Debug`、`Error` 是 `Log` 的便捷入口。
- `Log` 在格式化参数前检查级别；被禁用的日志不会执行 `fmt.Stringer` 等参数表达式。
- 未知级别在 `IsEnabled` 与各级写入方法中统一 panic。
- 泛型类型描述符按 logger 实例缓存，不会为每条日志重复反射。
- `CtorOptions` 支持设置最低级别、输出 writer、颜色和缓冲区大小。
- writer 默认异步写入，避免日志输出阻塞业务 goroutine。
- `Flush` 等待该 logger 此前入队的记录交给目标 writer；非正超时使用默认 5 秒，超时返回错误。它不调用目标 writer 的 `Flush`，也不保证 `bufio.Writer` 等内部缓冲落盘。共享 writer 按批写出时，`Flush` 以目标记录所在批次完成为界，同批并发入队的后续记录也可能先于返回完成。
- `Close` 使用默认 5 秒超时，`CloseWithTimeout` 可指定超时，非正超时同样使用默认 5 秒；两者只停止该 logger 继续入队并等待其已入队记录，同一 writer 上的其他 logger 不受影响，只有最后一个句柄关闭且队列排空后 worker 才退出。两者返回已保留的目标写入错误（若有）或关闭超时错误，且都不会关闭目标 writer（即使其实现 `io.Closer`）。
- `LastError` 返回已保留的目标 writer 或入队错误；成功写入不会清除已有错误，两类错误同时存在时返回组合错误。

## 配置与生命周期

`Ctor` 安装安全默认值；无论直接调用 `CtorOptions`，还是在 `Ctor` 之后调用，首次显式 `CtorOptions` 都会替换默认配置并生效，后续调用会被忽略。`ginject` 按构造参数选择构造函数；注入 `Options` 时直接调用 `CtorOptions`，不会先调用无参 `Ctor`。

logger 必须在首次并发使用前完成构造和配置。配置不是并发安全的，不得与日志写入同时进行。共享 logger 时应使用指针，首次使用后不得复制实例。

每个 logger 默认获得一个异步句柄；使用相同 writer 的 logger 共享一个队列和 worker。测试读取输出前应先调用 `Flush`；进程退出或服务停止前应调用 `Close`/`CloseWithTimeout`，否则队列中的日志可能丢失。由 DI 容器创建的 logger 会在 provider 或 scope 释放时通过 `core.IDisposable` 调用 `Dispose()`；`Dispose()` 幂等，等价于使用默认 5 秒超时的 `Close()`，并丢弃排空错误。`Flush` 的非正超时也使用默认 5 秒；它只保证该 logger 此前入队的记录已交给目标 writer，不会调用目标 writer 的 `Flush`，因此使用 `bufio.Writer` 等缓冲实现时仍需自行刷新。`Close` 默认等待 5 秒，只关闭当前 logger 的句柄，不会关闭其他 logger 的共享队列，也不会关闭目标 writer。默认共享队列容量为 8192 条、16 MiB，队列满时丢弃新记录，不阻塞调用方；worker 按当前已入队记录批量写入，不等待定时批量窗口，因此共享 writer 上的 `Flush`/`Close` 以目标记录所在批次完成为界，同批后续记录也可能一起完成。

## 并发

同一 logger 的并发写入由内部队列串行化，保持单 logger 内的 FIFO 顺序。多个 logger 如果使用同一个 `io.Writer` 实例，会按 writer 身份共享内部队列、worker 和 sink；同一共享队列内的记录按入队顺序批量写出，目标 writer 的写入会串行执行，避免非并发安全 writer 的数据竞争；不同 writer 实例仍相互独立。不同 writer 或队列重建周期之间不做全局顺序保证。

共享队列只覆盖 `Logger[T]` 的异步写入路径：不要绕过 logger 直接写同一 writer，也不要让同步 `core/logging.Logger` 与 `Logger[T]` 并发写同一非并发安全 writer。两个不同包装对象指向同一底层资源（例如两个 `bufio.Writer` 包同一个文件）无法自动识别，应共享同一个 writer 实例。动态值不可比较的 writer 会退化为独立队列并使用进程级互斥锁串行写入。一个慢 writer 会阻塞所有共享该 writer 的 logger。请求级 logger 应避免在高频路径重复创建和解析类型。

## 当前限制

- 日志写入失败不会返回给业务调用链，只能通过 `LastError` 查询。
- 异步队列的运行指标（`Dropped`、`Pending`、`PendingBytes`、`Capacity`）当前未通过公开 API 暴露；`LastError` 只保留最近一次目标写入和入队错误，不反映溢出淘汰次数。
- 不提供文件轮转、结构化字段、采样、脱敏或远程 sink。
- 异步队列容量与溢出策略当前使用内置默认值，尚未通过 `Logger` 暴露调优入口。
- 直接调用继承的 `LogCore` 仍执行级别过滤，但会使用调用方传入的 `core.Type`，不会复用 `Logger[T]` 的缓存前缀；普通业务应使用 `Log` 或便捷级别方法。
- 当前输出格式固定，不支持自定义 formatter 或字段编码。

## 文档

- [API 参考](https://pkg.go.dev/github.com/go-netcore/logging)
- [指南](https://doc.go-netcore.net/cn/logging)
- [源码仓库](https://github.com/go-netcore/logging)

## 许可证

本项目使用 [Apache License 2.0](LICENSE)。
