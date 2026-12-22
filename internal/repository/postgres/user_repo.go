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
		RETURNING id, created_at, updated_at
	`

	err := userRepo.db.QueryRowContext(ctx, query, user.Username, user.Email, user.Password).Scan(&user.Id, &user.CreatedAt, &user.UpdatedAt)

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
		SELECT id, username, password FROM users
		WHERE username=$1 OR email=$1
	`
	var user types.User
	err := userRepo.db.QueryRowContext(ctx, query, identifier).Scan(&user.Id, &user.Username, &user.Password)

	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (userRepo *UserRepository) GetUserById(ctx context.Context, id string) (*types.UserReponse, error) {
	var user types.UserReponse

	query := `
		SELECT id, username, email, created_at, updated_at FROM users
		WHERE id=$1
	`
	err := userRepo.db.QueryRowContext(ctx, query, id).Scan(&user.Id, &user.Username, &user.Email, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (userRepo *UserRepository) DeleteUserById(ctx context.Context, id string) error {
	query := `DELETE FROM users WHERE id = $1`
	res, err := userRepo.db.ExecContext(ctx, query, id)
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

	return nil
}
