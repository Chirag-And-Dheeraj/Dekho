# Recording feature plan

## Goal

Add browser-based screen and camera recording to Dekho. Users can record their screen, camera, or both; see a floating control panel; record offline; and find finished recordings in their video library.

## Existing architecture

Dekho currently serves a static HTML/JavaScript frontend, stores video metadata and processing status in PostgreSQL, uploads files directly to Appwrite through its S3-compatible API, processes videos in an Asynq worker with FFmpeg, and serves HLS playback.

The current upload flow uses S3 multipart uploads with 10 MiB parts. Multipart assembles parts into one object; it does not bypass Appwrite’s maximum file size for that completed object.

## Product experience

1. Replace the sidebar’s **Your account** footer with a **Record** button.
2. The button opens three choices: **Record screen**, **Camera**, and **Screen with camera**.
3. Request the appropriate browser permissions and show a preview before recording.
4. Let the user choose which audio sources to include: microphone, system audio, or both when available. Make this configurable before recording; system audio availability depends on the browser and selected display source.
5. In screen plus camera mode, use the screen as the main view and display the camera in a small draggable, dismissible squircle.
6. Show a floating control panel with camera, microphone, screen share, pause/resume, and stop controls. Turning screen share off does not pause recording: make the camera the primary video source. If camera is also off, continue as audio-only while an audio source is enabled.
7. On stop, create a video with a default date/time title. Allow the user to edit it in the library.
8. For screen plus camera, produce three artifacts: screen, camera, and composited screen-with-camera. Recommend showing each as a separate library item linked to the same recording session.

If screen share and camera are both off while at least one selected audio source is on, continue recording audio-only. If screen share, camera, and all selected audio sources are off, show an alert: **“No media sources found. Do you want to stop recording?”** Let the user choose whether to stop; if they keep recording, continue the recording session without media until a source is turned back on. Apply the user's selected microphone/system audio mix to the composite artifact; keep the individual camera and screen artifacts' audio behavior consistent with the selected sources and what the browser provides.

## Capture and upload design

Use browser screen and camera capture APIs with `MediaRecorder`. Compose the screen and camera into a canvas stream for the overlayed artifact. Capture screen and camera artifacts separately as well.

Use bounded-size storage objects for each artifact, with a target safely below the configured Appwrite bucket maximum. Store the ordered piece manifest, including artifact role, sequence number, size, and upload state. Treat pieces as parts of one recording stream: `MediaRecorder` timeslice blobs are not guaranteed to be independently playable video files.

After the recording ends and its pieces are uploaded, have the worker assemble each artifact in order, validate the assembled media, and send it through the existing FFmpeg/HLS processing pipeline. This keeps playback on the current HLS path while avoiding a single object that exceeds the bucket limit.

### Appwrite limit

The Appwrite bucket has a configurable maximum file size, and the S3 API enforces bucket constraints. Current Appwrite pricing lists different file limits by plan, including 50 MB and 5 GB tiers. Read the actual configured bucket limit before choosing a piece size; do not assume multipart permits larger final objects.

References: [Appwrite bucket settings](https://appwrite.io/docs/products/storage/buckets), [Appwrite S3 API](https://appwrite.io/docs/products/storage/s3), [Appwrite pricing](https://appwrite.io/pricing).

## Offline and recovery behavior

- Persist locally recorded pieces and their manifest in browser storage such as IndexedDB while offline.
- Upload pending pieces when connectivity returns and resume from the first piece not confirmed by the server.
- Keep the video in an uploading state until all pieces are present and assembly/processing can begin.
- Show local storage usage and warn when space is low. Browser storage can be capped or cleared, so offline recording duration is limited by device capacity.
- If a tab closes or the browser crashes, offer to resume uploading locally saved pieces on the next visit. Treat active capture as interrupted if the page or capture session ends.

## Data model and library integration

Add a recording session and artifact-piece manifest so related recordings can be tracked together. Give each finished artifact its own video record, using existing title, description, thumbnail, status, and playback behavior. Add capture mode and artifact role metadata; extend the video source values or add equivalent recording metadata.

Reuse the existing video status and processing pipeline where possible. Add an explicit resumable upload state if the current `UploadPending` state cannot safely represent a multi-piece recording session. Ensure failure and cleanup behavior handles partially uploaded pieces and a failure in only one artifact.

## Delivery phases

1. **Confirm constraints:** inspect the configured Appwrite bucket maximum, verify S3 upload behavior for the deployed Appwrite project, set a safe piece-size target, and establish supported browsers.
2. **Capture UX:** add the Record menu, permission/preview flow, draggable camera overlay, and floating controls.
3. **Online recording path:** implement recording sessions, piece uploads, server tracking, assembly, and existing worker processing.
4. **Library integration:** show the resulting artifacts, default titles, edit support, and session grouping.
5. **Offline queue:** persist local pieces, retry after reconnect, and support upload recovery after reload.
6. **Hardening:** handle permission denial, display-share ending, interrupted uploads, low storage, long recordings, and partial artifact failures.

## Main risks and dependencies

- Screen capture requires browser permission and a secure context; available system audio and capture options vary by browser and selected display.
- Simultaneously recording screen, camera, and composite streams increases CPU, memory, and local storage use.
- Browser storage is finite and may be cleared by the browser or user.
- Appwrite’s actual bucket maximum must be confirmed before setting piece size.
- Assembly must preserve piece order and produce a valid continuous media stream before FFmpeg processing.
