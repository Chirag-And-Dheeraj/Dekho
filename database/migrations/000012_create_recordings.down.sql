DROP TABLE IF EXISTS recording_chunks;
DROP TABLE IF EXISTS recording_artifacts;
DROP TABLE IF EXISTS recording_sessions;

UPDATE videos SET video_source='other'
WHERE video_source::text IN ('screen_recording', 'camera_recording', 'screen_camera_recording');

CREATE TYPE video_source_previous AS ENUM ('upload_form', 'url_import', 'api_import', 'other');
ALTER TABLE videos ALTER COLUMN video_source DROP DEFAULT;
ALTER TABLE videos ALTER COLUMN video_source TYPE video_source_previous USING video_source::text::video_source_previous;
DROP TYPE video_source;
ALTER TYPE video_source_previous RENAME TO video_source;
ALTER TABLE videos ALTER COLUMN video_source SET DEFAULT 'upload_form';
