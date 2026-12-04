package workdesk

import (
	"path/filepath"
	"time"

	durablesqlite "github.com/MichaelKinsy/PiG/durable/storage/sqlite"
	sqlitenode "github.com/MichaelKinsy/PiG/durable/storage/sqlite/node"
)

func openInspectionStorage(state string) (*durablesqlite.SqliteStorage, error) {
	const busyTimeout = 5 * time.Second
	path := filepath.Join(state, "session.sqlite")
	db, err := sqlitenode.NewDatabaseSync(path, sqlitenode.DatabaseSyncOptions{
		ReadOnly: true, TimeoutMs: int(busyTimeout.Milliseconds()),
	})
	if err != nil {
		return nil, err
	}
	return durablesqlite.Open(sqlitenode.NewNodeSqliteDatabase(db), durablesqlite.SqliteStorageOptions{ReadOnly: true})
}
