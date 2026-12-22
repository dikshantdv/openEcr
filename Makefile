.PHONY: build ui test vet notices up down logs

build: ui
	go build -o bin/openecr ./cmd/openecr

ui:
	cd web && npm ci --no-audit --no-fund && npm run build

test:
	go test ./...

vet:
	go vet ./...
	cd web && npm run typecheck

notices:
	cd web && npm ci --no-audit --no-fund
	go mod download
	node scripts/notices.mjs

up:
	docker compose up -d --build

down:
	docker compose down

logs:
	docker compose logs -f gateway registry scanner
