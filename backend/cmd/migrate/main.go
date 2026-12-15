package main

import (
	"context"
	_ "embed"
	"log"
	"os"

	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/previewdb"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/towns"
)

//go:embed release-mode
var mode string

func main() {
	cfg := config.Load()
	if err := cfg.ConfigureDemo(); err != nil {
		log.Fatal(err)
	}
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		log.Fatal("DATABASE_URL is required")
	}
	ctx := context.Background()

	switch mode {
	case "rollback\n":
		if err := db.CheckRollback(ctx, url); err != nil {
			log.Fatal(err)
		}
		log.Println("rollback database compatibility verified")
		return
	case "release\n":
	default:
		log.Fatal("invalid release mode")
	}
	if err := db.RunMigrations(url); err != nil {
		log.Fatalf("migrations failed: %v", err)
	}
	log.Println("migrations applied")

	// In production the runtime app role must use a secret password, not migration
	// 0005's dev literal. If HARBOR_APP_DB_PASSWORD is set, rotate it (idempotent).
	if pw := os.Getenv("HARBOR_APP_DB_PASSWORD"); pw != "" {
		conn, err := pgx.Connect(ctx, url)
		if err != nil {
			log.Fatalf("rotate connect: %v", err)
		}
		defer conn.Close(ctx)
		if err := db.RotateAppRolePassword(ctx, conn, pw); err != nil {
			log.Fatalf("%v", err)
		}
		log.Println("rotated harbor_app password from HARBOR_APP_DB_PASSWORD")
	}

	// Every New England town (internal/towns). The import runs only when the embedded file
	// changed since the last deploy. It runs before the preview seed, which links the demo
	// municipalities to their towns. A failed import stops the deploy.
	tr, err := towns.SyncURL(ctx, url)
	if err != nil {
		log.Fatalf("towns import failed, the deploy stops: %v", err)
	}
	if tr.Changed {
		log.Printf("towns: imported %d towns (sha256 %s)", tr.Towns, tr.SHA256[:12])
	} else {
		log.Printf("towns: the data file did not change (%d towns); nothing to import", tr.Towns)
	}

	// A Railway PR environment starts with an empty database. Seed loads the demo data
	// into it once, after the migrations. Outside a PR environment it does nothing. A seed
	// error stops the deploy, so a preview never starts with half its data.
	if _, err := previewdb.Seed(ctx, previewdb.ConfigFromEnv()); err != nil {
		log.Fatalf("preview seed failed, the deploy stops: %v", err)
	}
}
