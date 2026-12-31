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

type VideoHandler struct {
	videoService *service.VideoService
}

func NewVideoHandler(videoService *service.VideoService) *VideoHandler {
	return &VideoHandler{
		videoService: videoService,
	}
}

func (vh *VideoHandler) RegisterRoutes(mux *http.ServeMux, authMiddleware *middleware.AuthMiddleware) {
	mux.HandleFunc("GET /v1/genres", vh.GetGenres)
	mux.HandleFunc("GET /v1/videos", vh.GetVideos)
	mux.HandleFunc("GET /v1/videos/{id}", vh.GetVideo)

	// protected user routes
	mux.HandleFunc("GET /v1/videos/{id}/stream", authMiddleware.RequireAuthFunc(vh.GetStreamInfo))
	mux.HandleFunc("PUT /v1/videos/{id}/progress", authMiddleware.RequireAuthFunc(vh.UpdateVideoProgress))

	// protected admin routes
	mux.HandleFunc("POST /v1/genres", authMiddleware.RequireAdminFunc(vh.CreateGenre))
	mux.HandleFunc("PATCH /v1/genres/{id}", authMiddleware.RequireAdminFunc(vh.UpdateGenre))
	mux.HandleFunc("DELETE /v1/genres/{id}", authMiddleware.RequireAdminFunc(vh.DeleteGenre))
	mux.HandleFunc("POST /v1/videos", authMiddleware.RequireAdminFunc(vh.CreateVideo))
	mux.HandleFunc("POST /v1/videos/{id}/upload-url", authMiddleware.RequireAdminFunc(vh.GetUploadUrl))
	mux.HandleFunc("POST /v1/videos/{id}/upload-complete", authMiddleware.RequireAdminFunc(vh.UploadComplete))
	mux.HandleFunc("POST /v1/videos/{id}/upload/initiate", authMiddleware.RequireAdminFunc(vh.InitiateVideoUpload))
	mux.HandleFunc("POST /v1/videos/{id}/upload/part-urls", authMiddleware.RequireAdminFunc(vh.GetPartUrls))
	mux.HandleFunc("POST /v1/videos/{id}/upload/complete", authMiddleware.RequireAdminFunc(vh.CompleteMultiPartUpload))
	mux.HandleFunc("DELETE /v1/videos/{id}/delete", authMiddleware.RequireAdminFunc(vh.DeleteVideo))
}

func (vh *VideoHandler) GetGenres(w http.ResponseWriter, r *http.Request) {
	genres, err := vh.videoService.GetGenres(r.Context())
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	if len(genres) == 0 {
		response.WriteJson(w, http.StatusOK, []string{})
		return
	}

	response.WriteJson(w, http.StatusOK, genres)
}

func (vh *VideoHandler) CreateGenre(w http.ResponseWriter, r *http.Request) {
	var newGenre types.CreateGenre

	err := json.NewDecoder(r.Body).Decode(&newGenre)

	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	if err := validator.New().Struct(newGenre); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}
	genre, err := vh.videoService.CreateGenre(r.Context(), &newGenre)

	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusCreated, genre)
}

func (vh *VideoHandler) UpdateGenre(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("id is required")))
		return
	}

	var req types.UpdateGenre
	err := json.NewDecoder(r.Body).Decode(&req)
	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}
	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	if err := validator.New().Struct(req); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}

	genre, err := vh.videoService.UpdateGenre(r.Context(), id, &req)
	if err != nil {
		if errors.Is(err, types.ErrGenreNotFound) {
			response.WriteJson(w, http.StatusNotFound, response.GeneralError(err))
			return
		}
		if errors.Is(err, types.ErrDuplicateName) {
			response.WriteJson(w, http.StatusConflict, response.GeneralError(err))
			return
		}
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusOK, genre)
}

func (vh *VideoHandler) DeleteGenre(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("id is required")))
		return
	}

	if err := vh.videoService.DeleteGenre(r.Context(), id); err != nil {
		if errors.Is(err, types.ErrGenreNotFound) {
			response.WriteJson(w, http.StatusNotFound, response.GeneralError(err))
			return
		}
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusOK, map[string]string{
		"message": "genre deleted",
	})
}

func (vh *VideoHandler) CreateVideo(w http.ResponseWriter, r *http.Request) {
	var newVideo types.CreateVideoRequest

	err := json.NewDecoder(r.Body).Decode(&newVideo)

	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	if err := validator.New().Struct(newVideo); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}

	video, err := vh.videoService.CreateVideo(r.Context(), &newVideo)

	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusCreated, video)
}

func (vh *VideoHandler) GetVideos(w http.ResponseWriter, r *http.Request) {
	videos, err := vh.videoService.GetVideos(r.Context())
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}
	response.WriteJson(w, http.StatusOK, videos)
}

func (vh *VideoHandler) GetVideo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("id is required")))
		return
	}

	video, err := vh.videoService.GetVideoByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, types.ErrVideoNotFound) {
			response.WriteJson(w, http.StatusNotFound, response.GeneralError(err))
			return
		}
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusOK, video)
}

func (vh *VideoHandler) GetUploadUrl(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("id is required")))
		return
	}

	url, err := vh.videoService.GetUploadUrl(r.Context(), id)
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusOK, map[string]string{
		"url": url,
	})
}

func (vh *VideoHandler) UploadComplete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("id is required")))
		return
	}

	err := vh.videoService.UpdateVideoStatus(r.Context(), id)
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusOK, map[string]string{
		"message": "video status updated",
	})
}

func (vh *VideoHandler) GetStreamInfo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("id is required")))
		return
	}

	streamInfo, err := vh.videoService.GetStreamInfo(r.Context(), id)
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusOK, streamInfo)
}

func (vh *VideoHandler) UpdateVideoProgress(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("id is required")))
		return
	}

	var reqBody types.UpdateProgressRequest
	err := json.NewDecoder(r.Body).Decode(&reqBody)

	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	if err := validator.New().Struct(reqBody); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}

	res, err := vh.videoService.UpdateVideoProgress(r.Context(), id, reqBody.ProgressSeconds)
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusOK, res)
}

func (vh *VideoHandler) InitiateVideoUpload(w http.ResponseWriter, r *http.Request) {
	var id = r.PathValue("id")
	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("id not provided")))
		return
	}

	var reqBody types.InitiateVideoUpload
	err := json.NewDecoder(r.Body).Decode(&reqBody)

	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(err))
		return
	}

	if err := validator.New().Struct(reqBody); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}

	res, err := vh.videoService.InitiateVideoUpload(r.Context(), id, &reqBody)

	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusCreated, res)
}

func (vh *VideoHandler) GetPartUrls(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("invalid id")))
		return
	}

	var reqBody types.GetPartUrlsReq

	err := json.NewDecoder(r.Body).Decode(&reqBody)

	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err := validator.New().Struct(reqBody); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}
	// key is nothing but our id
	res, err := vh.videoService.GetPartUrls(r.Context(), id, reqBody.UploadId, reqBody.PartNumbers)
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}
	response.WriteJson(w, http.StatusOK, res)
}

func (vh *VideoHandler) CompleteMultiPartUpload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("invalid id ")))
		return
	}

	var reqBody types.CompleteMultiPartUploadReq

	err := json.NewDecoder(r.Body).Decode(&reqBody)
	if errors.Is(err, io.EOF) {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("empty body")))
		return
	}

	if err := validator.New().Struct(reqBody); err != nil {
		validationErrs := err.(validator.ValidationErrors)
		response.WriteJson(w, http.StatusBadRequest, response.ValidationError(validationErrs))
		return
	}

	// key is nothing but video id
	key := id
	err = vh.videoService.CompleteMultiPartUpload(r.Context(), reqBody.UploadId, key, reqBody.Parts)
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}

	response.WriteJson(w, http.StatusOK, map[string]string{
		"message": "complete upload",
	})
}

func (vh *VideoHandler) DeleteVideo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if id == "" {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("invalid id")))
		return
	}

	vh.videoService.DeleteVideo(r.Context(), id)
}
