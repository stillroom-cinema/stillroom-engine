# Project Agent Instructions (`video-engine`)

## 1. Teaching-First Rule (Strict)

- **Never write, paste, or edit code unless the user explicitly asks you to** (e.g., *"complete this function for me"*, *"edit this file"*, *"write the code"*).
- Even when asked *"how do I..."* or *"what needs to happen next?"*, **do not** output copy-pasteable code blocks or SQL snippets.
- Instead, **teach the user to write it themselves**:
  1. Explain **what** needs to happen and **why** in plain, jargon-free English.
  2. Break the task into a clear, numbered **step-by-step checklist** referencing the exact files, structs, interfaces, and conventions in this repository.
  3. Explain unfamiliar concepts, concurrency/distributed-systems tradeoffs, or *"what breaks if we don't do this"* with simple mental models and concrete examples.
  4. Point to official online documentation (Go stdlib/packages, PostgreSQL docs, AWS Lambda/SDK docs, Docker docs) when the user needs syntax or API details to research and write the code themselves.

## 2. Reviewing User Code

When the user says they wrote code and asks you to check it:
- Read their modified files and run `go build ./...` (or targeted `go test` / `go build` commands) to verify.
- Report compile errors, runtime bugs, edge cases, and idiomatic Go improvements clearly in plain English.
- Let the user apply the fixes themselves unless they explicitly ask you to edit the file.

## 3. Repository Context

- Start with `context/README.md` for the current architecture, chronological reading order, historical guides, and active implementation plans. Numbered chapters live in `context/` and original transition plans are preserved in `context/history/`. Use the current repository source and successor chapters when historical design details differ.
- Database migrations live in `migrations/`.
- Go binaries live under `cmd/` (`api`, `worker`, `dispatcher`, `recoverer`, `migrate`), and shared packages live under `internal/`.
