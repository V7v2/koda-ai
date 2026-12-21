/**
 * Koda Unified Shared Runtime (koda-shared.js)
 * Visual Spec: Monochrome Precision, Bricolage Grotesque, Video Layer
 */

// 1. Video Configuration (Optional marketing background layer)
export const VIDEO_CONFIG = {
  desktop: "",
  mobile: ""
};

// 2. Theme Initializer & Handler (koda-theme-v3, default: dark)
export function initTheme() {
  const THEME_KEY = "koda-theme-v3";
  let theme = "dark";
  try {
    const saved = localStorage.getItem(THEME_KEY);
    if (saved === "light" || saved === "dark") {
      theme = saved;
    }
  } catch (e) {}

  document.documentElement.setAttribute("data-theme", theme);

  const toggleBtn = document.getElementById("theme-toggle");
  if (toggleBtn) {
    updateThemeIcon(toggleBtn, theme);
    toggleBtn.addEventListener("click", () => {
      const current = document.documentElement.getAttribute("data-theme") || "dark";
      const next = current === "dark" ? "light" : "dark";
      document.documentElement.setAttribute("data-theme", next);
      try {
        localStorage.setItem(THEME_KEY, next);
        localStorage.setItem("koda-theme", next);
        const rawSettings = localStorage.getItem("koda_settings_v1");
        if (rawSettings) {
          const s = JSON.parse(rawSettings);
          s.appearance = s.appearance || {};
          s.appearance.theme = next;
          localStorage.setItem("koda_settings_v1", JSON.stringify(s));
        }
      } catch (e) {}
      updateThemeIcon(toggleBtn, next);
    });
  }
}

function updateThemeIcon(btn, theme) {
  // SVG Sun for dark mode (click to go light), Moon for light mode (click to go dark)
  if (theme === "dark") {
    btn.innerHTML = `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/></svg>`;
    btn.setAttribute("title", "Switch to light theme");
  } else {
    btn.innerHTML = `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/></svg>`;
    btn.setAttribute("title", "Switch to dark theme");
  }
}

// 3. Background Video Layer Setup
export function initVideoBackground() {
  // Check prefers-reduced-motion
  if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
    return;
  }
  // Check saveData or narrow mobile / Nokia CloudMosa screens
  if ((navigator.connection && navigator.connection.saveData) || window.innerWidth <= 480) {
    return;
  }

  const videoLayer = document.querySelector(".video-layer");
  if (!videoLayer) return;

  const isMobile = window.innerWidth < 900;
  const src = isMobile ? VIDEO_CONFIG.mobile : VIDEO_CONFIG.desktop;

  const video = document.createElement("video");
  video.muted = true;
  video.loop = true;
  video.playsInline = true;
  video.autoplay = true;

  video.addEventListener("error", () => {
    // Missing or invalid video: silently remove layer; CSS radial highlight fallback takes effect
    videoLayer.remove();
  });

  video.src = src;
  videoLayer.appendChild(video);
  video.play().catch(() => {
    // Autoplay failed or blocked by policy
    videoLayer.remove();
  });
}

// 4. Mobile Navigation Toggle
export function initNav() {
  const toggle = document.getElementById("nav-toggle");
  const menu = document.getElementById("site-menu");
  if (toggle && menu) {
    toggle.addEventListener("click", () => {
      const open = menu.classList.toggle("is-open");
      toggle.setAttribute("aria-expanded", String(open));
    });
  }
}

// 5. Shared Footer Utilities
export function initFooter() {
  const yr = document.getElementById("current-year");
  if (yr) {
    yr.textContent = String(new Date().getFullYear());
  }
}

// 6. Interactive Hero Panel (Approval Demo)
export function initHeroApprovalDemo() {
  const approveBtn = document.getElementById("hero-approve-btn");
  const rejectBtn = document.getElementById("hero-reject-btn");
  const statusDot = document.getElementById("hero-status-dot");
  const statusLabel = document.getElementById("hero-status-label");

  if (approveBtn && statusDot && statusLabel) {
    approveBtn.addEventListener("click", () => {
      statusDot.className = "status-dot status-dot--approved";
      statusLabel.textContent = "Approved";
      approveBtn.disabled = true;
      approveBtn.style.opacity = "0.5";
      if (rejectBtn) {
        rejectBtn.disabled = true;
        rejectBtn.style.opacity = "0.5";
      }
    });
  }

  if (rejectBtn && statusDot && statusLabel) {
    rejectBtn.addEventListener("click", () => {
      statusDot.className = "status-dot status-dot--rejected";
      statusLabel.textContent = "Rejected";
      rejectBtn.disabled = true;
      rejectBtn.style.opacity = "0.5";
      if (approveBtn) {
        approveBtn.disabled = true;
        approveBtn.style.opacity = "0.5";
      }
    });
  }
}

// 7. Approvals Ledger Table Filtering
export function initTableFilter() {
  const chips = document.querySelectorAll(".table-filter-bar .chip--filter");
  const rows = document.querySelectorAll(".ledger-table tbody tr");
  chips.forEach(chip => {
    chip.addEventListener("click", () => {
      chips.forEach(c => c.classList.remove("is-active"));
      chip.classList.add("is-active");
      const filter = chip.getAttribute("data-filter");
      rows.forEach(row => {
        if (filter === "all" || row.getAttribute("data-status") === filter) {
          row.style.display = "";
        } else {
          row.style.display = "none";
        }
      });
    });
  });
}

// 8. Dynamic Auth CTA Handler
export async function initAuthCta() {
  const tryBtns = document.querySelectorAll('a[href="/app"], a[href^="/auth/google/login"]');
  const signinBtns = document.querySelectorAll('.nav-signin-btn, a[href="/login"]');
  const signupBtns = document.querySelectorAll('.nav-signup-btn, a[href^="/login?"]');
  if (!tryBtns.length && !signinBtns.length) return;

  function getCookie(name) {
    if (typeof document === "undefined") return "";
    try {
      const match = document.cookie.match(new RegExp('(?:^|;\\s*)' + name + '=([^;]*)'));
      return match ? decodeURIComponent(match[1]) : "";
    } catch {
      return "";
    }
  }

  let isAuthenticated = false;
  try {
    const tok = (typeof localStorage !== "undefined" ? localStorage.getItem("koda_session_token") : "") || getCookie("koda_session_token") || "";
    const url = tok ? `/api/v1/auth/status?st=${encodeURIComponent(tok)}` : "/api/v1/auth/status";
    const headers = tok ? { "X-Koda-Session-Token": tok, "Authorization": `Bearer ${tok}` } : {};
    const resp = await fetch(url, { credentials: "include", headers });
    if (resp.ok) {
      const data = await resp.json();
      if (data && data.authenticated && data.user && data.user.email) {
        isAuthenticated = true;
      }
    }
  } catch (_) {}

  if (!isAuthenticated) {
    tryBtns.forEach(btn => {
      btn.setAttribute("href", "/auth/google/login?return_to=/app");
    });
    signinBtns.forEach(btn => {
      btn.setAttribute("href", "/auth/google/login?return_to=/app");
    });
    signupBtns.forEach(btn => {
      btn.setAttribute("href", "/auth/google/login?return_to=/app");
    });
  } else {
    tryBtns.forEach(btn => {
      btn.setAttribute("href", "/app");
    });
    signinBtns.forEach(btn => {
      btn.textContent = "Workspace";
      btn.setAttribute("href", "/app");
    });
    signupBtns.forEach(btn => {
      btn.style.display = "none";
    });
  }
}

// 9. Auto-run when DOM is ready
document.addEventListener("DOMContentLoaded", () => {
  initTheme();
  initVideoBackground();
  initNav();
  initFooter();
  initHeroApprovalDemo();
  initHeroScrollEffect();
  initTableFilter();
  initAuthCta();
});


// 7. Hero Sticky Parallax Scroll Effect (Kiro.dev style)
export function initHeroScrollEffect() {
  if (document.getElementById('landing-scrollytelling') || document.querySelector('script[src*="landing-scrollytelling"]')) {
    return; // landing-scrollytelling.js handles the smooth 3D scrub
  }
  if (window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
    return;
  }
  const hero = document.querySelector(".hero");
  if (!hero) return;

  let ticking = false;
  window.addEventListener("scroll", () => {
    if (!ticking) {
      window.requestAnimationFrame(() => {
        const scrolled = window.scrollY;
        const vh = window.innerHeight;
        if (scrolled <= vh) {
          const progress = Math.min(1, Math.max(0, scrolled / (vh * 0.7)));
          hero.style.opacity = String(1 - progress * 0.45);
          hero.style.transform = `scale(${1 - progress * 0.035}) translateY(${scrolled * 0.12}px)`;
        } else {
          hero.style.opacity = "0.55";
        }
        ticking = false;
      });
      ticking = true;
    }
  }, { passive: true });
}
