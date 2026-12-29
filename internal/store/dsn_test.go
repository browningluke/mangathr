package store

import (
	"testing"

	"github.com/lib/pq"

	"github.com/browningluke/mangathr/v3/internal/config"
)

func TestPgDSNQuotes(t *testing.T) {
	p := config.Default().Database.Postgres
	p.Password = `a b'c\`
	if _, err := pq.NewConnector(pgDSN(p, "my db")); err != nil {
		t.Fatal(err)
	}
}
