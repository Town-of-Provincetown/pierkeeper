.PHONY: db-up db-down migrate seed sqlc gen-go gen-ts generate schema test-backend dev-api dev-web

db-up:
	docker compose up -d db

db-down:
	docker compose down

migrate:
	cd backend && go run ./cmd/migrate

seed:
	psql "$$DATABASE_URL" -f backend/seed/seed.sql

sqlc:
	cd backend && sqlc generate

gen-go:
	cd backend && go generate ./...

gen-ts:
	pnpm gen:ts

generate: gen-go sqlc gen-ts

# schema writes backend/internal/db/schema.sql from a fresh database built from the
# migrations. Run it after adding or changing a migration, and commit the file. Needs PostGIS:
# Docker, or HARBOR_TEST_DATABASE_URL. Then it redraws the Schema page (web/schema-map/), which
# stops and names a new table that has no words in web/schema-map/words.json.
schema:
	cd backend && UPDATE_SCHEMA=1 go test ./internal/db/ -run '^TestSchemaFile$$' -count=1 -v | grep -E 'wrote|FAIL|ok'
	pnpm --filter web schema-map

test-backend:
	cd backend && go test ./... -timeout 300s

dev-api:
	cd backend && go run ./cmd/server

dev-web:
	pnpm --filter web dev
