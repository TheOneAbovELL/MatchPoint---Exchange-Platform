# Linux / WSL targets. On Windows use .\matchpoint.ps1 instead.
SHELL := /bin/bash
ENV := source infrastructure/scripts/env.sh &&

.PHONY: toolchain proto build test test-engine test-sanitize test-api test-web lint up down status bench docker-up docker-down

toolchain:
	bash infrastructure/scripts/bootstrap-toolchain.sh

proto:
	bash infrastructure/scripts/gen-proto.sh

build:
	bash infrastructure/scripts/native.sh build

test-engine:
	bash infrastructure/scripts/build-engine.sh test
	$(ENV) ctest --test-dir $$MP_HOME/build/engine-test --output-on-failure

test-sanitize:
	bash infrastructure/scripts/build-engine.sh sanitize
	$(ENV) ctest --test-dir $$MP_HOME/build/engine-sanitize --output-on-failure

test-api:
	$(ENV) go test ./apps/... ./tests/...

test-web:
	cd apps/web && npm run lint && npm run typecheck && npm test

test: test-engine test-sanitize test-api

lint:
	$(ENV) test -z "$$(gofmt -l apps tests database)" && go vet ./...

up:
	bash infrastructure/scripts/native.sh up

down:
	bash infrastructure/scripts/native.sh down

status:
	bash infrastructure/scripts/native.sh status

bench:
	bash infrastructure/scripts/bench.sh

docker-up:
	bash infrastructure/scripts/init-env.sh
	docker compose up -d --build --wait

docker-down:
	docker compose down
