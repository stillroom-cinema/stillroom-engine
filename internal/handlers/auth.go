package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/stillroom-cinema/stillroom-engine/internal/middleware"
	"github.com/stillroom-cinema/stillroom-engine/internal/service"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
	"github.com/stillroom-cinema/stillroom-engine/internal/utils/response"
)

type AuthHandler struct {
	authService *service.AuthService
}

func NewAuthHandler(authService *service.AuthService) *AuthHandler {
	return &AuthHandler{
		authService: authService,
	}
}

func (ah *AuthHandler) RegisterRoutes(mux *http.ServeMux, authMiddleware *middleware.AuthMiddleware) {
	mux.HandleFunc("POST /v1/auth/register", ah.Register)
	mux.HandleFunc("POST /v1/auth/login", ah.Login)

	mux.HandleFunc("GET /v1/auth/me", authMiddleware.RequireAuthFunc(ah.GetMe))
	mux.HandleFunc("DELETE /v1/auth/me", authMiddleware.RequireAuthFunc(ah.DeleteMe))
	mux.HandleFunc("POST /v1/auth/refresh", ah.AuthRefresh)
	mux.HandleFunc("POST /v1/auth/logout", ah.Logout)
	mux.HandleFunc("POST /v1/auth/logout-all", authMiddleware.RequireAuthFunc(ah.LogoutAll))
}

func (ah *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var registerUser types.RegisterRequest

	err := json.NewDecoder(r.Body).Decode(&registerUser)

	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	// request validation
	if err := validator.New().Struct(registerUser); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}

	var user = types.User{
		Email:    registerUser.Email,
		Password: registerUser.Password,
		Username: registerUser.Username,
	}

	error := ah.authService.RegisterUser(r.Context(), &user)

	if error != nil {
		if errors.Is(error, types.ErrDuplicateEmail) || errors.Is(error, types.ErrDuplicateUsername) {
			response.WriteJson(w, http.StatusConflict, response.GeneralError(error))
			return
		}
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(error))
		return
	}

	response.WriteJson(w, http.StatusCreated, map[string]string{
		"message": "user registered",
		"user_id": user.Id,
	})
}

func (ah *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var loginRequest types.LoginRequest

	err := json.NewDecoder(r.Body).Decode(&loginRequest)

	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	// request validation
	if err := validator.New().Struct(loginRequest); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}

	res, err := ah.authService.LoginUser(r.Context(), &loginRequest, clientIP(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, types.ErrInvalidCredentials) {
			response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(err))
			return
		}
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(fmt.Errorf("internal server error")))
		return
	}
	response.WriteJson(w, http.StatusOK, res)
}

func (ah *AuthHandler) GetMe(w http.ResponseWriter, r *http.Request) {
	id, ok := middleware.GetUserID(r.Context())
	if !ok {
		response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(fmt.Errorf("unauthorized")))
		return
	}
	user, err := ah.authService.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			response.WriteJson(w, http.StatusNotFound, response.GeneralError(fmt.Errorf("user not found")))
			return
		}
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(fmt.Errorf("internal server error")))
		return
	}
	response.WriteJson(w, http.StatusOK, user)
}

func (ah *AuthHandler) DeleteMe(w http.ResponseWriter, r *http.Request) {
	id, ok := middleware.GetUserID(r.Context())
	if !ok {
		response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(fmt.Errorf("unauthorized")))
		return
	}

	if err := ah.authService.DeleteUser(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			response.WriteJson(w, http.StatusNotFound, response.GeneralError(fmt.Errorf("user not found")))
			return
		}
		if errors.Is(err, types.ErrLastAdmin) {
			response.WriteJson(w, http.StatusConflict, response.GeneralError(fmt.Errorf("last admin")))
			return
		}

		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(fmt.Errorf("internal server error")))
		return
	}

	response.WriteJson(w, http.StatusOK, map[string]string{
		"message": "user deleted",
	})
}

func (ah *AuthHandler) AuthRefresh(w http.ResponseWriter, r *http.Request) {
	var refreshReq types.AuthRefreshReq

	err := json.NewDecoder(r.Body).Decode(&refreshReq)

	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	// request validation
	if err := validator.New().Struct(refreshReq); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}

	res, err := ah.authService.AuthRefresh(r.Context(), &refreshReq)
	if err != nil {
		if errors.Is(err, types.ErrInvalidRefreshToken) {
			response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(err))
			return
		}
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(fmt.Errorf("internal server error")))
		return
	}
	response.WriteJson(w, http.StatusOK, res)
}

func (ah *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	var logoutReq types.AuthRefreshReq

	err := json.NewDecoder(r.Body).Decode(&logoutReq)
	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	if err := validator.New().Struct(logoutReq); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}

	if err := ah.authService.Logout(r.Context(), &logoutReq); err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(fmt.Errorf("internal server error")))
		return
	}

	response.WriteJson(w, http.StatusOK, map[string]string{
		"message": "logged out",
	})
}

func (ah *AuthHandler) LogoutAll(w http.ResponseWriter, r *http.Request) {
	id, ok := middleware.GetUserID(r.Context())
	if !ok {
		response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(fmt.Errorf("unauthorized")))
		return
	}

	if err := ah.authService.LogoutAll(r.Context(), id); err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(fmt.Errorf("internal server error")))
		return
	}

	response.WriteJson(w, http.StatusOK, map[string]string{
		"message": "logged out from all sessions",
	})
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
