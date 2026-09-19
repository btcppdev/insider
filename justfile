set dotenv-load

default:
  @just --list

setup:
  npm ci

run:
  go run ./cmd/insider

test:
  go test ./...

check:
  make check

build:
  make build

mcp-playwright:
  mkdir -p target/playwright-mcp
  ./node_modules/.bin/playwright-mcp --browser=chrome --isolated --output-dir=target/playwright-mcp
