package controllers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"video-streaming-server/config"
	"video-streaming-server/queueing"
	"video-streaming-server/shared/logger"
	"video-streaming-server/storage"
	"video-streaming-server/storagekeys"
	"video-streaming-server/types"
	"video-streaming-server/utils"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/google/uuid"
	"github.com/hibiken/asynq"
)

const (
	abandonedUploadTTL      = 24 * time.Hour
	abandonedUploadInterval = 15 * time.Minute
	abandonedRecordingTTL   = 30 * 24 * time.Hour
)

type createUploadRequest struct {
	Title                string `json:"title"`
	Description          string `json:"description"`
	FileName             string `json:"file_name"`
	FileSize             int64  `json:"file_size"`
	ContentType          string `json:"content_type"`
	ThumbnailContentType string `json:"thumbnail_content_type"`
	ThumbnailFileSize    int64  `json:"thumbnail_file_size"`
}

type completeUploadRequest struct {
	Parts []completedUploadPart `json:"parts"`
}

type completedUploadPart struct {
	PartNumber int32  `json:"part_number"`
	ETag       string `json:"etag"`
}

type uploadPartURL struct {
	PartNumber int32  `json:"part_number"`
	UploadURL  string `json:"upload_url"`
}

func CreateVideoUpload(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	user, err := utils.GetUserFromRequest(r)
	if err != nil {
		utils.SendError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	var input createUploadRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&input); err != nil {
		utils.SendError(w, http.StatusBadRequest, "Invalid upload request")
		return
	}
	missingTitle := strings.TrimSpace(input.Title) == ""
	invalidFileSize := input.FileSize <= 0
	invalidFileName := input.FileName == "" || filepath.Base(input.FileName) != input.FileName
	if missingTitle || invalidFileSize || invalidFileName {
		utils.SendError(w, http.StatusBadRequest, "Title, valid file name, and positive file size are required")
		return
	}
	allowed := map[string]bool{"video/mp4": true, "video/x-matroska": true, "video/quicktime": true}
	if !allowed[input.ContentType] {
		utils.SendError(w, http.StatusBadRequest, "Unsupported video type")
		return
	}
	limit, err := strconv.ParseInt(config.AppConfig.FileSizeLimit, 10, 64)
	if err != nil {
		logger.Log.Error("invalid FILE_SIZE_LIMIT configuration", "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Upload service is not configured correctly")
		return
	}
	if limit <= 0 {
		logger.Log.Error("invalid FILE_SIZE_LIMIT configuration", "reason", "must be a positive integer")
		utils.SendError(w, http.StatusInternalServerError, "Upload service is not configured correctly")
		return
	}
	if input.FileSize > limit {
		utils.SendError(w, http.StatusRequestEntityTooLarge, "File too large.")
		return
	}
	if (input.FileSize-1)/storage.MultipartPartSize+1 > 10000 {
		utils.SendError(w, http.StatusBadRequest, "File size exceeds the multipart upload limit")
		return
	}
	ext := strings.ToLower(filepath.Ext(input.FileName))
	validExt := map[string]bool{".mp4": true, ".mkv": true, ".mov": true}
	if !validExt[ext] {
		utils.SendError(w, http.StatusBadRequest, "Unsupported video file extension")
		return
	}
	videoID := uuid.NewString()
	key := storagekeys.RawFile(videoID, ext)
	thumbnailURL, thumbnailUploadURL := "", ""
	if input.ThumbnailContentType != "" {
		if !validThumbnailType(input.ThumbnailContentType) {
			utils.SendError(w, http.StatusBadRequest, "Unsupported thumbnail image type")
			return
		}
		if input.ThumbnailFileSize <= 0 || input.ThumbnailFileSize > 5<<20 {
			utils.SendError(w, http.StatusBadRequest, "Thumbnail must be 5 MB or smaller")
			return
		}
		thumbnailUploadURL, err = storage.PresignPut(r.Context(), config.AppConfig.AppwriteBucketID, storagekeys.CustomThumbnail(videoID), input.ThumbnailContentType)
		if err != nil {
			logger.Log.Error("failed to presign custom thumbnail upload", "error", err)
			utils.SendError(w, http.StatusInternalServerError, "Unable to prepare thumbnail upload")
			return
		}
		thumbnailURL = "/video/" + videoID + "/thumbnail"
	} else if input.ThumbnailFileSize != 0 {
		utils.SendError(w, http.StatusBadRequest, "Invalid thumbnail size")
		return
	}
	uploadID, err := storage.CreateMultipartUpload(r.Context(), config.AppConfig.AppwriteBucketID, key, input.ContentType)
	if err != nil {
		logger.Log.Error("failed to create multipart upload", "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Unable to prepare video upload")
		return
	}
	_, err = db.Exec(`INSERT INTO videos (video_id,title,description,upload_initiate_time,status,delete_flag,user_id,source_file_key,source_file_size,source_upload_id,video_source,thumbnail,thumbnail_custom) VALUES ($1,$2,$3,$4,$5,0,$6,$7,$8,$9,$10,$11,$12)`, videoID, input.Title, input.Description, time.Now(), types.UploadPending, user.ID, key, input.FileSize, uploadID, types.VideoSourceUploadForm, nullableText(thumbnailURL), thumbnailURL != "")
	if err != nil {
		logger.Log.Error("failed to create video record", "error", err)
		if client, clientErr := storage.NewS3Client(r.Context()); clientErr == nil {
			if abortErr := storage.AbortMultipartUpload(r.Context(), client, config.AppConfig.AppwriteBucketID, key, uploadID); abortErr != nil {
				logger.Log.Error("failed to abort untracked multipart upload", "error", abortErr)
			}
		} else {
			logger.Log.Error("failed to create S3 client to abort untracked upload", "error", clientErr)
		}
		utils.SendError(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	partCount := int((input.FileSize-1)/storage.MultipartPartSize + 1)
	partURLs := make([]uploadPartURL, partCount)
	for i := range partURLs {
		partNumber := int32(i + 1)
		uploadURL, presignErr := storage.PresignUploadPart(r.Context(), config.AppConfig.AppwriteBucketID, key, uploadID, partNumber)
		if presignErr != nil {
			logger.Log.Error("failed to presign multipart upload part", "video_id", videoID, "part_number", partNumber, "error", presignErr)
			if client, clientErr := storage.NewS3Client(r.Context()); clientErr == nil {
				if abortErr := storage.AbortMultipartUpload(r.Context(), client, config.AppConfig.AppwriteBucketID, key, uploadID); abortErr != nil {
					logger.Log.Error("failed to abort multipart upload after presigning error", "video_id", videoID, "error", abortErr)
				}
			}
			if _, deleteErr := db.Exec(`DELETE FROM videos WHERE video_id=$1 AND user_id=$2 AND status=$3`, videoID, user.ID, types.UploadPending); deleteErr != nil {
				logger.Log.Error("failed to remove upload after presigning error", "video_id", videoID, "error", deleteErr)
			}
			utils.SendError(w, http.StatusInternalServerError, "Unable to prepare video upload")
			return
		}
		partURLs[i] = uploadPartURL{PartNumber: partNumber, UploadURL: uploadURL}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"video_id": videoID, "part_size": storage.MultipartPartSize, "parts": partURLs, "thumbnail_upload_url": thumbnailUploadURL})
}

func validThumbnailType(contentType string) bool {
	switch contentType {
	case "image/jpeg", "image/png", "image/webp":
		return true
	default:
		return false
	}
}

func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func AbortVideoUpload(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	user, err := utils.GetUserFromRequest(r)
	if err != nil {
		utils.SendError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) != 3 {
		utils.SendError(w, http.StatusBadRequest, "Invalid upload request")
		return
	}
	videoID := pathParts[1]
	releaseVideoLock, err := utils.AcquireVideoLock(r.Context(), db, videoID)
	if err != nil {
		logger.Log.Error("failed to lock video upload for abort", "video_id", videoID, "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Unable to cancel upload")
		return
	}
	defer releaseVideoLock()
	var key, uploadID string
	err = db.QueryRow(`SELECT source_file_key,source_upload_id FROM videos WHERE video_id=$1 AND user_id=$2 AND status=$3 AND delete_flag=0`, videoID, user.ID, types.UploadPending).Scan(&key, &uploadID)
	if err == sql.ErrNoRows {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		logger.Log.Error("failed to find pending upload to abort", "video_id", videoID, "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	client, err := storage.NewS3Client(r.Context())
	if err != nil {
		logger.Log.Error("failed to create S3 client to abort upload", "video_id", videoID, "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	if err := storage.AbortMultipartUpload(r.Context(), client, config.AppConfig.AppwriteBucketID, key, uploadID); err != nil {
		logger.Log.Error("failed to abort multipart upload", "video_id", videoID, "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Unable to cancel upload")
		return
	}
	if _, err := db.Exec(`DELETE FROM videos WHERE video_id=$1 AND user_id=$2 AND status=$3`, videoID, user.ID, types.UploadPending); err != nil {
		logger.Log.Error("failed to delete aborted upload record", "video_id", videoID, "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Unable to cancel upload")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// StartAbandonedUploadCleanup periodically removes multipart uploads that were
// created but never completed. The row's initiation time is the expiry clock.
func StartAbandonedUploadCleanup(db *sql.DB) {
	go func() {
		cleanupAbandonedUploads(db)
		ticker := time.NewTicker(abandonedUploadInterval)
		defer ticker.Stop()
		for range ticker.C {
			cleanupAbandonedUploads(db)
		}
	}()
}

func cleanupAbandonedUploads(db *sql.DB) {
	cutoff := time.Now().Add(-abandonedUploadTTL)
	rows, err := db.Query(`SELECT v.video_id FROM videos v WHERE v.status=$1 AND v.upload_initiate_time <= $2 AND NOT EXISTS (SELECT 1 FROM recording_artifacts a WHERE a.video_id=v.video_id) ORDER BY v.upload_initiate_time ASC LIMIT 100`, types.UploadPending, cutoff)
	if err != nil {
		logger.Log.Error("failed to find abandoned uploads", "error", err)
		return
	}
	videoIDs := []string{}
	for rows.Next() {
		var videoID string
		if err := rows.Scan(&videoID); err != nil {
			logger.Log.Error("failed to read abandoned upload", "error", err)
			continue
		}
		videoIDs = append(videoIDs, videoID)
	}
	if err := rows.Err(); err != nil {
		logger.Log.Error("failed while reading abandoned uploads", "error", err)
	}
	_ = rows.Close()

	for _, videoID := range videoIDs {
		if err := cleanupAbandonedUpload(db, videoID, cutoff); err != nil {
			logger.Log.Error("failed to clean abandoned upload", "video_id", videoID, "error", err)
		}
	}
	cleanupAbandonedRecordings(db)
}

func cleanupAbandonedRecordings(db *sql.DB) {
	cutoff := time.Now().Add(-abandonedRecordingTTL)
	rows, err := db.Query(`SELECT v.video_id FROM videos v JOIN recording_artifacts a USING(video_id) WHERE v.status=$1 AND v.upload_initiate_time <= $2 ORDER BY v.upload_initiate_time ASC LIMIT 100`, types.UploadPending, cutoff)
	if err != nil {
		logger.Log.Error("failed to find abandoned recordings", "error", err)
		return
	}
	var videoIDs []string
	for rows.Next() {
		var videoID string
		if err := rows.Scan(&videoID); err != nil {
			logger.Log.Error("failed to read abandoned recording", "error", err)
			continue
		}
		videoIDs = append(videoIDs, videoID)
	}
	if err := rows.Err(); err != nil {
		logger.Log.Error("failed while reading abandoned recordings", "error", err)
	}
	rows.Close()
	for _, videoID := range videoIDs {
		if err := cleanupAbandonedUpload(db, videoID, cutoff); err != nil {
			logger.Log.Error("failed to clean abandoned recording", "video_id", videoID, "error", err)
		}
	}
}

func cleanupAbandonedUpload(db *sql.DB, videoID string, cutoff time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	releaseVideoLock, err := utils.AcquireVideoLock(ctx, db, videoID)
	if err != nil {
		return fmt.Errorf("lock video upload: %w", err)
	}
	defer releaseVideoLock()

	var key, uploadID, recordingSessionID sql.NullString
	err = db.QueryRowContext(ctx, `SELECT v.source_file_key,v.source_upload_id,a.session_id FROM videos v LEFT JOIN recording_artifacts a USING(video_id) WHERE v.video_id=$1 AND v.status=$2 AND v.upload_initiate_time <= $3`, videoID, types.UploadPending, cutoff).Scan(&key, &uploadID, &recordingSessionID)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read pending upload: %w", err)
	}

	client, err := storage.NewS3Client(ctx)
	if err != nil {
		return fmt.Errorf("create S3 client: %w", err)
	}
	if key.Valid && key.String != "" && uploadID.Valid && uploadID.String != "" {
		if err := storage.AbortMultipartUpload(ctx, client, config.AppConfig.AppwriteBucketID, key.String, uploadID.String); err != nil {
			var apiErr smithy.APIError
			if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "NoSuchUpload" {
				return fmt.Errorf("abort multipart upload: %w", err)
			}
		}
	}
	if key.Valid && key.String != "" {
		if _, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(config.AppConfig.AppwriteBucketID), Key: aws.String(key.String)}); err != nil {
			return fmt.Errorf("delete source object: %w", err)
		}
	}
	if recordingSessionID.Valid {
		prefix := filepath.ToSlash(filepath.Join("recording_pieces", recordingSessionID.String, videoID)) + "/"
		paginator := s3.NewListObjectsV2Paginator(client, &s3.ListObjectsV2Input{Bucket: aws.String(config.AppConfig.AppwriteBucketID), Prefix: aws.String(prefix)})
		for paginator.HasMorePages() {
			page, err := paginator.NextPage(ctx)
			if err != nil {
				return fmt.Errorf("list abandoned recording pieces: %w", err)
			}
			for _, object := range page.Contents {
				if object.Key == nil {
					continue
				}
				if _, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(config.AppConfig.AppwriteBucketID), Key: object.Key}); err != nil {
					return fmt.Errorf("delete abandoned recording piece %q: %w", *object.Key, err)
				}
			}
		}
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM videos WHERE video_id=$1 AND status=$2 AND upload_initiate_time <= $3`, videoID, types.UploadPending, cutoff); err != nil {
		return fmt.Errorf("delete expired upload record: %w", err)
	}
	if recordingSessionID.Valid {
		if _, err := db.ExecContext(ctx, `DELETE FROM recording_sessions WHERE session_id=$1 AND NOT EXISTS (SELECT 1 FROM recording_artifacts WHERE session_id=$1)`, recordingSessionID.String); err != nil {
			return fmt.Errorf("delete expired recording session: %w", err)
		}
	}
	logger.Log.Info("abandoned upload and its storage objects deleted", "video_id", videoID)
	return nil
}

func CompleteVideoUpload(w http.ResponseWriter, r *http.Request, db *sql.DB, queueClient *asynq.Client) {
	path := strings.TrimSuffix(r.URL.Path, "/")
	videoID := strings.TrimSuffix(strings.TrimPrefix(path, "/video/"), "/complete")
	user, err := utils.GetUserFromRequest(r)
	if err != nil {
		utils.SendError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	var currentStatus types.VideoStatus
	err = db.QueryRow(`SELECT status FROM videos WHERE video_id=$1 AND user_id=$2 AND delete_flag=0`, videoID, user.ID).Scan(&currentStatus)
	if err == sql.ErrNoRows {
		utils.SendError(w, http.StatusNotFound, "Pending upload not found")
		return
	}
	if err != nil {
		logger.Log.Error("failed to check upload status", "video_id", videoID, "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	if currentStatus != types.UploadPending {
		if currentStatus == types.UploadedOnServer {
			if err := enqueueVideoProcessing(r.Context(), queueClient, videoID); err != nil {
				logger.Log.Error("failed to enqueue video processing retry", "video_id", videoID, "error", err)
				utils.SendError(w, http.StatusServiceUnavailable, "Video was uploaded but processing could not be queued")
				return
			}
		}
		writeUploadAccepted(w)
		return
	}
	var request completeUploadRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024*1024)).Decode(&request); err != nil {
		utils.SendError(w, http.StatusBadRequest, "Invalid upload completion request")
		return
	}
	releaseVideoLock, err := utils.AcquireVideoLock(r.Context(), db, videoID)
	if err != nil {
		logger.Log.Error("failed to lock video upload for completion", "video_id", videoID, "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Unable to complete upload")
		return
	}
	defer releaseVideoLock()
	var title, key, uploadID string
	var expectedSize int64
	err = db.QueryRow(`SELECT title,source_file_key,source_file_size,source_upload_id FROM videos WHERE video_id=$1 AND user_id=$2 AND status=$3 AND delete_flag=0`, videoID, user.ID, types.UploadPending).Scan(&title, &key, &expectedSize, &uploadID)
	if err == sql.ErrNoRows {
		var status types.VideoStatus
		advancedErr := db.QueryRow(`SELECT status FROM videos WHERE video_id=$1 AND user_id=$2 AND delete_flag=0`, videoID, user.ID).Scan(&status)
		if advancedErr == nil {
			if status != types.UploadPending {
				writeUploadAccepted(w)
			} else {
				utils.SendError(w, http.StatusNotFound, "Pending upload not found")
			}
			return
		}
		if advancedErr != sql.ErrNoRows {
			logger.Log.Error("failed to check completion retry status", "video_id", videoID, "error", advancedErr)
			utils.SendError(w, http.StatusInternalServerError, "Internal Server Error")
			return
		}
		utils.SendError(w, http.StatusNotFound, "Pending upload not found")
		return
	}
	if err != nil {
		logger.Log.Error("failed to find pending upload", "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	client, err := storage.NewS3Client(r.Context())
	if err != nil {
		logger.Log.Error("failed to create S3 client", "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	expectedParts := (expectedSize-1)/storage.MultipartPartSize + 1
	if len(request.Parts) != int(expectedParts) {
		utils.SendError(w, http.StatusBadRequest, "Upload is missing one or more parts")
		return
	}
	completedParts := make([]s3types.CompletedPart, len(request.Parts))
	for i, part := range request.Parts {
		if part.PartNumber != int32(i+1) || strings.TrimSpace(part.ETag) == "" {
			utils.SendError(w, http.StatusBadRequest, "Upload parts must be complete and ordered")
			return
		}
		completedParts[i] = s3types.CompletedPart{PartNumber: aws.Int32(part.PartNumber), ETag: aws.String(part.ETag)}
	}
	storedParts, listErr := client.ListParts(r.Context(), &s3.ListPartsInput{
		Bucket: aws.String(config.AppConfig.AppwriteBucketID), Key: aws.String(key), UploadId: aws.String(uploadID), MaxParts: aws.Int32(1000),
	})
	if listErr != nil {
		logger.Log.Error("failed to list multipart parts before completion", "video_id", videoID, "upload_id", uploadID, "error", listErr)
		utils.SendError(w, http.StatusBadGateway, "File upload failed. Check the file and its size, then try again later.")
		return
	}
	storedETags := make(map[int32]string, len(storedParts.Parts))
	for _, part := range storedParts.Parts {
		if part.PartNumber != nil && part.ETag != nil {
			storedETags[*part.PartNumber] = *part.ETag
		}
	}
	partsMatch := len(storedETags) == len(request.Parts)
	for _, part := range request.Parts {
		if storedETags[part.PartNumber] != part.ETag {
			partsMatch = false
			break
		}
	}
	if !partsMatch {
		logger.Log.Warn("uploaded parts do not match completion request", "video_id", videoID, "upload_id", uploadID, "stored_part_count", len(storedETags), "client_part_count", len(request.Parts))
		utils.SendError(w, http.StatusConflict, "Uploaded parts do not match; please retry the upload")
		return
	}
	_, err = client.CompleteMultipartUpload(r.Context(), &s3.CompleteMultipartUploadInput{
		Bucket: aws.String(config.AppConfig.AppwriteBucketID), Key: aws.String(key), UploadId: aws.String(uploadID),
		MultipartUpload: &s3types.CompletedMultipartUpload{Parts: completedParts},
	})
	if err != nil {
		logger.Log.Error("failed to complete multipart upload", "video_id", videoID, "upload_id", uploadID, "key", key, "client_part_count", len(completedParts), "error", err)
		if abortErr := storage.AbortMultipartUpload(r.Context(), client, config.AppConfig.AppwriteBucketID, key, uploadID); abortErr == nil {
			if _, deleteErr := db.Exec(`DELETE FROM videos WHERE video_id=$1 AND user_id=$2 AND status=$3`, videoID, user.ID, types.UploadPending); deleteErr != nil {
				logger.Log.Error("failed to remove rejected upload record", "video_id", videoID, "error", deleteErr)
			}
		} else {
			logger.Log.Warn("failed to abort rejected multipart upload", "video_id", videoID, "error", abortErr)
		}
		utils.SendError(w, http.StatusBadGateway, "File upload failed. Check the file and its size, then try again later.")
		return
	}
	objectSize, err := storage.GetObjectSize(r.Context(), client, config.AppConfig.AppwriteBucketID, key)
	if err != nil {
		logger.Log.Warn("failed to verify uploaded source in S3 storage", "video_id", videoID, "error", err)
		if _, deleteErr := client.DeleteObject(r.Context(), &s3.DeleteObjectInput{Bucket: aws.String(config.AppConfig.AppwriteBucketID), Key: aws.String(key)}); deleteErr == nil {
			if _, rowErr := db.Exec(`DELETE FROM videos WHERE video_id=$1 AND user_id=$2 AND status=$3`, videoID, user.ID, types.UploadPending); rowErr != nil {
				logger.Log.Error("failed to remove unverified upload record", "video_id", videoID, "error", rowErr)
			}
		} else {
			logger.Log.Error("failed to remove unverified upload object", "video_id", videoID, "error", deleteErr)
		}
		utils.SendError(w, http.StatusConflict, "Uploaded file is not available")
		return
	}
	if objectSize != expectedSize {
		if _, deleteErr := client.DeleteObject(r.Context(), &s3.DeleteObjectInput{Bucket: aws.String(config.AppConfig.AppwriteBucketID), Key: aws.String(key)}); deleteErr != nil {
			logger.Log.Error("failed to remove upload with unexpected size", "video_id", videoID, "error", deleteErr)
			utils.SendError(w, http.StatusInternalServerError, "Uploaded file size does not match; storage cleanup failed")
			return
		}
		if _, deleteErr := db.Exec(`DELETE FROM videos WHERE video_id=$1 AND user_id=$2 AND status=$3`, videoID, user.ID, types.UploadPending); deleteErr != nil {
			logger.Log.Error("failed to remove mismatched upload record", "video_id", videoID, "error", deleteErr)
		}
		utils.SendError(w, http.StatusConflict, "Uploaded file size does not match the upload request")
		return
	}
	result, err := db.Exec(`UPDATE videos SET status=$1,upload_end_time=$2 WHERE video_id=$3 AND user_id=$4 AND status=$5 AND delete_flag=0`, types.UploadedOnServer, time.Now(), videoID, user.ID, types.UploadPending)
	if err != nil {
		logger.Log.Error("failed to update video status", "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		utils.SendError(w, http.StatusConflict, "Upload has already been confirmed")
		return
	}
	if err := enqueueVideoProcessing(r.Context(), queueClient, videoID); err != nil {
		logger.Log.Error("failed to enqueue video processing", "video_id", videoID, "error", err)
		utils.SendError(w, http.StatusServiceUnavailable, "Upload was confirmed but processing could not be queued; retry this request")
		return
	}
	writeUploadAccepted(w)
}

func writeUploadAccepted(w http.ResponseWriter) {
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte("Video upload confirmed and processing started"))
}

func enqueueVideoProcessing(ctx context.Context, client *asynq.Client, videoID string) error {
	task, err := queueing.NewProcessVideoTask(videoID)
	if err != nil {
		return err
	}
	_, err = client.EnqueueContext(ctx, task, queueing.ProcessVideoTaskOptions(
		config.AppConfig.VideoTaskMaxRetries,
		config.AppConfig.VideoTaskTimeout,
		config.AppConfig.VideoTaskRetention,
		config.AppConfig.VideoTaskUniqueTTL,
	)...)
	if errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}
