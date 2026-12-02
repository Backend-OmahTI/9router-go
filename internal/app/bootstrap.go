package app

import (
	"context"

	"9router/proxy/internal/bootstrap"
	"9router/proxy/internal/db"
)

// RunBootstrap provisions the upstream node and teammate keys declared in the
// environment. It is wired as an fx.Invoke so it runs once during startup, after
// the database module has created the schema and sealed any plaintext
// credentials, and before the HTTP server begins accepting traffic.
func RunBootstrap(repo *db.Repo) {
	bootstrap.RunFromEnv(context.Background(), repo)
}
