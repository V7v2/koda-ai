# Contributing to Koda

Thank you for your interest in contributing to Koda!

## Local Development

1. Clone this repository.
2. Copy `.env.example` to `.env` and add only the provider API keys you need for local testing. Never commit `.env`.
3. Run tests:
   ```bash
   go test ./...
   ```
4. Build the binary:
   ```bash
   go build ./cmd/koda
   ```

## Guidelines

- Keep changes minimal, focused, and tested.
- Run `go test ./...` and `go build ./cmd/koda` before opening a pull request.
- Never commit API keys, tokens, `.env` files, or private data.
- For new provider adapters, implement `provider.ProviderAdapter` in `internal/provider/` and add unit tests.
