package handlers

import (
	"net/http"

	"github.com/stillroom-cinema/stillroom-engine/internal/middleware"
	"github.com/stillroom-cinema/stillroom-engine/internal/service"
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
}

func (jh *JobHandler) GetJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := jh.jobService.GetJobs(r.Context())
	if err != nil {
		response.WriteJson(w, http.StatusInternalServerError, response.GeneralError(err))
		return
	}
	response.WriteJson(w, http.StatusOK, jobs)
}
