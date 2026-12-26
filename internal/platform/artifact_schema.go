package platform

// Version 33 adds agent-produced artifacts. An artifact is an ordinary chat
// attachment marked with origin='artifact', so the Web history renders it with
// the same download endpoint as a user upload. Channel delivery rows reference
// artifacts through the outbox `files` JSON column.
const artifactSchema = `
 ALTER TABLE attachments ADD COLUMN origin TEXT NOT NULL DEFAULT '';
 ALTER TABLE channel_outbox ADD COLUMN files TEXT NOT NULL DEFAULT '[]';
 PRAGMA user_version=33;
`

func (s *Store) migrateArtifacts() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, column := range []struct{ table, name, ddl string }{
		{"attachments", "origin", "ALTER TABLE attachments ADD COLUMN origin TEXT NOT NULL DEFAULT ''"},
		{"channel_outbox", "files", "ALTER TABLE channel_outbox ADD COLUMN files TEXT NOT NULL DEFAULT '[]'"},
	} {
		exists, err := hasColumn(tx, column.table, column.name)
		if err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec(column.ddl); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec("PRAGMA user_version=33;"); err != nil {
		return err
	}
	return tx.Commit()
}
