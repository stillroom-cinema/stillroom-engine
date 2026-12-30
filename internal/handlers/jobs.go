package handlers

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/stillroom-cinema/stillroom-engine/internal/middleware"
	"github.com/stillroom-cinema/stillroom-engine/internal/service"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
	"github.com/stillroom-cinema/stillroom-engine/internal/utils/response"
)

type JobHandler struct {
	jobService *service.JobService
}

func NewJobHandler(jobService *service.JobService) *JobHandler {
	return &JobHandler{
		jobService: jobService,
	}
}

func (jh *JobHandler) RegisterRoutes(mux *http.ServeMux, authMiddleware *middleware.AuthMiddleware) {
	// Protected admin routes
	mux.HandleFunc("GET /v1/jobs", authMiddleware.RequireAdminFunc(jh.GetJobs))
	mux.HandleFunc("GET /v1/jobs/{id}", authMiddleware.RequireAdminFunc(jh.GetJobWithTasks))
}

func (jh *JobHandler) GetJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := jh.jobService.GetJobs(r.Context())
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}
	response.WriteJson(w, http.StatusOK, jobs)
}

func (jh *JobHandler) GetJobWithTasks(w http.ResponseWriter, r *http.Request) {
	jobId := r.PathValue("id")
	if _, err := uuid.Parse(jobId); err != nil {
		response.WriteJson(w, http.StatusBadRequest, response.GeneralError(fmt.Errorf("invalid job id")))
		return
	}

	job, err := jh.jobService.GetJobWithTasks(r.Context(), jobId)
	if err != nil {
		if errors.Is(err, types.ErrJobNotFound) {
			response.WriteJson(w, http.StatusNotFound, response.GeneralError(err))
			return
		}
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}
	response.WriteJson(w, http.StatusOK, job)
}
