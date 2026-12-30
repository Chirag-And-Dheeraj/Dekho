class VideoList extends HTMLElement {
  constructor() {
    super();
    this.shadow = this.attachShadow({ mode: "open" });
    this.viewMode = localStorage.getItem("viewMode") || "grid";
    this.filter = "all";
    this.query = "";

    const style = document.createElement("style");
    style.textContent = `
      :host { display: block; }
      .toolbar { display:flex; justify-content:space-between; align-items:center; gap:16px; margin:0 0 24px; }
      .toolbar-start { display:flex; align-items:center; flex-wrap:wrap; gap:12px; }
      .filters, .view-controls { display:flex; align-items:center; gap:6px; }
      .search { width:min(230px, 34vw); height:38px; border:1px solid #e7e9e5; border-radius:9px; padding:0 12px; color:#252924; background:var(--color-surface, #f5f6f4); font:inherit; font-size:13px; }
      button { font:inherit; cursor:pointer; }
      .filter, .view-toggle-button { border:0; border-radius:8px; padding:9px 13px; background:transparent; color:#68706a; font-size:13px; font-weight:600; transition:background .16s ease,color .16s ease; }
      .filter:hover, .view-toggle-button:hover { background:#f0f1ee; color:#202420; }
      .filter.active, .view-toggle-button.active { color:#252924; background:#e9ebe7; }
      .view-controls { border:1px solid #e7e9e5; padding:3px; border-radius:10px; }
      .view-toggle-button { padding:7px 10px; }
      .video-items-container.grid-view { display:grid; grid-template-columns:repeat(3,minmax(0,1fr)); gap:22px 20px; }
      .video-items-container.list-view { display:grid; grid-template-columns:minmax(0,1fr); gap:12px; }
      .loading, .error, .empty { grid-column:1/-1; color:#737a74; padding:56px 20px; text-align:center; background:var(--color-surface, #f5f6f4); border:1px solid #e9ebe7; border-radius:14px; }
      .error { color:#b64034; }
      .empty strong { color:#252924; display:block; font-size:17px; margin-bottom:7px; }
      .empty p { margin:0 0 18px; font-size:14px; }
      .upload-link { border:0; border-radius:8px; background:#566473; color:white; padding:10px 15px; font-weight:700; text-decoration:none; display:inline-block; }
      :host-context([data-theme="dark"]) .search { border-color:#303832; color:#eff2ee; background:#1b1f1c; }
      :host-context([data-theme="dark"]) .filter, :host-context([data-theme="dark"]) .view-toggle-button { color:#aab2aa; }
      :host-context([data-theme="dark"]) .filter:hover, :host-context([data-theme="dark"]) .view-toggle-button:hover { background:#252a26; color:#eff2ee; }
      :host-context([data-theme="dark"]) .filter.active, :host-context([data-theme="dark"]) .view-toggle-button.active { color:#eff2ee; background:#303832; }
      :host-context([data-theme="dark"]) .view-controls { border-color:#303832; }
      :host-context([data-theme="dark"]) .loading, :host-context([data-theme="dark"]) .error, :host-context([data-theme="dark"]) .empty { border-color:#303832; background:#1b1f1c; color:#aab2aa; }
      :host-context([data-theme="dark"]) .empty strong { color:#eff2ee; }
      @media(max-width:920px) { .video-items-container.grid-view { grid-template-columns:repeat(2,minmax(0,1fr)); } }
      @media(max-width:620px) { .toolbar { align-items:flex-start; flex-direction:column; } .toolbar-start { width:100%; } .search { width:100%; } .video-items-container.grid-view { grid-template-columns:minmax(0,1fr); } .filters { flex-wrap:wrap; } }
    `;
    this.shadow.append(style);
    this.toolbar = document.createElement("div");
    this.toolbar.className = "toolbar";
    this.filters = document.createElement("div");
    this.filters.className = "filters";
    this.filters.setAttribute("aria-label", "Filter videos");
    this.toolbarStart = document.createElement("div");
    this.toolbarStart.className = "toolbar-start";
    this.toolbarStart.append(this.filters);
    this.search = document.createElement("input");
    this.search.className = "search";
    this.search.type = "search";
    this.search.placeholder = "Search videos";
    this.search.setAttribute("aria-label", "Search videos");
    this.search.addEventListener("input", () => { this.query = this.search.value.trim(); this.render(); });
    this.toolbarStart.append(this.search);
    this.toolbar.append(this.toolbarStart);
    this.controls = document.createElement("div");
    this.controls.className = "view-controls";
    this.controls.setAttribute("aria-label", "Video layout");
    this.toolbar.append(this.controls);
    this.itemsContainer = document.createElement("div");
    this.itemsContainer.className = `video-items-container ${this.viewMode}-view`;
    this.shadow.append(this.toolbar, this.itemsContainer);
  }

  connectedCallback() {
    this.renderControls();
    this.loadVideos();
  }

  renderControls() {
    this.filters.replaceChildren();
    [["all", "All videos"], ["ready", "Ready"], ["processing", "Processing"], ["failed", "Failed"]].forEach(([value, label]) => {
      const button = document.createElement("button");
      button.type = "button";
      button.className = `filter${this.filter === value ? " active" : ""}`;
      button.textContent = label;
      button.setAttribute("aria-pressed", String(this.filter === value));
      button.addEventListener("click", () => { this.filter = value; this.renderControls(); this.render(); });
      this.filters.append(button);
    });
    this.controls.replaceChildren();
    [["grid", "Grid"], ["list", "List"]].forEach(([mode, label]) => {
      const button = document.createElement("button");
      button.type = "button";
      button.className = `view-toggle-button${this.viewMode === mode ? " active" : ""}`;
      button.textContent = label;
      button.setAttribute("aria-pressed", String(this.viewMode === mode));
      button.addEventListener("click", () => this.setViewMode(mode));
      this.controls.append(button);
    });
  }

  setViewMode(mode) {
    if (this.viewMode === mode) return;
    this.viewMode = mode;
    localStorage.setItem("viewMode", mode);
    this.itemsContainer.className = `video-items-container ${mode}-view`;
    this.renderControls();
    this.render();
  }

  async loadVideos() {
    try {
      this.render(true);
      const response = await fetch(`${window.ENV.API_URL}/video`);
      if (!response.ok) throw new Error(`HTTP error! status: ${response.status}`);
      const videos = await response.json();
      this.videos = Array.isArray(videos) ? videos : [];
      this.error = null;
      this.render();
    } catch (error) {
      console.error("Error loading videos:", error);
      this.error = error.message;
      this.render();
    }
  }

  render(loading = false) {
    this.itemsContainer.replaceChildren();
    if (loading) {
      this.itemsContainer.innerHTML = '<div class="loading">Loading your videos…</div>';
      return;
    }
    if (this.error) {
      const error = document.createElement("div");
      error.className = "error";
      error.textContent = `Failed to load videos: ${this.error}`;
      this.itemsContainer.append(error);
      return;
    }
    if (!this.videos) return;
    const videos = this.videos.filter((video) => {
      const status = Number(video.status);
      const matchesFilter = this.filter === "all" || (this.filter === "ready" && status === 2) || (this.filter === "processing" && (status === 0 || status === 1)) || (this.filter === "failed" && status === -1);
      const text = `${video.title || ""} ${video.description || ""}`.toLowerCase();
      return matchesFilter && text.includes(this.query.toLowerCase());
    });
    if (!videos.length) {
      const empty = document.createElement("div");
      empty.className = "empty";
      if (this.videos.length === 0) {
        empty.innerHTML = '<strong>Your library is ready for its first video</strong><p>Upload a recording to keep it organized here.</p><a class="upload-link" href="/upload">Upload a video</a>';
      } else {
        empty.innerHTML = '<strong>No videos match this view</strong><p>Try a different filter or search.</p>';
      }
      this.itemsContainer.append(empty);
      return;
    }
    videos.forEach((video) => {
      const item = document.createElement("video-item");
      item.setAttribute("name", video.title || "Untitled Video");
      item.setAttribute("description", video.description || "");
      item.setAttribute("thumbnail", video.thumbnail || "");
      item.setAttribute("video-id", video.id);
      item.setAttribute("status", video.status);
      item.classList.add(this.viewMode === "grid" ? "grid-mode-item" : "list-mode-item");
      this.itemsContainer.append(item);
    });
  }
}

customElements.define("video-container", VideoList);
