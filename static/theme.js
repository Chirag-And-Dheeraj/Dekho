(() => {
  const storageKey = "dekho-theme";
  let theme = "light";

  try {
    theme = localStorage.getItem(storageKey) || "light";
  } catch (_) {
    // Keep the page usable when browser storage is unavailable.
  }

  const applyTheme = (nextTheme) => {
    theme = nextTheme;
    document.documentElement.dataset.theme = theme;
    document.querySelectorAll("[data-theme-logo]").forEach((logo) => {
      logo.src = theme === "dark" ? "/static/logo/dekho_logo_dark.svg" : "/static/logo/dekho_logo.svg";
    });
    document.querySelectorAll("[data-theme-toggle]").forEach((button) => {
      const dark = theme === "dark";
      button.textContent = dark ? "☀ Light mode" : "☾ Dark mode";
      button.setAttribute("aria-label", dark ? "Switch to light mode" : "Switch to dark mode");
      button.setAttribute("aria-pressed", String(dark));
    });
  };

  applyTheme(theme);
  const initializeThemeControls = () => {
    applyTheme(theme);
  };

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", initializeThemeControls, { once: true });
  } else {
    initializeThemeControls();
  }

  // Delegation keeps the toggle working even if a client view inserts controls later.
  document.addEventListener("click", (event) => {
    if (!event.target.closest("[data-theme-toggle]")) return;
    const nextTheme = theme === "dark" ? "light" : "dark";
    applyTheme(nextTheme);
    try {
      localStorage.setItem(storageKey, nextTheme);
    } catch (_) {
      // The selected theme still applies for this page.
    }
  });
})();
