<!-- TEMPLATE (EN) BEGIN: BADGES -->

[![GitHub Workflow Status (branch)](https://img.shields.io/github/actions/workflow/status/yylego/ratelimit/release.yml?branch=main&label=BUILD)](https://github.com/yylego/ratelimit/actions/workflows/release.yml?query=branch%3Amain)
[![GoDoc](https://pkg.go.dev/badge/github.com/yylego/ratelimit)](https://pkg.go.dev/github.com/yylego/ratelimit)
[![Coverage Status](https://img.shields.io/coveralls/github/yylego/ratelimit/main.svg)](https://coveralls.io/github/yylego/ratelimit?branch=main)
[![Supported Go Versions](https://img.shields.io/badge/Go-1.25%2B-lightgrey.svg)](https://go.dev/)
[![GitHub Release](https://img.shields.io/github/release/yylego/ratelimit.svg)](https://github.com/yylego/ratelimit/releases)
[![Go Report Card](https://goreportcard.com/badge/github.com/yylego/ratelimit)](https://goreportcard.com/report/github.com/yylego/ratelimit)

<!-- TEMPLATE (EN) CLOSE: BADGES -->

# ratelimit

In-process rate limits with independent request groups.

---

<!-- TEMPLATE (EN) BEGIN: LANGUAGE NAVIGATION -->

## CHINESE README

[中文说明](README.zh.md)

<!-- TEMPLATE (EN) CLOSE: LANGUAGE NAVIGATION -->

## Features

- **Sliding Window**: Counts requests within a configurable window, precise QPS enforcement
- **Independent Limits**: Each request name has its own rate limit
- **Auto Eviction**: Idle keys are cleaned up to prevent unbounded RAM usage
- **Batch Sweep**: `SetSweepBatch` caps the nodes evicted in one sweep
- **Key Reset and Cap**: `Delete` drops one key's count; `SetMaxKeys` caps the tracked keys
- **Background Sweep**: Goroutine-based sweep via `StartSweepGoroutine` / `CloseSweepGoroutine`
- **Concurrent Access**: A mutex protects the map and heap; each limit has its own mutex

## Installation

```bash
go get github.com/yylego/ratelimit
```

## Usage

```go
package main

import (
    "fmt"
    "time"
    "github.com/yylego/ratelimit"
)

func main() {
    // each request name permits 1000 requests within one second
    gp := ratelimit.NewGroup(1000, time.Second)

    // check if request is allowed
    if gp.Allow("hot_name") {
        fmt.Println("request accepted")
    } else {
        fmt.Println("rate limited")
    }

    // each request name permits 100 requests within one minute
    gp2 := ratelimit.NewGroup(100, time.Minute)
    gp2.Allow("some_name")
}
```

## Design

### Sliding Window

Each `Limiter` maintains a sorted slice of request timestamps (nanoseconds). On each `Allow()`:

1. Find the first timestamp within the window via `sort.Search`, then trim expired entries
2. Check if count < threshold
3. Append current timestamp if within limit

### Auto Eviction

Idle keys are evicted via min-heap. Two modes:

- **Inline mode** (default): `Allow()` checks the heap top and removes expired nodes, up to `sweepBatch` at a time
- **Background mode**: `StartSweepGoroutine(tick)` launches a dedicated goroutine that sweeps on a fixed tick. `Allow()` skips inline sweep in this mode. `CloseSweepGoroutine()` stops it and switches back

Each background run retains its own stop channel, so restarting sweep does not attach an old goroutine to the new run. `StartSweepGoroutine` returns an error when tick <= 0; a positive tick starts sweep, and starting an active sweep again succeeds without changing it.

Map and heap are 1:1, no duplicate nodes.

### Key Reset and Cap

`Delete(key)` drops the key's count, so its next request starts over, e.g. once a password reset proves the account owner. `SetMaxKeys(n)` caps the tracked keys: once full, a new key is rejected and existing keys keep counting. The cap never evicts old keys, since evicting would let a flood of new names push out a key under limit. In inline mode expired keys are swept before a new key is judged; in background mode they keep their slots until the next tick sweeps them. Zero or a negative n means no cap, the default.

### Concurrence

- `Group` holds its mutex while accessing the map and heap, then releases it and calls `Limiter.Allow()`
- Each `Limiter` uses its own `sync.Mutex` — rate checks on distinct names can run at the same time

## API

| Type      | Method                                    | Description                                    |
| --------- | ----------------------------------------- | ---------------------------------------------- |
| `Group`   | `NewGroup(threshold, window)`             | Create independent rate limits                 |
| `Group`   | `Allow(key) bool`                         | Check if request is within limit               |
| `Group`   | `SetSweepBatch(n)`                        | Cap evictions in one sweep                     |
| `Group`   | `SetMaxKeys(n)`                           | Cap tracked keys, rejecting new keys once full |
| `Group`   | `Delete(key)`                             | Drop one key's count                           |
| `Group`   | `KeysCount() int`                         | Count tracked keys                             |
| `Group`   | `StartSweepGoroutine(tick) error`         | Start background sweep with a positive tick    |
| `Group`   | `CloseSweepGoroutine()`                   | Close background sweep, switch back to inline  |
| `Limiter` | `NewLimiter(threshold)`                   | Create a rate limit (1s window)                |
| `Limiter` | `NewLimiterWithWindow(threshold, window)` | Create a rate limit (custom window)            |
| `Limiter` | `Allow() bool`                            | Check if request is within limit               |

---

<!-- TEMPLATE (EN) BEGIN: STANDARD PROJECT FOOTER -->
<!-- VERSION 2025-11-25 03:52:28.131064 +0000 UTC -->

## 📄 License

MIT License - see [LICENSE](LICENSE).

---

## 💬 Contact & Feedback

Contributions are welcome! Report bugs, suggest features, and contribute code:

- 🐛 **Mistake reports?** Open an issue on GitHub with reproduction steps
- 💡 **Fresh ideas?** Create an issue to discuss
- 📖 **Documentation confusing?** Report it so we can improve
- 🚀 **Need new features?** Share the use cases to help us understand requirements
- ⚡ **Performance issue?** Help us optimize through reporting slow operations
- 🔧 **Configuration problem?** Ask questions about complex setups
- 📢 **Follow project progress?** Watch the repo to get new releases and features
- 🌟 **Success stories?** Share how this package improved the workflow
- 💬 **Feedback?** We welcome suggestions and comments

---

## 🔧 Development

New code contributions, follow this process:

1. **Fork**: Fork the repo on GitHub (using the webpage UI).
2. **Clone**: Clone the forked project (`git clone https://github.com/yourname/repo-name.git`).
3. **Navigate**: Navigate to the cloned project (`cd repo-name`)
4. **Branch**: Create a feature branch (`git checkout -b feature/xxx`).
5. **Code**: Implement the changes with comprehensive tests
6. **Testing**: (Golang project) Ensure tests pass (`go test ./...`) and follow Go code style conventions
7. **Documentation**: Update documentation to support client-facing changes
8. **Stage**: Stage changes (`git add .`)
9. **Commit**: Commit changes (`git commit -m "Add feature xxx"`) ensuring backward compatible code
10. **Push**: Push to the branch (`git push origin feature/xxx`).
11. **PR**: Open a merge request on GitHub (on the GitHub webpage) with detailed description.

Please ensure tests pass and include relevant documentation updates.

---

## 🌟 Support

Welcome to contribute to this project via submitting merge requests and reporting issues.

**Project Support:**

- ⭐ **Give GitHub stars** if this project helps you
- 🤝 **Share with teammates** and (golang) programming friends
- 📝 **Write tech blogs** about development tools and workflows - we provide content writing support
- 🌟 **Join the ecosystem** - committed to supporting open source and the (golang) development scene

**Have Fun Coding with this package!** 🎉🎉🎉

<!-- TEMPLATE (EN) CLOSE: STANDARD PROJECT FOOTER -->
