# Step 03: Video Catalog APIs & Pagination

## 1. Overview & Objective

Now that the catalog database schema is defined, the next step is building the **Catalog APIs** (Phase 1 of [`idea.md`](../idea.md#L1054-L1074)).

These endpoints allow clients to:

1. Browse and filter videos with pagination (`GET /v1/videos`).
2. View detailed metadata for an individual video (`GET /v1/videos/{id}`).
3. Retrieve available genres for UI filter bars (`GET /v1/genres`).
4. (Admin/Protected) Populate the catalog with new videos and genres (`POST /v1/videos`, `POST /v1/genres`).

---

## 2. API Endpoints Specification

### 1. `GET /v1/genres` (Public)

Retrieves all genres for category menus and filter dropdowns.

- **Method**: `GET`
- **Path**: `/v1/genres`
- **Response `200 OK`**:
  ```json
  [
    { "id": "uuid-1", "name": "Action", "slug": "action" },
    { "id": "uuid-2", "name": "Sci-Fi", "slug": "sci-fi" }
  ]
  ```

---

### 2. `POST /v1/genres` (Protected by `RequireAuth`)

Creates a new genre category.

- **Method**: `POST`
- **Path**: `/v1/genres`
- **Headers**: `Authorization: Bearer <token>`
- **Request Body**:
  ```json
  {
    "name": "Action",
    "slug": "action"
  }
  ```
- **Response `201 Created`**:
  ```json
  {
    "id": "uuid-1",
    "name": "Action",
    "slug": "action"
  }
  ```

---

### 3. `POST /v1/videos` (Protected by `RequireAuth`)

Registers new video metadata and links it to genre IDs.

- **Method**: `POST`
- **Path**: `/v1/videos`
- **Headers**: `Authorization: Bearer <token>`
- **Request Body**:
  ```json
  {
    "title": "Inception",
    "description": "A thief who steals corporate secrets through dream-sharing...",
    "release_year": 2010,
    "duration_seconds": 8880,
    "video_type": "movie",
    "status": "published",
    "thumbnail_url": "https://...",
    "genre_ids": ["uuid-action", "uuid-sci-fi"]
  }
  ```
- **Response `201 Created`**: Returns created video object with its populated genres.

---

### 4. `GET /v1/videos` (Public Catalog Browsing)

The primary browsing endpoint supporting filtering, search, and pagination.

- **Method**: `GET`
- **Path**: `/v1/videos`
- **Query Parameters**:
  - `page`: Page number (default: `1`)
  - `limit`: Items per page (default: `20`, max: `100`)
  - `genre`: Filter by genre slug (e.g. `?genre=action`)
  - `search`: Filter by title/description (e.g. `?search=inception`)
  - `status`: Filter by status (defaults to `published` for public clients)
- **Response `200 OK`**:
  ```json
  {
    "data": [
      {
        "id": "uuid-video-1",
        "title": "Inception",
        "description": "...",
        "release_year": 2010,
        "duration_seconds": 8880,
        "video_type": "movie",
        "status": "published",
        "thumbnail_url": "https://...",
        "genres": [{ "id": "uuid-1", "name": "Action", "slug": "action" }],
        "created_at": "2026-09-29T18:00:00Z",
        "updated_at": "2026-09-29T18:00:00Z"
      }
    ],
    "pagination": {
      "page": 1,
      "limit": 20,
      "total": 1,
      "total_pages": 1
    }
  }
  ```

---

### 5. `GET /v1/videos/{id}` (Public Video Details)

Retrieves full details for a single video, including all associated genres.

- **Method**: `GET`
- **Path**: `/v1/videos/{id}` (using Go 1.22 path value: `r.PathValue("id")`)
- **Response `200 OK`**:
  ```json
  {
    "id": "uuid-video-1",
    "title": "Inception",
    "description": "...",
    "release_year": 2010,
    "duration_seconds": 8880,
    "video_type": "movie",
    "status": "published",
    "thumbnail_url": "https://...",
    "genres": [
      { "id": "uuid-1", "name": "Action", "slug": "action" },
      { "id": "uuid-2", "name": "Sci-Fi", "slug": "sci-fi" }
    ],
    "created_at": "2026-09-29T18:00:00Z",
    "updated_at": "2026-09-29T18:00:00Z"
  }
  ```

---

## 3. Architecture & File Layout

Following our layered architecture:

```text
internal/
├── types/
│   └── video.go                # Video, Genre, CreateVideoRequest, VideoFilterParams
├── repository/
│   ├── repository.go           # VideoRepository & GenreRepository interfaces
│   └── postgres/
│       ├── video_repo.go       # PostgreSQL queries for videos (pagination, filtering)
│       └── genre_repo.go       # PostgreSQL queries for genres
├── service/
│   ├── video.go                # Business logic, validation, pagination math
│   └── genre.go                # Genre service logic
└── handlers/
    ├── video.go                # Handlers for /v1/videos
    └── genre.go                # Handlers for /v1/genres
```

---

## 4. Key Engineering Concepts to Learn & Apply

### 1. Database Transactions (`tx`) for Multi-Table Writes

When creating a video with genres (`POST /v1/videos`):

1. Insert row into `videos`.
2. Insert rows into `video_genres` join table.
   If step 2 fails, step 1 must be rolled back! Use `db.BeginTx(ctx, nil)`.

### 2. Many-to-Many Hydration in Go

In PostgreSQL, querying a video and its genres can be done via:

- `JSON_AGG`:
  ```sql
  SELECT v.id, v.title,
         COALESCE(json_agg(json_build_object('id', g.id, 'name', g.name, 'slug', g.slug)) FILTER (WHERE g.id IS NOT NULL), '[]') as genres
  FROM videos v
  LEFT JOIN video_genres vg ON v.id = vg.video_id
  LEFT JOIN genres g ON vg.genre_id = g.id
  WHERE v.id = $1
  GROUP BY v.id;
  ```
  _(Lets PostgreSQL assemble the genres array directly into a JSON column scanned into Go)._

### 3. Pagination & `EXPLAIN ANALYZE`

Start with standard `LIMIT` and `OFFSET`. As outlined in [`idea.md`](../idea.md#L798-L812), we will benchmark and compare this against cursor-based keyset pagination.

### Developer notes

- [x] 1. GET /v1/genres (Public)
- [x] 2. POST /v1/genres (Protected)
- [x] 3. POST /v1/videos (Protected)
- [x] 4. GET /v1/videos (Public)
- [x] 5. GET /v1/videos/:id (Public)
