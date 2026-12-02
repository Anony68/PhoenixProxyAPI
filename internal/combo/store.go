package combo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/store/postgres"
)

var (
	ErrNotFound     = errors.New("combo not found")
	ErrNameConflict = errors.New("combo id or name already exists")
	ErrInvalidInput = errors.New("invalid combo input")
)

type Store interface {
	Create(ctx context.Context, c Combo) error
	Get(ctx context.Context, id string) (Combo, error)
	GetByName(ctx context.Context, name string) (Combo, error)
	List(ctx context.Context) ([]Combo, error)
	Update(ctx context.Context, c Combo) error
	Delete(ctx context.Context, id string) error
	// Rename changes a combo id and every reference to it (key ACLs, usage) atomically.
	Rename(ctx context.Context, oldID, newID string) error
}

type MemoryStore struct {
	mu     sync.RWMutex
	byID   map[string]Combo
	byName map[string]string
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{byID: map[string]Combo{}, byName: map[string]string{}}
}

func (s *MemoryStore) Create(_ context.Context, c Combo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byID[c.ID]; ok {
		return ErrNameConflict
	}
	if _, ok := s.byName[c.Name]; ok {
		return ErrNameConflict
	}
	s.byID[c.ID] = c
	s.byName[c.Name] = c.ID
	return nil
}

func (s *MemoryStore) Get(_ context.Context, id string) (Combo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.byID[id]
	if !ok {
		return Combo{}, ErrNotFound
	}
	return c, nil
}

func (s *MemoryStore) GetByName(_ context.Context, name string) (Combo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.byName[name]
	if !ok {
		return Combo{}, ErrNotFound
	}
	return s.byID[id], nil
}

func (s *MemoryStore) List(_ context.Context) ([]Combo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Combo, 0, len(s.byID))
	for _, c := range s.byID {
		out = append(out, c)
	}
	return out, nil
}

func (s *MemoryStore) Update(_ context.Context, c Combo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.byID[c.ID]
	if !ok {
		return ErrNotFound
	}
	if old.Name != c.Name {
		if other, exists := s.byName[c.Name]; exists && other != c.ID {
			return ErrNameConflict
		}
		delete(s.byName, old.Name)
		s.byName[c.Name] = c.ID
	}
	s.byID[c.ID] = c
	return nil
}

func (s *MemoryStore) Rename(_ context.Context, oldID, newID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.byID[oldID]
	if !ok {
		return ErrNotFound
	}
	if _, exists := s.byID[newID]; exists {
		return ErrNameConflict
	}
	delete(s.byID, oldID)
	c.ID = newID
	s.byID[newID] = c
	s.byName[c.Name] = newID
	return nil
}

func (s *MemoryStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.byID[id]
	if !ok {
		return ErrNotFound
	}
	delete(s.byID, id)
	delete(s.byName, c.Name)
	return nil
}

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) *SQLiteStore {
	return &SQLiteStore{db: db}
}

func NewPostgresStore(db *sql.DB) *SQLiteStore {
	return NewSQLiteStore(db)
}

func NewStore(db *sql.DB) *SQLiteStore {
	return NewSQLiteStore(db)
}

func (s *SQLiteStore) q(query string) string {
	return postgres.Q(s.db, query)
}

func (s *SQLiteStore) Create(ctx context.Context, c Combo) error {
	membersJSON, optionsJSON, err := encodeComboJSON(c)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.q(`
INSERT INTO combos (id, name, enabled, strategy, members_json, options_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`),
		c.ID, c.Name, boolToInt(c.Enabled), c.Strategy, membersJSON, optionsJSON,
		c.CreatedAt.UTC().Format(time.RFC3339Nano), c.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		if postgres.IsUniqueViolation(err) {
			return ErrNameConflict
		}
		return fmt.Errorf("create combo: %w", err)
	}
	return nil
}

func (s *SQLiteStore) Get(ctx context.Context, id string) (Combo, error) {
	row := s.db.QueryRowContext(ctx, s.q(selectComboSQL+` WHERE id = ?`), id)
	return scanCombo(row)
}

func (s *SQLiteStore) GetByName(ctx context.Context, name string) (Combo, error) {
	row := s.db.QueryRowContext(ctx, s.q(selectComboSQL+` WHERE name = ?`), name)
	return scanCombo(row)
}

func (s *SQLiteStore) List(ctx context.Context) ([]Combo, error) {
	rows, err := s.db.QueryContext(ctx, selectComboSQL+` ORDER BY created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("list combos: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Combo
	for rows.Next() {
		c, err := scanCombo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) Update(ctx context.Context, c Combo) error {
	membersJSON, optionsJSON, err := encodeComboJSON(c)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, s.q(`
UPDATE combos SET name = ?, enabled = ?, strategy = ?, members_json = ?, options_json = ?, updated_at = ?
WHERE id = ?`),
		c.Name, boolToInt(c.Enabled), c.Strategy, membersJSON, optionsJSON,
		c.UpdatedAt.UTC().Format(time.RFC3339Nano), c.ID,
	)
	if err != nil {
		if postgres.IsUniqueViolation(err) {
			return ErrNameConflict
		}
		return fmt.Errorf("update combo: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Rename moves the combo, its usage rows and the API key ACL entries that name it to newID in
// one transaction. The tables share this database (see AGENTS.md: API Manager and Combo share one DB).
func (s *SQLiteStore) Rename(ctx context.Context, oldID, newID string) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("rename combo: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	res, err := tx.ExecContext(ctx, s.q(`UPDATE combos SET id = ? WHERE id = ?`), newID, oldID)
	if err != nil {
		if postgres.IsUniqueViolation(err) {
			return ErrNameConflict
		}
		return fmt.Errorf("rename combo: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	for _, table := range []string{"combo_usage_totals", "combo_usage_buckets"} {
		if _, err = tx.ExecContext(ctx, s.q(`UPDATE `+table+` SET combo_id = ? WHERE combo_id = ?`), newID, oldID); err != nil {
			return fmt.Errorf("rename combo usage: %w", err)
		}
	}
	if err = renameKeyACLs(ctx, tx, s.q, oldID, newID); err != nil {
		return err
	}
	return tx.Commit()
}

func renameKeyACLs(ctx context.Context, tx *sql.Tx, q func(string) string, oldID, newID string) error {
	rows, err := tx.QueryContext(ctx, q(`SELECT id, allowed_combos_json FROM api_keys`))
	if err != nil {
		return fmt.Errorf("rename combo acl: %w", err)
	}
	updates := map[string]string{}
	for rows.Next() {
		var id, raw string
		if err = rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return fmt.Errorf("rename combo acl: %w", err)
		}
		var list []string
		if json.Unmarshal([]byte(raw), &list) != nil {
			continue
		}
		changed := false
		for i, v := range list {
			if v == oldID {
				list[i], changed = newID, true
			}
		}
		if changed {
			out, _ := json.Marshal(list)
			updates[id] = string(out)
		}
	}
	_ = rows.Close()
	if err = rows.Err(); err != nil {
		return fmt.Errorf("rename combo acl: %w", err)
	}
	for id, raw := range updates {
		if _, err = tx.ExecContext(ctx, q(`UPDATE api_keys SET allowed_combos_json = ? WHERE id = ?`), raw, id); err != nil {
			return fmt.Errorf("rename combo acl: %w", err)
		}
	}
	return nil
}

func (s *SQLiteStore) Delete(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM combos WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("delete combo: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

const selectComboSQL = `SELECT id, name, enabled, strategy, members_json, options_json, created_at, updated_at FROM combos`

type scanner interface {
	Scan(dest ...any) error
}

func scanCombo(row scanner) (Combo, error) {
	var (
		c                        Combo
		enabled                  int
		membersJSON, optionsJSON string
		createdAt, updatedAt     string
	)
	if err := row.Scan(&c.ID, &c.Name, &enabled, &c.Strategy, &membersJSON, &optionsJSON, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Combo{}, ErrNotFound
		}
		return Combo{}, err
	}
	c.Enabled = enabled != 0
	if err := json.Unmarshal([]byte(membersJSON), &c.Members); err != nil {
		return Combo{}, fmt.Errorf("decode members: %w", err)
	}
	if optionsJSON != "" {
		if err := json.Unmarshal([]byte(optionsJSON), &c.Options); err != nil {
			return Combo{}, fmt.Errorf("decode options: %w", err)
		}
	}
	var err error
	if c.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt); err != nil {
		if c.CreatedAt, err = time.Parse(time.RFC3339, createdAt); err != nil {
			return Combo{}, fmt.Errorf("parse created_at: %w", err)
		}
	}
	if c.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedAt); err != nil {
		if c.UpdatedAt, err = time.Parse(time.RFC3339, updatedAt); err != nil {
			return Combo{}, fmt.Errorf("parse updated_at: %w", err)
		}
	}
	return c, nil
}

func encodeComboJSON(c Combo) (membersJSON, optionsJSON []byte, err error) {
	members := c.Members
	if members == nil {
		members = []Member{}
	}
	membersJSON, err = json.Marshal(members)
	if err != nil {
		return nil, nil, err
	}
	optionsJSON, err = json.Marshal(c.Options)
	if err != nil {
		return nil, nil, err
	}
	return membersJSON, optionsJSON, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
