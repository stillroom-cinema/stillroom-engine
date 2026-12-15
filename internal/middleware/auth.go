package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stillroom-cinema/stillroom-engine/internal/utils/response"
)

// contextKey is an unexported custom type to avoid context key collisions
type contextKey string

const (
	userIDKey   contextKey = "userID"
	usernameKey contextKey = "username"
)

type AuthMiddleware struct {
	jwtSecret []byte
}

func NewAuthMiddleware(secret string) *AuthMiddleware {
	return &AuthMiddleware{
		jwtSecret: []byte(secret),
	}
}

// RequireAuth wraps an http.Handler to ensure the request has a valid JWT
func (m *AuthMiddleware) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		if authHeader == "" {
			response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(errors.New("authorization header is required")))
			return
		}

		// Header must be in the format: "Bearer <token>"
		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" || strings.TrimSpace(parts[1]) == "" {
			response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(errors.New("invalid authorization header format")))
			return
		}

		tokenString := strings.TrimSpace(parts[1])

		// Parse and validate the JWT token
		token, err := jwt.Parse(tokenString, func(t *jwt.Token) (any, error) {
			// Verify signing method is HMAC
			if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
				return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
			}
			return m.jwtSecret, nil
		})

		if err != nil || !token.Valid {
			response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(errors.New("invalid or expired token")))
			return
		}

		// Extract claims
		claims, ok := token.Claims.(jwt.MapClaims)
		if !ok {
			response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(errors.New("invalid token claims")))
			return
		}

		userID, okID := claims["id"].(string)
		username, okUser := claims["username"].(string)
		if !okID || !okUser {
			response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(errors.New("token missing user identity")))
			return
		}

		// Inject user identity into request context
		ctx := r.Context()
		ctx = context.WithValue(ctx, userIDKey, userID)
		ctx = context.WithValue(ctx, usernameKey, username)

		// Call the next handler with the enriched context
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireAuthFunc is an ergonomic helper to protect http.HandlerFunc directly
func (m *AuthMiddleware) RequireAuthFunc(next http.HandlerFunc) http.HandlerFunc {
	return m.RequireAuth(next).ServeHTTP
}

// GetUserID retrieves the authenticated user's ID from context
func GetUserID(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(userIDKey).(string)
	return id, ok
}

// GetUsername retrieves the authenticated username from context
func GetUsername(ctx context.Context) (string, bool) {
	username, ok := ctx.Value(usernameKey).(string)
	return username, ok
}
