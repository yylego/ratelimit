<!-- TEMPLATE (EN) BEGIN: BADGES -->

[![GitHub Workflow Status (branch)](https://img.shields.io/github/actions/workflow/status/yylego/ratelimit/release.yml?branch=main&label=BUILD)](https://github.com/yylego/ratelimit/actions/workflows/release.yml?query=branch%3Amain)
[![GoDoc](https://pkg.go.dev/badge/github.com/yylego/ratelimit)](https://pkg.go.dev/github.com/yylego/ratelimit)
[![Coverage Status](https://img.shields.io/coveralls/github/yylego/ratelimit/main.svg)](https://coveralls.io/github/yylego/ratelimit?branch=main)
[![Supported Go Versions](https://img.shields.io/badge/Go-1.25%2B-lightgrey.svg)](https://go.dev/)
[![GitHub Release](https://img.shields.io/github/release/yylego/ratelimit.svg)](https://github.com/yylego/ratelimit/releases)
[![Go Report Card](https://goreportcard.com/badge/github.com/yylego/ratelimit)](https://goreportcard.com/report/github.com/yylego/ratelimit)

<!-- TEMPLATE (EN) CLOSE: BADGES -->

# ratelimit

Limit the times each key (an account, an IP) can do something within a time window, and know how much time remains before the next attempt can pass. The counts live in the RAM of one process.

---

<!-- TEMPLATE (EN) BEGIN: LANGUAGE NAVIGATION -->

## CHINESE README

[中文说明](README.zh.md)

<!-- TEMPLATE (EN) CLOSE: LANGUAGE NAVIGATION -->

## Features

- **Sliding Window**: At most N requests within each stretch of the window, with no burst at the edge of two windows
- **Independent Limits**: Each key has its own count
- **Known Wait**: `AllowWait` tells a rejected request how much time remains before there is room
- **Auto Cleanup**: Expired keys are removed as requests come in, with nothing more to start
- **Key Reset and Cap**: `Delete` drops one key's count; `SetMaxKeys` caps the tracked keys
- **Concurrent Use**: Safe to use from multiple goroutines

## Scope

- **One process**: The counts are not shared. With 4 processes running, a key gets 4 times the limit.
- **Lost on restart**: A restart clears each count.

When the count has to survive a restart, and when processes need to share it, keep it in a database such as Redis.

## Installation

```bash
go get github.com/yylego/ratelimit
```

## Usage

### Limit Each Key

```go
package main

import (
    "fmt"
    "time"

    "github.com/yylego/ratelimit"
)

func main() {
    // each IP can send 3 requests within one second
    group, err := ratelimit.NewGroup(3, time.Second)
    if err != nil {
        panic(err)
    }

    for range 5 {
        if group.Allow("192.0.2.1") {
            fmt.Println("accepted")
        } else {
            fmt.Println("rejected")
        }
    }
}
```

Keep one group for the whole program: creating a new one on each request restarts each count from zero.

`NewGroup` returns an error when the threshold is not positive, and when the window is below 1ms, since that comes from a missing unit: `NewGroup(3, 60)` means 60 nanoseconds, so write `60*time.Second`.

### Limit Sign-In Attempts

```go
package main

import (
    "fmt"
    "math"
    "time"

    "github.com/yylego/ratelimit"
)

func main() {
    // each account can be tried 3 times within 15 minutes
    group, err := ratelimit.NewGroup(3, 15*time.Minute)
    if err != nil {
        panic(err)
    }

    for range 5 {
        // ask ahead of checking the password, so concurrent guesses cannot slip through
        if wait, ok := group.AllowWait("alice"); !ok {
            fmt.Printf("too many attempts, come back in %.0f minutes\n", math.Ceil(wait.Minutes()))
            continue
        }
        fmt.Println("check the password")
    }
}
```

- An accepted request takes one attempt, including a sign-in with the correct password.
- A rejected request takes none, so trying again and again does not extend the wait.
- The wait is as of this moment: requests that come in between can take the room first.
- Round the wait up. In an HTTP response: `w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))`.
- Giving back one attempt, and asking without taking one, are not provided: asking first and counting second lets concurrent guesses slip through. Choose a threshold that leaves room for correct sign-ins.

### Limit One Thing

Use a `Limiter` when there is just one thing to limit, such as the messages coming from one connection. It is released along with the connection.

```go
package main

import (
    "fmt"

    "github.com/yylego/ratelimit"
)

func main() {
    // 20 messages within one second; NewLimiterWithWindow takes a custom window
    limiter, err := ratelimit.NewLimiter(20)
    if err != nil {
        panic(err)
    }
    fmt.Println(limiter.Allow())
}
```

## Design

### Sliding Window

Each key keeps the time of each accepted request within the window, 8 bytes each. A key at a threshold of 1000 takes about 8 KB, and 100,000 such keys take about 800 MB, so mind the RAM usage when both the threshold and the count of keys are big.

The time comes from the monotonic clock, so changing the system clock does not affect the limits.

### Cleanup of Expired Keys

A key expires once a whole window passes without a request on it, rejected ones included. Each `Allow` and `AllowWait` removes the expired keys first, so most programs have nothing to do here. Two settings are at hand when needed:

- `SetSweepBatch(n)` caps the keys removed at one time, so a single request does not spend much time on a huge pile of expired keys. Zero / negative means no cap, the default.
- `StartSweepGoroutine(tick)` moves the cleanup to a background goroutine. Use it when the RAM has to be released while no requests come in. Run `CloseSweepGoroutine()` once the group is no more in use.

### Key Reset

`Delete(key)` drops the key's count, so its next request counts from zero, e.g. once a password reset proves who owns the account.

It drops the attempts of each source. When the key is an account, avoid a `Delete` on each sign-in: it also gives a fresh limit to someone guessing the password.

### Key Cap

`SetMaxKeys(n)` caps the tracked keys: once the cap is reached, a new key is rejected and existing keys keep counting. Zero / negative means no cap, the default.

- The cap does not evict old keys, since evicting would let a flood of new names push out a key that is being limited.
- The cost: when outsiders can make up keys, such as account names, a flood of them uses up the cap, and then new keys of honest users are rejected too. Put a check such as a captcha ahead of it, and choose a cap with ample room beyond the count of keys in common use.

### IP as the Key

Behind a reverse proxy, the remote address is the one of the proxy, and then visitors share one count. Take the address from the headers that the proxy sets, and trust these headers just when the request comes from that proxy, since outsiders can forge them.

## API

| Type      | Function                                                    | Description                                           |
| --------- | ----------------------------------------------------------- | ----------------------------------------------------- |
| `Group`   | `NewGroup(threshold, window) (*Group, error)`               | Create a group where each key has its own limit       |
| `Group`   | `Allow(key) bool`                                           | Check if the key has room, and take one when it has   |
| `Group`   | `AllowWait(key) (time.Duration, bool)`                      | `Allow`, with the wait when rejected                  |
| `Group`   | `Delete(key)`                                               | Drop one key's count                                  |
| `Group`   | `SetMaxKeys(n)`                                             | Cap tracked keys, rejecting new keys once reached     |
| `Group`   | `SetSweepBatch(n)`                                          | Cap the expired keys removed at one time              |
| `Group`   | `StartSweepGoroutine(tick) error`                           | Remove expired keys in a background goroutine         |
| `Group`   | `CloseSweepGoroutine()`                                     | Close that goroutine                                  |
| `Group`   | `KeysCount() int`                                           | Count tracked keys, with expired ones not yet removed |
| `Limiter` | `NewLimiter(threshold) (*Limiter, error)`                   | Create one limit with a 1-second window               |
| `Limiter` | `NewLimiterWithWindow(threshold, window) (*Limiter, error)` | Create one limit with a custom window                 |
| `Limiter` | `Allow() bool`                                              | Check if there is room, and take one when there is    |
| `Limiter` | `AllowWait() (time.Duration, bool)`                         | `Allow`, with the wait when rejected                  |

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
5. **Code**: Implement the changes, with tests on the main use cases
6. **Testing**: (Golang project) Ensure tests pass (`go test ./...`) and follow Go code style conventions
7. **Documentation**: Update documentation to support client-facing changes
8. **Stage**: Stage changes (`git add .`)
9. **Commit**: Commit changes (`git commit -m "Add feature xxx"`)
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
