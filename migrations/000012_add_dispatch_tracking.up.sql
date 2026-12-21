ALTER TABLE transcoding_jobs
ADD COLUMN IF NOT EXISTS last_dispatched_at TIMESTAMP;
