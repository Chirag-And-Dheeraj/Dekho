package processing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/hibiken/asynq"

	"video-streaming-server/config"
	"video-streaming-server/queueing"
	"video-streaming-server/shared/logger"
	"video-streaming-server/statusbus"
	"video-streaming-server/storage"
	"video-streaming-server/types"
	"video-streaming-server/utils"
)

type Handler struct {
	DB *sql.DB
}

type sourceMetadata struct {
	duration  float64
	video     types.VideoCodec
	audio     types.AudioCodec
	container types.VideoContainer
	source    types.VideoSource
	hasVideo  bool
}

func (h *Handler) ProcessTask(ctx context.Context, task *asynq.Task) error {
	if task.Type() != queueing.TypeProcessVideo {
		return fmt.Errorf("unexpected task type %q", task.Type())
	}
	var payload queueing.ProcessVideoPayload
	if err := json.Unmarshal(task.Payload(), &payload); err != nil {
		return fmt.Errorf("decode video processing task: %w", err)
	}
	if payload.VideoID == "" {
		return errors.New("video processing task is missing video_id")
	}
	err := h.process(ctx, payload.VideoID)
	if err == nil {
		return nil
	}
	if errors.Is(err, utils.ErrVideoProcessingLocked) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		eligible, checkErr := h.videoEligibleForProcessing(ctx, payload.VideoID)
		if checkErr != nil {
			return errors.Join(err, checkErr)
		}
		if !eligible {
			return nil
		}
		return err
	}
	retryCount, retryOK := asynq.GetRetryCount(ctx)
	maxRetry, maxOK := asynq.GetMaxRetry(ctx)
	if retryOK && maxOK && retryCount >= maxRetry {
		failureCtx := ctx
		cancel := func() {}
		if ctx.Err() != nil {
			failureCtx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		}
		defer cancel()
		var ownerID, title string
		var metadata sourceMetadata
		if loadErr := h.DB.QueryRowContext(failureCtx, `SELECT user_id,title,COALESCE(duration_seconds,0),COALESCE(original_video_codec::text,'unknown'),COALESCE(original_audio_codec::text,'unknown'),COALESCE(original_container::text,'unknown'),video_source::text FROM videos WHERE video_id=$1 AND delete_flag=0 AND status=$2`, payload.VideoID, types.UploadedOnServer).Scan(&ownerID, &title, &metadata.duration, &metadata.video, &metadata.audio, &metadata.container, &metadata.source); loadErr == nil {
			if finishErr := h.finish(failureCtx, payload.VideoID, ownerID, title, types.ProcessingFailed, metadata, types.VideoCodecUnknown, types.AudioCodecUnknown, ""); finishErr != nil {
				return errors.Join(err, finishErr)
			}
			logger.Log.Error("video processing failed after retries", "video_id", payload.VideoID, "error", err)
			return nil
		}
	}
	return err
}

func (h *Handler) process(ctx context.Context, videoID string) error {
	ctx, finish, err := utils.BeginVideoProcessing(ctx, h.DB, videoID)
	if err != nil {
		return err
	}
	defer finish()

	var title, key, ownerID string
	var source string
	var status types.VideoStatus
	err = h.DB.QueryRowContext(ctx, `SELECT title,COALESCE(source_file_key,''),user_id,status,video_source::text FROM videos WHERE video_id=$1 AND delete_flag=0`, videoID).Scan(&title, &key, &ownerID, &status, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load video %s for processing: %w", videoID, err)
	}
	if status != types.UploadedOnServer {
		return nil
	}
	metadata := sourceMetadata{source: types.VideoSource(source)}
	log := logger.Log.With("video_id", videoID)
	workDir := filepath.Join(config.AppConfig.RootPath, "video", videoID)
	if err := os.MkdirAll(workDir, 0755); err != nil {
		return h.retryOrFail(ctx, videoID, ownerID, title, metadata, "", fmt.Errorf("create worker scratch directory: %w", err))
	}
	defer os.RemoveAll(workDir)
	extension := filepath.Ext(key)
	if extension == "" {
		var mimeType string
		if err := h.DB.QueryRowContext(ctx, `SELECT mime_type FROM recording_artifacts WHERE video_id=$1`, videoID).Scan(&mimeType); err != nil {
			return h.retryOrFail(ctx, videoID, ownerID, title, metadata, "", fmt.Errorf("load recording artifact format: %w", err))
		}
		extension = ".webm"
		if strings.Contains(mimeType, "mp4") {
			extension = ".mp4"
		}
	}
	sourcePath := filepath.Join(workDir, "recording"+extension)
	sourceFile, err := os.Create(sourcePath)
	if err != nil {
		return h.retryOrFail(ctx, videoID, ownerID, title, metadata, "", fmt.Errorf("create source scratch file: %w", err))
	}
	client, err := storage.NewS3Client(ctx)
	if err != nil {
		_ = sourceFile.Close()
		return h.retryOrFail(ctx, videoID, ownerID, title, metadata, "", fmt.Errorf("create storage client: %w", err))
	}
	if key != "" {
		object, getErr := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(config.AppConfig.AppwriteBucketID), Key: aws.String(key)})
		if getErr != nil {
			_ = sourceFile.Close()
			return h.retryOrFail(ctx, videoID, ownerID, title, metadata, "", fmt.Errorf("download source video: %w", getErr))
		}
		_, err = io.Copy(sourceFile, object.Body)
		_ = object.Body.Close()
	} else {
		chunkRows, queryErr := h.DB.QueryContext(ctx, `SELECT storage_key FROM recording_chunks WHERE video_id=$1 ORDER BY sequence_number`, videoID)
		if queryErr != nil {
			_ = sourceFile.Close()
			return h.retryOrFail(ctx, videoID, ownerID, title, metadata, "", fmt.Errorf("load recording pieces: %w", queryErr))
		}
		for chunkRows.Next() {
			var chunkKey string
			if scanErr := chunkRows.Scan(&chunkKey); scanErr != nil {
				err = scanErr
				break
			}
			object, getErr := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(config.AppConfig.AppwriteBucketID), Key: aws.String(chunkKey)})
			if getErr != nil {
				err = getErr
				break
			}
			_, err = io.Copy(sourceFile, object.Body)
			_ = object.Body.Close()
			if err != nil {
				break
			}
		}
		if err == nil {
			err = chunkRows.Err()
		}
		chunkRows.Close()
	}
	if err != nil {
		_ = sourceFile.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return h.retryOrFail(ctx, videoID, ownerID, title, metadata, "", fmt.Errorf("assemble recording source: %w", err))
	}
	if err := sourceFile.Close(); err != nil {
		return h.retryOrFail(ctx, videoID, ownerID, title, metadata, "", fmt.Errorf("close downloaded source: %w", err))
	}

	probe, err := utils.ProbeVideoMetadata(ctx, sourcePath)
	if err != nil {
		return h.retryOrFail(ctx, videoID, ownerID, title, metadata, "", fmt.Errorf("probe source video: %w", err))
	}
	metadata = normalizeMetadata(probe, extension)
	metadata.source = types.VideoSource(source)
	if !metadata.hasVideo {
		return h.finish(ctx, videoID, ownerID, title, types.ProcessingFailed, metadata, types.VideoCodecUnknown, types.AudioCodecUnknown, "")
	}
	if err := h.saveOriginalMetadata(ctx, videoID, metadata); err != nil {
		return h.retryOrFail(ctx, videoID, ownerID, title, metadata, "", fmt.Errorf("save source metadata: %w", err))
	}
	log.Info("source metadata extracted", "duration_seconds", metadata.duration, "video_codec", metadata.video, "audio_codec", metadata.audio, "container", metadata.container)

	output, err := utils.PostUploadProcessFile(ctx, utils.PostUploadProcessFileOptions{
		SourcePath: sourcePath,
		VideoID:    videoID,
		DB:         h.DB,
	})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ctx.Err()
		}
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
			return context.Canceled
		}
		return h.retryOrFail(ctx, videoID, ownerID, title, metadata, output.ThumbnailURL, err)
	}
	return h.finish(ctx, videoID, ownerID, title, types.ProcessingCompleted, metadata, output.FinalVideoCodec, output.FinalAudioCodec, output.ThumbnailURL)
}

func (h *Handler) videoEligibleForProcessing(ctx context.Context, videoID string) (bool, error) {
	if ctx.Err() != nil {
		ctx = context.Background()
	}
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var eligible bool
	err := h.DB.QueryRowContext(checkCtx, `SELECT EXISTS(SELECT 1 FROM videos WHERE video_id=$1 AND delete_flag=0 AND status=$2)`, videoID, types.UploadedOnServer).Scan(&eligible)
	if err != nil {
		return false, fmt.Errorf("check video eligibility after cancellation: %w", err)
	}
	return eligible, nil
}

func (h *Handler) retryOrFail(ctx context.Context, videoID, ownerID, title string, metadata sourceMetadata, thumbnail string, cause error) error {
	retryCount, retryOK := asynq.GetRetryCount(ctx)
	maxRetry, maxOK := asynq.GetMaxRetry(ctx)
	if retryOK && maxOK && retryCount < maxRetry {
		return cause
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return errors.Join(cause, context.Canceled)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return cause
	}
	if err := h.finish(ctx, videoID, ownerID, title, types.ProcessingFailed, metadata, types.VideoCodecUnknown, types.AudioCodecUnknown, thumbnail); err != nil {
		return errors.Join(cause, err)
	}
	logger.Log.Error("video processing failed after retries", "video_id", videoID, "error", cause)
	return nil
}

func (h *Handler) finish(ctx context.Context, videoID, ownerID, title string, status types.VideoStatus, metadata sourceMetadata, finalVideo types.VideoCodec, finalAudio types.AudioCodec, thumbnail string) error {
	tx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin video processing result transaction: %w", err)
	}
	defer tx.Rollback()
	var finalVideoValue, finalAudioValue any
	var finalContainer any
	if status == types.ProcessingCompleted {
		finalVideoValue, finalAudioValue, finalContainer = string(finalVideo), string(finalAudio), string(types.VideoContainerHLS)
	} else {
		finalVideoValue, finalAudioValue, finalContainer = nil, nil, nil
	}
	result, err := tx.ExecContext(ctx, `UPDATE videos SET status=$1,upload_end_time=CASE WHEN $2 THEN NOW() ELSE upload_end_time END,duration_seconds=COALESCE($3::numeric,duration_seconds),original_video_codec=COALESCE($4,original_video_codec),original_audio_codec=COALESCE($5,original_audio_codec),original_container=COALESCE($6,original_container),final_video_codec=$7,final_audio_codec=$8,final_container=$9 WHERE video_id=$10 AND user_id=$11 AND delete_flag=0 AND status=$12`, status, status == types.ProcessingCompleted, nullableDuration(metadata.duration), nullableVideoCodec(metadata.video), nullableAudioCodec(metadata.audio), nullableContainer(metadata.container), finalVideoValue, finalAudioValue, finalContainer, videoID, ownerID, types.UploadedOnServer)
	if err != nil {
		return fmt.Errorf("update video processing status: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read affected video rows: %w", err)
	}
	if affected == 0 {
		return nil
	}
	response := types.VideoResponseType{
		ID: videoID, Title: title, Thumbnail: thumbnail, Status: status,
		OriginalVideoCodec: metadata.video,
		OriginalAudioCodec: metadata.audio, OriginalContainer: metadata.container,
		VideoSource: metadata.source,
	}
	if metadata.duration > 0 {
		response.DurationSeconds = floatPointer(metadata.duration)
	}
	if status == types.ProcessingCompleted {
		response.FinalVideoCodec = finalVideo
		response.FinalAudioCodec = finalAudio
		response.FinalContainer = types.VideoContainerHLS
	}
	if _, err := statusbus.InsertVideoStatusOutboxEvent(ctx, tx, types.UserID(ownerID), response); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit video processing result: %w", err)
	}
	return nil
}

func (h *Handler) saveOriginalMetadata(ctx context.Context, videoID string, metadata sourceMetadata) error {
	_, err := h.DB.ExecContext(ctx, `UPDATE videos SET duration_seconds=$1,original_video_codec=$2,original_audio_codec=$3,original_container=$4 WHERE video_id=$5 AND delete_flag=0 AND status=$6`, nullableDuration(metadata.duration), nullableVideoCodec(metadata.video), nullableAudioCodec(metadata.audio), nullableContainer(metadata.container), videoID, types.UploadedOnServer)
	return err
}

func normalizeMetadata(probe *types.FFProbeOutput, extension string) sourceMetadata {
	metadata := sourceMetadata{video: types.VideoCodecNone, audio: types.AudioCodecNone, container: normalizeContainer(probe.Format.FormatName, extension)}
	if duration, err := strconv.ParseFloat(probe.Format.Duration, 64); err == nil && !math.IsNaN(duration) && !math.IsInf(duration, 0) && duration > 0 {
		metadata.duration = duration
	}
	for _, stream := range probe.Streams {
		switch stream.CodecType {
		case "video":
			metadata.hasVideo = true
			if metadata.video == types.VideoCodecNone {
				metadata.video = normalizeVideoCodec(stream.CodecName)
			}
		case "audio":
			if metadata.audio == types.AudioCodecNone {
				metadata.audio = normalizeAudioCodec(stream.CodecName)
			}
		}
	}
	return metadata
}

func normalizeVideoCodec(codec string) types.VideoCodec {
	switch strings.ToLower(codec) {
	case "h264", "avc":
		return types.VideoCodecH264
	case "hevc", "h265":
		return types.VideoCodecHEVC
	case "vp9":
		return types.VideoCodecVP9
	case "av1":
		return types.VideoCodecAV1
	case "mpeg4":
		return types.VideoCodecMPEG4
	case "mpeg2video":
		return types.VideoCodecMPEG2
	case "":
		return types.VideoCodecUnknown
	default:
		return types.VideoCodecUnknown
	}
}

func normalizeAudioCodec(codec string) types.AudioCodec {
	switch strings.ToLower(codec) {
	case "aac":
		return types.AudioCodecAAC
	case "mp3":
		return types.AudioCodecMP3
	case "opus":
		return types.AudioCodecOpus
	case "vorbis":
		return types.AudioCodecVorbis
	case "ac3":
		return types.AudioCodecAC3
	case "eac3":
		return types.AudioCodecEAC3
	case "pcm_s16le", "pcm_s24le", "pcm_s32le", "pcm_f32le", "pcm_f64le":
		return types.AudioCodecPCM
	case "":
		return types.AudioCodecUnknown
	default:
		return types.AudioCodecUnknown
	}
}

func normalizeContainer(formatName string, extension string) types.VideoContainer {
	if strings.Contains(strings.ToLower(formatName), "mov") {
		if strings.EqualFold(extension, ".mov") {
			return types.VideoContainerMOV
		}
		if strings.EqualFold(extension, ".mp4") {
			return types.VideoContainerMP4
		}
	}
	for _, name := range strings.Split(strings.ToLower(formatName), ",") {
		switch strings.TrimSpace(name) {
		case "mp4", "m4a", "3gp", "3g2", "mj2":
			return types.VideoContainerMP4
		case "matroska":
			return types.VideoContainerMatroska
		case "mov":
			return types.VideoContainerMOV
		case "webm":
			return types.VideoContainerWebM
		case "mpegts":
			return types.VideoContainerMPEGTS
		}
	}
	if formatName == "" {
		return types.VideoContainerUnknown
	}
	return types.VideoContainerOther
}

func nullableVideoCodec(value types.VideoCodec) any {
	if value == "" {
		return nil
	}
	return string(value)
}

func nullableAudioCodec(value types.AudioCodec) any {
	if value == "" {
		return nil
	}
	return string(value)
}

func nullableContainer(value types.VideoContainer) any {
	if value == "" {
		return nil
	}
	return string(value)
}

func nullableDuration(value float64) any {
	if value <= 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return value
}

func floatPointer(value float64) *float64 { return &value }
