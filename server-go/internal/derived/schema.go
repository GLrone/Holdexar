package derived

import (
	"context"
	"database/sql"
	"strings"
)

type schemaCapabilities struct {
	historyLowState bool
	subCatalog      bool
	editionOverride bool
	historySource   bool
}

const capabilityTable = "temp.holdexar_derived_schema"
const capabilityColumns = "history_low_state, sub_catalog, edition_override, history_source"

// Keep the cache on the SQLite connection so schema changes and cache updates roll back together.
func readSchemaCapabilities(ctx context.Context, conn *sql.Conn) (schemaCapabilities, error) {
	var features schemaCapabilities
	read := func(row *sql.Row) error {
		return row.Scan(&features.historyLowState, &features.subCatalog, &features.editionOverride, &features.historySource)
	}
	err := read(conn.QueryRowContext(ctx, "SELECT "+capabilityColumns+" FROM "+capabilityTable+
		" WHERE version=(SELECT schema_version FROM pragma_schema_version)"))
	if err == nil {
		return features, nil
	}
	if err != sql.ErrNoRows {
		if !strings.Contains(err.Error(), "no such table: "+capabilityTable) {
			return features, err
		}
		if _, err := conn.ExecContext(ctx, "CREATE TABLE "+capabilityTable+` (
			id INTEGER PRIMARY KEY, version INTEGER NOT NULL,
			history_low_state INTEGER NOT NULL, sub_catalog INTEGER NOT NULL,
			edition_override INTEGER NOT NULL, history_source INTEGER NOT NULL
		)`); err != nil {
			return features, err
		}
	}
	err = read(conn.QueryRowContext(ctx, "INSERT OR REPLACE INTO "+capabilityTable+
		"(id, version, "+capabilityColumns+`)
		SELECT 1, schema_version,
			EXISTS(SELECT 1 FROM pragma_table_info('games','main') WHERE name='history_low_state'),
			EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type='table' AND name='game_sub_catalog'),
			EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type='table' AND name='edition_overrides'),
			EXISTS(SELECT 1 FROM pragma_table_info('game_price_history','main') WHERE name='source')
		FROM pragma_schema_version
		RETURNING `+capabilityColumns))
	return features, err
}

func HasSubCatalog(ctx context.Context, conn *sql.Conn) (bool, error) {
	features, err := readSchemaCapabilities(ctx, conn)
	return features.subCatalog, err
}
