ALTER TABLE transcoding_jobs
DROP COLUMN IF EXISTS stage,
DROP COLUMN IF EXISTS manifest_key,
DROP COLUMN IF EXISTS total_chunks;

DROP TYPE IF EXISTS job_stage;

ALTER TABLE transcoding_jobs
ADD COLUMN execution_token UUID,
ADD COLUMN attempt_count INT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
ADD COLUMN max_attempts INT NOT NULL DEFAULT 3 CHECK (max_attempts > 0),
ADD COLUMN worker_id TEXT,
ADD COLUMN next_retry_at TIMESTAMP NOT NULL DEFAULT now(),
ADD COLUMN lease_expires_at TIMESTAMP,
ADD COLUMN last_error TEXT,
ADD COLUMN heartbeat_at TIMESTAMP,
ADD CONSTRAINT attempt_chk CHECK (attempt_count <= max_attempts),
ADD CONSTRAINT execution_token_chk CHECK (
    CASE
        WHEN status = 'PROCESSING' THEN execution_token IS NOT NULL
        AND lease_expires_at IS NOT NULL
        ELSE TRUE
    END
);
