/* ========================================================
   KODA LOGBOOK SHARED JAVASCRIPT
   Handles persistent theme, reading progress, active nav,
   code copying, folder tabs, modals, and toasts.
   ======================================================== */

(function() {
  // 1. Reading Progress & Scrolled Header
  window.addEventListener('scroll', function() {
    const winScroll = document.documentElement.scrollTop || document.body.scrollTop;
    const height = document.documentElement.scrollHeight - document.documentElement.clientHeight;
    const scrolled = height > 0 ? (winScroll / height) * 100 : 0;
    const progress = document.getElementById('scroll-progress');
    if (progress) progress.style.width = scrolled + '%';

    const nav = document.getElementById('site-nav');
    if (nav) {
      if (winScroll > 30) {
        nav.classList.add('is-scrolled');
      } else {
        nav.classList.remove('is-scrolled');
      }
    }
  });

  // 2. Persistent Dark/Light Theme Toggle
  const themeBtn = document.getElementById('theme-toggle');
  const themeIcon = document.getElementById('theme-icon');
  const themeText = document.getElementById('theme-text');

  function updateThemeUI(isDark) {
    if (themeIcon) themeIcon.textContent = isDark ? '☀️' : '🌒';
    if (themeText) themeText.textContent = isDark ? 'Paper Mode' : 'Ink Mode';
  }

  // Initialize UI based on current theme
  const initialDark = document.documentElement.getAttribute('data-theme') === 'dark';
  updateThemeUI(initialDark);

  if (themeBtn) {
    themeBtn.addEventListener('click', function() {
      const isDark = document.documentElement.getAttribute('data-theme') === 'dark';
      const nextDark = !isDark;
      if (nextDark) {
        document.documentElement.setAttribute('data-theme', 'dark');
        try { localStorage.setItem('koda-theme', 'dark'); } catch(e) {}
      } else {
        document.documentElement.setAttribute('data-theme', 'light');
        try { localStorage.setItem('koda-theme', 'light'); } catch(e) {}
      }
      updateThemeUI(nextDark);
    });
  }

  // 3. Dynamic Year in Footer
  const yearEl = document.getElementById('current-year');
  if (yearEl) yearEl.textContent = new Date().getFullYear();

  // 4. Contact Form Handler (Local Audit Queue)
  const contactForm = document.getElementById('contact-form');
  const contactFeedback = document.getElementById('contact-feedback');
  if (contactForm) {
    contactForm.addEventListener('submit', function(e) {
      e.preventDefault();
      if (contactFeedback) {
        contactFeedback.style.display = 'block';
        contactFeedback.textContent = '✓ Note recorded locally to audit queue. Thank you!';
        contactForm.reset();
        setTimeout(() => {
          contactFeedback.style.display = 'none';
        }, 4000);
      }
    });
  }

  // 5. Code Copying with Checkmark Micro-Interaction
  document.querySelectorAll('.code-copy-btn').forEach(btn => {
    btn.addEventListener('click', function() {
      const codeBlock = this.closest('.code-block-logbook');
      const textToCopy = codeBlock ? (codeBlock.querySelector('code')?.innerText || '') : '';
      if (!textToCopy) return;

      navigator.clipboard.writeText(textToCopy).then(() => {
        btn.classList.add('copied');
        const label = btn.querySelector('.copy-btn-label');
        const orig = label ? label.textContent : '';
        if (label) label.textContent = 'Copied!';
        setTimeout(() => {
          btn.classList.remove('copied');
          if (label) label.textContent = orig;
        }, 2200);
      }).catch(() => {
        btn.classList.add('copied');
        setTimeout(() => btn.classList.remove('copied'), 2000);
      });
    });
  });

  // 6. Physical Folder Tabs Handler
  document.querySelectorAll('.folder-tabs').forEach(tabGroup => {
    const tabs = tabGroup.querySelectorAll('.folder-tab');
    tabs.forEach(tab => {
      tab.addEventListener('click', function() {
        const targetId = this.getAttribute('data-tab-target');
        tabs.forEach(t => {
          t.classList.remove('is-active');
          t.setAttribute('aria-selected', 'false');
        });
        this.classList.add('is-active');
        this.setAttribute('aria-selected', 'true');

        if (targetId) {
          const container = tabGroup.closest('.folder-tabs-wrapper') || document;
          container.querySelectorAll('.tab-content-panel').forEach(panel => {
            if (panel.id === targetId) {
              panel.style.display = 'block';
            } else {
              panel.style.display = 'none';
            }
          });
        }
      });
    });
  });

  // 7. Toast Helper Function (Global)
  window.kodaToast = function(message, type = 'approved') {
    let container = document.getElementById('toast-container');
    if (!container) {
      container = document.createElement('div');
      container.id = 'toast-container';
      container.className = 'toast-container-logbook';
      document.body.appendChild(container);
    }

    const toast = document.createElement('div');
    toast.className = 'toast-slip';
    
    let tagClass = 'stamp-tag--approved';
    let tagText = 'APPROVED';
    if (type === 'pending') { tagClass = 'stamp-tag--pending'; tagText = 'PENDING'; }
    if (type === 'rejected') { tagClass = 'stamp-tag--rejected'; tagText = 'REJECTED'; }

    toast.innerHTML = `
      <div style="display:flex;align-items:center;gap:10px;">
        <span class="stamp-tag ${tagClass}">${tagText}</span>
        <span>${message}</span>
      </div>
      <button type="button" style="background:none;border:none;cursor:pointer;font-family:var(--font-mono);font-size:14px;color:var(--ink-soft);" onclick="this.parentElement.remove()">✕</button>
    `;

    container.appendChild(toast);
    requestAnimationFrame(() => toast.classList.add('show'));

    setTimeout(() => {
      toast.classList.remove('show');
      setTimeout(() => toast.remove(), 250);
    }, 3800);
  };

  // 8. Modal Helper Functions (Global)
  window.openKodaModal = function(modalId) {
    const modal = document.getElementById(modalId);
    if (modal) modal.classList.add('is-open');
  };

  window.closeKodaModal = function(modalId) {
    const modal = document.getElementById(modalId);
    if (modal) modal.classList.remove('is-open');
  };
})();
