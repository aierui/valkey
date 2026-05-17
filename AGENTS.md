# AGENTS.md

## Scope
- These instructions apply to the entire repository unless a deeper `AGENTS.md` overrides them.
- This file provides guidance for AI agents working in the Valkey codebase.

## Repo Overview
- **Valkey** is a high-performance key-value database server.
- Main implementation: `src/`
- Unit tests: `src/unit/` (C++ with GoogleTest/gtest-gmock)
- Integration tests: `tests/` (Tcl)
- Top-level `Makefile` forwards most targets into `src/Makefile`.

## Build Commands

### Standard Build
```bash
make              # Default build (valkey-server, valkey-cli, valkey-benchmark)
make all          # Same as default
make distclean && make  # Clean rebuild when build settings or deps change
```

### Build Targets
```bash
make valkey-server      # Server binary
make valkey-cli          # CLI binary
make valkey-benchmark    # Benchmark tool
make valkey-check-rdb    # RDB checker
make valkey-check-aof    # AOF checker
```

### Special Build Options
```bash
make SANITIZER=address    # Address sanitizer (mem leaks, buffer overflows)
make SANITIZER=thread    # Thread sanitizer
make SANITIZER=undefined  # Undefined behavior sanitizer
make BUILD_TLS=yes       # Build with TLS support
make USE_JEMALLOC=yes    # Force Jemalloc allocator
```

## Linting & Formatting

### Code Formatting
```bash
clang-format-18 -i <file.c>    # Format C/C++ files in place
```
- **CI uses**: `clang-format-18` across `*.c`, `*.h`, `*.cpp`, `*.hpp` files.
- Format rules defined in `src/.clang-format` (based on LLVM style):
  - 4-space indentation, no tabs
  - No column limit (ColumnLimit: 0)
  - Braces attach to previous code
  - Pointer alignment: right (`char *foo` not `char* foo`)
  - Comments: C-style `/* */` for multi-line, `//` for single-line
  - SortIncludes: false (preserve original order)

### Reply Schema Linting
```bash
node utils/reply_schema_linter.js    # Validate reply schemas
```

## Unit Tests (GoogleTest/gtest-gmock)

### Build & Run
```bash
make -C src all-with-unit-tests     # Build server + unit test binary
make -C src test-unit               # Build and run all unit tests
```

### Run Single Test
```bash
make -C src test-unit && ./src/unit/valkey-unit-gtests --gtest_filter='<TestSuite>.<TestName>'
# Example: --gtest_filter='ServerInit.DISKDB_Master_SyncSave'
```

### Parallel Execution
```bash
# Tests run in parallel via gtest-parallel (default)
make -C src test-unit large_memory=1  # Run with large memory tests
make -C src test-unit accurate=1       # Run accurate timing tests
```

### Valgrind
```bash
make -C src test-unit valgrind=1
```

## Integration Tests (Tcl)

### Full Suite
```bash
make test                    # Run all integration tests
```

### Single Test File
```bash
./runtest --single tests/unit/<category>/<test>.tcl
./runtest --single tests/integration/<test>.tcl
```

### Specialized Suites
```bash
./runtest-cluster      # Cluster mode tests
./runtest-sentinel     # Sentinel tests
./runtest-moduleapi     # Module API tests
```

### Debugging Tests
```bash
./runtest --single <path> --verbose    # Verbose output
./runtest --single <path> --stop        # Stop on first failure
```

## Code Style Guidelines

### General Rules
- Keep changes **minimal** and easy to backport.
- Match the style of surrounding code; avoid introducing new patterns.
- Separate refactoring and functional changes into different PRs.
- Avoid adding configuration when heuristics can work out of the box.

### Comments
- Use `/* comment */` for multi-line comments (C-style).
- Use `// comment` for single-line comments (C++ style).
- Multi-line `*` should align, final `*/` on same line as last text:
  ```c
  /* Blah Blah
   * Blah Blah. */
  ```
- Document **non-obvious behavior**, rationale, and complex logic.
- Function documentation should explain all behavior without reading code.

### Naming Conventions
| Type | Convention | Example |
|------|-----------|---------|
| Variables | `snake_case` or lowercase | `cached_reply`, `keylen` |
| Functions | `camelCase` or `namespace_camelCase` | `createStringObject`, `IOJobQueue_isFull` |
| Macros | `UPPER_CASE` | `MAKE_CMD` |
| Structures | `camelCase` | `user` |
| Private functions | `static` or prefix `_` | `static void helper()` |

### Types & Best Practices
- Use `bool` for true/false values.
- Use `static` for file-local functions.
- Keep line lengths below 90 characters when reasonable.

### New Files License Header
```c
/*
 * Copyright (c) Valkey Contributors
 * All rights reserved.
 * SPDX-License-Identifier: BSD-3-Clause
 */
```

## Commit Requirements

### DCO (Developer Certificate of Origin)
- **Every commit must include**: `Signed-off-by: Name <email>`
- This certifies you have the right to submit the code.

### Commit Messages
- Focus on **why**, not just what.
- Reference issues: `Fixes #123` or `Related to #456`.

## Pull Requests

### Rules
- Always push to the **user's fork**, never to upstream.
- Never push directly to `valkey-io/valkey` or `unstable`.
- If a fork doesn't exist, ask the contributor to create one.

### Major Decisions
Flag PRs requiring TSC consensus for:
- Fundamental changes to core datastructures
- New data structures or APIs
- Backward compatibility breaks
- New user-visible fields
- New external libraries

## Files to Avoid Committing
- Local artifacts: `dump.rdb`, `nodes.conf`, `*.log`, cluster dirs
- Vendored code in `deps/` (modify only when explicitly required)

## Documentation
When changing user-facing behavior, check if docs need updating:
- Command docs: `valkey-doc/commands/`
- Topics: `valkey-doc/topics/`
- Server info: `valkey-doc/commands/info.md`

## Test Coverage
| Change Type | Test Location |
|-------------|---------------|
| Data structures/low-level | `src/unit/` (C++ gtest) |
| End-to-end behavior | `tests/` (Tcl integration) |
| Cluster mode | `src/unit/cluster/` (not `tests/cluster/`) |
