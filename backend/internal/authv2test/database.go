package authv2test

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
)

func loopback(host string) bool { return host == "localhost" || host == "127.0.0.1" }

// FixtureConfig accepts a single explicitly local, disposable test database.
func FixtureConfig(dsn string) (*pgx.ConnConfig, error) {
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "postgres" || !loopback(u.Hostname()) ||
		!strings.HasPrefix(strings.TrimPrefix(u.Path, "/"), "ops_v2_ci_") ||
		u.RawQuery != "sslmode=disable" || u.Fragment != "" {
		return nil, fmt.Errorf("requires a local ops_v2_ci_* test database")
	}
	c, err := pgx.ParseConfig(dsn)
	if err != nil || !loopback(c.Host) || !strings.HasPrefix(c.Database, "ops_v2_ci_") ||
		len(c.Fallbacks) != 0 || c.TLSConfig != nil {
		return nil, fmt.Errorf("effective connection must select the local test database")
	}
	return c, nil
}

func CheckFixtureMarker(ctx context.Context, conn *pgx.Conn) error {
	var marker bool
	err := conn.QueryRow(ctx, "SELECT disposable FROM public.explorer_native_v2_fixture WHERE disposable").Scan(&marker)
	if err != nil || !marker {
		return fmt.Errorf("requires the initialized native V2 test database marker")
	}
	return nil
}
