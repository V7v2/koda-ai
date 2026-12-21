// KODA Logbook Shared Client Runtime
(function() {
  // 1. Initial theme application (avoids flash of light theme)
  const savedTheme = localStorage.getItem('koda_theme') || 'light';
  document.documentElement.setAttribute('data-theme', savedTheme);

  function syncThemeUI(theme) {
    const icon = document.getElementById('theme-icon');
    const text = document.getElementById('theme-text');
    if (icon && text) {
      if (theme === 'dark') {
        icon.textContent = '☀️';
        text.textContent = 'Paper Mode';
      } else {
        icon.textContent = '🌒';
        text.textContent = 'Ink Mode';
      }
    }
  }

  document.addEventListener('DOMContentLoaded', function() {
    syncThemeUI(document.documentElement.getAttribute('data-theme') || 'light');

    // Theme Toggle Handler
    const themeBtn = document.getElementById('theme-toggle');
    if (themeBtn) {
      themeBtn.addEventListener('click', function() {
        const current = document.documentElement.getAttribute('data-theme') === 'dark' ? 'dark' : 'light';
        const next = current === 'dark' ? 'light' : 'dark';
        document.documentElement.setAttribute('data-theme', next);
        localStorage.setItem('koda_theme', next);
        syncThemeUI(next);
      });
    }

    // Reading Scroll Progress
    const progressBar = document.getElementById('scroll-progress');
    if (progressBar) {
      window.addEventListener('scroll', function() {
        const max = document.documentElement.scrollHeight - window.innerHeight;
        const pct = max > 0 ? (window.pageYOffset / max) * 100 : 0;
        progressBar.style.width = pct + '%';
      }, { passive: true });
    }

    // Copy Code Block Micro-interaction
    document.querySelectorAll('.code-copy-btn, .copy-snippet-btn').forEach(btn => {
      btn.addEventListener('click', function() {
        const block = this.closest('.code-block-logbook, .quickstart-box');
        if (!block) return;
        const codeEl = block.querySelector('code, pre, .terminal-content');
        if (!codeEl) return;
        const text = codeEl.innerText || codeEl.textContent;
        navigator.clipboard.writeText(text).then(() => {
          this.classList.add('copied');
          const label = this.querySelector('#copy-btn-label, span:not(.checkmark-svg)');
          const originalText = label ? label.textContent : '';
          if (label) label.textContent = 'Copied!';
          setTimeout(() => {
            this.classList.remove('copied');
            if (label) label.textContent = originalText;
          }, 2200);
        }).catch(err => {
          console.warn('Clipboard write failed:', err);
        });
      });
    });

    // Contact Form Handler
    const contactForm = document.getElementById('contact-form');
    const contactFeedback = document.getElementById('contact-feedback');
    if (contactForm) {
      contactForm.addEventListener('submit', function(e) {
        e.preventDefault();
        if (contactFeedback) {
          contactFeedback.style.display = 'block';
          contactFeedback.textContent = '✓ Note saved to local audit log. Thank you!';
          setTimeout(() => {
            contactFeedback.style.display = 'none';
          }, 4500);
        }
        contactForm.reset();
      });
    }
  });
})();
