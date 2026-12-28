.PHONY: generate-backend check-generate preview-emails dev-backend dev-web build build-backend build-web test test-backend typecheck-web migrate admin deploy deploy-diff deploy-destroy

DATA_DIR ?= $(CURDIR)/data

dev-backend:
	cd backend && GITLY_DATA_DIR="$(DATA_DIR)" go run ./cmd/gitly serve

dev-web:
	cd web && bun run dev

build: build-backend build-web

generate-backend:
	cd backend && go tool templ generate

# Fails if the committed *_templ.go files are out of date.
check-generate: generate-backend
	@git diff --exit-code -- 'backend/**/*_templ.go' || { echo "Generated templ files are stale. Run make generate-backend and commit them."; exit 1; }
	@test -z "$$(git ls-files --others --exclude-standard -- 'backend/**/*_templ.go')" || { echo "Untracked generated templ files. Add them."; exit 1; }

# Renders every email with sample data into backend/build/emails/.
preview-emails: generate-backend
	cd backend && go run ./cmd/mail-preview -out build/emails

build-backend: generate-backend
	cd backend && mkdir -p bin && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gitly ./cmd/gitly

build-web:
	cd web && bun run build

test: test-backend typecheck-web

test-backend: generate-backend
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

deploy:
	./infra/scripts/deploy.sh deploy

deploy-diff:
	./infra/scripts/deploy.sh diff

deploy-destroy:
	./infra/scripts/deploy.sh remove
