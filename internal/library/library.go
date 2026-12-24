// Package library is the app's domain logic: artists, albums, producers, songs, settings
// and the import workflow.
package library

import (
	"database/sql"
	"errors"
	"runtime"
	"time"

	"leaks-manager/internal/models"
)

var errNotImplemented = errors.New("library: not implemented")

// Library is safe for concurrent use.
type Library struct {
	db         *sql.DB
	staticPath string
	isMac      bool // a field, not a constant, so tests can cover both platforms
}

// New returns a library over an open, migrated database. staticPath contains uploads/.
func New(db *sql.DB, staticPath string) *Library {
	return &Library{db: db, staticPath: staticPath, isMac: runtime.GOOS == "darwin"}
}

func now() int64 { return time.Now().Unix() }

var _ = models.InitialData{}
