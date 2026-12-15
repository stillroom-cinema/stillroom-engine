package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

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
}

func (ah *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var user types.User

	err := json.NewDecoder(r.Body).Decode(&user)

	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	// request validation
	if err := validator.New().Struct(user); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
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

	token, err := ah.authService.LoginUser(r.Context(), &loginRequest)
	if err != nil {
		response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(err))
		return
	}
	response.WriteJson(w, http.StatusOK, map[string]string{
		"accessToken": token,
	})
}

func (ah *AuthHandler) GetMe(w http.ResponseWriter, r *http.Request) {
	id, ok := middleware.GetUserID(r.Context())
	if !ok {
		response.WriteJson(w, http.StatusUnauthorized, response.GeneralError(fmt.Errorf("unauthorized")))
		return
	}
	user, err := ah.authService.GetUser(r.Context(), id)
	if err != nil {
		response.WriteJson(w, http.StatusNotFound, response.GeneralError(err))
		return
	}
	response.WriteJson(w, http.StatusOK, user)
}
