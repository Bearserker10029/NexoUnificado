package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	mysql "github.com/go-sql-driver/mysql"
)

var (
	// ErrNotFound indica que la persona todavía no tiene marcaciones ese día.
	ErrNotFound = errors.New("sin marcaciones para ese día")
	// Errores de negocio: se muestran tal cual en la interfaz.
	ErrAlreadyCheckedIn  = errors.New("ya registraste tu entrada hoy")
	ErrNotCheckedIn      = errors.New("todavía no registraste tu entrada hoy")
	ErrAlreadyCheckedOut = errors.New("ya registraste tu salida hoy")
	ErrOpenBreak         = errors.New("termina el descanso actual antes de continuar")
	ErrNoOpenBreak       = errors.New("no hay un descanso en curso")
)

// attendanceStore es la superficie que usan los handlers. Permite probar la
// capa HTTP sin una base de datos real.
type attendanceStore interface {
	Day(ctx context.Context, tenant, username, date string) (*DayRecord, error)
	Records(ctx context.Context, tenant, username, from, to string) ([]*DayRecord, error)
	Users(ctx context.Context, tenant string) ([]UserSummary, error)
	CheckIn(ctx context.Context, identity *Identity, now time.Time, ip string) (*DayRecord, error)
	CheckOut(ctx context.Context, identity *Identity, now time.Time, ip string) (*DayRecord, error)
	StartBreak(ctx context.Context, identity *Identity, now time.Time, ip string) (*DayRecord, error)
	EndBreak(ctx context.Context, identity *Identity, now time.Time, ip string) (*DayRecord, error)
	Ping(ctx context.Context) error
	Close() error
}

// DayRecord es una jornada de una persona en una empresa. Las horas se
// guardan en UTC; la fecha de trabajo es la fecha local de la empresa.
type DayRecord struct {
	ID          int64
	Tenant      string
	Username    string
	DisplayName string
	WorkDate    string
	CheckIn     *time.Time
	CheckOut    *time.Time
	Breaks      []BreakRecord
}

type BreakRecord struct {
	ID        int64
	StartedAt time.Time
	EndedAt   *time.Time
}

type UserSummary struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
}

// Store implementa la persistencia en la misma MariaDB de Nextcloud, en una
// base propia y aislada por empresa.
type Store struct {
	db  *sql.DB
	loc *time.Location
}

func newStore(config *Config) (*Store, error) {
	mysqlConfig := mysql.NewConfig()
	mysqlConfig.User = config.DBUser
	mysqlConfig.Passwd = config.DBPassword
	mysqlConfig.Net = "tcp"
	mysqlConfig.Addr = fmt.Sprintf("%s:%d", config.DBHost, config.DBPort)
	mysqlConfig.DBName = config.DBName
	mysqlConfig.ParseTime = true
	mysqlConfig.Loc = time.UTC
	mysqlConfig.Collation = "utf8mb4_unicode_ci"
	mysqlConfig.Timeout = 5 * time.Second
	mysqlConfig.ReadTimeout = 10 * time.Second
	mysqlConfig.WriteTimeout = 10 * time.Second

	db, err := sql.Open("mysql", mysqlConfig.FormatDSN())
	if err != nil {
		return nil, fmt.Errorf("no se pudo abrir la base de asistencia: %w", err)
	}
	db.SetMaxOpenConns(12)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetConnMaxIdleTime(2 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("la base de asistencia no responde: %w", err)
	}
	store := &Store{db: db, loc: config.Location}
	if err := store.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("base de asistencia no inicializada")
	}
	return s.db.PingContext(ctx)
}

func (s *Store) migrate(ctx context.Context) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS attendance_days (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
			tenant VARCHAR(31) NOT NULL,
			username VARCHAR(64) NOT NULL,
			display_name VARCHAR(255) NOT NULL,
			work_date DATE NOT NULL,
			check_in DATETIME(6) NULL,
			check_out DATETIME(6) NULL,
			created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
			updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
			PRIMARY KEY (id),
			UNIQUE KEY uq_attendance_day (tenant, username, work_date),
			KEY idx_attendance_tenant_date (tenant, work_date)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS attendance_breaks (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
			day_id BIGINT UNSIGNED NOT NULL,
			tenant VARCHAR(31) NOT NULL,
			username VARCHAR(64) NOT NULL,
			started_at DATETIME(6) NOT NULL,
			ended_at DATETIME(6) NULL,
			PRIMARY KEY (id),
			KEY idx_attendance_breaks_day (day_id),
			KEY idx_attendance_breaks_tenant_user (tenant, username),
			CONSTRAINT fk_attendance_breaks_day FOREIGN KEY (day_id)
				REFERENCES attendance_days (id) ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS attendance_audit (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
			tenant VARCHAR(31) NOT NULL,
			username VARCHAR(64) NOT NULL,
			action VARCHAR(16) NOT NULL,
			work_date DATE NOT NULL,
			detail VARCHAR(255) NOT NULL DEFAULT '',
			created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
			PRIMARY KEY (id),
			KEY idx_attendance_audit_tenant_date (tenant, work_date)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
	}
	for _, statement := range statements {
		if _, err := s.db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("no se pudo preparar la base de asistencia: %w", err)
		}
	}
	return nil
}

func (s *Store) localDate(now time.Time) string {
	return now.In(s.loc).Format("2006-01-02")
}

func (s *Store) utc(now time.Time) time.Time {
	return now.UTC().Truncate(time.Microsecond)
}

func (s *Store) Day(ctx context.Context, tenant, username, date string) (*DayRecord, error) {
	record, err := s.dayByDate(ctx, s.db, tenant, username, date)
	if err != nil {
		return nil, err
	}
	breaks, err := s.breaksForDays(ctx, s.db, tenant, []int64{record.ID})
	if err != nil {
		return nil, err
	}
	record.Breaks = breaks[record.ID]
	return record, nil
}

func (s *Store) Records(ctx context.Context, tenant, username, from, to string) ([]*DayRecord, error) {
	query := `SELECT d.id, d.tenant, d.username, d.display_name,
			DATE_FORMAT(d.work_date, '%Y-%m-%d'), d.check_in, d.check_out,
			b.id, b.started_at, b.ended_at
		FROM attendance_days d
		LEFT JOIN attendance_breaks b ON b.day_id = d.id
		WHERE d.tenant = ? AND d.work_date BETWEEN ? AND ?`
	args := []any{tenant, from, to}
	if username != "" {
		query += ` AND d.username = ?`
		args = append(args, username)
	}
	query += ` ORDER BY d.work_date DESC, d.username ASC, b.started_at ASC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	records := []*DayRecord{}
	index := map[int64]*DayRecord{}
	for rows.Next() {
		var record DayRecord
		var breakID sql.NullInt64
		var breakStarted sql.NullTime
		var breakEnded sql.NullTime
		if err := rows.Scan(
			&record.ID, &record.Tenant, &record.Username, &record.DisplayName,
			&record.WorkDate, &record.CheckIn, &record.CheckOut,
			&breakID, &breakStarted, &breakEnded,
		); err != nil {
			return nil, err
		}
		existing := index[record.ID]
		if existing == nil {
			copy := record
			copy.Breaks = []BreakRecord{}
			index[record.ID] = &copy
			records = append(records, &copy)
			existing = &copy
		}
		if breakID.Valid && breakStarted.Valid {
			started := breakStarted.Time
			var ended *time.Time
			if breakEnded.Valid {
				value := breakEnded.Time
				ended = &value
			}
			existing.Breaks = append(existing.Breaks, BreakRecord{
				ID:        breakID.Int64,
				StartedAt: started,
				EndedAt:   ended,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

func (s *Store) Users(ctx context.Context, tenant string) ([]UserSummary, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT username, MAX(display_name)
		 FROM attendance_days
		 WHERE tenant = ?
		 GROUP BY username
		 ORDER BY MAX(display_name) ASC, username ASC`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []UserSummary{}
	for rows.Next() {
		var user UserSummary
		if err := rows.Scan(&user.Username, &user.DisplayName); err != nil {
			return nil, err
		}
		users = append(users, user)
	}
	return users, rows.Err()
}

func (s *Store) CheckIn(ctx context.Context, identity *Identity, now time.Time, ip string) (*DayRecord, error) {
	date := s.localDate(now)
	at := s.utc(now)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		`INSERT INTO attendance_days (tenant, username, display_name, work_date, check_in)
		 VALUES (?, ?, ?, ?, ?)`,
		identity.Tenant, identity.Username, identity.DisplayName, date, at)
	if err != nil {
		if isDuplicateKey(err) {
			return nil, ErrAlreadyCheckedIn
		}
		return nil, err
	}
	if err := audit(ctx, tx, identity, "check_in", date, ip); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.Day(ctx, identity.Tenant, identity.Username, date)
}

func (s *Store) CheckOut(ctx context.Context, identity *Identity, now time.Time, ip string) (*DayRecord, error) {
	date := s.localDate(now)
	at := s.utc(now)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	record, err := s.dayForUpdate(ctx, tx, identity.Tenant, identity.Username, date)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotCheckedIn
	}
	if err != nil {
		return nil, err
	}
	if record.CheckIn == nil {
		return nil, ErrNotCheckedIn
	}
	if record.CheckOut != nil {
		return nil, ErrAlreadyCheckedOut
	}
	// Una salida cierra cualquier descanso que haya quedado abierto.
	if _, err := tx.ExecContext(ctx,
		`UPDATE attendance_breaks SET ended_at = ? WHERE day_id = ? AND ended_at IS NULL`,
		at, record.ID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE attendance_days SET check_out = ? WHERE id = ?`, at, record.ID); err != nil {
		return nil, err
	}
	if err := audit(ctx, tx, identity, "check_out", date, ip); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.Day(ctx, identity.Tenant, identity.Username, date)
}

func (s *Store) StartBreak(ctx context.Context, identity *Identity, now time.Time, ip string) (*DayRecord, error) {
	date := s.localDate(now)
	at := s.utc(now)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	record, err := s.dayForUpdate(ctx, tx, identity.Tenant, identity.Username, date)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotCheckedIn
	}
	if err != nil {
		return nil, err
	}
	if record.CheckIn == nil {
		return nil, ErrNotCheckedIn
	}
	if record.CheckOut != nil {
		return nil, ErrAlreadyCheckedOut
	}
	var open int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM attendance_breaks WHERE day_id = ? AND ended_at IS NULL`,
		record.ID).Scan(&open); err != nil {
		return nil, err
	}
	if open > 0 {
		return nil, ErrOpenBreak
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO attendance_breaks (day_id, tenant, username, started_at) VALUES (?, ?, ?, ?)`,
		record.ID, identity.Tenant, identity.Username, at); err != nil {
		return nil, err
	}
	if err := audit(ctx, tx, identity, "break_start", date, ip); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.Day(ctx, identity.Tenant, identity.Username, date)
}

func (s *Store) EndBreak(ctx context.Context, identity *Identity, now time.Time, ip string) (*DayRecord, error) {
	date := s.localDate(now)
	at := s.utc(now)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	record, err := s.dayForUpdate(ctx, tx, identity.Tenant, identity.Username, date)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotCheckedIn
	}
	if err != nil {
		return nil, err
	}
	if record.CheckOut != nil {
		return nil, ErrAlreadyCheckedOut
	}
	var breakID int64
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM attendance_breaks WHERE day_id = ? AND ended_at IS NULL ORDER BY id DESC LIMIT 1 FOR UPDATE`,
		record.ID).Scan(&breakID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoOpenBreak
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE attendance_breaks SET ended_at = ? WHERE id = ?`, at, breakID); err != nil {
		return nil, err
	}
	if err := audit(ctx, tx, identity, "break_end", date, ip); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.Day(ctx, identity.Tenant, identity.Username, date)
}

func (s *Store) dayByDate(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, tenant, username, date string) (*DayRecord, error) {
	record := &DayRecord{}
	err := queryer.QueryRowContext(ctx,
		`SELECT id, tenant, username, display_name, DATE_FORMAT(work_date, '%Y-%m-%d'), check_in, check_out
		 FROM attendance_days
		 WHERE tenant = ? AND username = ? AND work_date = ?`,
		tenant, username, date).Scan(
		&record.ID, &record.Tenant, &record.Username, &record.DisplayName,
		&record.WorkDate, &record.CheckIn, &record.CheckOut,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	record.Breaks = []BreakRecord{}
	return record, nil
}

func (s *Store) dayForUpdate(ctx context.Context, tx *sql.Tx, tenant, username, date string) (*DayRecord, error) {
	record := &DayRecord{}
	err := tx.QueryRowContext(ctx,
		`SELECT id, tenant, username, display_name, DATE_FORMAT(work_date, '%Y-%m-%d'), check_in, check_out
		 FROM attendance_days
		 WHERE tenant = ? AND username = ? AND work_date = ?
		 FOR UPDATE`,
		tenant, username, date).Scan(
		&record.ID, &record.Tenant, &record.Username, &record.DisplayName,
		&record.WorkDate, &record.CheckIn, &record.CheckOut,
	)
	if err != nil {
		return nil, err
	}
	record.Breaks = []BreakRecord{}
	return record, nil
}

func (s *Store) breaksForDays(ctx context.Context, queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, tenant string, dayIDs []int64) (map[int64][]BreakRecord, error) {
	result := map[int64][]BreakRecord{}
	if len(dayIDs) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(dayIDs))
	args := make([]any, 0, len(dayIDs)+1)
	args = append(args, tenant)
	for index, id := range dayIDs {
		placeholders[index] = "?"
		args = append(args, id)
	}
	rows, err := queryer.QueryContext(ctx,
		`SELECT day_id, id, started_at, ended_at
		 FROM attendance_breaks
		 WHERE tenant = ? AND day_id IN (`+strings.Join(placeholders, ",")+`)
		 ORDER BY started_at ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var dayID int64
		var item BreakRecord
		if err := rows.Scan(&dayID, &item.ID, &item.StartedAt, &item.EndedAt); err != nil {
			return nil, err
		}
		result[dayID] = append(result[dayID], item)
	}
	return result, rows.Err()
}

func audit(ctx context.Context, tx *sql.Tx, identity *Identity, action, date, ip string) error {
	detail := strings.TrimSpace(ip)
	if len(detail) > 255 {
		detail = detail[:255]
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO attendance_audit (tenant, username, action, work_date, detail)
		 VALUES (?, ?, ?, ?, ?)`,
		identity.Tenant, identity.Username, action, date, detail)
	return err
}

func isDuplicateKey(err error) bool {
	var mysqlError *mysql.MySQLError
	return errors.As(err, &mysqlError) && mysqlError.Number == 1062
}
