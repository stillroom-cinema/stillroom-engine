# Step 02: Video Catalog Schema & Relational Database Design

## 1. Overview & Objective

With the authentication system and middleware operational, we are now entering **Phase 1 — Video Catalog** as outlined in [`idea.md`](../idea.md#L1054-L1074).

The core of any streaming platform is its catalog. Before building listing APIs, search, or pagination benchmarks, we need a robust PostgreSQL schema that models:
1. **Videos**: Metadata, publication status, duration, release year.
2. **Genres**: Categorization (e.g. Action, Sci-Fi, Drama).
3. **Video-Genre Relationships**: A many-to-many join table with foreign key cascade rules.

---

## 2. Entity-Relationship (ER) Diagram

```mermaid
erDiagram
    VIDEOS ||--o{ VIDEO_GENRES : "categorized by"
    GENRES ||--o{ VIDEO_GENRES : "contains"

    VIDEOS {
        uuid id PK "gen_random_uuid()"
        varchar title "NOT NULL"
        text description
        int release_year
        int duration_seconds "Total duration in sec"
        varchar video_type "movie / episode"
        varchar status "draft / processing / published"
        varchar thumbnail_url
        timestamp created_at "DEFAULT NOW()"
        timestamp updated_at "DEFAULT NOW()"
    }

    GENRES {
        uuid id PK "gen_random_uuid()"
        varchar name "UNIQUE NOT NULL"
        varchar slug "UNIQUE NOT NULL"
        timestamp created_at "DEFAULT NOW()"
    }

    VIDEO_GENRES {
        uuid video_id FK "REFERENCES videos(id) ON DELETE CASCADE"
        uuid genre_id FK "REFERENCES genres(id) ON DELETE CASCADE"
    }
```

---

## 3. PostgreSQL Schema Design Decisions

### 1. Composite Primary Key on Join Table
`video_genres` uses `PRIMARY KEY (video_id, genre_id)`:
- Guarantees a video cannot be tagged with the exact same genre twice.
- Automatically creates a B-tree index on `(video_id, genre_id)`, making queries for a video's genres instantaneous.
- We also add an index on `genre_id` (`CREATE INDEX idx_video_genres_genre_id ON video_genres(genre_id)`) so queries like *"Find all videos in genre X"* don't do a full table scan.

### 2. Foreign Key Cascade Rules (`ON DELETE CASCADE`)
- If an admin deletes a video or a genre, PostgreSQL automatically cleans up the join table rows.
- Prevents orphaned foreign key references.

### 3. Publication Status & Indexing Strategy
- In a production streaming system, users only browse `status = 'published'` videos.
- Adding an index on `(status, created_at DESC)` ensures our catalog listing query (`SELECT * FROM videos WHERE status = 'published' ORDER BY created_at DESC LIMIT 20`) is an efficient index scan rather than a slow sequential scan and sort.

---

## 4. Migration Files

Migration files implemented:
- [`migrations/000003_create_catalog_tables.up.sql`](../migrations/000003_create_catalog_tables.up.sql)
- [`migrations/000003_create_catalog_tables.down.sql`](../migrations/000003_create_catalog_tables.down.sql)

### Up Migration: `migrations/000003_create_catalog_tables.up.sql`
```sql
CREATE TABLE videos (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title VARCHAR(255) NOT NULL,
    description TEXT,
    release_year INT,
    duration_seconds INT DEFAULT 0,
    video_type VARCHAR(50) NOT NULL DEFAULT 'movie',
    status VARCHAR(50) NOT NULL DEFAULT 'draft',
    thumbnail_url VARCHAR(255),
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE TABLE genres (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name VARCHAR(100) NOT NULL UNIQUE,
    slug VARCHAR(100) NOT NULL UNIQUE,
    created_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE TABLE video_genres (
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    genre_id UUID NOT NULL REFERENCES genres(id) ON DELETE CASCADE,
    PRIMARY KEY (video_id, genre_id)
);

-- Recommended query performance indexes
CREATE INDEX idx_videos_status ON videos(status);
CREATE INDEX idx_videos_created_at ON videos(created_at DESC);
CREATE INDEX idx_video_genres_genre_id ON video_genres(genre_id);
```

### Down Migration: `migrations/000003_create_catalog_tables.down.sql`
```sql
DROP TABLE IF EXISTS video_genres;
DROP TABLE IF EXISTS genres;
DROP TABLE IF EXISTS videos;
```

---

## 5. Domain Models ([`internal/types/video.go`](../internal/types/video.go))

Defined domain models with typed enums:
```go
package types

import "time"

type Genre struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	CreatedAt time.Time `json:"created_at"`
}

type VideoType string

const (
	VideoTypeMovie VideoType = "movie"
	VideoTypeTV    VideoType = "tv"
)

type Status string

const (
	StatusDraft     Status = "draft"
	StatusPublished Status = "published"
)

type Video struct {
	ID              string    `json:"id"`
	Title           string    `json:"title"`
	Description     string    `json:"description"`
	ReleaseYear     int       `json:"release_year"`
	DurationSeconds int       `json:"duration_seconds"`
	VideoType       VideoType `json:"video_type"`
	Status          Status    `json:"status"`
	ThumbnailUrl    string    `json:"thumbnail_url"`
	Genres          []Genre   `json:"genres,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}
```

---

## 6. Developer Implementation Checklist

1. [x] Create `migrations/000003_create_catalog_tables.up.sql` and `migrations/000003_create_catalog_tables.down.sql`.
2. [x] Define domain models and types in `internal/types/video.go`.
3. [x] Apply database migration using `make migrate-up`.

---

## 7. Status: Complete ✅
Schema and domain definitions are ready. Next step: **[`Step 03: Video Catalog APIs & Pagination`](03_video_catalog_apis.md)**.
