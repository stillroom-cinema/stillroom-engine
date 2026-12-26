package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type UserRepository struct {
	db *sql.DB
}

func NewUserRepository(db *sql.DB) *UserRepository {
	return &UserRepository{
		db: db,
	}
}

func (userRepo *UserRepository) CreateUser(ctx context.Context, user *types.User) error {
	query := `
		INSERT INTO users (username, email, password)
		VALUES ($1, $2, $3)
		RETURNING id, created_at, updated_at, role
	`

	err := userRepo.db.QueryRowContext(ctx, query, user.Username, user.Email, user.Password).Scan(&user.Id, &user.CreatedAt, &user.UpdatedAt, &user.Role)

	if err != nil {
		var pgErr *pgconn.PgError

		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			switch pgErr.ConstraintName {
			case "user_email_key":
				return types.ErrDuplicateEmail
			case "user_username_key":
				return types.ErrDuplicateUsername
			}
		}
		return err
	}
	return nil
}

func (userRepo *UserRepository) GetUserByEmailOrUsername(ctx context.Context, identifier string) (*types.User, error) {
	query := `
		SELECT id, username, password, role FROM users
		WHERE username=$1 OR email=$1
	`
	var user types.User
	err := userRepo.db.QueryRowContext(ctx, query, identifier).Scan(&user.Id, &user.Username, &user.Password, &user.Role)

	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (userRepo *UserRepository) GetUserById(ctx context.Context, id string) (*types.UserReponse, error) {
	var user types.UserReponse

	query := `
		SELECT id, username, email, role, created_at, updated_at FROM users
		WHERE id=$1
	`
	err := userRepo.db.QueryRowContext(ctx, query, id).Scan(&user.Id, &user.Username, &user.Email, &user.Role, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (userRepo *UserRepository) DeleteUserById(ctx context.Context, id string) error {
	tx, err := userRepo.db.BeginTx(ctx, &sql.TxOptions{
		Isolation: sql.LevelReadCommitted,
	})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, adminMembershipLockKey); err != nil {
		return err
	}

	var userRole types.UserRole
	err = tx.QueryRowContext(ctx, `SELECT role FROM users WHERE id = $1`, id).Scan(&userRole)
	if err != nil {
		return err
	}

	if userRole == types.RoleAdmin {
		countAdminQuery := `SELECT count(*) FROM users WHERE role = $1`

		var adminCount int
		err = tx.QueryRowContext(ctx, countAdminQuery, types.RoleAdmin).Scan(&adminCount)
		if err != nil {
			return err
		}

		if adminCount <= 1 {
			return types.ErrLastAdmin
		}
	}

	query := `DELETE FROM users WHERE id = $1`
	res, err := tx.ExecContext(ctx, query, id)
	if err != nil {
		return err
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}

	return tx.Commit()
}

// adminMembershipLockKey is a fixed advisory lock ID shared by every operation
// that changes admin membership (bootstrap, future promote/demote, and last-admin deletion).
const adminMembershipLockKey int64 = 48291047291047

func (userRepo *UserRepository) CreateInitialAdmin(ctx context.Context, admin *types.RegisterRequest) error {
	tx, err := userRepo.db.BeginTx(ctx, &sql.TxOptions{
		Isolation: sql.LevelReadCommitted,
	})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, adminMembershipLockKey); err != nil {
		return err
	}

	var adminExists bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE role = $1)`, types.RoleAdmin).Scan(&adminExists)
	if err != nil {
		return err
	}

	if adminExists {
		return types.ErrAdminAlreadyExists
	}

	query := `
		INSERT INTO users (username, email, password, role)
		VALUES ($1, $2, $3, $4)
	`

	_, err = tx.ExecContext(ctx, query, admin.Username, admin.Email, admin.Password, types.RoleAdmin)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			switch pgErr.ConstraintName {
			case "user_email_key":
				return types.ErrDuplicateEmail
			case "user_username_key":
				return types.ErrDuplicateUsername
			}
		}
		return err
	}
	return tx.Commit()
}
