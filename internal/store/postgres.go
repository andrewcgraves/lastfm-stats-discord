// Package store persists the links between Discord accounts and listening
// service accounts in Postgres.
package store

import (
	"context"
	"fmt"
	"sync"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/listens"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/trace"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// User links a Discord account to one listening account.
type User struct {
	DiscordID int64
	listens.Account
}

// Store reads and writes account links.
type Store interface {
	LinkUser(ctx context.Context, u User) error
	Users(ctx context.Context) ([]User, error)
}

// schema is safe to run any number of times.
const schema = `CREATE TABLE IF NOT EXISTS links (
	discord_id BIGINT PRIMARY KEY,
	service    TEXT NOT NULL CHECK (service IN ('lastfm', 'listenbrainz')),
	name       TEXT NOT NULL CHECK (name <> ''),
	linked_at  TIMESTAMPTZ NOT NULL DEFAULT now()
)`

// Postgres is a Postgres-backed Store. It creates its table on first use, so
// the database may be down when it is opened.
type Postgres struct {
	pool *pgxpool.Pool

	mu    sync.Mutex
	ready bool // the links table exists
}

// Open returns a store for the database at databaseURL. It does not connect:
// a database that is down only fails the calls made while it is down.
func Open(ctx context.Context, databaseURL string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parsing DATABASE_URL: %w", err)
	}
	return &Postgres{pool: pool}, nil
}

// Close closes every connection.
func (p *Postgres) Close() { p.pool.Close() }

// ensureSchema creates the links table once. A failure is not remembered, so
// the next call tries again.
func (p *Postgres) ensureSchema(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ready {
		return nil
	}
	if _, err := p.pool.Exec(ctx, schema); err != nil {
		return fmt.Errorf("creating links table: %w", err)
	}
	p.ready = true
	return nil
}

// Ping checks that the database is reachable and the links table exists.
func (p *Postgres) Ping(ctx context.Context) error {
	if err := p.ensureSchema(ctx); err != nil {
		return err
	}
	return p.pool.Ping(ctx)
}

// LinkUser creates or replaces the link for u.DiscordID, so linking another
// service drops the previous one.
func (p *Postgres) LinkUser(ctx context.Context, u User) (err error) {
	ctx, end := trace.Start(ctx, "store link user")
	defer func() { end(err) }()
	if err := p.ensureSchema(ctx); err != nil {
		return err
	}
	_, err = p.pool.Exec(ctx, `INSERT INTO links (discord_id, service, name) VALUES ($1, $2, $3)
		ON CONFLICT (discord_id) DO UPDATE SET service = excluded.service, name = excluded.name, linked_at = now()`,
		u.DiscordID, u.Service(), u.Name())
	if err != nil {
		return fmt.Errorf("saving link for %d: %w", u.DiscordID, err)
	}
	return nil
}

// Users returns every linked account, ordered by Discord ID.
func (p *Postgres) Users(ctx context.Context) (users []User, err error) {
	ctx, end := trace.Start(ctx, "store users")
	defer func() { end(err) }()
	if err := p.ensureSchema(ctx); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `SELECT discord_id, service, name FROM links ORDER BY discord_id`)
	if err != nil {
		return nil, fmt.Errorf("reading links: %w", err)
	}
	users, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (User, error) {
		var (
			id      int64
			service listens.Service
			name    string
		)
		if err := row.Scan(&id, &service, &name); err != nil {
			return User{}, err
		}
		// The table's CHECK constraints rule this error out. If it happens the
		// table is not the one this version made, so say so and stop.
		account, err := listens.NewAccount(service, name)
		if err != nil {
			return User{}, fmt.Errorf("link for %d: %w", id, err)
		}
		return User{DiscordID: id, Account: account}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading links: %w", err)
	}
	return users, nil
}

// Import adds the links of Discord accounts that have none yet, in one
// transaction, and returns how many it added. A link that already exists was
// made after the export, so it is kept, and running the same import again
// adds nothing.
func (p *Postgres) Import(ctx context.Context, users []User) (added int, err error) {
	if err := p.ensureSchema(ctx); err != nil {
		return 0, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after Commit
	for _, u := range users {
		tag, err := tx.Exec(ctx, `INSERT INTO links (discord_id, service, name) VALUES ($1, $2, $3)
			ON CONFLICT (discord_id) DO NOTHING`, u.DiscordID, u.Service(), u.Name())
		if err != nil {
			return 0, fmt.Errorf("importing link for %d: %w", u.DiscordID, err)
		}
		added += int(tag.RowsAffected())
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return added, nil
}
