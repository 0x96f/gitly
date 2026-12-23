.PHONY: dev-backend dev-web build build-backend build-web test test-backend typecheck-web migrate admin

DATA_DIR ?= $(CURDIR)/data

dev-backend:
	cd backend && GITLY_DATA_DIR="$(DATA_DIR)" go run ./cmd/gitly serve

dev-web:
	cd web && bun run dev

build: build-backend build-web

build-backend:
	cd backend && mkdir -p bin && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gitly ./cmd/gitly

build-web:
	cd web && bun run build

test: test-backend typecheck-web

test-backend:
	cd backend && go test ./...

typecheck-web:
	cd web && bun run typecheck

migrate:
	cd backend && GITLY_DATA_DIR="$(DATA_DIR)" go run ./cmd/gitly migrate

admin:
	cd backend && GITLY_DATA_DIR="$(DATA_DIR)" go run ./cmd/gitly admin create \
		$(if $(USERNAME),--username "$(USERNAME)") \
		$(if $(EMAIL),--email "$(EMAIL)") \
		$(if $(PASSWORD),--password "$(PASSWORD)") \
		$(if $(DISPLAY_NAME),--display-name "$(DISPLAY_NAME)") \
		$(ARGS)
