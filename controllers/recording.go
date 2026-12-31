package controllers

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"video-streaming-server/config"
	"video-streaming-server/queueing"
	"video-streaming-server/shared/logger"
	"video-streaming-server/storage"
	"video-streaming-server/types"
	"video-streaming-server/utils"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
)

const defaultRecordingPieceLimit int64 = 32 << 20

func configuredRecordingPieceLimit() int64 {
	limit := defaultRecordingPieceLimit
	if configured, err := strconv.ParseInt(config.AppConfig.FileSizeLimit, 10, 64); err == nil && configured > 0 && configured < limit {
		limit = configured
	}
	return limit
}

type createRecordingRequest struct {
	Mode         string   `json:"mode"`
	Title        string   `json:"title"`
	AudioSources []string `json:"audio_sources"`
}

type recordingPieceRequest struct {
	VideoID  string `json:"video_id"`
	Sequence int    `json:"sequence"`
	Size     int64  `json:"size"`
	MimeType string `json:"mime_type"`
}

type recordingArtifact struct {
	VideoID string `json:"video_id"`
	Role    string `json:"role"`
}

func RecordingHandler(w http.ResponseWriter, r *http.Request, db *sql.DB, queueClient *asynq.Client) {
	user, err := utils.GetUserFromRequest(r)
	if err != nil {
		utils.SendError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.URL.Path == "/recording/" && r.Method == http.MethodPost {
		createRecording(w, r, db, user.ID)
		return
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/recording/"), "/"), "/")
	if len(parts) == 2 && parts[1] == "piece" && r.Method == http.MethodPost {
		createRecordingPiece(w, r, db, user.ID, parts[0])
		return
	}
	if len(parts) == 2 && parts[1] == "complete" && r.Method == http.MethodPost {
		completeRecording(w, r, db, queueClient, user.ID, parts[0])
		return
	}
	utils.SendError(w, http.StatusNotFound, "Not Found")
}

func createRecording(w http.ResponseWriter, r *http.Request, db *sql.DB, userID string) {
	var input createRecordingRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&input); err != nil {
		utils.SendError(w, http.StatusBadRequest, "Invalid recording request")
		return
	}
	roles := map[string][]string{
		"screen": {"screen"}, "camera": {"camera"}, "screen_camera": {"screen", "camera", "composite"},
	}
	videoSources := map[string]types.VideoSource{
		"screen": types.VideoSourceScreenRecording, "camera": types.VideoSourceCameraRecording,
		"screen_camera": types.VideoSourceScreenCameraRecording,
	}
	if _, ok := roles[input.Mode]; !ok || strings.TrimSpace(input.Title) == "" {
		utils.SendError(w, http.StatusBadRequest, "A valid mode and title are required")
		return
	}
	for _, source := range input.AudioSources {
		if source != "microphone" && source != "system" {
			utils.SendError(w, http.StatusBadRequest, "Unsupported audio source")
			return
		}
	}
	sessionID := uuid.NewString()
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		utils.SendError(w, http.StatusInternalServerError, "Unable to start recording")
		return
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(r.Context(), `INSERT INTO recording_sessions(session_id,user_id,capture_mode,audio_sources) VALUES($1,$2,$3,$4)`, sessionID, userID, input.Mode, input.AudioSources)
	if err != nil {
		logger.Log.Error("failed to create recording session", "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Unable to start recording")
		return
	}
	artifacts := make([]recordingArtifact, 0, len(roles[input.Mode]))
	for _, role := range roles[input.Mode] {
		videoID := uuid.NewString()
		title := strings.TrimSpace(input.Title)
		if input.Mode == "screen_camera" {
			switch role {
			case "screen":
				title += " — Screen"
			case "camera":
				title += " — Camera"
			case "composite":
				title += " — Screen + Camera"
			}
		}
		_, err = tx.ExecContext(r.Context(), `INSERT INTO videos(video_id,title,description,upload_initiate_time,status,delete_flag,user_id,video_source) VALUES($1,$2,'',NOW(),$3,0,$4,$5)`, videoID, title, types.UploadPending, userID, videoSources[input.Mode])
		if err == nil {
			_, err = tx.ExecContext(r.Context(), `INSERT INTO recording_artifacts(video_id,session_id,artifact_role) VALUES($1,$2,$3)`, videoID, sessionID, role)
		}
		if err != nil {
			logger.Log.Error("failed to create recording artifact", "error", err)
			utils.SendError(w, http.StatusInternalServerError, "Unable to start recording")
			return
		}
		artifacts = append(artifacts, recordingArtifact{VideoID: videoID, Role: role})
	}
	if err := tx.Commit(); err != nil {
		utils.SendError(w, http.StatusInternalServerError, "Unable to start recording")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"session_id": sessionID, "artifacts": artifacts, "piece_limit": configuredRecordingPieceLimit()})
}

func createRecordingPiece(w http.ResponseWriter, r *http.Request, db *sql.DB, userID, sessionID string) {
	var input recordingPieceRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&input); err != nil || input.VideoID == "" || input.Sequence < 0 || input.Size <= 0 || input.Size > configuredRecordingPieceLimit() {
		utils.SendError(w, http.StatusBadRequest, "Invalid recording piece")
		return
	}
	if input.MimeType != "video/webm" && input.MimeType != "video/mp4" && input.MimeType != "audio/webm" && input.MimeType != "audio/mp4" {
		utils.SendError(w, http.StatusBadRequest, "Unsupported recording format")
		return
	}
	var allowed bool
	err := db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM recording_artifacts a JOIN recording_sessions s USING(session_id) JOIN videos v USING(video_id) WHERE a.session_id=$1 AND a.video_id=$2 AND s.user_id=$3 AND v.status=$4 AND v.delete_flag=0)`, sessionID, input.VideoID, userID, types.UploadPending).Scan(&allowed)
	if err != nil || !allowed {
		utils.SendError(w, http.StatusNotFound, "Recording artifact not found")
		return
	}
	key := path.Join("recording_pieces", sessionID, input.VideoID, fmt.Sprintf("%08d", input.Sequence)+".bin")
	_, err = db.ExecContext(r.Context(), `INSERT INTO recording_chunks(video_id,sequence_number,storage_key,byte_size) VALUES($1,$2,$3,$4) ON CONFLICT(video_id,sequence_number) DO UPDATE SET storage_key=EXCLUDED.storage_key,byte_size=EXCLUDED.byte_size`, input.VideoID, input.Sequence, key, input.Size)
	if err != nil {
		logger.Log.Error("failed to record recording piece metadata", "error", err)
		utils.SendError(w, http.StatusInternalServerError, "Unable to prepare recording upload")
		return
	}
	_, _ = db.ExecContext(r.Context(), `UPDATE recording_artifacts SET mime_type=$1 WHERE video_id=$2`, input.MimeType, input.VideoID)
	url, err := storage.PresignPut(r.Context(), config.AppConfig.AppwriteBucketID, key, input.MimeType)
	if err != nil {
		utils.SendError(w, http.StatusInternalServerError, "Unable to prepare recording upload")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"upload_url": url, "storage_key": key})
}

func completeRecording(w http.ResponseWriter, r *http.Request, db *sql.DB, queueClient *asynq.Client, userID, sessionID string) {
	var artifacts []recordingArtifact
	rows, err := db.QueryContext(r.Context(), `SELECT a.video_id,a.artifact_role FROM recording_artifacts a JOIN recording_sessions s USING(session_id) WHERE a.session_id=$1 AND s.user_id=$2`, sessionID, userID)
	if err != nil {
		utils.SendError(w, http.StatusInternalServerError, "Unable to finish recording")
		return
	}
	for rows.Next() {
		var item recordingArtifact
		if err := rows.Scan(&item.VideoID, &item.Role); err != nil {
			rows.Close()
			utils.SendError(w, http.StatusInternalServerError, "Unable to finish recording")
			return
		}
		artifacts = append(artifacts, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		utils.SendError(w, http.StatusInternalServerError, "Unable to finish recording")
		return
	}
	rows.Close()
	if len(artifacts) == 0 {
		utils.SendError(w, http.StatusNotFound, "Recording not found")
		return
	}
	for _, artifact := range artifacts {
		var count int
		var first, last int
		if err := db.QueryRowContext(r.Context(), `SELECT COUNT(*),MIN(sequence_number),MAX(sequence_number) FROM recording_chunks WHERE video_id=$1`, artifact.VideoID).Scan(&count, &first, &last); err != nil || count == 0 || first != 0 || last != count-1 {
			utils.SendError(w, http.StatusConflict, "Recording upload is incomplete")
			return
		}
		var expected int64
		if err := db.QueryRowContext(r.Context(), `SELECT COALESCE(SUM(byte_size),0) FROM recording_chunks WHERE video_id=$1`, artifact.VideoID).Scan(&expected); err != nil || expected <= 0 {
			utils.SendError(w, http.StatusConflict, "Recording upload is incomplete")
			return
		}
		storageClient, storageErr := storage.NewS3Client(r.Context())
		if storageErr != nil {
			utils.SendError(w, http.StatusInternalServerError, "Unable to verify recording upload")
			return
		}
		chunkRows, queryErr := db.QueryContext(r.Context(), `SELECT storage_key,byte_size FROM recording_chunks WHERE video_id=$1 ORDER BY sequence_number`, artifact.VideoID)
		if queryErr != nil {
			utils.SendError(w, http.StatusInternalServerError, "Unable to verify recording upload")
			return
		}
		for chunkRows.Next() {
			var key string
			var size, actual int64
			if scanErr := chunkRows.Scan(&key, &size); scanErr != nil {
				chunkRows.Close()
				utils.SendError(w, http.StatusInternalServerError, "Unable to verify recording upload")
				return
			}
			actual, err = storage.GetObjectSize(r.Context(), storageClient, config.AppConfig.AppwriteBucketID, key)
			if err != nil || actual != size {
				chunkRows.Close()
				utils.SendError(w, http.StatusConflict, "Recording upload is incomplete")
				return
			}
		}
		if err := chunkRows.Err(); err != nil {
			chunkRows.Close()
			utils.SendError(w, http.StatusInternalServerError, "Unable to verify recording upload")
			return
		}
		chunkRows.Close()
		if _, err := db.ExecContext(r.Context(), `UPDATE videos SET status=$1,upload_end_time=$2 WHERE video_id=$3 AND user_id=$4 AND status=$5`, types.UploadedOnServer, time.Now(), artifact.VideoID, userID, types.UploadPending); err != nil {
			utils.SendError(w, http.StatusInternalServerError, "Unable to finish recording")
			return
		}
		if queueClient != nil {
			task, taskErr := queueing.NewProcessVideoTask(artifact.VideoID)
			if taskErr == nil {
				_, taskErr = queueClient.EnqueueContext(r.Context(), task, queueing.ProcessVideoTaskOptions(config.AppConfig.VideoTaskMaxRetries, config.AppConfig.VideoTaskTimeout, config.AppConfig.VideoTaskRetention, config.AppConfig.VideoTaskUniqueTTL)...)
			}
			if taskErr != nil {
				logger.Log.Error("failed to enqueue recorded video processing", "video_id", artifact.VideoID, "error", taskErr)
			}
		}
	}
	_, _ = db.ExecContext(r.Context(), `UPDATE recording_sessions SET completed_at=NOW() WHERE session_id=$1 AND user_id=$2`, sessionID, userID)
	w.WriteHeader(http.StatusAccepted)
}
