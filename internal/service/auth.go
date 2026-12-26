package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stillroom-cinema/stillroom-engine/internal/repository"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
	"golang.org/x/crypto/bcrypt"
)

type AuthService struct {
	userRepo    repository.UserRepository
	sessionRepo repository.SessionRepository
	jwtSecret   []byte
}

func NewAuthService(userRepo repository.UserRepository, sessionRepo repository.SessionRepository, jwtSecret string) *AuthService {
	return &AuthService{
		userRepo:    userRepo,
		sessionRepo: sessionRepo,
		jwtSecret:   []byte(jwtSecret),
	}
}

func (s *AuthService) RegisterUser(ctx context.Context, user *types.User) error {
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(user.Password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	user.Password = string(hashedPassword)
	user.Role = types.RoleUser

	err = s.userRepo.CreateUser(ctx, user)
	if err != nil {
		return err
	}
	return nil
}

func generateRefreshToken() (string, error) {
	var token = make([]byte, 32)
	_, err := rand.Read(token)
	if err != nil {
		return "", err
	}

	res := base64.RawURLEncoding.EncodeToString(token)
	return res, nil
}

func hashToken(rawToken string) string {
	rawTokenBytes := []byte(rawToken)

	sum := sha256.Sum256(rawTokenBytes)
	return hex.EncodeToString(sum[:])
}

func (s *AuthService) generateAccessToken(userID, sessionID string) (string, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"id":  userID,
		"exp": time.Now().Add(time.Minute * 2).Unix(),
		"sid": sessionID,
	})

	return token.SignedString(s.jwtSecret)
}

func (s *AuthService) LoginUser(ctx context.Context, loginReq *types.LoginRequest, ipAddress string, userAgent string) (*types.LoginResponse, error) {
	user, err := s.userRepo.GetUserByEmailOrUsername(ctx, loginReq.Identifier)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, types.ErrInvalidCredentials
		}
		return nil, err
	}
	err = bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(loginReq.Password))

	if err != nil {
		return nil, types.ErrInvalidCredentials
	}

	rawToken, err := generateRefreshToken()
	if err != nil {
		return nil, types.ErrFailedToGetRefreshToken
	}

	tokenHash := hashToken(rawToken)
	expiresAt := time.Now().UTC().Add(time.Hour * 24 * 7)

	session, err := s.sessionRepo.CreateSession(ctx, user.Id, tokenHash, expiresAt, ipAddress, userAgent)
	if err != nil {
		return nil, err
	}

	accessToken, err := s.generateAccessToken(user.Id, session.Id)
	if err != nil {
		return nil, err
	}

	return &types.LoginResponse{
		AccessToken:  accessToken,
		RefreshToken: rawToken,
	}, nil
}

func (s *AuthService) GetUser(ctx context.Context, id string) (*types.UserReponse, error) {
	user, err := s.userRepo.GetUserById(ctx, id)
	if err != nil {
		return nil, err
	}
	return user, nil
}

func (s *AuthService) DeleteUser(ctx context.Context, id string) error {
	return s.userRepo.DeleteUserById(ctx, id)
}

func (s *AuthService) AuthRefresh(ctx context.Context, input *types.AuthRefreshReq) (*types.LoginResponse, error) {
	oldTokenHash := hashToken(input.RefreshToken)

	newRawToken, err := generateRefreshToken()
	if err != nil {
		slog.Error("failed to generate token", "error", err)
		return nil, types.ErrFailedToGetRefreshToken
	}

	newTokenHash := hashToken(newRawToken)
	newExpiresAt := time.Now().UTC().Add(time.Hour * 24 * 7)

	session, err := s.sessionRepo.RotateSession(ctx, oldTokenHash, newTokenHash, newExpiresAt)
	if err != nil {
		slog.Error("failed to rotate session", "error", err)
		return nil, err
	}

	accessToken, err := s.generateAccessToken(session.UserId, session.Id)
	if err != nil {
		slog.Error("failed to generate access token", "error", err)
		return nil, err
	}

	return &types.LoginResponse{
		AccessToken:  accessToken,
		RefreshToken: newRawToken,
	}, nil
}

func (s *AuthService) Logout(ctx context.Context, input *types.AuthRefreshReq) error {
	tokenHash := hashToken(input.RefreshToken)
	return s.sessionRepo.DeleteSessionByToken(ctx, tokenHash)
}

func (s *AuthService) LogoutAll(ctx context.Context, userID string) error {
	return s.sessionRepo.DeleteSessionsByUserID(ctx, userID)
}
