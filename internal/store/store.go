// Package store persists agents, model providers, devices and chat history in SQLite.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("not found")

type Provider struct {
	ID        int64          `json:"id"`
	Kind      string         `json:"kind"` // asr | llm | tts
	Name      string         `json:"name"`
	Type      string         `json:"type"`
	Config    map[string]any `json:"config"`
	CreatedAt time.Time      `json:"created_at"`
}

type Agent struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	SystemPrompt string    `json:"system_prompt"`
	ASRID        int64     `json:"asr_id"`
	LLMID        int64     `json:"llm_id"`
	TTSID        int64     `json:"tts_id"`
	Voice        string    `json:"voice"`
	MaxHistory   int       `json:"max_history"`
	IsDefault    bool      `json:"is_default"`
	CreatedAt    time.Time `json:"created_at"`
}

type Device struct {
	DeviceID   string    `json:"device_id"`
	ClientID   string    `json:"client_id"`
	Alias      string    `json:"alias"`
	Board      string    `json:"board"`
	AppVersion string    `json:"app_version"`
	AgentID    int64     `json:"agent_id"`
	LastSeen   time.Time `json:"last_seen"`
	CreatedAt  time.Time `json:"created_at"`
}

type Message struct {
	ID        int64     `json:"id"`
	DeviceID  string    `json:"device_id"`
	AgentID   int64     `json:"agent_id"`
	SessionID string    `json:"session_id"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

// User is an app account that can talk to an agent from a phone browser.
type User struct {
	ID           int64     `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	Nickname     string    `json:"nickname"`
	AgentID      int64     `json:"agent_id"`
	Enabled      bool      `json:"enabled"`
	LastLogin    time.Time `json:"last_login"`
	CreatedAt    time.Time `json:"created_at"`
}

// DeviceID is the virtual device a user's phone sessions run as.
func (u *User) DeviceID() string { return UserDevicePrefix + strconv.FormatInt(u.ID, 10) }

// UserDevicePrefix marks virtual devices that belong to app users.
const UserDevicePrefix = "user-"

var ErrDuplicate = errors.New("duplicate")

type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS providers (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	kind TEXT NOT NULL,
	name TEXT NOT NULL,
	type TEXT NOT NULL,
	config TEXT NOT NULL DEFAULT '{}',
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS agents (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	system_prompt TEXT NOT NULL DEFAULT '',
	asr_id INTEGER NOT NULL DEFAULT 0,
	llm_id INTEGER NOT NULL DEFAULT 0,
	tts_id INTEGER NOT NULL DEFAULT 0,
	voice TEXT NOT NULL DEFAULT '',
	max_history INTEGER NOT NULL DEFAULT 20,
	is_default INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS devices (
	device_id TEXT PRIMARY KEY,
	client_id TEXT NOT NULL DEFAULT '',
	alias TEXT NOT NULL DEFAULT '',
	board TEXT NOT NULL DEFAULT '',
	app_version TEXT NOT NULL DEFAULT '',
	agent_id INTEGER NOT NULL DEFAULT 0,
	last_seen INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS messages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	device_id TEXT NOT NULL,
	agent_id INTEGER NOT NULL DEFAULT 0,
	session_id TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL,
	content TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_device ON messages(device_id, id);
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL UNIQUE COLLATE NOCASE,
	password_hash TEXT NOT NULL,
	nickname TEXT NOT NULL DEFAULT '',
	agent_id INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	last_login INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
`

func Open(path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema + mcpSchema + settingsSchema + metricsSchema); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func ms(t time.Time) int64     { return t.UnixMilli() }
func fromMs(v int64) time.Time { return time.UnixMilli(v) }
func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---- providers ----

func (s *Store) ListProviders(kind string) ([]Provider, error) {
	q := `SELECT id, kind, name, type, config, created_at FROM providers`
	args := []any{}
	if kind != "" {
		q += ` WHERE kind = ?`
		args = append(args, kind)
	}
	q += ` ORDER BY id`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Provider{}
	for rows.Next() {
		p, err := scanProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

type scanner interface{ Scan(...any) error }

func scanProvider(r scanner) (*Provider, error) {
	var p Provider
	var cfg string
	var created int64
	if err := r.Scan(&p.ID, &p.Kind, &p.Name, &p.Type, &cfg, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.CreatedAt = fromMs(created)
	p.Config = map[string]any{}
	_ = json.Unmarshal([]byte(cfg), &p.Config)
	return &p, nil
}

func (s *Store) GetProvider(id int64) (*Provider, error) {
	return scanProvider(s.db.QueryRow(`SELECT id, kind, name, type, config, created_at FROM providers WHERE id = ?`, id))
}

func (s *Store) SaveProvider(p *Provider) error {
	if p.Config == nil {
		p.Config = map[string]any{}
	}
	cfg, err := json.Marshal(p.Config)
	if err != nil {
		return err
	}
	if p.ID == 0 {
		p.CreatedAt = time.Now()
		res, err := s.db.Exec(`INSERT INTO providers(kind, name, type, config, created_at) VALUES(?,?,?,?,?)`,
			p.Kind, p.Name, p.Type, string(cfg), ms(p.CreatedAt))
		if err != nil {
			return err
		}
		p.ID, _ = res.LastInsertId()
		return nil
	}
	res, err := s.db.Exec(`UPDATE providers SET kind=?, name=?, type=?, config=? WHERE id=?`, p.Kind, p.Name, p.Type, string(cfg), p.ID)
	return affected(res, err)
}

func (s *Store) DeleteProvider(id int64) error {
	return affected(s.db.Exec(`DELETE FROM providers WHERE id=?`, id))
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- agents ----

const agentCols = `id, name, system_prompt, asr_id, llm_id, tts_id, voice, max_history, is_default, created_at`

func scanAgent(r scanner) (*Agent, error) {
	var a Agent
	var def int
	var created int64
	if err := r.Scan(&a.ID, &a.Name, &a.SystemPrompt, &a.ASRID, &a.LLMID, &a.TTSID, &a.Voice, &a.MaxHistory, &def, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.IsDefault = def == 1
	a.CreatedAt = fromMs(created)
	return &a, nil
}

func (s *Store) ListAgents() ([]Agent, error) {
	rows, err := s.db.Query(`SELECT ` + agentCols + ` FROM agents ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Agent{}
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (s *Store) GetAgent(id int64) (*Agent, error) {
	return scanAgent(s.db.QueryRow(`SELECT `+agentCols+` FROM agents WHERE id=?`, id))
}

func (s *Store) DefaultAgent() (*Agent, error) {
	a, err := scanAgent(s.db.QueryRow(`SELECT ` + agentCols + ` FROM agents ORDER BY is_default DESC, id LIMIT 1`))
	return a, err
}

func (s *Store) SaveAgent(a *Agent) error {
	if a.MaxHistory <= 0 {
		a.MaxHistory = 20
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if a.IsDefault {
		if _, err := tx.Exec(`UPDATE agents SET is_default=0`); err != nil {
			return err
		}
	}
	if a.ID == 0 {
		a.CreatedAt = time.Now()
		res, err := tx.Exec(`INSERT INTO agents(name, system_prompt, asr_id, llm_id, tts_id, voice, max_history, is_default, created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			a.Name, a.SystemPrompt, a.ASRID, a.LLMID, a.TTSID, a.Voice, a.MaxHistory, b2i(a.IsDefault), ms(a.CreatedAt))
		if err != nil {
			return err
		}
		a.ID, _ = res.LastInsertId()
	} else {
		res, err := tx.Exec(`UPDATE agents SET name=?, system_prompt=?, asr_id=?, llm_id=?, tts_id=?, voice=?, max_history=?, is_default=? WHERE id=?`,
			a.Name, a.SystemPrompt, a.ASRID, a.LLMID, a.TTSID, a.Voice, a.MaxHistory, b2i(a.IsDefault), a.ID)
		if err := affected(res, err); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteAgent(id int64) error {
	if err := affected(s.db.Exec(`DELETE FROM agents WHERE id=?`, id)); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE devices SET agent_id=0 WHERE agent_id=?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE users SET agent_id=0 WHERE agent_id=?`, id)
	return err
}

// ---- devices ----

const deviceCols = `device_id, client_id, alias, board, app_version, agent_id, last_seen, created_at`

func scanDevice(r scanner) (*Device, error) {
	var d Device
	var last, created int64
	if err := r.Scan(&d.DeviceID, &d.ClientID, &d.Alias, &d.Board, &d.AppVersion, &d.AgentID, &last, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	d.LastSeen, d.CreatedAt = fromMs(last), fromMs(created)
	return &d, nil
}

func (s *Store) ListDevices() ([]Device, error) {
	rows, err := s.db.Query(`SELECT ` + deviceCols + ` FROM devices ORDER BY last_seen DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (s *Store) GetDevice(id string) (*Device, error) {
	return scanDevice(s.db.QueryRow(`SELECT `+deviceCols+` FROM devices WHERE device_id=?`, id))
}

// TouchDevice registers a device on first contact and refreshes its metadata afterwards.
// Empty values leave the stored ones unchanged.
func (s *Store) TouchDevice(deviceID, clientID, board, appVersion string) error {
	now := ms(time.Now())
	_, err := s.db.Exec(`INSERT INTO devices(device_id, client_id, board, app_version, last_seen, created_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(device_id) DO UPDATE SET
			client_id = CASE WHEN excluded.client_id <> '' THEN excluded.client_id ELSE devices.client_id END,
			board = CASE WHEN excluded.board <> '' THEN excluded.board ELSE devices.board END,
			app_version = CASE WHEN excluded.app_version <> '' THEN excluded.app_version ELSE devices.app_version END,
			last_seen = excluded.last_seen`,
		deviceID, clientID, board, appVersion, now, now)
	return err
}

func (s *Store) UpdateDevice(id, alias string, agentID int64) error {
	return affected(s.db.Exec(`UPDATE devices SET alias=?, agent_id=? WHERE device_id=?`, alias, agentID, id))
}

func (s *Store) DeleteDevice(id string) error {
	return affected(s.db.Exec(`DELETE FROM devices WHERE device_id=?`, id))
}

// ---- messages ----

func (s *Store) AddMessage(m *Message) error {
	m.CreatedAt = time.Now()
	res, err := s.db.Exec(`INSERT INTO messages(device_id, agent_id, session_id, role, content, created_at) VALUES(?,?,?,?,?,?)`,
		m.DeviceID, m.AgentID, m.SessionID, m.Role, m.Content, ms(m.CreatedAt))
	if err != nil {
		return err
	}
	m.ID, _ = res.LastInsertId()
	return nil
}

// ListMessages returns up to limit messages, oldest first. beforeID > 0 pages backwards.
func (s *Store) ListMessages(deviceID string, beforeID int64, limit int) ([]Message, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := `SELECT id, device_id, agent_id, session_id, role, content, created_at FROM messages WHERE 1=1`
	args := []any{}
	if deviceID != "" {
		q += ` AND device_id=?`
		args = append(args, deviceID)
	}
	if beforeID > 0 {
		q += ` AND id<?`
		args = append(args, beforeID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		var created int64
		if err := rows.Scan(&m.ID, &m.DeviceID, &m.AgentID, &m.SessionID, &m.Role, &m.Content, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = fromMs(created)
		out = append(out, m)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

func (s *Store) DeleteMessages(deviceID string) error {
	_, err := s.db.Exec(`DELETE FROM messages WHERE device_id=?`, deviceID)
	return err
}

type Stats struct {
	Devices       int `json:"devices"`
	Agents        int `json:"agents"`
	Providers     int `json:"providers"`
	Messages      int `json:"messages"`
	MessagesToday int `json:"messages_today"`
}

func (s *Store) Stats() (Stats, error) {
	var st Stats
	y, m, d := time.Now().Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	err := s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM devices),
		(SELECT COUNT(*) FROM agents),
		(SELECT COUNT(*) FROM providers),
		(SELECT COUNT(*) FROM messages),
		(SELECT COUNT(*) FROM messages WHERE created_at >= ?)`, ms(start)).
		Scan(&st.Devices, &st.Agents, &st.Providers, &st.Messages, &st.MessagesToday)
	return st, err
}

// DailyMessageCounts returns message counts for the last n days, oldest first.
func (s *Store) DailyMessageCounts(n int) ([]DayCount, error) {
	y, m, d := time.Now().Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	out := make([]DayCount, n)
	for i := 0; i < n; i++ {
		day := today.AddDate(0, 0, i-n+1)
		var c int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE created_at >= ? AND created_at < ?`,
			ms(day), ms(day.AddDate(0, 0, 1))).Scan(&c); err != nil {
			return nil, err
		}
		out[i] = DayCount{Date: day.Format("01-02"), Count: c}
	}
	return out, nil
}

type DayCount struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
}

// ---- users ----

const userCols = `id, username, password_hash, nickname, agent_id, enabled, last_login, created_at`

func scanUser(r scanner) (*User, error) {
	var u User
	var enabled int
	var last, created int64
	if err := r.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Nickname, &u.AgentID, &enabled, &last, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.Enabled = enabled == 1
	u.LastLogin, u.CreatedAt = fromMs(last), fromMs(created)
	return &u, nil
}

func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`SELECT ` + userCols + ` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Store) GetUser(id int64) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE id=?`, id))
}

func (s *Store) GetUserByName(username string) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE username=?`, username))
}

// SaveUser inserts or updates a user. An empty PasswordHash on update keeps the old password.
func (s *Store) SaveUser(u *User) error {
	var err error
	if u.ID == 0 {
		u.CreatedAt = time.Now()
		var res sql.Result
		res, err = s.db.Exec(`INSERT INTO users(username, password_hash, nickname, agent_id, enabled, created_at) VALUES(?,?,?,?,?,?)`,
			u.Username, u.PasswordHash, u.Nickname, u.AgentID, b2i(u.Enabled), ms(u.CreatedAt))
		if err == nil {
			u.ID, _ = res.LastInsertId()
		}
	} else if u.PasswordHash != "" {
		err = affected(s.db.Exec(`UPDATE users SET username=?, password_hash=?, nickname=?, agent_id=?, enabled=? WHERE id=?`,
			u.Username, u.PasswordHash, u.Nickname, u.AgentID, b2i(u.Enabled), u.ID))
	} else {
		err = affected(s.db.Exec(`UPDATE users SET username=?, nickname=?, agent_id=?, enabled=? WHERE id=?`,
			u.Username, u.Nickname, u.AgentID, b2i(u.Enabled), u.ID))
	}
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrDuplicate
	}
	return err
}

func (s *Store) SetUserPassword(id int64, hash string) error {
	return affected(s.db.Exec(`UPDATE users SET password_hash=? WHERE id=?`, hash, id))
}

func (s *Store) TouchUserLogin(id int64) error {
	_, err := s.db.Exec(`UPDATE users SET last_login=? WHERE id=?`, ms(time.Now()), id)
	return err
}

// DeleteUser removes the user together with its virtual device and chat history.
func (s *Store) DeleteUser(id int64) error {
	if err := affected(s.db.Exec(`DELETE FROM users WHERE id=?`, id)); err != nil {
		return err
	}
	dev := UserDevicePrefix + strconv.FormatInt(id, 10)
	if _, err := s.db.Exec(`DELETE FROM devices WHERE device_id=?`, dev); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM messages WHERE device_id=?`, dev)
	return err
}

// EnsureUserDevice registers the user's virtual device and keeps its alias and agent in sync with the user.
func (s *Store) EnsureUserDevice(u *User, clientID string) error {
	if err := s.TouchDevice(u.DeviceID(), clientID, "phone", ""); err != nil {
		return err
	}
	alias := u.Nickname
	if alias == "" {
		alias = u.Username
	}
	_, err := s.db.Exec(`UPDATE devices SET alias=?, agent_id=? WHERE device_id=?`, "📱 "+alias, u.AgentID, u.DeviceID())
	return err
}
