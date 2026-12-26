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

type TvHandler struct {
	tvService *service.TvService
}

func NewTvHandler(tvService *service.TvService) *TvHandler {
	return &TvHandler{
		tvService: tvService,
	}
}

func (tvh *TvHandler) RegisterRoutes(mux *http.ServeMux, authMiddleware *middleware.AuthMiddleware) {
	// Public routes
	mux.HandleFunc("GET /v1/series", tvh.GetTvShows)
	mux.HandleFunc("GET /v1/series/{id}", tvh.GetTvSeries)
	mux.HandleFunc("GET /v1/seasons/{id}", tvh.GetTvSeason)

	// Protected admin routes
	mux.HandleFunc("POST /v1/series", authMiddleware.RequireAdminFunc(tvh.CreateTvSeries))
	mux.HandleFunc("POST /v1/series/{id}/seasons", authMiddleware.RequireAdminFunc(tvh.CreateTvShowSeason))
}

func (tvh *TvHandler) CreateTvSeries(w http.ResponseWriter, r *http.Request) {
	var newTvShow types.CreateSeriesRequest

	err := json.NewDecoder(r.Body).Decode(&newTvShow)

	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	if err := validator.New().Struct(newTvShow); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}

	tvShow, err := tvh.tvService.CreateTvSeries(r.Context(), &newTvShow)

	// If cache invalidation fails, we log the error but do not return it to the client, as the genre creation was successful.
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusCreated, tvShow)
}

func (tvh *TvHandler) GetTvShows(w http.ResponseWriter, r *http.Request) {
	tvShows, err := tvh.tvService.GetTvShows(r.Context())
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}
	response.WriteJson(w, http.StatusOK, tvShows)
}

func (tvh *TvHandler) CreateTvShowSeason(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("series id required")))
		return
	}

	var newTvSeason types.CreateSeasonRequest

	err := json.NewDecoder(r.Body).Decode(&newTvSeason)

	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	if err := validator.New().Struct(newTvSeason); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}

	res, err := tvh.tvService.CreateSeason(r.Context(), id, &newTvSeason)
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusCreated, res)
}

func (tvh *TvHandler) GetTvSeason(w http.ResponseWriter, r *http.Request) {
	seasonId := r.PathValue("id")

	if seasonId == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("season id required")))
		return
	}

	res, err := tvh.tvService.GetSeason(r.Context(), seasonId)

	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusOK, res)
}

func (tvh *TvHandler) GetTvSeries(w http.ResponseWriter, r *http.Request) {
	seriesId := r.PathValue("id")

	if seriesId == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("series id required")))
		return
	}

	res, err := tvh.tvService.GetSeries(r.Context(), seriesId)

	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusOK, res)
}
