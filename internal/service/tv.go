package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/stillroom-cinema/stillroom-engine/internal/cache"
	"github.com/stillroom-cinema/stillroom-engine/internal/constants"
	"github.com/stillroom-cinema/stillroom-engine/internal/repository"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type TvService struct {
	tvRepo     repository.TvRepository
	logger     *slog.Logger
	cache      cache.Cache
	cdnBaseUrl string
}

func NewTvService(tvRepo repository.TvRepository, logger *slog.Logger, cache cache.Cache, cdnBaseUrl string) *TvService {
	return &TvService{
		tvRepo:     tvRepo,
		logger:     logger,
		cache:      cache,
		cdnBaseUrl: cdnBaseUrl,
	}
}

func (tvs *TvService) CreateTvSeries(ctx context.Context, newTvShow *types.CreateSeriesRequest) (*types.CreateSeriesResponse, error) {
	res, err := tvs.tvRepo.CreateTvShow(ctx, newTvShow)
	if err != nil {
		tvs.logger.Error("failed to create tv series", "title", newTvShow.Name, "description", newTvShow.Description, "error", err)
		return nil, fmt.Errorf("failed to created tv show")
	}
	// Invalidate the tv shows cache
	err = tvs.cache.Delete(ctx, string(constants.SeriesCacheKey))

	if err != nil {
		tvs.logger.Error("failed to invaidate cache", "title", newTvShow.Name, "description", newTvShow.Description, "error", err)
	}

	// Invalidate the tv shows cache
	err = tvs.cache.Delete(ctx, constants.SeriesKey(res.Id))

	if err != nil {
		tvs.logger.Error("failed to invaidate cache", "title", newTvShow.Name, "description", newTvShow.Description, "error", err)
	}
	return res, nil
}

func (tvs *TvService) GetTvShows(ctx context.Context) ([]*types.TvShow, error) {
	key := string(constants.SeriesCacheKey)

	return cache.GetOrSet(ctx, tvs.cache, key, time.Hour*24, func(ctx context.Context) ([]*types.TvShow, error) {
		return tvs.tvRepo.GetTvShows(ctx)
	})
}

func (tvs *TvService) CreateSeason(ctx context.Context, seriesId string, newTvSeason *types.CreateSeasonRequest) (*types.CreateSeasonResponse, error) {
	res, err := tvs.tvRepo.CreateTvSeason(ctx, seriesId, newTvSeason)
	if err != nil {
		tvs.logger.Error("failed to create tv series", "title", newTvSeason.Name, "error", err)
		return nil, fmt.Errorf("failed to created tv show")
	}

	// Invalidate the tv shows cache
	err = tvs.cache.Delete(ctx, string(constants.SeriesCacheKey))
	if err != nil {
		tvs.logger.Error("failed to invaidate cache", "title", newTvSeason.Name, "error", err)
	}

	err = tvs.cache.Delete(ctx, constants.SeriesKey(seriesId))

	if err != nil {
		tvs.logger.Error("failed to invaidate cache", "title", newTvSeason.Name, "error", err)
	}
	return res, nil
}

func (tvs *TvService) GetSeason(ctx context.Context, seasonId string) (*types.TvSeason, error) {
	key := constants.SeasonKey(seasonId)

	return cache.GetOrSet(ctx, tvs.cache, key, time.Hour*24, func(ctx context.Context) (*types.TvSeason, error) {
		season, err := tvs.tvRepo.GetSeason(ctx, seasonId)
		if err != nil {
			return nil, err
		}
		for _, episode := range season.Episodes {
			if episode.ThumbnailUrl != "" {
				episode.ThumbnailUrl = fmt.Sprintf("%s/%s", tvs.cdnBaseUrl, episode.ThumbnailUrl)
			}
		}
		return season, nil
	})
}

func (tvs *TvService) GetSeries(ctx context.Context, seriesId string) (*types.TvShowWithSeasons, error) {
	key := constants.SeriesKey(seriesId)

	return cache.GetOrSet(ctx, tvs.cache, key, time.Hour*24, func(ctx context.Context) (*types.TvShowWithSeasons, error) {
		return tvs.tvRepo.GetSeries(ctx, seriesId)
	})
}
