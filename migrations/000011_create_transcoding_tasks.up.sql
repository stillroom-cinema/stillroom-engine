CREATE TABLE transcoding_tasks (
    id UUID NOT NULL DEFAULT gen_random_uuid () PRIMARY KEY,
    job_id UUID NOT NULL REFERENCES transcoding_jobs (id) ON DELETE CASCADE,
    task_type job_stage NOT NULL,
    chunk_index INT, -- Nullable because only transcode task type needs it
    status TEXT NOT NULL DEFAULT 'PENDING' CHECK (
        status IN (
            'PENDING',
            'PROCESSING',
            'RETRY_PENDING',
            'COMPLETED',
            'FAILED'
        )
    ),
    execution_token UUID,
    attempt_count INT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    max_attempts INT NOT NULL DEFAULT 3 CHECK (max_attempts > 0),
    worker_id TEXT,
    next_retry_at TIMESTAMP NOT NULL DEFAULT now(),
    last_error TEXT,
    lease_expires_at TIMESTAMP,
    heartbeat_at TIMESTAMP,
    output_key TEXT,
    created_at TIMESTAMP NOT NULL DEFAULT now(),
    updated_at TIMESTAMP NOT NULL DEFAULT now(),
    started_at TIMESTAMP,
    finished_at TIMESTAMP,
    CHECK (attempt_count <= max_attempts),
    CHECK (
        CASE
            WHEN status = 'PROCESSING' THEN execution_token IS NOT NULL
            AND lease_expires_at IS NOT NULL
            ELSE TRUE
        END
    ),
    CHECK (
        CASE
            WHEN task_type = 'TRANSCODE' THEN chunk_index IS NOT NULL
            AND chunk_index >= 0
            ELSE chunk_index IS NULL
        END
    ),
    CONSTRAINT unique_task_per_run UNIQUE NULLS NOT DISTINCT (
        job_id,
        task_type,
        chunk_index
    )
);
