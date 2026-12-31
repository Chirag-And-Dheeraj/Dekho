ALTER TYPE video_source ADD VALUE IF NOT EXISTS 'screen_recording';
ALTER TYPE video_source ADD VALUE IF NOT EXISTS 'camera_recording';
ALTER TYPE video_source ADD VALUE IF NOT EXISTS 'screen_camera_recording';

CREATE TABLE recording_sessions (
    session_id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id),
    capture_mode TEXT NOT NULL CHECK (capture_mode IN ('screen', 'camera', 'screen_camera')),
    audio_sources TEXT[] NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at TIMESTAMPTZ
);

CREATE TABLE recording_artifacts (
    video_id TEXT PRIMARY KEY REFERENCES videos(video_id) ON DELETE CASCADE,
    session_id TEXT NOT NULL REFERENCES recording_sessions(session_id) ON DELETE CASCADE,
    artifact_role TEXT NOT NULL CHECK (artifact_role IN ('screen', 'camera', 'composite')),
    mime_type TEXT NOT NULL DEFAULT 'video/webm',
    UNIQUE (session_id, artifact_role)
);

CREATE TABLE recording_chunks (
    video_id TEXT NOT NULL REFERENCES recording_artifacts(video_id) ON DELETE CASCADE,
    sequence_number INTEGER NOT NULL CHECK (sequence_number >= 0),
    storage_key TEXT NOT NULL UNIQUE,
    byte_size BIGINT NOT NULL CHECK (byte_size > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (video_id, sequence_number)
);

CREATE INDEX recording_artifacts_session_idx ON recording_artifacts (session_id);
