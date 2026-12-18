CREATE TYPE job_stage as ENUM('PREPARE','TRANSCODE','FINALIZE');

ALTER TABLE transcoding_jobs
ADD COLUMN IF NOT EXISTS stage job_stage DEFAULT 'PREPARE' NOT NULL,
ADD COLUMN IF NOT EXISTS manifest_key TEXT,
ADD COLUMN IF NOT EXISTS total_chunks INT;

ALTER TABLE transcoding_jobs
DROP COLUMN execution_token,
DROP COLUMN attempt_count,
DROP COLUMN max_attempts,
DROP COLUMN worker_id,
DROP COLUMN next_retry_at,
DROP COLUMN lease_expires_at,
DROP COLUMN heartbeat_at,
DROP COLUMN IF EXISTS last_error;

ALTER TABLE transcoding_jobs
ADD CONSTRAINT chk_total_chunks CHECK (total_chunks > 0);
