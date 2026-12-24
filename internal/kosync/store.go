package kosync

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Errors the store returns.
var (
	ErrUserExists   = errors.New("kosync: user already exists")
	ErrNoSuchUser   = errors.New("kosync: no such user")
	ErrBadPassword  = errors.New("kosync: incorrect password")
	ErrNoProgress   = errors.New("kosync: no progress for that document")
	ErrEmptyRequest = errors.New("kosync: username and password are required")
)

const storeSchema = `
CREATE TABLE users (
  username   TEXT PRIMARY KEY,
  salt       TEXT NOT NULL,
  key_hash   TEXT NOT NULL,
  created_at INTEGER NOT NULL
);

CREATE TABLE progress (
  username    TEXT NOT NULL,
  document    TEXT NOT NULL,
  progress    TEXT,
  percentage  REAL,
  device      TEXT,
  device_id   TEXT,
  -- The CrossPoint position extension, stored verbatim as JSON. See the note
  -- on Position for why it is usually absent.
  position    TEXT,
  updated_at  INTEGER NOT NULL,
  PRIMARY KEY (username, document)
);
CREATE INDEX progress_document ON progress(document);
`

const storeSchemaVersion = 1

// Store persists users and reading progress.
//
// Unlike the library index, this is NOT disposable: it is the only copy of
// where you are in each book. Deleting it loses reading positions that exist
// nowhere else, because the device pushes progress here and does not keep a
// synchronised copy of its own.
type Store struct {
	db   *sql.DB
	path string
}

// OpenStore opens or creates the progress database.
func OpenStore(path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("kosync: create %s: %w", dir, err)
		}
	}

	dsn := path
	if path != ":memory:" {
		dsn = path + "?_pragma=busy_timeout(5000)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("kosync: open store: %w", err)
	}
	db.SetMaxOpenConns(1)

	s := &Store{db: db, path: path}
	if err := s.init(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) init() error {
	if _, err := s.db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		_ = err // unavailable on some filesystems; not fatal
	}

	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("kosync: read schema version: %w", err)
	}
	switch {
	case version == storeSchemaVersion:
		return s.ensureSelfRegistered()
	case version != 0:
		// Refuse rather than guess. This database holds the only copy of your
		// reading positions, so a wrong migration is not recoverable by
		// rescanning anything.
		return fmt.Errorf("kosync: store schema version %d, expected %d", version, storeSchemaVersion)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(storeSchema); err != nil {
		return fmt.Errorf("kosync: create schema: %w", err)
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version=%d`, storeSchemaVersion)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.ensureSelfRegistered()
}

// selfRegisteredSchema lists the accounts made through POST /users/create.
//
// That endpoint takes no credentials, so anyone who can reach it can make an
// account; such an account is good for progress sync and the catalog, which is
// all registration ever offered, and nothing more. Kept in a table of its own,
// created if missing, rather than as a column under a new schema version: an
// older shelf opening this store then neither refuses it nor needs to know.
// An older shelf deleting a user leaves its row behind, and a later account of
// that name inherits less access, never more.
const selfRegisteredSchema = `
CREATE TABLE IF NOT EXISTS self_registered (
  username TEXT PRIMARY KEY
);
`

func (s *Store) ensureSelfRegistered() error {
	if _, err := s.db.Exec(selfRegisteredSchema); err != nil {
		return fmt.Errorf("kosync: create schema: %w", err)
	}
	if err := s.ensureHighlights(); err != nil {
		return err
	}
	if err := s.ensureDeliveries(); err != nil {
		return err
	}
	return s.ensureAdmins()
}

// adminsSchema lists the accounts that may use the web UI, the API and MCP.
//
// Every other account is a reader account: the catalog and progress sync, and
// nothing more. A reader account's password is typed on the e-reader, sent as
// Basic auth to the catalog, and may face the internet through Funnel, so if
// it leaks it must not also be able to upload, rewrite books, add devices or
// reset other accounts. Admin is a grant rather than a restriction for the
// same reason the self_registered table is a table: an older shelf that makes
// an account leaves no row here, and that account gets less access, not more.
const adminsSchema = `
CREATE TABLE admins (
  username TEXT PRIMARY KEY
);
`

// ensureAdmins creates the admins table the first time a store is opened by a
// shelf that has it. Accounts that existed before are made admins, except the
// ones the reader registered itself: before roles, every operator-made account
// could use the API, and taking that away on upgrade would lock the owner out.
func (s *Store) ensureAdmins() error {
	var exists int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'admins'`).Scan(&exists); err != nil {
		return fmt.Errorf("kosync: read schema: %w", err)
	}
	if exists > 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(adminsSchema); err != nil {
		return fmt.Errorf("kosync: create schema: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO admins (username)
		SELECT username FROM users WHERE username NOT IN (SELECT username FROM self_registered)`); err != nil {
		return fmt.Errorf("kosync: grant existing accounts: %w", err)
	}
	return tx.Commit()
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

// Path is the store's location on disk.
func (s *Store) Path() string { return s.path }

// Credential storage.
//
// The protocol transmits MD5(password) as the auth key, so that value is the
// credential: anything holding it can authenticate. shelf therefore does not
// store it. What is stored is SHA-256(salt || key) with a per-user random salt,
// so a stolen database does not hand over something directly replayable.
//
// This is deliberately not sold as password hashing. SHA-256 is fast and MD5 of
// a password is weak to begin with; the protocol's design is the ceiling here
// and shelf does not get to raise it. What the salting buys is narrow and real:
// the database file stops being a list of working credentials.

// CreateUser adds a reader account the operator made, from the command line,
// the API or the web UI: the catalog and progress sync. key is the MD5 the
// client sends.
func (s *Store) CreateUser(username, key string) error {
	return s.createUser(username, key, false, false)
}

// CreateAdmin adds an account that may also use the web UI, the API and MCP.
func (s *Store) CreateAdmin(username, key string) error {
	return s.createUser(username, key, false, true)
}

// IsAdmin reports whether an account may use the web UI, the API and MCP.
func (s *Store) IsAdmin(username string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM admins WHERE username = ?`,
		NormalizeUsername(username)).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("kosync: look up user: %w", err)
	}
	return n > 0, nil
}

// SetAdmin grants or withdraws an account's admin access. Its password and
// reading positions are unchanged.
func (s *Store) SetAdmin(username string, admin bool) error {
	username = NormalizeUsername(username)
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM users WHERE username = ?`, username).Scan(&n); err != nil {
		return fmt.Errorf("kosync: look up user: %w", err)
	}
	if n == 0 {
		return ErrNoSuchUser
	}
	q := `DELETE FROM admins WHERE username = ?`
	if admin {
		q = `INSERT OR REPLACE INTO admins (username) VALUES (?)`
	}
	if _, err := s.db.Exec(q, username); err != nil {
		return fmt.Errorf("kosync: set role: %w", err)
	}
	return nil
}

// RegisterUser adds an account through the unauthenticated registration
// endpoint. It works for progress sync and the catalog; SelfRegistered
// reports it, so a caller can keep it out of anything more.
func (s *Store) RegisterUser(username, key string) error {
	return s.createUser(username, key, true, false)
}

// SelfRegistered reports whether an account was made by RegisterUser.
func (s *Store) SelfRegistered(username string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM self_registered WHERE username = ?`,
		NormalizeUsername(username)).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("kosync: look up user: %w", err)
	}
	return n > 0, nil
}

func (s *Store) createUser(username, key string, registered, admin bool) error {
	username = NormalizeUsername(username)
	if username == "" || key == "" {
		return ErrEmptyRequest
	}

	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("kosync: generate salt: %w", err)
	}
	saltHex := hex.EncodeToString(salt)

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(
		`INSERT INTO users (username, salt, key_hash, created_at) VALUES (?,?,?,?)`,
		username, saltHex, hashKey(saltHex, key), time.Now().Unix())
	if err != nil {
		// The protocol has a specific status for an existing user, so this
		// needs to be distinguishable rather than a generic failure.
		if isUniqueViolation(err) {
			return ErrUserExists
		}
		return fmt.Errorf("kosync: create user: %w", err)
	}
	// Cleared for an operator's account in case an older shelf left a stale
	// row for a user of this name; the same transaction, so the account never
	// exists for a moment with the wrong access.
	mark := `DELETE FROM self_registered WHERE username = ?`
	if registered {
		mark = `INSERT OR REPLACE INTO self_registered (username) VALUES (?)`
	}
	if _, err := tx.Exec(mark, username); err != nil {
		return fmt.Errorf("kosync: create user: %w", err)
	}
	role := `DELETE FROM admins WHERE username = ?`
	if admin {
		role = `INSERT OR REPLACE INTO admins (username) VALUES (?)`
	}
	if _, err := tx.Exec(role, username); err != nil {
		return fmt.Errorf("kosync: create user: %w", err)
	}
	return tx.Commit()
}

// Authenticate verifies a username and auth key.
func (s *Store) Authenticate(username, key string) error {
	username = NormalizeUsername(username)
	if username == "" || key == "" {
		return ErrEmptyRequest
	}

	var salt, stored string
	err := s.db.QueryRow(`SELECT salt, key_hash FROM users WHERE username = ?`, username).
		Scan(&salt, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoSuchUser
	}
	if err != nil {
		return fmt.Errorf("kosync: look up user: %w", err)
	}

	// Constant time, so a wrong key cannot be narrowed down by timing.
	if subtle.ConstantTimeCompare([]byte(hashKey(salt, key)), []byte(stored)) != 1 {
		return ErrBadPassword
	}
	return nil
}

// CheckPassword verifies a plaintext password.
//
// Authenticate takes the MD5 the kosync protocol puts on the wire; this takes
// the password itself, which is what HTTP Basic carries. Both reduce to the
// same stored verifier, so one account works for kosync and for the OPDS
// catalog without either caller needing to know how credentials are derived.
func (s *Store) CheckPassword(username, password string) error {
	if password == "" {
		return ErrEmptyRequest
	}
	return s.Authenticate(username, PasswordKey(password))
}

// hashKey derives the stored verifier from a salt and the client's auth key.
func hashKey(saltHex, key string) string {
	h := sha256.New()
	h.Write([]byte(saltHex))
	h.Write([]byte{0})
	h.Write([]byte(key))
	return hex.EncodeToString(h.Sum(nil))
}

// isUniqueViolation reports whether an insert failed on a primary key.
//
// modernc's driver does not expose a typed constraint error, so this matches on
// the message. Narrow enough not to swallow unrelated failures.
func isUniqueViolation(err error) bool {
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// SetPassword replaces a user's credential. key is the MD5 the client sends.
//
// A fresh salt is generated rather than reusing the old one, so two accounts
// that happen to share a password still store different verifiers.
func (s *Store) SetPassword(username, key string) error {
	username = NormalizeUsername(username)
	if username == "" || key == "" {
		return ErrEmptyRequest
	}

	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("kosync: generate salt: %w", err)
	}
	saltHex := hex.EncodeToString(salt)

	res, err := s.db.Exec(`UPDATE users SET salt = ?, key_hash = ? WHERE username = ?`,
		saltHex, hashKey(saltHex, key), username)
	if err != nil {
		return fmt.Errorf("kosync: set password: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoSuchUser
	}
	return nil
}

// DeleteUser removes an account and everything it had read.
//
// Progress goes with it deliberately: it is keyed by username, so leaving it
// would orphan rows that a later account of the same name would silently
// inherit.
func (s *Store) DeleteUser(username string) error {
	username = NormalizeUsername(username)

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`DELETE FROM users WHERE username = ?`, username)
	if err != nil {
		return fmt.Errorf("kosync: delete user: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoSuchUser
	}
	if _, err := tx.Exec(`DELETE FROM progress WHERE username = ?`, username); err != nil {
		return fmt.Errorf("kosync: delete progress: %w", err)
	}
	if err := deleteUserHighlights(tx, username); err != nil {
		return err
	}
	if err := deleteUserDeliveries(tx, username); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM self_registered WHERE username = ?`, username); err != nil {
		return fmt.Errorf("kosync: delete user: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM admins WHERE username = ?`, username); err != nil {
		return fmt.Errorf("kosync: delete user: %w", err)
	}
	return tx.Commit()
}

// UserInfo describes an account for display.
type UserInfo struct {
	Username  string
	CreatedAt int64
	Books     int
	// Admin is true for an account that may use the web UI, API and MCP.
	Admin bool
}

// UserList returns every account with how many books it has progress for.
func (s *Store) UserList() ([]UserInfo, error) {
	rows, err := s.db.Query(`
SELECT u.username, u.created_at, (SELECT count(*) FROM progress p WHERE p.username = u.username),
       EXISTS (SELECT 1 FROM admins a WHERE a.username = u.username)
FROM users u ORDER BY u.username`)
	if err != nil {
		return nil, fmt.Errorf("kosync: list users: %w", err)
	}
	defer rows.Close()

	var out []UserInfo
	for rows.Next() {
		var u UserInfo
		if err := rows.Scan(&u.Username, &u.CreatedAt, &u.Books, &u.Admin); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Progress is one book's reading position.
type Progress struct {
	Document   string  `json:"document"`
	Progress   string  `json:"progress"`
	Percentage float64 `json:"percentage"`
	Device     string  `json:"device,omitempty"`
	DeviceID   string  `json:"device_id,omitempty"`

	// Position is CrossPoint's extension: a structured location (spine index,
	// page, xpath) that is richer than the standard progress string.
	//
	// It will almost always be empty here. The firmware only sends it when the
	// configured server URL exactly equals CrossPoint's own sync server, so a
	// self-hosted shelf never receives it. Stored verbatim when it does arrive,
	// which costs nothing and means shelf is ready if that check ever loosens.
	Position json.RawMessage `json:"position,omitempty"`

	// Timestamp is when the server recorded this, in Unix seconds.
	Timestamp int64 `json:"timestamp"`
}

// PutProgress records a reading position, replacing any previous one.
func (s *Store) PutProgress(username string, p Progress) (int64, error) {
	username = NormalizeUsername(username)
	if p.Document == "" {
		return 0, fmt.Errorf("kosync: progress requires a document id")
	}

	now := time.Now().Unix()
	var position any
	if len(p.Position) > 0 {
		position = string(p.Position)
	}

	_, err := s.db.Exec(`
INSERT INTO progress (username, document, progress, percentage, device, device_id, position, updated_at)
VALUES (?,?,?,?,?,?,?,?)
ON CONFLICT(username, document) DO UPDATE SET
  progress=excluded.progress, percentage=excluded.percentage,
  device=excluded.device, device_id=excluded.device_id,
  position=excluded.position, updated_at=excluded.updated_at`,
		username, p.Document, p.Progress, p.Percentage, p.Device, p.DeviceID, position, now)
	if err != nil {
		return 0, fmt.Errorf("kosync: save progress: %w", err)
	}
	return now, nil
}

// GetProgress returns a stored position.
func (s *Store) GetProgress(username, document string) (*Progress, error) {
	username = NormalizeUsername(username)

	var (
		p        Progress
		progress sql.NullString
		device   sql.NullString
		deviceID sql.NullString
		position sql.NullString
		pct      sql.NullFloat64
	)
	err := s.db.QueryRow(`
SELECT progress, percentage, device, device_id, position, updated_at
FROM progress WHERE username = ? AND document = ?`, username, document).
		Scan(&progress, &pct, &device, &deviceID, &position, &p.Timestamp)

	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoProgress
	}
	if err != nil {
		return nil, fmt.Errorf("kosync: read progress: %w", err)
	}

	p.Document = document
	p.Progress = progress.String
	p.Percentage = pct.Float64
	p.Device = device.String
	p.DeviceID = deviceID.String
	if position.Valid && position.String != "" {
		p.Position = json.RawMessage(position.String)
	}
	return &p, nil
}

// AllProgress returns every recorded position for a user, keyed by document id.
//
// This is what the library table uses: one query, then an in-memory join, since
// hashing every book on every listing would be far slower than the lookup.
func (s *Store) AllProgress(username string) (map[string]Progress, error) {
	username = NormalizeUsername(username)

	rows, err := s.db.Query(`
SELECT document, progress, percentage, device, device_id, updated_at
FROM progress WHERE username = ?`, username)
	if err != nil {
		return nil, fmt.Errorf("kosync: list progress: %w", err)
	}
	defer rows.Close()

	out := map[string]Progress{}
	for rows.Next() {
		var (
			p        Progress
			progress sql.NullString
			device   sql.NullString
			deviceID sql.NullString
			pct      sql.NullFloat64
		)
		if err := rows.Scan(&p.Document, &progress, &pct, &device, &deviceID, &p.Timestamp); err != nil {
			return nil, err
		}
		p.Progress = progress.String
		p.Percentage = pct.Float64
		p.Device = device.String
		p.DeviceID = deviceID.String
		out[p.Document] = p
	}
	return out, rows.Err()
}

// DeleteProgress forgets a user's position in one document. It reports
// ErrNoProgress when there was none, so a caller can tell a typo from a clear.
//
// This forgets only shelf's copy. The reader keeps its own position and pushes
// it again the next time the book is open with sync on; clearing is for a
// position that should stop showing up here, not a way to move the reader.
func (s *Store) DeleteProgress(username, document string) error {
	res, err := s.db.Exec(`DELETE FROM progress WHERE username = ? AND document = ?`,
		NormalizeUsername(username), document)
	if err != nil {
		return fmt.Errorf("kosync: delete progress: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoProgress
	}
	return nil
}

// Users lists registered usernames.
func (s *Store) Users() ([]string, error) {
	rows, err := s.db.Query(`SELECT username FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
