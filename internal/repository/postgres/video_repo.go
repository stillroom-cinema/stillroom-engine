package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type VideoRepository struct {
	db *sql.DB
}

func NewVideoRepository(db *sql.DB) *VideoRepository {
	return &VideoRepository{db: db}
}

func (vh *VideoRepository) GetGenres(ctx context.Context) ([]*types.Genre, error) {
	query := `
		SELECT id, name, slug, created_at FROM genres
	`
	rows, err := vh.db.QueryContext(ctx, query)

	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var genres []*types.Genre

	for rows.Next() {
		var genre types.Genre

		if err := rows.Scan(&genre.ID, &genre.Name, &genre.Slug, &genre.CreatedAt); err != nil {
			return nil, err
		}
		genres = append(genres, &genre)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return genres, nil
}

func (vh *VideoRepository) CreateGenre(ctx context.Context, newGenre *types.CreateGenre) (*types.Genre, error) {
	query := `
		INSERT INTO genres (name, slug)
		VALUES ($1, $2)
		RETURNING id, name, slug, created_at, updated_at
		`

	var genre types.Genre
	err := vh.db.QueryRowContext(ctx, query, &newGenre.Name, &newGenre.Slug).Scan(&genre.ID, &genre.Name, &genre.Slug, &genre.CreatedAt, &genre.UpdatedAt)

	if err != nil {
		var pgErr *pgconn.PgError

		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			switch pgErr.ConstraintName {
			case "genres_name_key":
				{
					return nil, types.ErrDuplicateName
				}
			case "genres_slug_key":
				{
					return nil, types.ErrDuplicateSlug
				}
			}
			return nil, pgErr
		}
		return nil, err
	}

	return &genre, nil
}

func (vh *VideoRepository) UpdateGenre(ctx context.Context, id string, req *types.UpdateGenre) (*types.Genre, error) {
	query := `
		UPDATE genres
		SET name = $1, updated_at = NOW()
		WHERE id = $2
		RETURNING id, name, slug, created_at, updated_at
	`

	var genre types.Genre
	err := vh.db.QueryRowContext(ctx, query, req.Name, id).Scan(&genre.ID, &genre.Name, &genre.Slug, &genre.CreatedAt, &genre.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, types.ErrGenreNotFound
		}

		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "genres_name_key" {
			return nil, types.ErrDuplicateName
		}

		return nil, err
	}

	return &genre, nil
}

func (vh *VideoRepository) DeleteGenre(ctx context.Context, id string) error {
	query := `
		DELETE FROM genres
		WHERE id = $1
	`

	result, err := vh.db.ExecContext(ctx, query, id)
	if err != nil {
		return err
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}

	if rowsAffected == 0 {
		return types.ErrGenreNotFound
	}

	return nil
}

func (vh *VideoRepository) CreateVideo(ctx context.Context, newVideo *types.CreateVideoRequest) (*types.VideoResponse, error) {
	// Start db transaction
	tx, err := vh.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})

	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Insert into Videos Table
	videoQuery := `
		INSERT INTO videos (title, description, release_year, duration_seconds, video_type, status, season_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, title, description, release_year, duration_seconds, video_type, status, created_at, updated_at, season_id
	`

	var video types.VideoResponse

	err = tx.QueryRowContext(ctx, videoQuery, &newVideo.Title, &newVideo.Description, &newVideo.ReleaseYear, &newVideo.DurationSeconds, &newVideo.VideoType, &newVideo.Status, &newVideo.SeasonId).Scan(&video.ID, &video.Title, &video.Description, &video.ReleaseYear, &video.DurationSeconds, &video.VideoType, &video.Status, &video.CreatedAt, &video.UpdatedAt, &video.SeasonId)

	if err != nil {
		return nil, err
	}

	// Create entry in video_genres
	genreQuery := `
		INSERT INTO video_genres (video_id,genre_id)
		VALUES ($1, $2)
		`

	for _, genreId := range newVideo.Genre_IDs {
		_, err := tx.ExecContext(ctx, genreQuery, video.ID, genreId)

		if err != nil {
			var pgErr *pgconn.PgError

			if errors.As(err, &pgErr) && pgErr.Code == "23503" {
				return nil, types.ErrInvalidGenre
			}
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return &video, nil
}

func (vh *VideoRepository) GetVideos(ctx context.Context) ([]*types.VideoResponse, error) {
	videoQuery := `
		SELECT v.id, v.title, COALESCE(v.description, '') AS description, COALESCE(v.release_year, 0) AS release_year, v.duration_seconds, v.video_type, v.status, COALESCE(v.thumbnail_url, '') AS thumbnail_url, v.created_at, v.updated_at,
		COALESCE(
			JSON_AGG(
				json_build_object(
					'id', g.id,
			 		'name', g.name,
					'slug', g.slug,
					'created_at', g.created_at AT TIME ZONE 'UTC',
					'updated_at', g.updated_at AT TIME ZONE 'UTC'
					)
				) FILTER (WHERE g.id IS NOT NULL),
				'[]'
		) as genres
		FROM videos v
		LEFT JOIN video_genres vg ON v.id = vg.video_id
		LEFT JOIN genres g ON vg.genre_id = g.id
		GROUP BY v.id
		HAVING v.video_type != 'tv'
	`

	rows, err := vh.db.QueryContext(ctx, videoQuery)

	if err != nil {
		return nil, err
	}
	var videos = make([]*types.VideoResponse, 0)
	defer rows.Close()

	for rows.Next() {
		var video types.VideoResponse
		var genresJSON []byte

		if err := rows.Scan(&video.ID, &video.Title, &video.Description, &video.ReleaseYear, &video.DurationSeconds, &video.VideoType, &video.Status, &video.ThumbnailUrl, &video.CreatedAt, &video.UpdatedAt, &genresJSON); err != nil {
			return nil, err
		}

		if len(genresJSON) > 0 {
			if err := json.Unmarshal(genresJSON, &video.Genres); err != nil {
				return nil, err
			}
		}
		videos = append(videos, &video)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return videos, nil
}

func (vh *VideoRepository) GetVideoByID(ctx context.Context, id string) (*types.VideoResponse, error) {
	query := `
		SELECT v.id, v.title, COALESCE(v.description, '') AS description, COALESCE(v.release_year, 0) AS release_year, v.duration_seconds, v.video_type, v.status, COALESCE(v.thumbnail_url, '') AS thumbnail_url, v.created_at, v.updated_at,
		COALESCE(
			JSON_AGG(
				json_build_object(
					'id', g.id,
					'name', g.name,
					'slug', g.slug,
					'created_at', g.created_at AT TIME ZONE 'UTC',
					'updated_at', g.updated_at AT TIME ZONE 'UTC'
				)
			) FILTER (WHERE g.id IS NOT NULL),
			'[]'
		) as genres
		FROM videos v
		LEFT JOIN video_genres vg ON v.id = vg.video_id
		LEFT JOIN genres g ON vg.genre_id = g.id
		WHERE v.id = $1
		GROUP BY v.id
	`

	rows := vh.db.QueryRowContext(ctx, query, id)

	var video types.VideoResponse

	var genresJSON []byte

	if err := rows.Scan(&video.ID, &video.Title, &video.Description, &video.ReleaseYear, &video.DurationSeconds, &video.VideoType, &video.Status, &video.ThumbnailUrl, &video.CreatedAt, &video.UpdatedAt, &genresJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, types.ErrVideoNotFound
		}
		return nil, err
	}

	if len(genresJSON) > 0 {
		if err := json.Unmarshal(genresJSON, &video.Genres); err != nil {
			return nil, err
		}
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &video, nil
}

func (vh *VideoRepository) GetUploadUrl(ctx context.Context, videoId string) (string, error) {
	query := `
		SELECT id, status
		FROM videos
		WHERE id = $1
	`

	var id string
	var videoStatus string
	err := vh.db.QueryRowContext(ctx, query, videoId).Scan(&id, &videoStatus)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", types.ErrVideoNotFound
		}
		return "", err
	}
	if videoStatus == "published" {
		return "", types.ErrVideoAlreadyPublished
	}
	path := fmt.Sprintf("%s", id)

	return path, nil
}

func (vh *VideoRepository) UpdateVideoStatus(ctx context.Context, videoID string, raw_file_key string, file_size int64) error {
	check_video_status := `
		SELECT status
		FROM videos
		WHERE id = $1
		`
	var videoStatus string

	err := vh.db.QueryRowContext(ctx, check_video_status, videoID).Scan(&videoStatus)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return types.ErrVideoNotFound
		}
		return err
	}

	if videoStatus == "published" {
		return types.ErrVideoAlreadyPublished
	}

	query := `
		UPDATE videos
		SET status = 'queued', raw_file_key = $2, file_size_bytes = $3
		WHERE id = $1
		`

	_, err = vh.db.ExecContext(ctx, query, videoID, raw_file_key, file_size)
	if err != nil {
		return err
	}
	return nil
}

func (vh *VideoRepository) UpdateVideoPublished(ctx context.Context, videoId string, durationSeconds int, thumbnailUrl string, streamUrl string) (*string, error) {
	query := `
		UPDATE videos
		SET status = 'published', duration_seconds = $2, thumbnail_url = $3, stream_url = $4
		WHERE id = $1
		RETURNING season_id
		`

	var seasonID *string
	err := vh.db.QueryRowContext(ctx, query, videoId, durationSeconds, thumbnailUrl, streamUrl).Scan(&seasonID)
	if err != nil {
		return nil, err
	}
	return seasonID, nil
}

func (vh *VideoRepository) GetStreamInfo(ctx context.Context, videoId string, userId string) (*types.StreamResponse, error) {
	query := `
		SELECT v.id, v.title, v.status, v.duration_seconds, v.stream_url, v.thumbnail_url, v.video_type,
		COALESCE(w.progress_seconds, 0) AS progress_seconds
		FROM videos v
		LEFT JOIN watch_progress w ON v.id = w.video_id AND w.user_id = $2
		WHERE id = $1
	`
	var streamInfo types.StreamResponse

	err := vh.db.QueryRowContext(ctx, query, videoId, userId).Scan(&streamInfo.ID, &streamInfo.Title, &streamInfo.Status, &streamInfo.DurationSeconds, &streamInfo.StreamUrl, &streamInfo.ThumbnailUrl, &streamInfo.VideoType, &streamInfo.ProgressSeconds)

	if err != nil {
		return nil, err
	}

	if streamInfo.Status == types.StatusDraft {
		return nil, types.ErrVideoNotPublished
	}

	return &streamInfo, nil
}

func (vh *VideoRepository) UpdateVideoProgress(ctx context.Context, videoId string, userId string, progress_seconds int) (*types.UpdateProgressResponse, error) {
	videoQuery := `
		SELECT duration_seconds FROM videos
		WHERE id = $1
	`

	var duration_seconds int

	if err := vh.db.QueryRowContext(ctx, videoQuery, videoId).Scan(&duration_seconds); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, types.ErrVideoNotFound
		}
		return nil, err
	}

	query := `
		INSERT INTO watch_progress (user_id, video_id, progress_seconds, completed)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id, video_id)
		DO UPDATE
	 	SET progress_seconds = $3,
			completed = $4,
			updated_at = NOW()
		RETURNING video_id, progress_seconds, completed
	`
	var completed bool

	if float64(progress_seconds) >= float64(duration_seconds)*0.95 {
		completed = true
	} else {
		completed = false
	}

	var updateProgressData types.UpdateProgressResponse
	err := vh.db.QueryRowContext(ctx, query, userId, videoId, progress_seconds, completed).Scan(&updateProgressData.VideoId, &updateProgressData.ProgressSeconds, &updateProgressData.Completed)

	if err != nil {
		return nil, err
	}

	return &updateProgressData, err
}

func (vh *VideoRepository) CreateUploadEntry(ctx context.Context, videoId string, uploadRes *types.InitiateVideoUploadRes, fileSize int) error {
	query := `
		INSERT INTO video_uploads (video_id, upload_id, status, storage_key, file_size_bytes, part_size_bytes, total_parts)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`

	_, err := vh.db.ExecContext(ctx, query, videoId, uploadRes.UploadId, "initiated", uploadRes.Key, fileSize, uploadRes.PartSizeBytes, uploadRes.TotalParts)
	return err
}

/*
return id, total parts and error
*/
func (vh *VideoRepository) CheckUploadEntry(ctx context.Context, uploadId string) (string, int, error) {
	query := `SELECT id, total_parts FROM video_uploads WHERE upload_id=$1`

	var entryId string
	var total_parts int
	err := vh.db.QueryRowContext(ctx, query, uploadId).Scan(&entryId, &total_parts)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", 0, types.ErrInvalidUploadId
		}
		return "", 0, err
	}
	return entryId, total_parts, nil
}

func (vh *VideoRepository) UpdateVideoUploadStatus(ctx context.Context, uploadId string, status types.VideoUploadStatus) error {
	query := `
		UPDATE video_uploads
		SET status=$1
		WHERE upload_id=$2
	`

	_, err := vh.db.ExecContext(ctx, query, status, uploadId)
	if err != nil {
		return err
	}
	return nil
}

func (vh *VideoRepository) DeleteVideo(ctx context.Context, id string) (*string, error) {
	query := `
		DELETE FROM videos
		WHERE id=$1
		RETURNING season_id
	`
	var seasonID *string
	err := vh.db.QueryRowContext(ctx, query, id).Scan(&seasonID)
	if err != nil {
		return nil, err
	}
	return seasonID, nil
}
