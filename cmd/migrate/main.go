package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/wib3/paysplit/migrations"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	count, err := migrate(ctx, strings.TrimSpace(os.Getenv("DATABASE_URL")))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("PostgreSQL migrations complete (%d applied)\n", count)
}

func migrate(ctx context.Context, dsn string) (int, error) {
	if dsn == "" {
		return 0, errors.New("DATABASE_URL is required")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return 0, errors.New("configure PostgreSQL: check DATABASE_URL")
	}
	defer db.Close()

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return 0, errors.New("configure PostgreSQL migration lock")
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.SQL, goose.WithSessionLocker(locker))
	if err != nil {
		return 0, errors.New("configure embedded PostgreSQL migrations")
	}
	applied, err := provider.Up(ctx)
	if err != nil {
		var pgError *pgconn.PgError
		if errors.As(err, &pgError) {
			return 0, fmt.Errorf("apply PostgreSQL migrations: SQLSTATE %s", pgError.Code)
		}
		return 0, errors.New("apply PostgreSQL migrations: check database connectivity and migrations")
	}
	return len(applied), nil
}
