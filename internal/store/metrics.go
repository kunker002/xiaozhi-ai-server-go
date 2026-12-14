package store

import "time"

// Resource samples the SSH speech launcher writes on the GPU server (one JSON object each),
// kept so the console can chart server and per-model usage over time.

const metricsSchema = `
CREATE TABLE IF NOT EXISTS server_metrics (
	host TEXT NOT NULL,
	t INTEGER NOT NULL,
	data TEXT NOT NULL,
	PRIMARY KEY (host, t)
);
CREATE INDEX IF NOT EXISTS server_metrics_t ON server_metrics(t);
`

// MetricRow is one stored sample; Data is the raw JSON.
type MetricRow struct {
	Host string
	T    time.Time
	Data []byte
}

// AddMetrics stores samples, ignoring ones already stored (same host and time).
func (s *Store) AddMetrics(rows []MetricRow) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO server_metrics(host, t, data) VALUES(?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		if _, err := stmt.Exec(r.Host, ms(r.T), string(r.Data)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Metrics returns the samples of host taken in [from, to], oldest first.
func (s *Store) Metrics(host string, from, to time.Time) ([]MetricRow, error) {
	rows, err := s.db.Query(`SELECT t, data FROM server_metrics WHERE host = ? AND t >= ? AND t <= ? ORDER BY t`, host, ms(from), ms(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MetricRow
	for rows.Next() {
		var t int64
		var data string
		if err := rows.Scan(&t, &data); err != nil {
			return nil, err
		}
		out = append(out, MetricRow{Host: host, T: fromMs(t), Data: []byte(data)})
	}
	return out, rows.Err()
}

// LatestMetric is the newest sample of host, or nil.
func (s *Store) LatestMetric(host string) (*MetricRow, error) {
	rows, err := s.db.Query(`SELECT t, data FROM server_metrics WHERE host = ? ORDER BY t DESC LIMIT 1`, host)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var t int64
	var data string
	if err := rows.Scan(&t, &data); err != nil {
		return nil, err
	}
	return &MetricRow{Host: host, T: fromMs(t), Data: []byte(data)}, nil
}

// PruneMetrics deletes samples older than before.
func (s *Store) PruneMetrics(before time.Time) error {
	_, err := s.db.Exec(`DELETE FROM server_metrics WHERE t < ?`, ms(before))
	return err
}

// ClearMetrics deletes every sample of host.
func (s *Store) ClearMetrics(host string) error {
	_, err := s.db.Exec(`DELETE FROM server_metrics WHERE host = ?`, host)
	return err
}
