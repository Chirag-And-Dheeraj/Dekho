class VideoItem extends HTMLElement {
  constructor() {
    super();
    this.shadow = this.attachShadow({ mode: "open" });
    const style = document.createElement("style");

    style.textContent = `
      *,*::before,*::after { box-sizing:border-box; }
      :host { display:block; min-width:0; font-family:Manrope, sans-serif; }
      :host(.list-mode-item) .video-item { display:flex; align-items:center; gap:18px; padding:12px; border:1px solid #e7e9e5; border-radius:14px; background:var(--color-surface, #f5f6f4); }
      :host(.list-mode-item) .thumbnail-container { width:178px; height:100px; flex:0 0 auto; border-radius:9px; }
      :host(.list-mode-item) .content { flex:1; min-width:0; }
      :host(.list-mode-item) .actions { margin-left:auto; }
      :host(.grid-mode-item) .video-item { display:flex; flex-direction:column; height:100%; overflow:hidden; border:1px solid #e7e9e5; border-radius:14px; background:var(--color-surface, #f5f6f4); }
      :host(.grid-mode-item) .thumbnail-container { width:100%; height:auto; aspect-ratio:16/9; border-radius:13px 13px 0 0; }
      :host(.grid-mode-item) .content { padding:14px 15px 6px; display:flex; flex-direction:column; flex:1; min-width:0; }
      :host(.grid-mode-item) .actions { padding:8px 15px 14px; justify-content:flex-start; }
      :host(.grid-mode-item) .action-button { padding:7px 10px; font-size:12px; }
      .video-item { color:#202420; cursor:pointer; position:relative; transition:transform .18s ease,border-color .18s ease,box-shadow .18s ease; }
      .video-item:hover { transform:translateY(-2px); border-color:#d6dad4 !important; box-shadow:0 8px 22px rgba(28,36,28,.07); }
      .thumbnail-container { position:relative; overflow:hidden; background:#ecefeb; }
      .thumbnail-container img { display:block; width:100%; height:100%; object-fit:cover; }
      .content .name { margin:0 0 5px; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; font-size:14px; font-weight:700; color:#202420; }
      .content .description { margin:0; color:#777f78; font-size:12px; line-height:1.55; display:-webkit-box; -webkit-line-clamp:2; -webkit-box-orient:vertical; overflow:hidden; }
      .actions { display:flex; gap:7px; flex-shrink:0; }
      .action-button { padding:8px 11px; border:1px solid #e5e8e3; border-radius:8px; background:var(--color-surface, #f5f6f4); color:#454b45; font-size:12px; font-weight:650; cursor:pointer; }
      .action-button:hover { background:#f5f6f4; }
      .action-button.delete-modal,.action-button.delete { background:var(--color-surface, #f5f6f4); color:#bf4c42; border-color:#f0d9d5; }
      .action-button.delete-modal:hover,.action-button.delete:hover { background:#fff3f1; }
      .action-button.update { background:#566473; color:#fff; border-color:#566473; }
      .action-button.update:hover { background:#46535f; }
      .thumbnail-container::before { content:""; position:absolute; inset:0; background:rgba(22,27,22,.12); opacity:0; transition:opacity .18s ease; pointer-events:none; }
      .video-item:hover .thumbnail-container::before { opacity:1; }
      .play-button { position:absolute; top:50%; left:50%; transform:translate(-50%,-50%) scale(.92); opacity:0; transition:opacity .18s ease,transform .18s ease; border:0; background:var(--color-surface, #f5f6f4); border-radius:50%; width:44px; height:44px; box-shadow:0 3px 12px rgba(0,0,0,.16); cursor:pointer; pointer-events:none; }
      .play-button::before { content:"▶"; color:#566473; font-size:16px; margin-left:3px; }
      .video-item:hover .play-button { opacity:1; transform:translate(-50%,-50%) scale(1); }
      #title,#description { display:block; width:100%; padding:11px 12px; border:1px solid #dfe3dd; border-radius:9px; outline:none; background:var(--color-surface, #f5f6f4); color:#202420; font:inherit; }
      #description { min-height:92px; resize:vertical; }
      .edit-form { display:grid; gap:18px; }
      .edit-field { display:grid; gap:6px; }
      .edit-field label { color:inherit; font-size:13px; font-weight:700; }
      .edit-form .modal-actions { margin-top:2px; }
      .special-red { color:#bd493f; font-size:12px; }
      .modal { position:fixed; inset:0; z-index:1000; display:flex; justify-content:center; align-items:center; padding:20px; background:rgba(25,29,25,.38); opacity:0; transition:opacity .2s ease; pointer-events:none; backdrop-filter:blur(3px); }
      .modal[style*="display: flex"] { opacity:1; pointer-events:auto; }
      .modal-content { width:min(440px,100%); padding:26px; border:1px solid #e7e9e5; border-radius:16px; background:var(--color-surface, #f5f6f4); color:#202420; box-shadow:0 20px 60px rgba(20,25,20,.18); transform:translateY(5px); transition:transform .2s ease; }
      .modal[style*="display: flex"] .modal-content { transform:translateY(0); }
      .modal-content p { color:#737a74; margin:0 0 10px; }
      .modal-content .name { color:#202420; margin:0; padding:12px; border-radius:9px; background:#f5f6f4; word-break:break-word; }
      .modal-actions { display:flex; justify-content:flex-end; gap:8px; margin-top:20px; }
      .action-button.cancel { background:#f3f4f2; border-color:#f3f4f2; }
      .status-message { margin-top:8px; padding:6px 9px; border-radius:7px; font-size:11px; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; color:#737a74; background:#f2f3f1; }
      .status-failed { color:#b64034; background:#fff1ee; }
      .status-processing { display:flex; align-items:center; color:#9b6c18; background:#fff7e8; }
      .loader { width:13px; height:13px; margin-left:7px; border:2px solid #ead9b8; border-top-color:#ba8529; border-radius:50%; animation:spin .9s linear infinite; }
      @keyframes spin { to { transform:rotate(360deg); } }
      :host-context([data-theme="dark"]) .video-item { border-color:#303832 !important; background:#1b1f1c; color:#eff2ee; }
      :host-context([data-theme="dark"]) .video-item:hover { border-color:#465048 !important; }
      :host-context([data-theme="dark"]) .thumbnail-container { background:#252a26; }
      :host-context([data-theme="dark"]) .content .name { color:#eff2ee; }
      :host-context([data-theme="dark"]) .content .description { color:#aab2aa; }
      :host-context([data-theme="dark"]) .action-button { border-color:#39413a; background:#242a25; color:#dce2dc; }
      :host-context([data-theme="dark"]) .action-button:hover { background:#303832; }
      :host-context([data-theme="dark"]) .action-button.delete-modal, :host-context([data-theme="dark"]) .action-button.delete { border-color:#603c37; background:#342320; color:#ff9185; }
      :host-context([data-theme="dark"]) .modal-content { border-color:#39413a; background:#1b1f1c; color:#eff2ee; }
      :host-context([data-theme="dark"]) .modal-content .name { background:#252a26; color:#eff2ee; }
      :host-context([data-theme="dark"]) .status-message { background:#252a26; color:#b0b8b0; }
      :host-context([data-theme="dark"]) .status-failed { background:#382520; color:#ff9185; }
      :host-context([data-theme="dark"]) .status-processing { background:#342e20; color:#e6bd6f; }
      @media(max-width:580px) { :host(.list-mode-item) .video-item { flex-wrap:wrap; } :host(.list-mode-item) .thumbnail-container { width:112px; height:68px; } :host(.list-mode-item) .actions { width:100%; margin:0; } }
      @media(prefers-reduced-motion:reduce) { *,*::before,*::after { animation-duration:.01ms !important; transition-duration:.01ms !important; } }
    `;

    const template = document.createElement("template");

    template.innerHTML = `
      <div class="video-item">
          <div class="thumbnail-container">
              <img class="thumbnail" alt="thumbnail" loading="lazy"/>
              <button class="play-button" aria-label="Play video"></button>
          </div>
          <div class="content">
              <h3 class="name"></h3>
              <p class="description"></p>
              <div class="status-message" style="display: none;"></div>
          </div>
          <div class="actions">
              <button class="action-button update-modal" title="Update Video">Edit</button>
              <button class="action-button delete-modal" title="Delete Video">Delete</button>
          </div>

      </div>
    `;

    const modalTemplate = document.createElement("template");

    modalTemplate.innerHTML = `
      <div class="modal" id="deleteConfirmModal" style="display: none;">
          <div class="modal-content">
              <p>Are you sure you want to delete:</p>
              <h3 class="name"></h3>
              <div class="modal-actions">
                  <button class="action-button cancel">Cancel</button>
                  <button class="action-button delete">Delete</button>
              </div>
          </div>
      </div>
    `;

    const updateModalTemplate = document.createElement("template");
    updateModalTemplate.innerHTML = `
      <div class="modal" id="updateModal" style="display: none;">
          <div class="modal-content">
              <form id="file-form" class="edit-form">
                <div class="edit-field">
                  <label for="title">Title</label>
                  <input id="title" type="text" name="title" required />
                  <span id="titleError" class="special-red" style="display: none"></span>
                </div>
                <div class="edit-field">
                  <label for="description">Description</label>
                  <textarea id="description" name="description" required></textarea>
                  <span id="descriptionError" class="special-red" style="display: none"></span>
                </div>
                <div class="edit-field">
                  <label for="thumbnail">Custom thumbnail <span class="optional-label">(optional)</span></label>
                  <input id="thumbnail" type="file" accept="image/png,image/jpeg,image/webp" />
                  <span class="thumbnail-help">Choose a PNG, JPEG, or WebP image up to 5 MB.</span>
                  <span id="thumbnailError" class="special-red" style="display: none"></span>
                </div>
                  <div class="modal-actions">
                    <button type="button" class="action-button cancel">Cancel</button>
                    <button type="submit" class="action-button update">Save</button>
                  </div>
              </form>
          </div>
      </div>
  `;

    this.shadow.appendChild(style);
    this.shadow.appendChild(template.content.cloneNode(true));
    this.shadow.appendChild(updateModalTemplate.content.cloneNode(true));
    this.shadow.appendChild(modalTemplate.content.cloneNode(true));

    this.videoItemElement = this.shadow.querySelector(".video-item");
    this.modalElement = this.shadow.querySelector("#deleteConfirmModal");
    this.updateModalElement = this.shadow.querySelector("#updateModal");
    this.statusMessageElement = this.shadow.querySelector(".status-message"); // Get the status message element
    this.playButton = this.shadow.querySelector(".play-button"); // Get the play button

    this.initialize();
    this.initializeModal();
    this.initializeUpdateModal();
  }

  initialize() {
    this.videoItemElement.addEventListener("click", (e) => {
      if (e.target.closest(".actions")) {
        return;
      }
      e.preventDefault();
      this.handlePlay();
    });

    const deleteModalButton = this.shadow.querySelector(".delete-modal");
    if (deleteModalButton) {
      deleteModalButton.addEventListener("click", (e) => {
        e.stopPropagation();
        const fileName = this.getAttribute("name") || "this video";
        const fileNameElement = this.modalElement.querySelector(".name");
        fileNameElement.textContent = fileName;
        this.modalElement.style.display = "flex";
      });
    }

    const updateModalButton = this.shadow.querySelector(".update-modal");
    if (updateModalButton) {
      updateModalButton.addEventListener("click", (e) => {
        e.stopPropagation();
        const title = this.getAttribute("name");
        const fileNameElement = this.updateModalElement.querySelector("#title");
        fileNameElement.value = title;
        const description = this.getAttribute("description");
        const descriptionElement = this.updateModalElement.querySelector("#description");
        descriptionElement.value = description;
        this.updateModalElement.querySelector("#thumbnail").value = "";
        this.updateModalElement.querySelector("#thumbnailError").style.display = "none";
        this.updateModalElement.style.display = "flex";
      });
    }
  }

  initializeUpdateModal() {
    const cancelButton = this.updateModalElement.querySelector("#updateModal .cancel");
    const fileForm = this.updateModalElement.querySelector("#file-form");

    cancelButton.addEventListener("click", () => {
      this.updateModalElement.style.display = "none";
    });

    fileForm.addEventListener("submit", (e) => {
      e.preventDefault();
      this.handleUpdate();
    });

    this.updateModalElement.addEventListener("click", (e) => {
      if (e.target === this.updateModalElement) {
        this.updateModalElement.style.display = "none";
      }
    });
  }

  initializeModal() {
    const cancelButton = this.modalElement.querySelector(".cancel");
    const deleteConfirmButton = this.modalElement.querySelector(".delete");

    cancelButton.addEventListener("click", (e) => {
      e.stopPropagation();
      this.modalElement.style.display = "none";
    });

    deleteConfirmButton.addEventListener("click", (e) => {
      e.stopPropagation();
      this.modalElement.style.display = "none";
      this.handleDelete();
    });

    this.modalElement.addEventListener("click", (e) => {
      if (e.target === this.modalElement) {
        this.modalElement.style.display = "none";
      }
    });
  }

  handlePlay() {
    // Only allow playing if the video is not in a processing state
    const status = parseInt(this.getAttribute("status")); // Parse status as integer
    if (status === 1 || status === -1) {
      // 1 for UploadedOnServer/Processing, -1 for ProcessingFailed
      return; // Prevent playback if still processing or failed
    }

    const videoId = this.getAttribute("video-id");
    if (videoId) {
      try {
        const watchUrl = new URL(`${window.ENV.API_URL}/watch`);
        watchUrl.searchParams.set("v", videoId);
        window.location.href = watchUrl.toString();
      } catch (e) {
        console.error("Error creating watch URL:", e);
        window.location.href = `/watch?v=${videoId}`;
      }
    } else {
      console.error("Video ID attribute is missing, cannot play.");
    }
  }

  handleDelete() {
    const videoId = this.getAttribute("video-id");
    if (!videoId) {
      console.error("Video ID missing, cannot delete.");
      alert("Cannot delete video: ID is missing.");
      return;
    }

    const deleteButton = this.shadowRoot.querySelector(".delete-modal");
    const originalText = deleteButton.textContent;
    const originalTitle = deleteButton.title;
    deleteButton.textContent = "Deleting...";
    deleteButton.title = "Deleting...";
    deleteButton.disabled = true;

    fetch(`${window.ENV.API_URL}/video/${videoId}`, {
      method: "DELETE",
      headers: {
        Accept: "application/json",
      },
    })
      .then(async (response) => {
        if (response.ok) {
          this.remove();
          this.dispatchEvent(
            new CustomEvent("item-deleted", {
              bubbles: true,
              composed: true,
              detail: { id: videoId },
            })
          );
        } else {
          let errorMsg = `HTTP ${response.status} ${response.statusText}`;
          try {
            const errData = await response.json();
            errorMsg = errData.detail || errData.message || errorMsg;
          } catch (e) {}
          console.error("Error deleting video:", errorMsg);
          alert(`Failed to delete video: ${errorMsg}`);
          deleteButton.textContent = "Error";
          deleteButton.title = "Deletion failed";
          setTimeout(() => {
            deleteButton.textContent = originalText;
            deleteButton.title = originalTitle;
            deleteButton.disabled = false;
          }, 2500);
        }
      })
      .catch((error) => {
        console.error("Network error during delete:", error);
        alert(`Failed to delete video: Network error. ${error.message}`);
        deleteButton.textContent = "Error";
        deleteButton.title = "Deletion failed";
        setTimeout(() => {
          deleteButton.textContent = originalText;
          deleteButton.title = originalTitle;
          deleteButton.disabled = false;
        }, 2500);
      });
  }

  handleUpdate() {
    const videoId = this.getAttribute("video-id");
    const updateButton = this.shadowRoot.querySelector(".update");
    const titleElement = this.shadowRoot.getElementById("title");
    const descriptionElement = this.shadowRoot.getElementById("description");
    const titleError = this.shadowRoot.getElementById("titleError");
    const descriptionError = this.shadowRoot.getElementById("descriptionError");
    const thumbnailElement = this.shadowRoot.getElementById("thumbnail");
    const thumbnailError = this.shadowRoot.getElementById("thumbnailError");

    const title = titleElement.value;
    const description = descriptionElement.value;
    const regex = /^[a-zA-Z0-9\s\-_',.!&():]+$/;

    if (!regex.test(title)) {
      titleError.textContent = "Invalid Title";
      titleError.style.display = "block";
      return;
    }

    if (!regex.test(description)) {
      descriptionError.textContent = "Invalid Description";
      descriptionError.style.display = "block";
      return;
    }

    const thumbnail = thumbnailElement.files[0];
    if (thumbnail && (!( ["image/png", "image/jpeg", "image/webp"].includes(thumbnail.type)) || thumbnail.size > 5 * 1024 * 1024)) {
      thumbnailError.textContent = "Choose a PNG, JPEG, or WebP image up to 5 MB.";
      thumbnailError.style.display = "block";
      return;
    }

    updateButton.textContent = "Saving...";

    const changes = new FormData();
    changes.append("title", title);
    changes.append("description", description);
    if (thumbnail) changes.append("thumbnail", thumbnail);

    fetch(`${window.ENV.API_URL}/video/${videoId}`, {
      method: "PATCH",
      headers: {
        Accept: "application/json",
      },
      body: changes,
    })
      .then((response) => {
        if (response.ok) {
          this.remove();
          window.location.reload(true);
        } else {
          updateButton.textContent = "Error";
        }
      })
      .catch((error) => {
        updateButton.textContent = "Error";
        console.error("Error updating video details:", error);
      });
  }

  static get observedAttributes() {
    return ["name", "description", "thumbnail", "video-id", "status"];
  }

  attributeChangedCallback(name, oldValue, newValue) {
    if (name === "thumbnail") {
      const element = this.shadow.querySelector(".thumbnail");
      if (element) {
        const fallback = `${window.ENV.API_URL}/static/logo/android-chrome-192x192.png`;
        const thumbnailURL = newValue ? (newValue.startsWith("/") ? `${window.ENV.API_URL}${newValue}` : newValue) : fallback;
        element.onerror = () => {
          element.onerror = null;
          element.src = fallback;
        };
        element.src = thumbnailURL;
      }
    } else if (name === "name") {
      const element = this.shadow.querySelector(".content .name");
      if (element) {
        element.textContent = newValue || "Untitled Video";
      }
    } else if (name === "description") {
      const element = this.shadow.querySelector(".content .description");
      if (element) {
        element.textContent = newValue || "";
      }
    } else if (name === "status") {
      this.updateStatusDisplay(newValue);
    }
  }

  updateStatusDisplay(status) {
    this.statusMessageElement.style.display = "none";
    this.statusMessageElement.innerHTML = "";
    this.statusMessageElement.classList.remove("status-failed", "status-processing");
    this.playButton.style.display = "block";

    switch (parseInt(status)) {
      case -1:
        this.statusMessageElement.textContent = "Processing Failed";
        this.statusMessageElement.classList.add("status-failed");
        this.statusMessageElement.style.display = "block";
        this.playButton.style.display = "none";
        break;
      case 1:
        this.statusMessageElement.innerHTML = 'Processing <div class="loader"></div>';
        this.statusMessageElement.classList.add("status-processing");
        this.statusMessageElement.style.display = "flex";
        this.playButton.style.display = "none";
        break;
      case 0:
        this.statusMessageElement.textContent = "Upload Pending";
        this.statusMessageElement.style.display = "block";
        this.playButton.style.display = "none";
        break;
      case 2:
        break;
      default:
        break;
    }
  }
}

customElements.define("video-item", VideoItem);
