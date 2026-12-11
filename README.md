# GO-NETCORE 泛型日志

[![Go Reference](https://pkg.go.dev/badge/github.com/go-netcore/logging.svg)](https://pkg.go.dev/github.com/go-netcore/logging)
[![Go 1.21+](https://img.shields.io/badge/Go-1.21%2B-00ADD8?logo=go&style=flat-square)](https://go.dev/dl/)
[![Apache-2.0 License](https://img.shields.io/badge/license-Apache--2.0-blue.svg?style=flat-square)](LICENSE)
[![Latest Tag](https://img.shields.io/github/v/tag/go-netcore/logging.svg?style=flat-square)](https://github.com/go-netcore/logging/tags)

<div align="left">

中文 | [English](README_EN.md)

</div>

`logging` 提供带泛型类型标识的日志器。`GenericLogger[T]` 在每个日志记录前写入 `T` 的完整类型名，并复用 `github.com/go-netcore/core/logging` 的级别过滤和格式化能力。配置的 writer 默认由内部 `AsyncWriter` 接管：调用侧完成时间戳和格式化后立即入队，目标 writer 的 I/O 由单个后台 worker 串行执行。

## 使用要求

- Go 1.21 或更高版本。
- `github.com/go-netcore/core v1.0.4` 或兼容版本。
- `github.com/go-netcore/ginject v1.0.2` 或兼容版本；仅在依赖注入路径中需要。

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

	logger := core.New[*logging.GenericLogger[Service]]()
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

- `GenericLogger[T]` 实现 `ILogger[T]`，可直接作为依赖注入服务使用。
- `IAsyncLogger[T]` 在 `ILogger[T]` 之外暴露 `Flush`、`Close`、`CloseWithTimeout` 和 `LastError`，供需要管理异步生命周期的调用方使用。
- `Information`、`Warning`、`Debug`、`Error` 是 `Log` 的便捷入口。
- `Log` 在格式化参数前检查级别；被禁用的日志不会执行 `fmt.Stringer` 等参数表达式。
- 未知级别在 `IsEnabled` 与各级写入方法中统一 panic。
- 泛型类型描述符按 logger 实例缓存，不会为每条日志重复反射。
- `CtorOptions` 支持设置最低级别、输出 writer、颜色和缓冲区大小。
- writer 默认异步写入，避免日志输出阻塞业务 goroutine。
- `Flush` 等待此前入队的记录落盘；`Close`/`CloseWithTimeout` 停止 worker。
- `LastError` 返回目标 writer 或入队错误；两者同时存在时返回组合错误，可用 `errors.Is` 分别检查。

## 配置与生命周期

`Ctor` 安装安全默认值；`Ctor` 之后第一次调用 `CtorOptions` 会替换默认配置并生效，后续调用会被忽略。这一行为也覆盖 ginject 先调用无参构造、再调用 `CtorOptions` 的依赖注入路径。

logger 必须在首次并发使用前完成构造和配置。配置不是并发安全的，不得与日志写入同时进行。共享 logger 时应使用指针，首次使用后不得复制实例。

每个 logger 默认创建一个异步 writer。测试读取输出前应先调用 `Flush`；进程退出或服务停止前应调用 `Close`/`CloseWithTimeout`，否则队列中的日志可能丢失。默认队列容量为 8192 条、16 MiB，队列满时丢弃新记录，不阻塞调用方。

## 并发

同一 logger 的并发写入由内部锁保护，不会交错破坏单条记录。不同 logger 使用各自的 writer、级别和缓冲区，状态相互隔离。请求级 logger 应避免在高频路径重复创建和解析类型。

## 当前限制

- 日志写入失败不会返回给业务调用链，只能通过 `LastError` 查询。
- 不提供文件轮转、结构化字段、采样、脱敏或远程 sink。
- 异步队列容量与溢出策略当前使用内置默认值，尚未通过 `GenericLogger` 暴露调优入口。
- 直接调用继承的 `LogCore` 会绕过 `GenericLogger.Log` 的级别预过滤；普通业务应使用 `Log` 或便捷级别方法。
- 当前输出格式固定，不支持自定义 formatter 或字段编码。

## 文档

- [API 参考](https://pkg.go.dev/github.com/go-netcore/logging)
- [指南](https://doc.go-netcore.net/cn/logging)
- [源码仓库](https://github.com/go-netcore/logging)

## 许可证

本项目使用 [Apache License 2.0](LICENSE)。
