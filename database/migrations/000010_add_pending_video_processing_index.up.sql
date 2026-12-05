CREATE INDEX videos_pending_processing_idx
    ON videos (status, upload_end_time ASC NULLS FIRST, video_id)
    WHERE delete_flag = 0;
