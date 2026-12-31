package postgres

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type TvRepository struct {
	db *sql.DB
}

func NewTvRepository(db *sql.DB) *TvRepository {
	return &TvRepository{
		db: db,
	}
}

func (tv *TvRepository) CreateTvShow(ctx context.Context, newTvSeries *types.CreateSeriesRequest) (*types.CreateSeriesResponse, error) {
	query := `
		INSERT INTO series (name, description)
		VALUES ($1,$2)
		RETURNING id, name, description
	`

	var response types.CreateSeriesResponse
	err := tv.db.QueryRowContext(ctx, query, newTvSeries.Name, newTvSeries.Description).Scan(&response.Id, &response.Name, &response.Description)

	if err != nil {
		return nil, err
	}

	return &response, nil
}

func (tv *TvRepository) GetTvShows(ctx context.Context) ([]*types.TvShow, error) {
	query := `
		SELECT id, name, description
		FROM series
	`
	rows, err := tv.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tvShows = make([]*types.TvShow, 0)

	for rows.Next() {
		var tvShow types.TvShow

		if err := rows.Scan(&tvShow.Id, &tvShow.Name, &tvShow.Description); err != nil {
			return nil, err
		}
		tvShows = append(tvShows, &tvShow)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return tvShows, nil
}

func (tv *TvRepository) CreateTvSeason(ctx context.Context, seriesId string, newTvSeason *types.CreateSeasonRequest) (*types.CreateSeasonResponse, error) {
	query := `
		INSERT INTO seasons (name, series_id, release_year)
		VALUES ($1,$2,$3)
		RETURNING id, name, series_id, release_year
	`

	var res types.CreateSeasonResponse
	err := tv.db.QueryRowContext(ctx, query, newTvSeason.Name, seriesId, newTvSeason.ReleaseYear).Scan(&res.Id, &res.Name, &res.SeriesId, &res.ReleaseYear)

	if err != nil {
		return nil, err
	}

	return &res, nil
}

func (tv *TvRepository) GetSeason(ctx context.Context, seasonId string) (*types.TvSeason, error) {
	query := `
		SELECT
			s.id,
			s.name,
			s.series_id,
			s.release_year,
			COALESCE(
				JSON_AGG(
					json_build_object(
						'id', v.id,
						'title', v.title,
						'description', v.description,
						'release_year', v.release_year,
						'duration_seconds', v.duration_seconds,
						'video_type', v.video_type,
						'status', v.status,
						'thumbnail_url', v.thumbnail_url,
						'created_at', v.created_at AT TIME ZONE 'UTC',
						'updated_at', v.updated_at AT TIME ZONE 'UTC'
					)
					ORDER BY v.created_at ASC
				) FILTER (WHERE v.id IS NOT NULL),
				'[]'::json
			) AS episodes
		FROM seasons s
		LEFT JOIN videos v ON v.season_id = s.id
		WHERE s.id = $1
		GROUP BY s.id, s.name, s.series_id, s.release_year
	`

	var res types.TvSeason
	var episodesJSON []byte
	if err := tv.db.QueryRowContext(ctx, query, seasonId).Scan(&res.Id, &res.Name, &res.SeriesId, &res.ReleaseYear, &episodesJSON); err != nil {
		return nil, err
	}

	if len(episodesJSON) > 0 {
		if err := json.Unmarshal(episodesJSON, &res.Episodes); err != nil {
			return nil, err
		}
	}

	return &res, nil
}

func (tv *TvRepository) GetSeries(ctx context.Context, seriesId string) (*types.TvShowWithSeasons, error) {
	query := `
		SELECT ser.id, ser.name, ser.description,
		COALESCE(
			JSON_AGG(
				json_build_object(
					'id', sea.id,
					'name', sea.name,
					'release_year', sea.release_year
				)
			) FILTER (WHERE sea.id IS NOT NULL),
			'[]'::json
		) AS seasons
		FROM series ser
		LEFT JOIN seasons sea ON ser.id = sea.series_id
		WHERE ser.id = $1
		GROUP BY ser.id
	`

	var res types.TvShowWithSeasons
	var seasonsJSON []byte

	if err := tv.db.QueryRowContext(ctx, query, seriesId).Scan(&res.Id, &res.Name, &res.Description, &seasonsJSON); err != nil {
		return nil, err
	}

	if len(seasonsJSON) > 0 {
		if err := json.Unmarshal(seasonsJSON, &res.Seasons); err != nil {
			return nil, err
		}
	}

	return &res, nil
}
