(() => {
  const $ = (id) => document.getElementById(id);
  const apiURL = window.ENV.API_URL.replace(/\/+$/, "");
  const setup = $("record-setup");
  const stage = $("record-stage");
  const startButton = $("start-recording");
  const setupMessage = $("record-setup-message");
  const status = $("record-status");
  const titleInput = $("record-title");
  const displayPreview = $("record-preview");
  const cameraBubble = $("camera-bubble");
  const localDBName = "dekho-recordings-v1";
  let selectedMode = "";
  let localSessionID = "";
  let serverSessionID = "";
  let artifacts = {};
  let recorders = [];
  let displayStream = null;
  let cameraStream = null;
  let microphoneStream = null;
  let audioContexts = [];
  let audioMixStreams = {};
  let canvasStream = null;
  let drawFrame = 0;
  let recordingStartedAt = 0;
  let elapsedBeforePause = 0;
  let timerID = 0;
  let isPaused = false;
  let busyStopping = false;
  let progressTotal = 0;
  let progressDone = 0;
  let pendingPieceWrites = [];

  function openDB() {
    return new Promise((resolve, reject) => {
      const request = indexedDB.open(localDBName, 1);
      request.onupgradeneeded = () => {
        const db = request.result;
        if (!db.objectStoreNames.contains("sessions")) db.createObjectStore("sessions", { keyPath: "id" });
        if (!db.objectStoreNames.contains("pieces")) db.createObjectStore("pieces", { keyPath: "id" });
      };
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => reject(request.error);
    });
  }

  async function putStore(storeName, value) {
    const db = await openDB();
    return new Promise((resolve, reject) => {
      const tx = db.transaction(storeName, "readwrite");
      tx.objectStore(storeName).put(value);
      tx.oncomplete = () => { db.close(); resolve(); };
      tx.onerror = () => { db.close(); reject(tx.error); };
    });
  }

  async function deleteStore(storeName, key) {
    const db = await openDB();
    return new Promise((resolve, reject) => {
      const tx = db.transaction(storeName, "readwrite");
      tx.objectStore(storeName).delete(key);
      tx.oncomplete = () => { db.close(); resolve(); };
      tx.onerror = () => { db.close(); reject(tx.error); };
    });
  }

  async function getAll(storeName) {
    const db = await openDB();
    return new Promise((resolve, reject) => {
      const tx = db.transaction(storeName, "readonly");
      const request = tx.objectStore(storeName).getAll();
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => reject(request.error);
      tx.oncomplete = () => db.close();
    });
  }

  function makeDefaultTitle() {
    return `Recording ${new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date())}`;
  }

  function setMode(mode) {
    selectedMode = mode;
    document.querySelectorAll(".record-mode-card").forEach((card) => {
      const active = card.dataset.mode === mode;
      card.classList.toggle("selected", active);
      card.setAttribute("aria-pressed", String(active));
    });
    startButton.disabled = false;
    startButton.textContent = `Start ${mode === "screen_camera" ? "screen + camera" : mode} recording`;
    $("audio-system").disabled = mode === "camera";
    if (mode === "camera") $("audio-system").checked = false;
  }

  document.querySelectorAll(".record-mode-card").forEach((card) => card.addEventListener("click", () => setMode(card.dataset.mode)));
  const requestedMode = new URLSearchParams(location.search).get("mode");
  if (["screen", "camera", "screen_camera"].includes(requestedMode)) setMode(requestedMode);
  titleInput.value = makeDefaultTitle();
  startButton.addEventListener("click", startRecording);
  $("recover-recordings").addEventListener("click", async () => {
    const sessions = await getAll("sessions");
    for (const session of sessions) {
      session.completeRequested = true;
      await putStore("sessions", session);
    }
    status.textContent = "Resuming saved uploads…";
    stage.hidden = false;
    setup.hidden = true;
    $("upload-progress-wrap").hidden = false;
    stage.querySelector(".record-controls").hidden = true;
    await syncLocalSessions();
  });

  async function startRecording() {
    if (!navigator.mediaDevices?.getUserMedia || (selectedMode !== "camera" && !navigator.mediaDevices?.getDisplayMedia) || !window.MediaRecorder) {
      setupMessage.textContent = "This browser does not support the required recording features.";
      return;
    }
    startButton.disabled = true;
    setupMessage.textContent = "Requesting capture permissions…";
    const includeMic = $("audio-microphone").checked;
    const includeSystem = $("audio-system").checked && selectedMode !== "camera";
    const audioSources = [includeMic && "microphone", includeSystem && "system"].filter(Boolean);
    try {
      if (selectedMode !== "camera") {
        displayStream = await navigator.mediaDevices.getDisplayMedia({ video: { frameRate: 30 }, audio: includeSystem });
      }
      if (selectedMode !== "screen") {
        cameraStream = await navigator.mediaDevices.getUserMedia({ video: { width: { ideal: 1280 }, height: { ideal: 720 } }, audio: false });
      }
      if (includeMic) microphoneStream = await navigator.mediaDevices.getUserMedia({ video: false, audio: true });
      if (selectedMode === "camera") displayStream = null;
      prepareAudioMix(audioSources);
      await beginRecording({ audioSources });
    } catch (error) {
      stopTracks(displayStream);
      stopTracks(cameraStream);
      stopTracks(microphoneStream);
      displayStream = cameraStream = null;
      microphoneStream = null;
      startButton.disabled = false;
      setupMessage.textContent = error?.name === "NotAllowedError" ? "Capture permission was denied. Choose a mode and try again." : (error?.message || "Unable to start capture.");
    }
  }

  async function beginRecording({ audioSources }) {
    localSessionID = crypto.randomUUID();
    const mimeType = bestMimeType();
    const roleStreams = createRoleStreams(audioSources);
    const roles = Object.keys(roleStreams);
    const session = {
      id: localSessionID, remoteSessionID: "", mode: selectedMode, title: titleInput.value.trim() || makeDefaultTitle(),
      audioSources, roles, mimeType, createdAt: Date.now(), completeRequested: false,
    };
    await putStore("sessions", session);
    artifacts = {};
    pendingPieceWrites = [];
    for (const role of roles) {
      artifacts[role] = { sequence: 0, stream: roleStreams[role] };
      const recorderOptions = { videoBitsPerSecond: role === "camera" ? 1400000 : 2200000, audioBitsPerSecond: 128000 };
      if (mimeType) recorderOptions.mimeType = mimeType;
      const recorder = new MediaRecorder(roleStreams[role], recorderOptions);
      recorder.addEventListener("dataavailable", (event) => {
        if (event.data?.size) pendingPieceWrites.push(persistPiece(role, event.data, recorder.mimeType || mimeType));
      });
      recorder.addEventListener("error", (event) => { status.textContent = event.error?.message || "Recording capture failed."; });
      recorders.push(recorder);
    }
    if (selectedMode === "screen_camera") startCompositePreview();
    else if (displayStream) displayPreview.srcObject = displayStream;
    else displayPreview.srcObject = cameraStream;
    cameraBubble.hidden = selectedMode !== "screen_camera";
    $("dismiss-camera").hidden = cameraBubble.hidden;
    if (selectedMode === "screen_camera") cameraBubble.srcObject = cameraStream;
    displayStream?.getVideoTracks().forEach((track) => track.addEventListener("ended", () => {
      setScreenEnabled(false);
      status.textContent = "Screen sharing ended. Camera recording continues.";
    }));
    setup.hidden = true;
    stage.hidden = false;
    $("toggle-screen").hidden = selectedMode === "camera";
    $("toggle-camera").hidden = selectedMode === "screen";
    $("toggle-mic").disabled = !(microphoneStream?.getAudioTracks().length);
    $("toggle-mic").textContent = microphoneStream?.getAudioTracks().some((track) => track.enabled) ? "Mic off" : "Mic off (not selected)";
    for (const recorder of recorders) recorder.start(10000);
    recordingStartedAt = Date.now();
    timerID = window.setInterval(updateTimer, 500);
    status.textContent = navigator.onLine ? "Recording. Uploading pieces as they’re captured." : "Recording offline. Pieces are saved on this device for upload later.";
    if (navigator.storage?.estimate) {
      const estimate = await navigator.storage.estimate();
      const remaining = estimate.quota && estimate.usage ? Math.max(0, estimate.quota - estimate.usage) : null;
      if (remaining !== null && remaining < 300 * 1024 * 1024) status.textContent = "Device storage is running low. Stop soon to protect this recording.";
    }
  }

  function bestMimeType() {
    return ["video/webm;codecs=vp9,opus", "video/webm;codecs=vp8,opus", "video/webm", "video/mp4"].find((type) => MediaRecorder.isTypeSupported(type)) || "";
  }

  function combineStreams(videoTracks, audioSources) {
    const stream = new MediaStream(videoTracks || []);
    const mix = audioMixStreams[audioSources.slice().sort().join("+")];
    if (audioSources.length && mix?.getAudioTracks()[0]) stream.addTrack(mix.getAudioTracks()[0].clone());
    return stream;
  }

  function prepareAudioMix(audioSources) {
    const requestedMixes = [audioSources];
    if (selectedMode === "screen_camera") {
      if (audioSources.includes("microphone")) requestedMixes.push(["microphone"]);
      if (audioSources.includes("system")) requestedMixes.push(["system"]);
    }
    for (const requested of requestedMixes) {
      const sources = [];
      if (requested.includes("microphone") && microphoneStream?.getAudioTracks().length) sources.push(microphoneStream);
      if (requested.includes("system") && displayStream?.getAudioTracks().length) sources.push(displayStream);
      if (!sources.length) continue;
      const context = new AudioContext();
      audioContexts.push(context);
      const destination = context.createMediaStreamDestination();
      for (const sourceStream of sources) context.createMediaStreamSource(sourceStream).connect(destination);
      audioMixStreams[requested.slice().sort().join("+")] = destination.stream;
    }
  }

  function createRoleStreams(audioSources) {
    const result = {};
    if (selectedMode === "screen") result.screen = combineStreams(displayStream?.getVideoTracks() || [], audioSources);
    if (selectedMode === "camera") result.camera = combineStreams(cameraStream?.getVideoTracks() || [], audioSources);
    if (selectedMode === "screen_camera") {
      result.screen = combineStreams(displayStream?.getVideoTracks() || [], audioSources.includes("system") ? ["system"] : []);
      result.camera = combineStreams(cameraStream?.getVideoTracks() || [], audioSources.includes("microphone") ? ["microphone"] : []);
      const canvas = document.createElement("canvas");
      canvas.width = 1280;
      canvas.height = 720;
      window.recordCompositeCanvas = canvas;
      canvasStream = canvas.captureStream(30);
      result.composite = combineStreams(canvasStream.getVideoTracks(), audioSources);
    }
    return result;
  }

  function startCompositePreview() {
    const canvas = window.recordCompositeCanvas;
    const context = canvas.getContext("2d");
    const draw = () => {
      const screenTrackOn = displayStream?.getVideoTracks().some((track) => track.enabled && track.readyState === "live");
      const cameraTrackOn = cameraStream?.getVideoTracks().some((track) => track.enabled && track.readyState === "live");
      const primary = screenTrackOn ? displayStream : (cameraTrackOn ? cameraStream : null);
      context.fillStyle = "#111827";
      context.fillRect(0, 0, canvas.width, canvas.height);
      const source = primary?.getVideoTracks().length ? (primary === displayStream ? displayPreview : cameraBubble) : null;
      if (source && source.readyState >= 2) {
        const scale = Math.min(canvas.width / source.videoWidth, canvas.height / source.videoHeight);
        const width = source.videoWidth * scale;
        const height = source.videoHeight * scale;
        context.drawImage(source, (canvas.width - width) / 2, (canvas.height - height) / 2, width, height);
      }
      if (primary === displayStream && cameraTrackOn && !cameraBubble.hidden) {
        const width = 280;
        const height = 158;
        const x = Math.max(16, Math.min(canvas.width - width - 16, bubblePosition.x * canvas.width));
        const y = Math.max(16, Math.min(canvas.height - height - 16, bubblePosition.y * canvas.height));
        context.save();
        context.beginPath();
        context.roundRect(x, y, width, height, 28);
        context.clip();
        context.drawImage(cameraBubble, x, y, width, height);
        context.restore();
      }
      drawFrame = requestAnimationFrame(draw);
    };
    draw();
  }

  let bubblePosition = { x: 0.7, y: 0.68 };
  let dragStart = null;
  cameraBubble.addEventListener("pointerdown", (event) => {
    dragStart = { x: event.clientX, y: event.clientY, origin: { ...bubblePosition } };
    cameraBubble.setPointerCapture(event.pointerId);
  });
  cameraBubble.addEventListener("pointermove", (event) => {
    if (!dragStart) return;
    const bounds = cameraBubble.parentElement.getBoundingClientRect();
    bubblePosition = { x: Math.max(0, Math.min(0.75, dragStart.origin.x + (event.clientX - dragStart.x) / bounds.width)), y: Math.max(0, Math.min(0.75, dragStart.origin.y + (event.clientY - dragStart.y) / bounds.height)) };
    cameraBubble.style.left = `${bubblePosition.x * 100}%`;
    cameraBubble.style.top = `${bubblePosition.y * 100}%`;
    $("dismiss-camera").style.left = `${Math.min(94, (bubblePosition.x + 0.195) * 100)}%`;
    $("dismiss-camera").style.top = `${bubblePosition.y * 100}%`;
  });
  cameraBubble.addEventListener("pointerup", () => { dragStart = null; });
  $("dismiss-camera").addEventListener("click", () => { cameraBubble.hidden = true; $("dismiss-camera").hidden = true; });

  async function persistPiece(role, blob, recorderMime) {
    const sequence = artifacts[role].sequence++;
    const id = `${localSessionID}:${role}:${sequence}`;
    const piece = { id, localSessionID, role, sequence, blob, mimeType: recorderMime.split(";")[0], size: blob.size, createdAt: Date.now() };
    try {
      await putStore("pieces", piece);
      if (navigator.onLine) await uploadPiece(piece);
    } catch (error) {
      status.textContent = `Could not save a recording piece locally. Check device storage and stop recording soon. ${error.message || ""}`;
    }
  }

  async function apiJSON(url, options) {
    const response = await fetch(url, { credentials: "same-origin", ...options });
    if (!response.ok) {
      let message = "Recording request failed";
      try { message = (await response.json()).error || message; } catch (_) {}
      const error = new Error(message);
      error.status = response.status;
      throw error;
    }
    return response;
  }

  async function getSession(localID) {
    const all = await getAll("sessions");
    return all.find((session) => session.id === localID);
  }

  async function ensureRemoteSession(session) {
    if (session.remoteSessionID) return session;
    const response = await apiJSON(`${apiURL}/recording/`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ mode: session.mode, title: session.title, audio_sources: session.audioSources }) });
    const data = await response.json();
    session.remoteSessionID = data.session_id;
    session.artifacts = data.artifacts;
    session.pieceLimit = data.piece_limit;
    await putStore("sessions", session);
    return session;
  }

  async function uploadPiece(piece) {
    if (!navigator.onLine) throw new Error("Offline");
    const session = await getSession(piece.localSessionID);
    const remote = await ensureRemoteSession(session);
    const artifact = remote.artifacts.find((item) => item.role === piece.role);
    if (!artifact) throw new Error("Recording artifact is missing");
    if (piece.size > remote.pieceLimit) throw new Error("A recording piece exceeded the storage limit. Stop the recording and try a lower capture quality.");
    let response;
    try {
      response = await apiJSON(`${apiURL}/recording/${encodeURIComponent(remote.remoteSessionID)}/piece`, {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ video_id: artifact.video_id, sequence: piece.sequence, size: piece.size, mime_type: piece.mimeType }),
      });
    } catch (error) {
      if (error.status !== 404) throw error;
      remote.remoteSessionID = "";
      remote.artifacts = [];
      await putStore("sessions", remote);
      const replacement = await ensureRemoteSession(remote);
      const replacementArtifact = replacement.artifacts.find((item) => item.role === piece.role);
      response = await apiJSON(`${apiURL}/recording/${encodeURIComponent(replacement.remoteSessionID)}/piece`, {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ video_id: replacementArtifact.video_id, sequence: piece.sequence, size: piece.size, mime_type: piece.mimeType }),
      });
    }
    const { upload_url: uploadURL } = await response.json();
    const upload = await fetch(uploadURL, { method: "PUT", headers: { "Content-Type": piece.mimeType }, body: piece.blob });
    if (!upload.ok) throw new Error("Could not upload a recording piece");
    await deleteStore("pieces", piece.id);
    progressDone += piece.size;
    if (progressTotal > 0) $("upload-progress").value = Math.round(progressDone / progressTotal * 100);
  }

  async function syncLocalSessions() {
    if (!navigator.onLine) return;
    const sessions = await getAll("sessions");
    const pieces = await getAll("pieces");
    for (const session of sessions) {
      const pending = pieces.filter((piece) => piece.localSessionID === session.id).sort((a, b) => a.role.localeCompare(b.role) || a.sequence - b.sequence);
      try {
        if (!pending.length && !session.completeRequested) continue;
        await ensureRemoteSession(session);
        for (const piece of pending) await uploadPiece(piece);
        const latest = await getSession(session.id);
        if (latest.completeRequested) {
          await apiJSON(`${apiURL}/recording/${encodeURIComponent(latest.remoteSessionID)}/complete`, { method: "POST" });
          await deleteStore("sessions", latest.id);
          status.textContent = "Recording uploaded. It will appear in your videos after processing.";
        }
      } catch (error) {
        status.textContent = `Recording saved on this device. Upload will retry when online. ${error.message || ""}`;
      }
    }
  }

  window.addEventListener("online", syncLocalSessions);
  window.addEventListener("beforeunload", (event) => {
    if (recorders.some((recorder) => recorder.state !== "inactive")) {
      event.preventDefault();
      event.returnValue = "Recording is active.";
    }
  });
  document.addEventListener("visibilitychange", () => { if (!document.hidden) syncLocalSessions(); });

  function setTrackEnabled(stream, enabled) {
    stream?.getTracks().forEach((track) => { track.enabled = enabled; });
  }
  function setScreenEnabled(enabled) {
    setTrackEnabled(displayStream, enabled);
    $("toggle-screen").textContent = enabled ? "Screen share off" : "Screen share on";
    const cameraEnabled = cameraStream?.getVideoTracks().some((track) => track.enabled && track.readyState === "live");
    if (selectedMode === "screen_camera") {
      displayPreview.srcObject = enabled ? displayStream : (cameraEnabled ? cameraStream : displayStream);
      cameraBubble.hidden = !enabled || !cameraEnabled;
      $("dismiss-camera").hidden = cameraBubble.hidden;
    }
    checkNoSources();
  }
  function setCameraEnabled(enabled) {
    setTrackEnabled(cameraStream, enabled);
    $("toggle-camera").textContent = enabled ? "Camera off" : "Camera on";
    cameraBubble.hidden = !enabled || selectedMode !== "screen_camera" || !displayStream?.getVideoTracks().some((track) => track.enabled);
    $("dismiss-camera").hidden = cameraBubble.hidden;
    if (selectedMode === "screen_camera" && !displayStream?.getVideoTracks().some((track) => track.enabled)) displayPreview.srcObject = enabled ? cameraStream : displayStream;
    checkNoSources();
  }
  function checkNoSources() {
    const videoOn = [displayStream, cameraStream].some((stream) => stream?.getVideoTracks().some((track) => track.enabled && track.readyState === "live"));
    const audioOn = [microphoneStream, displayStream].some((stream) => stream?.getAudioTracks().some((track) => track.enabled && track.readyState === "live"));
    if (!videoOn && !audioOn && !isPaused) {
      if (window.confirm("No media sources found. Do you want to stop recording?")) stopRecording();
    }
  }

  $("toggle-screen").addEventListener("click", () => {
    const enabled = !displayStream?.getVideoTracks().some((track) => track.enabled);
    setScreenEnabled(enabled);
  });
  $("toggle-camera").addEventListener("click", () => setCameraEnabled(!cameraStream?.getVideoTracks().some((track) => track.enabled)));
  $("toggle-mic").addEventListener("click", () => {
    const tracks = microphoneStream?.getAudioTracks() || [];
    const enabled = !tracks.some((track) => track.enabled);
    tracks.forEach((track) => { track.enabled = enabled; });
    $("toggle-mic").textContent = enabled ? "Mic off" : "Mic on";
    checkNoSources();
  });
  $("toggle-pause").addEventListener("click", () => {
    if (!recorders.length) return;
    isPaused = !isPaused;
    for (const recorder of recorders) {
      if (isPaused && recorder.state === "recording") recorder.pause();
      else if (!isPaused && recorder.state === "paused") recorder.resume();
    }
    if (isPaused) elapsedBeforePause += Date.now() - recordingStartedAt;
    else recordingStartedAt = Date.now();
    $("toggle-pause").textContent = isPaused ? "Resume" : "Pause";
    $("recording-indicator").classList.toggle("paused", isPaused);
    status.textContent = isPaused ? "Recording paused." : "Recording resumed.";
    if (!isPaused) checkNoSources();
  });
  $("stop-recording").addEventListener("click", stopRecording);

  function updateTimer() {
    const elapsed = elapsedBeforePause + (isPaused ? 0 : Date.now() - recordingStartedAt);
    const seconds = Math.floor(elapsed / 1000);
    $("recording-time").textContent = `${String(Math.floor(seconds / 60)).padStart(2, "0")}:${String(seconds % 60).padStart(2, "0")}`;
  }

  async function stopRecording() {
    if (busyStopping) return;
    busyStopping = true;
    $("stop-recording").disabled = true;
    if (timerID) clearInterval(timerID);
    if (drawFrame) cancelAnimationFrame(drawFrame);
    status.textContent = "Finishing recording…";
    const stopped = Promise.all(recorders.map((recorder) => new Promise((resolve) => {
      if (recorder.state === "inactive") return resolve();
      recorder.addEventListener("stop", resolve, { once: true });
      try { recorder.requestData(); } catch (_) {}
      recorder.stop();
    })));
    await stopped;
    await Promise.allSettled(pendingPieceWrites);
    stopTracks(displayStream);
    stopTracks(cameraStream);
    stopTracks(microphoneStream);
    stopTracks(canvasStream);
    audioContexts.forEach((context) => context.close());
    const session = await getSession(localSessionID);
    session.completeRequested = true;
    await putStore("sessions", session);
    stage.querySelector(".record-controls").hidden = true;
    $("upload-progress-wrap").hidden = false;
    const pieces = (await getAll("pieces")).filter((piece) => piece.localSessionID === localSessionID);
    progressTotal = pieces.reduce((sum, piece) => sum + piece.size, 0);
    progressDone = 0;
    if (pieces.length) {
      for (const piece of pieces.sort((a, b) => a.role.localeCompare(b.role) || a.sequence - b.sequence)) {
        try { await uploadPiece(piece); } catch (_) {}
      }
    }
    if (navigator.onLine) await syncLocalSessions();
    else status.textContent = "Recording saved on this device. It will upload when you’re back online.";
    $("upload-progress-label").textContent = navigator.onLine ? "Upload queued" : "Waiting for a connection";
    recorders = [];
    displayStream = cameraStream = microphoneStream = canvasStream = null;
    audioContexts = [];
    audioMixStreams = {};
    busyStopping = false;
  }

  function stopTracks(stream) { stream?.getTracks().forEach((track) => track.stop()); }

  getAll("sessions").then((sessions) => {
    if (sessions.length) {
      setupMessage.textContent = `${sessions.length} saved recording${sessions.length === 1 ? "" : "s"} found on this device.`;
      $("recover-recordings").hidden = false;
    }
  }).catch(() => {});
})();
