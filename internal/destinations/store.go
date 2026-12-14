// Package destinations stores user configuration: Wallets, Beneficiaries and
// the one split rule allowed per destination. It never stores money state.
package destinations

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalid     = errors.New("invalid destination configuration")
	ErrNotFound    = errors.New("destination not found")
	ErrConflict    = errors.New("destination already exists")
	ErrDestination = errors.New("destination has funds or pending transfers")
)

var walletCategories = map[string]bool{
	"savings": true, "emergency": true, "rent": true, "bills": true,
	"education": true, "travel": true, "investment": true, "other": true,
}

var beneficiaryCategories = map[string]bool{
	"family": true, "personal": true, "rent": true, "utilities": true,
	"education": true, "bills": true, "other": true,
}

type Wallet struct {
	ID          string
	UserID      string
	Name        string
	Category    string
	TargetKobo  *int64
	Description string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type Beneficiary struct {
	ID            string
	UserID        string
	Name          string
	Category      string
	BankName      string
	BankCode      string
	AccountNumber string
	AccountName   string
	Narration     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type Rule struct {
	ID              string
	UserID          string
	DestinationKind string
	DestinationID   string
	Priority        int
	FixedKobo       int64
	BasisPoints     int64
	Active          bool
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type WalletPatch struct {
	Name        *string
	Category    *string
	TargetKobo  *int64 // zero clears the target
	Description *string
}

type BeneficiaryPatch struct {
	Name          *string
	Category      *string
	BankName      *string
	BankCode      *string
	AccountNumber *string
	AccountName   *string
	Narration     *string
}

type RulePatch struct {
	Priority    *int
	FixedKobo   *int64
	BasisPoints *int64
	Active      *bool
}

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func NewID(prefix string) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(raw[:]), nil
}

// CreateWallet validates and stores a Wallet owned by userID.
func (s *Store) CreateWallet(ctx context.Context, wallet *Wallet) error {
	if s == nil || s.pool == nil || wallet == nil {
		return ErrInvalid
	}
	wallet.UserID = strings.TrimSpace(wallet.UserID)
	wallet.Name = strings.TrimSpace(wallet.Name)
	wallet.Category = strings.ToLower(strings.TrimSpace(wallet.Category))
	wallet.Description = strings.TrimSpace(wallet.Description)
	if err := validateOwner(wallet.UserID); err != nil {
		return err
	}
	if err := validateName(wallet.Name); err != nil {
		return err
	}
	if !walletCategories[wallet.Category] {
		return fmt.Errorf("%w: unsupported Wallet category", ErrInvalid)
	}
	if wallet.TargetKobo != nil && *wallet.TargetKobo <= 0 {
		return fmt.Errorf("%w: target amount must be positive", ErrInvalid)
	}
	if len(wallet.Description) > 500 {
		return fmt.Errorf("%w: description is too long", ErrInvalid)
	}
	id, err := NewID("wal_")
	if err != nil {
		return fmt.Errorf("generate Wallet ID")
	}
	wallet.ID = id
	err = s.pool.QueryRow(ctx, `
		INSERT INTO wallets (id, user_id, name, category, target_kobo, description)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING created_at, updated_at`,
		wallet.ID, wallet.UserID, wallet.Name, wallet.Category, wallet.TargetKobo, wallet.Description).
		Scan(&wallet.CreatedAt, &wallet.UpdatedAt)
	if err != nil {
		return fmt.Errorf("store Wallet: %w", err)
	}
	return nil
}

func (s *Store) ListWallets(ctx context.Context, userID string) ([]Wallet, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, name, category, target_kobo, description, created_at, updated_at
		FROM wallets WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list Wallets: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Wallet, error) {
		var w Wallet
		var target pgtype.Int8
		err := row.Scan(&w.ID, &w.UserID, &w.Name, &w.Category, &target, &w.Description, &w.CreatedAt, &w.UpdatedAt)
		w.TargetKobo = int8Pointer(target)
		return w, err
	})
}

func (s *Store) GetWallet(ctx context.Context, userID, id string) (Wallet, error) {
	var w Wallet
	var target pgtype.Int8
	err := s.pool.QueryRow(ctx, `
		SELECT id, user_id, name, category, target_kobo, description, created_at, updated_at
		FROM wallets WHERE user_id = $1 AND id = $2`, userID, id).
		Scan(&w.ID, &w.UserID, &w.Name, &w.Category, &target, &w.Description, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Wallet{}, ErrNotFound
	}
	if err != nil {
		return Wallet{}, fmt.Errorf("read Wallet: %w", err)
	}
	w.TargetKobo = int8Pointer(target)
	return w, nil
}

func (s *Store) UpdateWallet(ctx context.Context, userID, id string, patch WalletPatch) (Wallet, error) {
	wallet, err := s.GetWallet(ctx, userID, id)
	if err != nil {
		return Wallet{}, err
	}
	if patch.Name != nil {
		wallet.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Category != nil {
		wallet.Category = strings.ToLower(strings.TrimSpace(*patch.Category))
	}
	if patch.Description != nil {
		wallet.Description = strings.TrimSpace(*patch.Description)
	}
	if patch.TargetKobo != nil {
		if *patch.TargetKobo == 0 {
			wallet.TargetKobo = nil
		} else if *patch.TargetKobo < 0 {
			return Wallet{}, fmt.Errorf("%w: target amount must be positive", ErrInvalid)
		} else {
			target := *patch.TargetKobo
			wallet.TargetKobo = &target
		}
	}
	if err := validateName(wallet.Name); err != nil {
		return Wallet{}, err
	}
	if !walletCategories[wallet.Category] {
		return Wallet{}, fmt.Errorf("%w: unsupported Wallet category", ErrInvalid)
	}
	if len(wallet.Description) > 500 {
		return Wallet{}, fmt.Errorf("%w: description is too long", ErrInvalid)
	}
	err = s.pool.QueryRow(ctx, `
		UPDATE wallets SET name = $3, category = $4, target_kobo = $5, description = $6, updated_at = now()
		WHERE user_id = $1 AND id = $2
		RETURNING created_at, updated_at`,
		userID, id, wallet.Name, wallet.Category, wallet.TargetKobo, wallet.Description).
		Scan(&wallet.CreatedAt, &wallet.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Wallet{}, ErrNotFound
	}
	if err != nil {
		return Wallet{}, fmt.Errorf("update Wallet: %w", err)
	}
	return wallet, nil
}

// DeleteWallet removes a Wallet and its rule. It refuses while the Wallet holds
// money, because ledger accounts and history must outlive configuration.
func (s *Store) DeleteWallet(ctx context.Context, userID, id string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin Wallet deletion")
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists bool
	if err := tx.QueryRow(ctx, "SELECT true FROM wallets WHERE user_id = $1 AND id = $2 FOR UPDATE", userID, id).Scan(&exists); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("lock Wallet: %w", err)
	}
	var balance int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(CASE WHEN e.side = 'credit' THEN e.amount_kobo ELSE -e.amount_kobo END), 0)
		FROM ledger_entries AS e
		JOIN ledger_accounts AS a ON a.id = e.account_id
		WHERE a.kind = 'wallet_available' AND a.owner_id = $1 AND a.reference = $2`,
		userID, id).Scan(&balance); err != nil {
		return fmt.Errorf("read Wallet balance: %w", err)
	}
	if balance != 0 {
		return ErrDestination
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM split_rules WHERE user_id = $1 AND destination_kind = 'wallet' AND destination_id = $2`,
		userID, id); err != nil {
		return fmt.Errorf("delete Wallet rule: %w", err)
	}
	if _, err := tx.Exec(ctx, "DELETE FROM wallets WHERE user_id = $1 AND id = $2", userID, id); err != nil {
		return fmt.Errorf("delete Wallet: %w", err)
	}
	return tx.Commit(ctx)
}

func (s *Store) CreateBeneficiary(ctx context.Context, b *Beneficiary) error {
	if s == nil || s.pool == nil || b == nil {
		return ErrInvalid
	}
	b.UserID = strings.TrimSpace(b.UserID)
	b.Name = strings.TrimSpace(b.Name)
	b.Category = strings.ToLower(strings.TrimSpace(b.Category))
	b.BankName = strings.TrimSpace(b.BankName)
	b.BankCode = strings.TrimSpace(b.BankCode)
	b.AccountNumber = strings.TrimSpace(b.AccountNumber)
	b.AccountName = strings.TrimSpace(b.AccountName)
	b.Narration = strings.TrimSpace(b.Narration)
	if err := validateOwner(b.UserID); err != nil {
		return err
	}
	if err := validateName(b.Name); err != nil {
		return err
	}
	if !beneficiaryCategories[b.Category] {
		return fmt.Errorf("%w: unsupported Beneficiary category", ErrInvalid)
	}
	if b.BankName == "" || len(b.BankName) > 120 || b.BankCode == "" || len(b.BankCode) > 20 {
		return fmt.Errorf("%w: bank name and code are required", ErrInvalid)
	}
	if !isDigits(b.AccountNumber, 10) {
		return fmt.Errorf("%w: account number must be 10 digits", ErrInvalid)
	}
	if len(b.AccountName) > 120 || len(b.Narration) > 140 {
		return fmt.Errorf("%w: account name or narration is too long", ErrInvalid)
	}
	id, err := NewID("ben_")
	if err != nil {
		return fmt.Errorf("generate Beneficiary ID")
	}
	b.ID = id
	err = s.pool.QueryRow(ctx, `
		INSERT INTO beneficiaries (id, user_id, name, category, bank_name, bank_code, account_number, account_name, narration)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at, updated_at`,
		b.ID, b.UserID, b.Name, b.Category, b.BankName, b.BankCode, b.AccountNumber, b.AccountName, b.Narration).
		Scan(&b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrConflict
		}
		return fmt.Errorf("store Beneficiary: %w", err)
	}
	return nil
}

func (s *Store) ListBeneficiaries(ctx context.Context, userID string) ([]Beneficiary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, name, category, bank_name, bank_code, account_number, account_name, narration, created_at, updated_at
		FROM beneficiaries WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list Beneficiaries: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Beneficiary, error) {
		var b Beneficiary
		err := row.Scan(&b.ID, &b.UserID, &b.Name, &b.Category, &b.BankName, &b.BankCode,
			&b.AccountNumber, &b.AccountName, &b.Narration, &b.CreatedAt, &b.UpdatedAt)
		return b, err
	})
}

func (s *Store) GetBeneficiary(ctx context.Context, userID, id string) (Beneficiary, error) {
	var b Beneficiary
	err := s.pool.QueryRow(ctx, `
		SELECT id, user_id, name, category, bank_name, bank_code, account_number, account_name, narration, created_at, updated_at
		FROM beneficiaries WHERE user_id = $1 AND id = $2`, userID, id).
		Scan(&b.ID, &b.UserID, &b.Name, &b.Category, &b.BankName, &b.BankCode,
			&b.AccountNumber, &b.AccountName, &b.Narration, &b.CreatedAt, &b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Beneficiary{}, ErrNotFound
	}
	if err != nil {
		return Beneficiary{}, fmt.Errorf("read Beneficiary: %w", err)
	}
	return b, nil
}

func (s *Store) UpdateBeneficiary(ctx context.Context, userID, id string, patch BeneficiaryPatch) (Beneficiary, error) {
	b, err := s.GetBeneficiary(ctx, userID, id)
	if err != nil {
		return Beneficiary{}, err
	}
	if patch.Name != nil {
		b.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Category != nil {
		b.Category = strings.ToLower(strings.TrimSpace(*patch.Category))
	}
	if patch.BankName != nil {
		b.BankName = strings.TrimSpace(*patch.BankName)
	}
	if patch.BankCode != nil {
		b.BankCode = strings.TrimSpace(*patch.BankCode)
	}
	if patch.AccountNumber != nil {
		b.AccountNumber = strings.TrimSpace(*patch.AccountNumber)
	}
	if patch.AccountName != nil {
		b.AccountName = strings.TrimSpace(*patch.AccountName)
	}
	if patch.Narration != nil {
		b.Narration = strings.TrimSpace(*patch.Narration)
	}
	if err := validateName(b.Name); err != nil {
		return Beneficiary{}, err
	}
	if !beneficiaryCategories[b.Category] {
		return Beneficiary{}, fmt.Errorf("%w: unsupported Beneficiary category", ErrInvalid)
	}
	if b.BankName == "" || len(b.BankName) > 120 || b.BankCode == "" || len(b.BankCode) > 20 {
		return Beneficiary{}, fmt.Errorf("%w: bank name and code are required", ErrInvalid)
	}
	if !isDigits(b.AccountNumber, 10) {
		return Beneficiary{}, fmt.Errorf("%w: account number must be 10 digits", ErrInvalid)
	}
	if len(b.AccountName) > 120 || len(b.Narration) > 140 {
		return Beneficiary{}, fmt.Errorf("%w: account name or narration is too long", ErrInvalid)
	}
	err = s.pool.QueryRow(ctx, `
		UPDATE beneficiaries
		SET name = $3, category = $4, bank_name = $5, bank_code = $6,
		    account_number = $7, account_name = $8, narration = $9, updated_at = now()
		WHERE user_id = $1 AND id = $2
		RETURNING created_at, updated_at`,
		userID, id, b.Name, b.Category, b.BankName, b.BankCode, b.AccountNumber, b.AccountName, b.Narration).
		Scan(&b.CreatedAt, &b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Beneficiary{}, ErrNotFound
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return Beneficiary{}, ErrConflict
		}
		return Beneficiary{}, fmt.Errorf("update Beneficiary: %w", err)
	}
	return b, nil
}

// DeleteBeneficiary removes a Beneficiary and its rule, but not while a payout
// reservation for it is still open.
func (s *Store) DeleteBeneficiary(ctx context.Context, userID, id string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin Beneficiary deletion")
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var existing string
	err = tx.QueryRow(ctx, "SELECT id FROM beneficiaries WHERE user_id = $1 AND id = $2 FOR UPDATE", userID, id).Scan(&existing)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock Beneficiary: %w", err)
	}
	var pending int
	if err := tx.QueryRow(ctx, `
		SELECT count(*)
		FROM split_allocations AS a
		JOIN salary_receipts AS r ON r.id = a.receipt_id
		WHERE a.destination_kind = 'beneficiary' AND a.destination_id = $1
		  AND r.user_id = $2 AND a.status = 'payout_reserved'`, id, userID).Scan(&pending); err != nil {
		return fmt.Errorf("read pending transfers: %w", err)
	}
	if pending != 0 {
		return ErrDestination
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM split_rules WHERE user_id = $1 AND destination_kind = 'beneficiary' AND destination_id = $2`,
		userID, id); err != nil {
		return fmt.Errorf("delete Beneficiary rule: %w", err)
	}
	if _, err := tx.Exec(ctx, "DELETE FROM beneficiaries WHERE user_id = $1 AND id = $2", userID, id); err != nil {
		return fmt.Errorf("delete Beneficiary: %w", err)
	}
	return tx.Commit(ctx)
}

func (s *Store) CreateRule(ctx context.Context, rule *Rule) error {
	if s == nil || s.pool == nil || rule == nil {
		return ErrInvalid
	}
	rule.UserID = strings.TrimSpace(rule.UserID)
	rule.DestinationKind = strings.ToLower(strings.TrimSpace(rule.DestinationKind))
	rule.DestinationID = strings.TrimSpace(rule.DestinationID)
	if err := validateOwner(rule.UserID); err != nil {
		return err
	}
	if err := validateRule(rule); err != nil {
		return err
	}
	id, err := NewID("rule_")
	if err != nil {
		return fmt.Errorf("generate rule ID")
	}
	rule.ID = id

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin rule creation")
	}
	defer func() { _ = tx.Rollback(ctx) }()

	table := "wallets"
	if rule.DestinationKind == "beneficiary" {
		table = "beneficiaries"
	}
	var exists bool
	err = tx.QueryRow(ctx, "SELECT true FROM "+table+" WHERE user_id = $1 AND id = $2", rule.UserID, rule.DestinationID).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read rule destination: %w", err)
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO split_rules (id, user_id, destination_kind, destination_id, priority, fixed_kobo, basis_points, active)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING created_at, updated_at`,
		rule.ID, rule.UserID, rule.DestinationKind, rule.DestinationID, rule.Priority,
		rule.FixedKobo, rule.BasisPoints, rule.Active).
		Scan(&rule.CreatedAt, &rule.UpdatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrConflict
		}
		return fmt.Errorf("store split rule: %w", err)
	}
	return tx.Commit(ctx)
}

func (s *Store) ListRules(ctx context.Context, userID string, activeOnly bool) ([]Rule, error) {
	query := `
		SELECT id, user_id, destination_kind, destination_id, priority, fixed_kobo, basis_points, active, created_at, updated_at
		FROM split_rules WHERE user_id = $1`
	if activeOnly {
		query += " AND active"
	}
	query += " ORDER BY priority, created_at, id"
	rows, err := s.pool.Query(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("list split rules: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Rule, error) {
		var r Rule
		err := row.Scan(&r.ID, &r.UserID, &r.DestinationKind, &r.DestinationID, &r.Priority,
			&r.FixedKobo, &r.BasisPoints, &r.Active, &r.CreatedAt, &r.UpdatedAt)
		return r, err
	})
}

func (s *Store) GetRule(ctx context.Context, userID, id string) (Rule, error) {
	var r Rule
	err := s.pool.QueryRow(ctx, `
		SELECT id, user_id, destination_kind, destination_id, priority, fixed_kobo, basis_points, active, created_at, updated_at
		FROM split_rules WHERE user_id = $1 AND id = $2`, userID, id).
		Scan(&r.ID, &r.UserID, &r.DestinationKind, &r.DestinationID, &r.Priority,
			&r.FixedKobo, &r.BasisPoints, &r.Active, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Rule{}, ErrNotFound
	}
	if err != nil {
		return Rule{}, fmt.Errorf("read split rule: %w", err)
	}
	return r, nil
}

func (s *Store) UpdateRule(ctx context.Context, userID, id string, patch RulePatch) (Rule, error) {
	rule, err := s.GetRule(ctx, userID, id)
	if err != nil {
		return Rule{}, err
	}
	if patch.Priority != nil {
		rule.Priority = *patch.Priority
	}
	if patch.FixedKobo != nil {
		rule.FixedKobo = *patch.FixedKobo
		if rule.FixedKobo > 0 {
			rule.BasisPoints = 0
		}
	}
	if patch.BasisPoints != nil {
		rule.BasisPoints = *patch.BasisPoints
		if rule.BasisPoints > 0 {
			rule.FixedKobo = 0
		}
	}
	if patch.Active != nil {
		rule.Active = *patch.Active
	}
	if err := validateRule(&rule); err != nil {
		return Rule{}, err
	}
	err = s.pool.QueryRow(ctx, `
		UPDATE split_rules
		SET priority = $3, fixed_kobo = $4, basis_points = $5, active = $6, updated_at = now()
		WHERE user_id = $1 AND id = $2
		RETURNING created_at, updated_at`,
		userID, id, rule.Priority, rule.FixedKobo, rule.BasisPoints, rule.Active).
		Scan(&rule.CreatedAt, &rule.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Rule{}, ErrNotFound
	}
	if err != nil {
		return Rule{}, fmt.Errorf("update split rule: %w", err)
	}
	return rule, nil
}

func (s *Store) DeleteRule(ctx context.Context, userID, id string) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM split_rules WHERE user_id = $1 AND id = $2", userID, id)
	if err != nil {
		return fmt.Errorf("delete split rule: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func validateOwner(userID string) error {
	if userID == "" || len(userID) > 256 {
		return fmt.Errorf("%w: a verified user is required", ErrInvalid)
	}
	return nil
}

func validateName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > 120 {
		return fmt.Errorf("%w: name is required and must be at most 120 characters", ErrInvalid)
	}
	return nil
}

func validateRule(rule *Rule) error {
	if rule.DestinationKind != "wallet" && rule.DestinationKind != "beneficiary" {
		return fmt.Errorf("%w: destination kind must be wallet or beneficiary", ErrInvalid)
	}
	if rule.DestinationID == "" {
		return fmt.Errorf("%w: a destination is required", ErrInvalid)
	}
	if rule.Priority < 1 || rule.Priority > 10 {
		return fmt.Errorf("%w: priority must be between 1 and 10", ErrInvalid)
	}
	if rule.FixedKobo < 0 || rule.BasisPoints < 0 || rule.BasisPoints > 10000 {
		return fmt.Errorf("%w: allocation value is out of range", ErrInvalid)
	}
	if (rule.FixedKobo == 0) == (rule.BasisPoints == 0) {
		return fmt.Errorf("%w: use either a positive fixed amount or 1-10000 basis points", ErrInvalid)
	}
	return nil
}

func isDigits(value string, length int) bool {
	if len(value) != length {
		return false
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func int8Pointer(value pgtype.Int8) *int64 {
	if !value.Valid {
		return nil
	}
	amount := value.Int64
	return &amount
}
