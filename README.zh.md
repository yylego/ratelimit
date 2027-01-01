<!-- TEMPLATE (ZH) BEGIN: BADGES -->

[![GitHub Workflow Status (branch)](https://img.shields.io/github/actions/workflow/status/yylego/ratelimit/release.yml?branch=main&label=BUILD)](https://github.com/yylego/ratelimit/actions/workflows/release.yml?query=branch%3Amain)
[![GoDoc](https://pkg.go.dev/badge/github.com/yylego/ratelimit)](https://pkg.go.dev/github.com/yylego/ratelimit)
[![Coverage Status](https://img.shields.io/coveralls/github/yylego/ratelimit/main.svg)](https://coveralls.io/github/yylego/ratelimit?branch=main)
[![Supported Go Versions](https://img.shields.io/badge/Go-1.25%2B-lightgrey.svg)](https://go.dev/)
[![GitHub Release](https://img.shields.io/github/release/yylego/ratelimit.svg)](https://github.com/yylego/ratelimit/releases)
[![Go Report Card](https://goreportcard.com/badge/github.com/yylego/ratelimit)](https://goreportcard.com/report/github.com/yylego/ratelimit)

<!-- TEMPLATE (ZH) CLOSE: BADGES -->

# ratelimit

限制每个键（如账号、IP）在一段时间内最多能做几次，被拒绝时说出还要等多久。计数放在单个进程的内存里。

---

<!-- TEMPLATE (ZH) BEGIN: LANGUAGE NAVIGATION -->

## 英文文档

[ENGLISH README](README.md)

<!-- TEMPLATE (ZH) CLOSE: LANGUAGE NAVIGATION -->

## 功能特性

- **滑动窗口**：任意一段窗口时长内最多放行 N 次，两个窗口的交界处也不会多放
- **各自计数**：每个键有自己的次数，互不影响
- **等待时长**：`AllowWait` 告诉被拒绝的请求，再过多久才有名额
- **自动清理**：过期的键顺手就清掉，不用另外启动
- **清除与上限**：`Delete` 清掉单个键的计数，`SetMaxKeys` 限制同时跟踪的键数
- **并发安全**：多个协程可以同时使用

## 适用边界

- **单个进程**：计数不共用。同时开 4 个进程，一个键就能用到 4 倍的次数。
- **重启清零**：程序一重启，所有计数重新开始。

计数需要在重启后保留，或者要在几个进程之间共用时，请放到 Redis 或数据库里。

## 安装

```bash
go get github.com/yylego/ratelimit
```

## 使用示例

### 按键限流

```go
package main

import (
    "fmt"
    "time"

    "github.com/yylego/ratelimit"
)

func main() {
    // 每个 IP 每秒最多 3 次请求
    group, err := ratelimit.NewGroup(3, time.Second)
    if err != nil {
        panic(err)
    }

    for range 5 {
        if group.Allow("192.0.2.1") {
            fmt.Println("放行")
        } else {
            fmt.Println("拒绝")
        }
    }
}
```

整个程序共用一个限流组：每来一个请求就新建一个的话，次数每次都从头算。

阈值不是正数、窗口不到 1 毫秒时，`NewGroup` 返回错误。窗口这么短，多半是漏写单位：`NewGroup(3, 60)` 的意思是 60 纳秒，要写成 `60*time.Second`。

### 登录限次

```go
package main

import (
    "fmt"
    "math"
    "time"

    "github.com/yylego/ratelimit"
)

func main() {
    // 每个账号 15 分钟内最多试 3 次
    group, err := ratelimit.NewGroup(3, 15*time.Minute)
    if err != nil {
        panic(err)
    }

    for range 5 {
        // 先占名额、再核对密码，同时发来的一批猜测才不会一起溜过去
        if wait, ok := group.AllowWait("alice"); !ok {
            fmt.Printf("尝试次数过多，请 %.0f 分钟后再试\n", math.Ceil(wait.Minutes()))
            continue
        }
        fmt.Println("核对密码")
    }
}
```

- 放行一次就用掉一次，密码正确的登录也算。
- 被拒绝的请求不计数，反复重试不会让等待变长。
- 时长按此刻计算：这段时间里别的请求可能先占掉名额。
- 时长要向上取整。写进 HTTP 响应头：`w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))`。
- 不提供「退还一次」和「只查询、不计数」：先查询、后计数，同时发来的一批猜测会一起溜过去。阈值定得宽一点，给正常登录留出次数。

### 单个对象

只管一个对象时直接用 `Limiter`，例如限制一条长连接发来的消息。连接断开，它也跟着回收。

```go
package main

import (
    "fmt"

    "github.com/yylego/ratelimit"
)

func main() {
    // 每秒 20 条消息；窗口长度要自定时用 NewLimiterWithWindow
    limiter, err := ratelimit.NewLimiter(20)
    if err != nil {
        panic(err)
    }
    fmt.Println(limiter.Allow())
}
```

## 设计

### 滑动窗口

每个键记着窗口内每次放行的时刻，一次占 8 字节。阈值 1000 的键用满时约占 8 KB，十万个这样的键约占 800 MB，所以阈值大、键又多时要留意内存。

计时用的是单调时钟，改动系统时间不影响限流。

### 过期键的清理

一个键满一个窗口没有请求（被拒绝的也算请求），就算过期。每次 `Allow` 和 `AllowWait` 都会顺手清掉过期的键，所以一般什么也不用做。有需要时，另有两项设置：

- `SetSweepBatch(n)` 限制一次最多清掉几个，免得过期的键堆得很多时，某一个请求花很久去清。零或负数表示不设上限，这也是默认值。
- `StartSweepGoroutine(tick)` 把清理交给后台协程。没有请求进来时也要把内存还回去，才需要它。限流组不再使用时，要调用 `CloseSweepGoroutine()`。

### 清除计数

`Delete(key)` 清掉这个键的计数，它的下一次请求重新开始计数，例如重置密码成功、证明是账号本人之后。

清掉的是所有来源的次数。键是账号时，不要每次登录成功都 `Delete`：正在猜密码的人也会重新得到全部次数。

### 键数上限

`SetMaxKeys(n)` 限制同时跟踪的键数：满员以后新键一律拒绝，旧键照常计数。零或负数表示不设上限，这也是默认值。

- 上限不会挤掉旧键：挤掉的话，换一批新名字就能把正在受限的键冲掉，让限流失效。
- 代价是：键由外人随手能编时（如账号名），有人灌满以后，正常用户的新键也会被拒绝。请在它前面加上验证码这类检查，上限也要比平时用到的键数高出很多。

### 用 IP 当键

前面有反向代理时，直接取到的是代理的地址，所有访客就共用一份次数。请从代理写入的请求头里取地址，并且只信任自己的代理发来的请求头，因为外人可以伪造它。

## 接口

| 类型      | 函数                                                        | 说明                               |
| --------- | ----------------------------------------------------------- | ---------------------------------- |
| `Group`   | `NewGroup(threshold, window) (*Group, error)`               | 创建限流组，每个键各自限流         |
| `Group`   | `Allow(key) bool`                                           | 检查这个键有没有名额，有就用掉一次 |
| `Group`   | `AllowWait(key) (time.Duration, bool)`                      | 同 `Allow`，被拒绝时给出要等多久   |
| `Group`   | `Delete(key)`                                               | 清掉单个键的计数                   |
| `Group`   | `SetMaxKeys(n)`                                             | 限制键数，满员以后拒绝新键         |
| `Group`   | `SetSweepBatch(n)`                                          | 限制一次最多清掉几个过期的键       |
| `Group`   | `StartSweepGoroutine(tick) error`                           | 由后台协程清理过期的键             |
| `Group`   | `CloseSweepGoroutine()`                                     | 关闭这个协程                       |
| `Group`   | `KeysCount() int`                                           | 统计跟踪的键数，含过期还没清掉的   |
| `Limiter` | `NewLimiter(threshold) (*Limiter, error)`                   | 创建单个限流器，窗口是 1 秒        |
| `Limiter` | `NewLimiterWithWindow(threshold, window) (*Limiter, error)` | 创建单个限流器，窗口长度自定       |
| `Limiter` | `Allow() bool`                                              | 检查有没有名额，有就用掉一次       |
| `Limiter` | `AllowWait() (time.Duration, bool)`                         | 同 `Allow`，被拒绝时给出要等多久   |

---

<!-- TEMPLATE (ZH) BEGIN: STANDARD PROJECT FOOTER -->
<!-- VERSION 2025-11-25 03:52:28.131064 +0000 UTC -->

## 📄 许可证类型

MIT 许可证 - 详见 [LICENSE](LICENSE)。

---

## 💬 联系与反馈

非常欢迎贡献代码！报告 BUG、建议功能、贡献代码：

- 🐛 **问题报告？** 在 GitHub 上提交问题并附上重现步骤
- 💡 **新颖思路？** 创建 issue 讨论
- 📖 **文档疑惑？** 报告问题，帮助我们完善文档
- 🚀 **需要功能？** 分享使用场景，帮助理解需求
- ⚡ **性能瓶颈？** 报告慢操作，协助解决性能问题
- 🔧 **配置困扰？** 询问复杂设置的相关问题
- 📢 **关注进展？** 关注仓库以获取新版本和功能
- 🌟 **成功案例？** 分享这个包如何改善工作流程
- 💬 **反馈意见？** 欢迎提出建议和意见

---

## 🔧 代码贡献

新代码贡献，请遵循此流程：

1. **Fork**：在 GitHub 上 Fork 仓库（使用网页界面）
2. **克隆**：克隆 Fork 的项目（`git clone https://github.com/yourname/repo-name.git`）
3. **导航**：进入克隆的项目（`cd repo-name`）
4. **分支**：创建功能分支（`git checkout -b feature/xxx`）
5. **编码**：实现您的更改，并给主要用法写测试
6. **测试**：（Golang 项目）确保测试通过（`go test ./...`）并遵循 Go 代码风格约定
7. **文档**：面向用户的更改需要更新文档
8. **暂存**：暂存更改（`git add .`）
9. **提交**：提交更改（`git commit -m "Add feature xxx"`）
10. **推送**：推送到分支（`git push origin feature/xxx`）
11. **PR**：在 GitHub 上打开 Merge Request（在 GitHub 网页上）并提供详细描述

请确保测试通过并包含相关的文档更新。

---

## 🌟 项目支持

非常欢迎通过提交 Merge Request 和报告问题来贡献此项目。

**项目支持：**

- ⭐ **给予星标**如果项目对您有帮助
- 🤝 **分享项目**给团队成员和（golang）编程朋友
- 📝 **撰写博客**关于开发工具和工作流程 - 我们提供写作支持
- 🌟 **加入生态** - 致力于支持开源和（golang）开发场景

**祝你用这个包编程愉快！** 🎉🎉🎉

<!-- TEMPLATE (ZH) CLOSE: STANDARD PROJECT FOOTER -->
